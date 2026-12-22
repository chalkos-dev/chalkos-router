package hooks

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
)

// Status returns the router's section of a node's status. Each part is left out if the image does
// not have the feature or the router has nothing to show for it:
//
//   - its BGP sessions, a problem while one that the config does not shut down is not established
//   - its OSPF neighbours, a problem while one is neither Full nor 2-Way
//   - its virtual routers, a problem while one that is not shut down runs neither as master nor as
//     backup, or while one is shut down without a hold
//   - the VRRP hold
//   - the sessions, bindings and pools of its NAT64 instances
//   - the leases of its DHCP servers
//   - the units of its DHCP relays
//   - its LLDP neighbours
func (h *Hooks) Status(ctx context.Context, c hook.Call, _ hook.None) hook.Result[display.Status] {
	routing := h.observeRouting(ctx, collectAll)
	markers := h.observeHold(routing.routersErr == nil && len(routing.routers) > 0)
	s := display.Status{Blocks: routingBlocks(c.Self, routing, markers)}
	switch instances, err := h.nat64(ctx); {
	case err != nil:
		s.Blocks = append(s.Blocks, display.Block{Line: "nat64: unknown: " + err.Error(), Problem: true})
	case len(instances) > 0:
		t := &display.Table{Columns: []string{"NAME", "SESSIONS", "BINDINGS", "TCP", "UDP", "ICMP"}}
		for _, n := range instances {
			row := []string{n.name, strconv.FormatUint(n.sessions, 10), strconv.FormatUint(n.bindings, 10)}
			for _, size := range n.pools {
				row = append(row, strconv.FormatUint(size, 10))
			}
			t.Rows = append(t.Rows, row)
		}
		s.Blocks = append(s.Blocks, display.Block{Line: "nat64:", Table: t})
	}
	if b, ok := h.dhcpBlock(ctx); ok {
		s.Blocks = append(s.Blocks, b)
	}
	if b, ok := h.relayBlock(ctx); ok {
		s.Blocks = append(s.Blocks, b)
	}
	if b, ok := h.lldpBlock(ctx); ok {
		s.Blocks = append(s.Blocks, b)
	}
	return hook.OK(s, "")
}

// routingBlocks renders what was already read. It asks neither FRR nor the file system.
func routingBlocks(self string, state routingSnapshot, markers holdStatus) []display.Block {
	blocks := []display.Block{}
	if b, ok := state.bgpBlock(); ok {
		blocks = append(blocks, b)
	}
	if b, ok := state.ospfBlock(); ok {
		blocks = append(blocks, b)
	}
	blocks = append(blocks, state.vrrpBlocks(self, markers)...)
	if b, ok := markers.restoringBlock(self); ok {
		blocks = append(blocks, b)
	}
	return blocks
}

func (s routingSnapshot) bgpBlock() (display.Block, bool) {
	peers, peersErr := s.peers, s.peersErr
	switch {
	case peersErr != nil:
		return display.Block{Line: "bgp: unknown: " + peersErr.Error(), Problem: true}, true
	case len(peers) > 0:
		t := &display.Table{Columns: []string{"VRF", "PEER", "NEIGHBOR", "STATE", "UP", "RECEIVED", "SENT", "BFD"}}
		for _, p := range peers {
			state, up := p.State, "-"
			switch {
			case p.Shutdown:
				state = "shutdown"
			case p.State == "Established":
				up = (time.Duration(p.UptimeSeconds) * time.Second).String()
			}
			t.Rows = append(t.Rows, []string{p.VRF, p.Name, p.Neighbor, state, up,
				strconv.FormatUint(uint64(p.PrefixesReceived), 10), strconv.FormatUint(uint64(p.PrefixesSent), 10), cmp.Or(p.BFD, "-")})
		}
		return display.Block{Line: "bgp:", Table: t, Problem: len(down(peers, false)) > 0}, true
	}
	return display.Block{}, false
}

func (s routingSnapshot) ospfBlock() (display.Block, bool) {
	neighbours, neighboursErr := s.neighbours, s.neighboursErr
	switch {
	case neighboursErr != nil:
		return display.Block{Line: "ospf: unknown: " + neighboursErr.Error(), Problem: true}, true
	case len(neighbours) > 0:
		t := &display.Table{Columns: []string{"VRF", "FAMILY", "NEIGHBOR", "INTERFACE", "STATE"}}
		for _, n := range neighbours {
			t.Rows = append(t.Rows, []string{n.VRF, n.Family, n.RouterID, n.Interface, n.State})
		}
		return display.Block{Line: "ospf:", Table: t, Problem: len(notUp(neighbours)) > 0}, true
	}
	return display.Block{}, false
}

