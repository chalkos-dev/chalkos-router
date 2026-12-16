package hooks

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// PeerCarriesArgs name the router that is to reboot, the virtual routers it is master of, and
// those each other router runs as backup, by the cluster's facts, as "vrid (family)".
type PeerCarriesArgs struct {
	Away    string     `json:"away"`
	Masters []string   `json:"masters"`
	Backups [][]string `json:"backups"`
}

// uncovered are the virtual routers away is master of that no other router runs as backup.
func (a PeerCarriesArgs) uncovered() []string {
	var out []string
	for _, m := range a.Masters {
		if !slices.ContainsFunc(a.Backups, func(b []string) bool { return slices.Contains(b, m) }) {
			out = append(out, m)
		}
	}
	return out
}

// PeerCarries answers, on another router than away, whether it carries the routes while away
// reboots: OK while every session of its own that the config does not shut down is established,
// one at least while it has sessions and one of the VRF of each of its virtual routers that away
// is master of, while that VRF has sessions, every OSPF neighbour it has is Full or 2-Way, every
// virtual router of its own runs as master or backup, ready to take away's addresses, another router runs each virtual router away is master
// of as backup, and neither it nor a virtual router of its own is shut down; DENIED PEER_DOWN or
// SHUT_DOWN otherwise, which a gate asks again until its timeout. A graceful shutdown whose end
// did not reload yet counts as one.
func (h *Hooks) PeerCarries(ctx context.Context, c hook.Call, a PeerCarriesArgs) hook.Result[hook.None] {
	if h.o.Vtysh == "" {
		return hook.OK(hook.None{}, "%s runs no BGP", c.Self)
	}
	shutdown, err := h.holding()
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if shutdown {
		return hook.Denied[hook.None](ShutDown, "%s announces a graceful shutdown of its own, so it carries no routes while %s reboots", c.Self, a.Away)
	}
	if u := a.uncovered(); len(u) > 0 {
		return hook.Denied[hook.None](PeerDown, "no other router runs as backup the virtual routers %s is master of: %s", a.Away, strings.Join(u, ", "))
	}
	peers, err := h.peers(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	routers, err := h.virtualRouters(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	gateways, err := h.gateways(peers, a.taken(routers))
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if why := bgpDown(peers, gateways, false); why != "" {
		return hook.Denied[hook.None](PeerDown, "%s cannot carry the routes while %s reboots: %s", c.Self, a.Away, why)
	}
	neighbours, err := h.ospfNeighbors(ctx)
	return peerReadiness(c.Self, a.Away, peers, routers, neighbours, err)
}

func (a PeerCarriesArgs) taken(routers []*status.VRRPRouter) []*status.VRRPRouter {
	// The virtual routers the router takes from away, whose gateways need an upstream.
	var taken []*status.VRRPRouter
	for _, r := range routers {
		if slices.Contains(a.Masters, fmt.Sprintf("%d (%s)", r.VRID, r.Family)) {
			taken = append(taken, r)
		}
	}
	return taken
}

// Check the remaining protocols only after the peer passes the BGP gate.
func peerReadiness(self, away string, peers []*status.Peer, routers []*status.VRRPRouter, neighbours []*status.OSPFNeighbor, err error) hook.Result[hook.None] {
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	if d := notUp(neighbours); len(d) > 0 {
		return hook.Denied[hook.None](PeerDown, "%s cannot carry the routes while %s reboots: OSPF adjacencies not up: %s", self, away, strings.Join(d, ", "))
	}
	// FRR keeps a hold's shutdown when bgp-restore removed the marker but its reload failed.
	if d := shutDown(routers); len(d) > 0 {
		return hook.Denied[hook.None](ShutDown, "%s cannot take the virtual addresses while %s reboots: virtual routers shut down: %s", self, away, strings.Join(d, ", "))
	}
	if d := notRunning(routers); len(d) > 0 {
		return hook.Denied[hook.None](PeerDown, "%s cannot take the virtual addresses while %s reboots: virtual routers not running: %s", self, away, strings.Join(d, ", "))
	}
	received := uint32(0)
	for _, p := range peers {
		received += p.PrefixesReceived
	}
	return hook.OK(hook.None{}, "%s carries the routes: %s, %d prefixes received%s%s", self, sessions(peers), received, adjacencies(neighbours), running(routers))
}
