package hooks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// Shutdown announces a graceful shutdown of the router's BGP sessions (RFC 8326) before a reboot.
// It writes the marker and reloads frr.service, whose fill then changes the config:
//
//   - It adds bgp graceful-shutdown to each BGP instance and the highest cost to each OSPF link. Peers
//     and neighbours then prefer other paths while the sessions and adjacencies stay up.
//   - It shuts down each virtual router, so that another router on its link takes its addresses.
//
// The marker is in /run, so the reboot removes it. Shutdown writes the VRRP hold before the marker.
// The hold survives the reboot and keeps the virtual routers shut down until Restore, which runs
// once the router routes again. A router with a higher priority therefore does not take its
// addresses back too early. A router without FRR has nothing to shut down.
func (h *Hooks) Shutdown(ctx context.Context, c hook.Call, _ hook.None) hook.Result[hook.None] {
	if h.o.Vtysh == "" {
		return hook.OK(hook.None{}, "%s runs no BGP", c.Self)
	}
	if h.o.VRRPHold != "" {
		if err := h.writeHold(); err != nil {
			return hook.Retry[hook.None](retryAfter, "%v", err)
		}
	}
	if err := writeWithDir(h.o.Marker, nil); err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if err := h.reload(ctx); err != nil {
		return hook.Retry[hook.None](retryAfter, "reload frr.service: %v", err)
	}
	if h.o.VRRP {
		return hook.OK(hook.None{}, "%s announces a graceful shutdown of its BGP sessions and shuts its virtual routers down", c.Self)
	}
	return hook.OK(hook.None{}, "%s announces a graceful shutdown of its BGP sessions", c.Self)
}

// Restore ends the VRRP hold, which survives a reboot. It also ends a graceful shutdown that no
// reboot has cleared, for example because the run stopped before the reboot. If there is neither,
// it changes nothing.
func (h *Hooks) Restore(ctx context.Context, c hook.Call, _ hook.None) hook.Result[hook.None] {
	ended, err := h.end(ctx)
	switch {
	case err != nil:
		return hook.Retry[hook.None](retryAfter, "%v", err)
	case !ended:
		return hook.OK(hook.None{}, "%s announces no graceful shutdown", c.Self)
	}
	return hook.OK(hook.None{}, "%s ends its graceful shutdown", c.Self)
}

// ReleaseHoldArgs are release-hold's arguments.
type ReleaseHoldArgs struct {
	// Force releases the hold even if the router does not route yet.
	Force bool `json:"force"`
}

// ReleaseHold does the same as Restore, at an operator's request. It is for the hold of an
// abandoned run, which would otherwise keep the virtual routers shut down through every later
// reboot.
//
// Like a run's ready gate before Restore, it requires that the router routes, so that a router with
// a higher priority and preempt does not take its addresses back too early. Without Force, it
// denies with PEER_DOWN while a session, an adjacency or a virtual router is down. Sessions that
// the config shuts down count as down too. If there is no hold, it changes nothing.
func (h *Hooks) ReleaseHold(ctx context.Context, c hook.Call, a ReleaseHoldArgs) hook.Result[hook.None] {
	pending, err := h.pending()
	switch {
	case err != nil:
		return hook.Retry[hook.None](retryAfter, "%v", err)
	case !pending:
		return hook.OK(hook.None{}, "%s holds nothing", c.Self)
	}
	if !a.Force {
		why, err := h.observeRouting(ctx, stopOnError).readiness(manualRelease)
		if err != nil {
			return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
		}
		if why != "" {
			return hook.Denied[hook.None](PeerDown, "%s does not route yet, so its virtual routers stay held: %s; release it anyway with force", c.Self, why)
		}
	}
	ended, err := h.end(ctx)
	switch {
	case err != nil:
		return hook.Retry[hook.None](retryAfter, "%v", err)
	case !ended:
		return hook.OK(hook.None{}, "%s holds nothing", c.Self)
	}
	return hook.OK(hook.None{}, "%s released its hold: it announces no graceful shutdown, and its virtual routers run again", c.Self)
}

// end ends a graceful shutdown and the VRRP hold, and reports whether there was one. It renames the
// marker to restoring, which the fill does not read, or replaces the VRRP hold by restoring. Then
// it reloads frr.service and removes restoring if the reload succeeded. After a failed reload, the
// next call therefore reloads again.
func (h *Hooks) end(ctx context.Context) (bool, error) {
	// Read the markers again before changing files, because the routing queries may have taken
	// time.
	state, err := h.restoreState()
	if err != nil {
		return false, err
	}
	if !state.pending() {
		return false, nil
	}
	if err := h.restore(ctx, state); err != nil {
		return false, err
	}
	return true, nil
}

// restore ends what state shows, the marker first. It keeps the restoring marker until FRR has
// reloaded successfully, also when it is retried after a crash.
func (h *Hooks) restore(ctx context.Context, state restoreState) error {
	if state.shutdown {
		if err := os.Rename(h.o.Marker, h.restoring()); err != nil {
			return err
		}
	}
	if state.held {
		if err := writeWithDir(h.restoring(), nil); err != nil {
			return err
		}
		if err := os.Remove(h.o.VRRPHold); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := h.reload(ctx); err != nil {
		return fmt.Errorf("reload frr.service: %w", err)
	}
	if err := os.Remove(h.restoring()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
