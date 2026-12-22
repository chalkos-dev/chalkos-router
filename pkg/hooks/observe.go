package hooks

import (
	"cmp"
	"context"
	"fmt"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
)

// routingSnapshot has what was read from each protocol, with the errors. An error differs from an
// empty result: the status can still show the other protocols, but a hook that decides about a
// disruption must retry.
type routingSnapshot struct {
	peers         []*status.Peer
	neighbours    []*status.OSPFNeighbor
	routers       []*status.VRRPRouter
	gateways      map[string][]string
	peersErr      error
	neighboursErr error
	routersErr    error
	gatewaysErr   error
}

type observationMode int

const (
	stopOnError observationMode = iota
	collectAll
)

// observeRouting reads the state of all protocols. The status needs all of them. The hooks that
// decide about a disruption stop at the first failed read.
func (h *Hooks) observeRouting(ctx context.Context, mode observationMode) routingSnapshot {
	var s routingSnapshot
	s.peers, s.peersErr = h.peers(ctx)
	if mode == stopOnError && s.peersErr != nil {
		return s
	}
	s.neighbours, s.neighboursErr = h.ospfNeighbors(ctx)
	if mode == stopOnError && s.neighboursErr != nil {
		return s
	}
	s.routers, s.routersErr = h.virtualRouters(ctx)
	if s.peersErr == nil && s.routersErr == nil {
		s.gateways, s.gatewaysErr = h.gateways(s.peers, s.routers)
	}
	return s
}

// peers returns the router's BGP sessions, or nil without FRR.
func (h *Hooks) peers(ctx context.Context) ([]*status.Peer, error) {
	if h.o.Vtysh == "" {
		return nil, nil
	}
	return status.ReadPeers(ctx, h.o.Run, h.o.Vtysh)
}

// ospfNeighbors returns the neighbours of the router's OSPF instances in the default VRF and in the
// VRFs of the node's VRF devices. It returns nil without FRR or its OSPF daemons.
func (h *Hooks) ospfNeighbors(ctx context.Context) ([]*status.OSPFNeighbor, error) {
	if h.o.Vtysh == "" || !h.o.OSPF {
		return nil, nil
	}
	out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.OSPFNeighborsCommand("ipv4", ""))
	if err != nil {
		return nil, err
	}
	neighbours, err := status.ParseOSPFNeighbors(out)
	if err != nil {
		return nil, err
	}
	links, err := h.o.Links()
	if err != nil {
		return nil, err
	}
	vrfs := []string{derive.DefaultVRF}
	for _, l := range links {
		// The name is part of a vtysh command, and other characters could end that command. FRR
		// reads the VRF name all as every VRF, and the OSPF kind refuses it.
		if l.Kind == "vrf" && l.Name != "all" && derive.PlainInterface.MatchString(l.Name) {
			vrfs = append(vrfs, l.Name)
		}
	}
	for _, vrf := range vrfs {
		out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.OSPFNeighborsCommand("ipv6", vrf))
		if err != nil {
			return nil, err
		}
		ns, err := status.ParseOSPF6Neighbors(vrf, out)
		if err != nil {
			return nil, err
		}
		neighbours = append(neighbours, ns...)
	}
	status.SortOSPFNeighbors(neighbours)
	return neighbours, nil
}

// virtualRouters returns the router's virtual routers of each family, or nil without FRR or vrrpd.
func (h *Hooks) virtualRouters(ctx context.Context) ([]*status.VRRPRouter, error) {
	if h.o.Vtysh == "" || !h.o.VRRP {
		return nil, nil
	}
	out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.VRRPCommand)
	if err != nil {
		return nil, err
	}
	return status.ParseVRRP(out)
}

// gateways returns the routers by the VRF of their links, as "vrid on interface (family)", for
// bgpDown. If a link is missing, for example because it was removed after FRR answered, the VRF is
// unknown and gateways returns an error. It returns nil if the router has no sessions, because no
// VRF needs an upstream then.
func (h *Hooks) gateways(peers []*status.Peer, routers []*status.VRRPRouter) (map[string][]string, error) {
	if len(peers) == 0 || len(routers) == 0 {
		return nil, nil
	}
	links, err := h.o.Links()
	if err != nil {
		return nil, err
	}
	vrfs := map[string]string{}
	for _, l := range links {
		vrfs[l.Name] = l.VRF
	}
	out := map[string][]string{}
	for _, r := range routers {
		vrf, ok := vrfs[r.Interface]
		if !ok {
			return nil, fmt.Errorf("the VRF of the virtual router %d on %s (%s): the node has no device %s", r.VRID, r.Interface, r.Family, r.Interface)
		}
		vrf = cmp.Or(vrf, derive.DefaultVRF)
		out[vrf] = append(out[vrf], fmt.Sprintf("%d on %s (%s)", r.VRID, r.Interface, r.Family))
	}
	return out, nil
}
