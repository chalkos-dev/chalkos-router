package hooks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// Shutdown announces a graceful shutdown of the router's BGP sessions (RFC 8326) before it
// reboots: it writes the marker and reloads frr.service, whose fill adds bgp graceful-shutdown to
// each BGP instance and the highest cost to each OSPF link, so its peers and neighbours prefer
// other paths while the sessions and adjacencies stay up, and shuts each virtual router down, so
// another router of its link takes its addresses. The marker lives in /run, which the reboot
// clears. The VRRP hold, which it writes first, outlives the reboot and keeps the virtual routers
// shut down until Restore, after the router routes again, so that a router of a higher priority
// takes its addresses back only then. A router without FRR has nothing to shut down.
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

// Restore ends a graceful shutdown that Shutdown announced and no reboot cleared, as after a run
// stopped before the reboot, and the VRRP hold, which the reboot keeps. Without either it changes
// nothing.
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
	// Force releases the hold while the router does not route yet.
	Force bool `json:"force"`
}

// ReleaseHold ends what Restore ends, at an operator's request: the hold of a run that was
// abandoned and never ends it, which keeps the virtual routers shut down through every later
// reboot. As a run's ready gate does before its Restore, it waits until the router routes, so a
// router of a higher priority with preempt takes its addresses back only then: it denies
// PEER_DOWN while a session, one the config shuts down too, an adjacency or a virtual router is
// down, unless Force. Without a hold it changes nothing.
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

// end ends a graceful shutdown and the VRRP hold, and reports whether there was any to end: it
// renames the marker to restoring, which fill does not read, or writes restoring in place of the
// VRRP hold, reloads frr.service and removes restoring once the reload succeeded, so that an end
// after a failed reload reloads again.
func (h *Hooks) end(ctx context.Context) (bool, error) {
	// Recheck the markers after any routing queries before changing files.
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

// restore applies the observed markers in order. Keep the restoring marker
// until FRR has reloaded successfully, including on a retry after a crash.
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
