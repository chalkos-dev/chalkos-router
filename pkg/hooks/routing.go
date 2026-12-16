package hooks

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// sessionsWait is how long a caller waits before asking again while a session comes up.
const sessionsWait = 5 * time.Second

// Routing answers OK once every BGP session the config does not shut down is established, one at
// least while the router has sessions and one of each VRF with sessions that a virtual router of
// the router's is in, every OSPF neighbour the router has is Full or 2-Way and
// every virtual router that is not shut down runs as master or backup, and RETRY while one does
// not, as after a boot until the sessions and adjacencies come up: a boot's health check and a
// run's ready gate wait for it. A neighbour OSPF has not met yet holds nothing.
// A router without FRR, sessions, neighbours or virtual routers routes as its kernel does, and
// passes.
func (h *Hooks) Routing(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
	s := h.observeRouting(ctx, stopOnError)
	why, err := s.readiness(readyGate)
	if err != nil {
		if s.gatewaysErr != nil {
			return hook.Retry[hook.None](retryAfter, "%v", err)
		}
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	if why != "" {
		return hook.Retry[hook.None](sessionsWait, "%s", why)
	}
	return hook.OK(hook.None{}, "%s%s%s", sessions(s.peers), adjacencies(s.neighbours), running(s.routers))
}

type routingCheck int

const (
	readyGate routingCheck = iota
	manualRelease
)

// readiness distinguishes missing observations from a known routing problem.
// Manual release also counts administratively disabled sessions as down.
func (s routingSnapshot) readiness(check routingCheck) (string, error) {
	for _, err := range []error{s.peersErr, s.neighboursErr, s.routersErr, s.gatewaysErr} {
		if err != nil {
			return "", err
		}
	}
	if why := bgpDown(s.peers, s.gateways, check == manualRelease); why != "" {
		return why, nil
	}
	if d := notUp(s.neighbours); len(d) > 0 {
		return "OSPF adjacencies not up: " + strings.Join(d, ", "), nil
	}
	if d := notRunning(s.routers); len(d) > 0 {
		return "virtual routers not running: " + strings.Join(d, ", "), nil
	}
	return "", nil
}

// bgpDown is why the router's BGP does not route: a session that is not established, also one the
// config shuts down with shutDown, no established session at all of a router that has sessions,
// as when they are all shut down and leave it without an upstream, or none of a VRF of gateways
// that has sessions, which leaves the gateways of that VRF without one, though another VRF's
// session is established; empty otherwise. A VRF of gateways without sessions, as one with static
// routes alone, needs none.
func bgpDown(peers []*status.Peer, gateways map[string][]string, shutDown bool) string {
	if d := down(peers, shutDown); len(d) > 0 {
		return "BGP sessions not established: " + strings.Join(d, ", ")
	}
	if len(peers) > 0 && established(peers) == 0 {
		return "no BGP session established: " + strings.Join(down(peers, true), ", ")
	}
	for _, vrf := range slices.Sorted(maps.Keys(gateways)) {
		var in []*status.Peer
		for _, p := range peers {
			if p.VRF == vrf {
				in = append(in, p)
			}
		}
		if len(in) > 0 && established(in) == 0 {
			return fmt.Sprintf("no BGP session established in VRF %s, the VRF of the virtual routers %s: %s",
				vrf, strings.Join(gateways[vrf], ", "), strings.Join(down(in, true), ", "))
		}
	}
	return ""
}

// down are the sessions of peers that are not established, as "name (neighbor) state", sorted.
// A session the config shuts down is down on purpose and left out unless shutDown, with the state
// shutdown.
func down(peers []*status.Peer, shutDown bool) []string {
	var out []string
	for _, p := range peers {
		switch {
		case p.Shutdown && shutDown:
			out = append(out, fmt.Sprintf("%s (%s) shutdown", p.Name, p.Neighbor))
		case p.State != "Established" && !p.Shutdown:
			out = append(out, fmt.Sprintf("%s (%s) %s", p.Name, p.Neighbor, p.State))
		}
	}
	slices.Sort(out)
	return out
}

// notRunning are the virtual routers vrrpd runs neither as master nor as backup, though they are
// not shut down, as "vrid on interface (family) state".
func notRunning(routers []*status.VRRPRouter) []string {
	var out []string
	for _, r := range routers {
		if !r.Shutdown && !r.Running() {
			out = append(out, fmt.Sprintf("%d on %s (%s) %s", r.VRID, r.Interface, r.Family, r.State))
		}
	}
	return out
}

// shutDown are the virtual routers that are shut down, as "vrid on interface (family)".
func shutDown(routers []*status.VRRPRouter) []string {
	var out []string
	for _, r := range routers {
		if r.Shutdown {
			out = append(out, fmt.Sprintf("%d on %s (%s)", r.VRID, r.Interface, r.Family))
		}
	}
	return out
}

// notUp are the OSPF neighbours whose adjacency is not up, as "router ID on interface (vrf,
// family) state".
func notUp(neighbours []*status.OSPFNeighbor) []string {
	var out []string
	for _, n := range neighbours {
		if !n.Up() {
			out = append(out, fmt.Sprintf("%s on %s (%s, %s) %s", n.RouterID, n.Interface, n.VRF, n.Family, n.State))
		}
	}
	return out
}

func established(peers []*status.Peer) int {
	n := 0
	for _, p := range peers {
		if p.State == "Established" {
			n++
		}
	}
	return n
}

// sessions counts the established sessions and those the config shuts down for a message.
func sessions(peers []*status.Peer) string {
	s := fmt.Sprintf("%d BGP sessions established", established(peers))
	if n := len(peers) - established(peers) - len(down(peers, false)); n > 0 {
		s += fmt.Sprintf(", %d shut down", n)
	}
	return s
}

// running counts the virtual routers that run for a message, which leaves them out without any.
func running(routers []*status.VRRPRouter) string {
	n := 0
	for _, r := range routers {
		if r.Running() {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d virtual routers running", n)
}

// adjacencies counts the OSPF adjacencies for a message, which leaves them out without any.
func adjacencies(neighbours []*status.OSPFNeighbor) string {
	if len(neighbours) == 0 {
		return ""
	}
	return fmt.Sprintf(", %d OSPF adjacencies up", len(neighbours))
}
