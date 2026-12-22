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

// RoutesCommand returns the vtysh command that shows the paths of a family, ipv4 or ipv6, in the
// VRF with the given name, or in the default VRF if the name is empty. With a valid prefix, it only
// asks for the paths within it, so that a router with a full table answers quickly:
//
//	show bgp [vrf <name>] <family> unicast detail json
//	show bgp [vrf <name>] <family> unicast <prefix> longer-prefixes json detail
//
// Both print the same paths. The first prints each prefix as a list of its paths, because FRR reads
// detail as detail-routes there. The second has json detail and prints each prefix as an object
// with its paths in the field paths.
func RoutesCommand(vrf, family string, prefix netip.Prefix) string {
	command := "show bgp "
	if vrf != "" {
		command += "vrf " + vrf + " "
	}
	command += family + " unicast "
	if prefix.IsValid() {
		return command + prefix.String() + " longer-prefixes json detail"
	}
	return command + "detail json"
}

// BGPRoute is a path that BGP selected and installs for a prefix.
type BGPRoute struct {
	Prefix string `json:"prefix"`
	// ASPath has the path's AS numbers, separated by spaces. Peer is the neighbour that sent the
	// path. Both are empty for a route that the router originates.
	ASPath   string   `json:"asPath"`
	Peer     string   `json:"peer"`
	NextHops []string `json:"nextHops"`
	// LocalPref is nil for a path without one.
	LocalPref   *uint32  `json:"localPref"`
	MED         uint32   `json:"med"`
	Communities []string `json:"communities"`
	// Best is set for the best path. The other paths are equal paths that are installed with it.
	Best bool `json:"best"`
	// ImportedFrom is the VRF from whose instance the path was imported. It is empty for a path
	// from the instance's own peers or networks.
	ImportedFrom string `json:"importedFrom"`
}

// path is a path as printed by the commands from RoutesCommand.
type path struct {
	// ImportedFrom is set for a path that the instance imports from another VRF. NHVRFName is that
	// VRF's name.
	ImportedFrom string `json:"importedFrom"`
	NHVRFName    string `json:"nhVrfName"`

	ASPath struct {
		String string `json:"string"`
	} `json:"aspath"`
	Metric    uint32  `json:"metric"`
	LocalPref *uint32 `json:"locPrf"`
	Valid     bool    `json:"valid"`
	Multipath bool    `json:"multipath"`
	// Local is set for a network or aggregate of the instance and for a path imported from another
	// VRF. Sourced is set for a network, a redistributed route and an imported path. FRR sets
	// neither for a path from a peer.
	Local   bool `json:"local"`
	Sourced bool `json:"sourced"`
	Best    *struct {
		Overall bool `json:"overall"`
	} `json:"bestpath"`
	NextHops []struct {
		IP string `json:"ip"`
	} `json:"nexthops"`
	Peer struct {
		PeerID    string `json:"peerId"`
		Interface string `json:"interface"`
	} `json:"peer"`
	Community *struct {
		List []string `json:"list"`
	} `json:"community"`
	LargeCommunity *struct {
		List []string `json:"list"`
	} `json:"largeCommunity"`
}

// prefixPaths are the paths of a prefix. In JSON, they are a list or an object with the list in
// paths.
type prefixPaths []path

func (ps *prefixPaths) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '{' {
		var entry struct {
			Paths []path `json:"paths"`
		}
		err := json.Unmarshal(data, &entry)
		*ps = entry.Paths
		return err
	}
	return json.Unmarshal(data, (*[]path)(ps))
}

// ParseRoutes reads the output of the commands from RoutesCommand and returns the routes that BGP
// selected, sorted by prefix: the best path of each prefix and the equal paths installed with it.
// Without a BGP instance, FRR prints a warning and no routes.
func ParseRoutes(data []byte) ([]*BGPRoute, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("bgpd did not answer")
	}
	var table struct {
		Routes map[string]prefixPaths `json:"routes"`
	}
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, fmt.Errorf("read FRR's BGP paths: %w", err)
	}
	var routes []*BGPRoute
	for prefix, paths := range table.Routes {
		for _, p := range paths {
			best := p.Best != nil && p.Best.Overall
			if !p.Valid || !best && !p.Multipath {
				continue
			}
			r := &BGPRoute{Prefix: prefix, MED: p.Metric, LocalPref: p.LocalPref, Best: best}
			switch {
			case p.ImportedFrom != "":
				// FRR marks an imported path as local. The path keeps the AS path from its VRF,
				// where the router's own networks have the path Local. If it has no VRF name for
				// its next hop, use the route distinguisher it came from.
				r.ImportedFrom = cmp.Or(p.NHVRFName, p.ImportedFrom)
				if p.ASPath.String != "Local" {
					r.ASPath = p.ASPath.String
				}
			case !p.Local && !p.Sourced:
				r.ASPath = p.ASPath.String
				r.Peer = cmp.Or(p.Peer.Interface, p.Peer.PeerID)
			}
			for _, h := range p.NextHops {
				if h.IP != "" && !slices.Contains(r.NextHops, h.IP) {
					r.NextHops = append(r.NextHops, h.IP)
				}
			}
			if p.Community != nil {
				r.Communities = append(r.Communities, p.Community.List...)
			}
			if p.LargeCommunity != nil {
				r.Communities = append(r.Communities, p.LargeCommunity.List...)
			}
			routes = append(routes, r)
		}
	}
	slices.SortStableFunc(routes, func(a, b *BGPRoute) int {
		if c := comparePrefixes(a.Prefix, b.Prefix); c != 0 {
			return c
		}
		// Sort the best path first.
		switch {
		case a.Best && !b.Best:
			return -1
		case b.Best && !a.Best:
			return 1
		}
		return strings.Compare(a.Peer, b.Peer)
	})
	return routes, nil
}

// comparePrefixes sorts address ranges by family, address and length, and other strings after them.
func comparePrefixes(a, b string) int {
	pa, errA := netip.ParsePrefix(a)
	pb, errB := netip.ParsePrefix(b)
	switch {
	case errA != nil || errB != nil:
		return strings.Compare(a, b)
	case pa.Addr() != pb.Addr():
		return pa.Addr().Compare(pb.Addr())
	}
	return pa.Bits() - pb.Bits()
}
