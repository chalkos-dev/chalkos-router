package hooks

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// PeerCarriesArgs has the router that is about to reboot, the virtual routers it is master of, and
// those that each other router runs as backup. They come from the cluster's facts and have the form
// "vrid (family)".
type PeerCarriesArgs struct {
	Away    string     `json:"away"`
	Masters []string   `json:"masters"`
	Backups [][]string `json:"backups"`
}

// uncovered returns the virtual routers that away is master of and no other router runs as backup.
func (a PeerCarriesArgs) uncovered() []string {
	var out []string
	for _, m := range a.Masters {
		if !slices.ContainsFunc(a.Backups, func(b []string) bool { return slices.Contains(b, m) }) {
			out = append(out, m)
		}
	}
	return out
}

// PeerCarries runs on another router than away and checks whether it carries the routes while away
// reboots. It returns OK if all of these are true:
//
//   - The router announces no graceful shutdown. One whose final reload has not succeeded counts too.
//   - Another router runs each virtual router that away is master of as backup.
//   - Each of its own BGP sessions is established, except those that the config shuts down. If it has
//     sessions, at least one is established. The same applies to the sessions in the VRF of each
//     virtual router that it would take over from away.
//   - Each of its OSPF neighbours is Full or 2-Way.
//   - None of its own virtual routers is shut down, and each runs as master or backup, so that it can
//     take away's addresses.
//
// Otherwise it denies with PEER_DOWN or SHUT_DOWN, and a gate asks again until its timeout.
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
	// The virtual routers that this router takes over from away. Their VRFs need an upstream.
	var taken []*status.VRRPRouter
	for _, r := range routers {
		if slices.Contains(a.Masters, fmt.Sprintf("%d (%s)", r.VRID, r.Family)) {
			taken = append(taken, r)
		}
	}
	return taken
}

// peerReadiness checks the other protocols after the BGP sessions have passed.
func peerReadiness(self, away string, peers []*status.Peer, routers []*status.VRRPRouter, neighbours []*status.OSPFNeighbor, err error) hook.Result[hook.None] {
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	if d := notUp(neighbours); len(d) > 0 {
		return hook.Denied[hook.None](PeerDown, "%s cannot carry the routes while %s reboots: OSPF adjacencies not up: %s", self, away, strings.Join(d, ", "))
	}
	// FRR still has the shutdown of a hold if bgp-restore removed the marker but its reload failed.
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
