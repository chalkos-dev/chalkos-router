package status

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// OSPFRoutesCommand returns the vtysh command that shows the routes OSPF gave zebra in the default
// VRF: from ospfd for ipv4 and from ospf6d for ipv6. If the prefix is valid, only the routes within
// it are shown:
//
//	show <ip|ipv6> route [<prefix> longer-prefixes] <ospf|ospf6> json
func OSPFRoutesCommand(family string, prefix netip.Prefix) string {
	command, protocol := "show ip route ", "ospf"
	if family == "ipv6" {
		command, protocol = "show ipv6 route ", "ospf6"
	}
	if prefix.IsValid() {
		command += prefix.String() + " longer-prefixes "
	}
	return command + protocol + " json"
}

// OSPFRoute is a route that OSPF gave zebra.
type OSPFRoute struct {
	Prefix string `json:"prefix"`
	// Installed is set if zebra installed the route in the kernel. Another protocol's route with a
	// lower distance takes precedence over it.
	Installed bool `json:"installed"`
	// Metric is the route's cost.
	Metric uint32 `json:"metric"`
	// NextHops have the form "<address> on <interface>", or "on <interface>" for a next hop without
	// an address.
	NextHops []string `json:"nextHops"`
}

// ParseOSPFRoutes reads the routes printed by the command from OSPFRoutesCommand and sorts them by
// prefix.
func ParseOSPFRoutes(data []byte) ([]*OSPFRoute, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("zebra did not answer")
	}
	var table map[string][]struct {
		Installed bool   `json:"installed"`
		Metric    uint32 `json:"metric"`
		NextHops  []struct {
			IP        string `json:"ip"`
			Interface string `json:"interfaceName"`
		} `json:"nexthops"`
	}
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, fmt.Errorf("read zebra's OSPF routes: %w", err)
	}
	var routes []*OSPFRoute
	for prefix, entries := range table {
		for _, e := range entries {
			r := &OSPFRoute{Prefix: prefix, Installed: e.Installed, Metric: e.Metric}
			for _, h := range e.NextHops {
				hop := "on " + h.Interface
				if h.IP != "" {
					hop = h.IP + " " + hop
				}
				r.NextHops = append(r.NextHops, hop)
			}
			routes = append(routes, r)
		}
	}
	slices.SortStableFunc(routes, func(a, b *OSPFRoute) int { return comparePrefixes(a.Prefix, b.Prefix) })
	return routes, nil
}

// OSPFNeighborsCommand returns the vtysh command that shows OSPF's neighbours of a family. For
// ipv4, it shows those of every VRF's OSPFv2 instance, by VRF. For ipv6, it shows only those of the
// given VRF's OSPFv3 instance, because ospf6d prints the instances of all VRFs without the VRFs'
// names.
func OSPFNeighborsCommand(family, vrf string) string {
	if family == "ipv6" {
		return "show ipv6 ospf6 vrf " + vrf + " neighbor json"
	}
	return "show ip ospf vrf all neighbor json"
}

// OSPFNeighbor is a neighbour of an OSPF instance.
type OSPFNeighbor struct {
	VRF    string `json:"vrf"`
	Family string `json:"family"`
	// RouterID is the neighbour's router ID. Interface is the router's link to the neighbour.
	RouterID  string `json:"routerID"`
	Interface string `json:"interface"`
	// State is the adjacency's state, such as Full, 2-Way, ExStart or Init. ospf6d writes 2-Way as
	// Twoway.
	State string `json:"state"`
}

// Up reports whether the adjacency is up. The state is then Full, or 2-Way between two routers on a
// broadcast link if neither is the designated router.
func (n *OSPFNeighbor) Up() bool {
	return n.State == "Full" || n.State == "2-Way" || n.State == "Twoway"
}

// ParseOSPFNeighbors reads ospfd's answer to OSPFNeighborsCommand: the neighbours of each VRF's
// instance. ospfd prints the state with the neighbour's role, such as Full/DR, and the interface
// with the router's address on it, such as eth1:192.0.2.1. An empty answer has no neighbours.
func ParseOSPFNeighbors(data []byte) ([]*OSPFNeighbor, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var vrfs map[string]struct {
		Neighbors map[string][]struct {
			State     string `json:"nbrState"`
			Interface string `json:"ifaceName"`
		} `json:"neighbors"`
	}
	if err := json.Unmarshal(data, &vrfs); err != nil {
		return nil, fmt.Errorf("read ospfd's neighbours: %w", err)
	}
	var out []*OSPFNeighbor
	for vrf, v := range vrfs {
		for id, entries := range v.Neighbors {
			for _, e := range entries {
				state, _, _ := strings.Cut(e.State, "/")
				iface, _, _ := strings.Cut(e.Interface, ":")
				out = append(out, &OSPFNeighbor{VRF: vrf, Family: "ipv4", RouterID: id, Interface: iface, State: state})
			}
		}
	}
	return out, nil
}

// ParseOSPF6Neighbors reads ospf6d's answer to OSPFNeighborsCommand for the VRF. The answer is
// empty if the VRF has no instance.
func ParseOSPF6Neighbors(vrf string, data []byte) ([]*OSPFNeighbor, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var answer struct {
		Neighbors []struct {
			RouterID  string `json:"neighborId"`
			State     string `json:"state"`
			Interface string `json:"interfaceName"`
		} `json:"neighbors"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, fmt.Errorf("read ospf6d's neighbours of the VRF %s: %w", vrf, err)
	}
	var out []*OSPFNeighbor
	for _, n := range answer.Neighbors {
		out = append(out, &OSPFNeighbor{VRF: vrf, Family: "ipv6", RouterID: n.RouterID, Interface: n.Interface, State: n.State})
	}
	return out, nil
}

// SortOSPFNeighbors sorts neighbours by VRF (default first), family, interface and router ID.
func SortOSPFNeighbors(ns []*OSPFNeighbor) {
	slices.SortFunc(ns, func(a, b *OSPFNeighbor) int {
		return cmp.Or(strings.Compare(vrfOrder(a.VRF), vrfOrder(b.VRF)), strings.Compare(a.Family, b.Family),
			strings.Compare(a.Interface, b.Interface), strings.Compare(a.RouterID, b.RouterID))
	})
}