func (s routingSnapshot) vrrpBlocks(self string, markers holdStatus) []display.Block {
	var blocks []display.Block
	routers, routersErr := s.routers, s.routersErr
	why, readErr := s.readiness(readyGate)
	var off []string
	for _, p := range s.peers {
		if p.Shutdown {
			off = append(off, fmt.Sprintf("%s (%s)", p.Name, p.Neighbor))
		}
	}
	hold := markers.holdBlock(self, readErr == nil && why == "", off)
	switch {
	case routersErr != nil:
		blocks = append(blocks, display.Block{Line: "vrrp: unknown: " + routersErr.Error(), Problem: true})
	case len(routers) > 0:
		t := &display.Table{Columns: []string{"INTERFACE", "VRID", "FAMILY", "STATE", "PRIORITY"}}
		for _, r := range routers {
			state := r.State
			if r.Shutdown {
				state += " (shut down)"
			}
			t.Rows = append(t.Rows, []string{r.Interface, strconv.Itoa(r.VRID), r.Family, state, strconv.Itoa(r.Priority)})
		}
		// A virtual router stays shut down during a hold. It also stays shut down after a restore
		// whose reload failed, which is a problem.
		held, err := markers.held, markers.heldErr
		b := display.Block{Line: "vrrp:", Table: t, Problem: len(notRunning(routers)) > 0 || err != nil || (!held && len(shutDown(routers)) > 0)}
		// Show the hold in the line above the virtual routers that it keeps shut down.
		if hold != nil {
			b.Line, b.Problem, hold = hold.Line, b.Problem || hold.Problem, nil
		}
		blocks = append(blocks, b)
	}
	if hold != nil {
		blocks = append(blocks, *hold)
	}
	return blocks
}

// holdBlock returns the status line of the VRRP hold with the time when it began, or nil if there
// is none.
//
// The hold is a problem if it looks abandoned: the router has rebooted since the hold began, and it
// routes. The run's bgp-restore only waits for that. The router cannot see whether a run is still
// about to end the hold, so the line only suggests the release. release-hold counts the sessions in
// shutDown, as "name (neighbor)", as down, so the line mentions them.
func (s holdStatus) holdBlock(self string, routes bool, shutDown []string) *display.Block {
	o, err := s.record, s.readErr
	switch {
	case err != nil:
		return &display.Block{Line: "vrrp: hold: unknown: " + err.Error(), Problem: true}
	case o == nil:
		return nil
	case o.Since.IsZero():
		return &display.Block{Line: "vrrp: held for an upgrade"}
	}
	since := o.Since.Format(time.RFC3339)
	if s.rebooted && routes {
		if len(shutDown) > 0 {
			return &display.Block{Line: fmt.Sprintf("vrrp: held since %s though %s rebooted and routes; if no upgrade run is under way, release-hold counts the shut-down BGP sessions %s as down: "+
				"bring them up with shutdown: false, or check the upstream of the gateway the hold keeps and release it with chalkctl router release-hold --node %s --force",
				since, self, strings.Join(shutDown, ", "), self), Problem: true}
		}
		return &display.Block{Line: fmt.Sprintf("vrrp: held since %s though %s rebooted and routes; if no upgrade run is under way release it with chalkctl router release-hold --node %s", since, self, self), Problem: true}
	}
	return &display.Block{Line: "vrrp: held for an upgrade since " + since}
}

// restoringBlock returns the status line for a graceful shutdown or VRRP hold whose final reload of
// frr.service failed, or false if there is none. This is a problem, because FRR may keep the
// shutdown until a reload succeeds.
func (s holdStatus) restoringBlock(self string) (display.Block, bool) {
	restoring, err := s.restoring, s.restoringErr
	switch {
	case err != nil:
		return display.Block{Line: "hold: unknown: " + err.Error(), Problem: true}, true
	case !restoring:
		return display.Block{}, false
	}
	return display.Block{Line: fmt.Sprintf("hold: the reload of frr.service that ends it failed; release it with chalkctl router release-hold --node %s", self), Problem: true}, true
}
