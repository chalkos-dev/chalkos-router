// Package vrrp follows the roles of the router's virtual routers. Some per-VRF services have
// instances that only run on a virtual router's master, as defined by their gates. chalkos-router
// vrrp watch reloads the reconcilers of these services whenever vrrpd holds a virtual router's
// devices down or releases them.
package vrrp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Watch calls reload once at the start and again after changes. changes has the names of the
// devices that the kernel announces, and wanted selects those that matter, such as a virtual
// router's devices.
//
// Before each further reload, Watch waits for settle, so that the two devices of a transition only
// cause one reload. A reload reads the devices itself. Announcements during a reload cause another
// one afterwards, so the last reload always sees the last change. If a reload fails, Watch logs the
// error and continues. It returns errClosed when changes closes, and nil when ctx ends.
func Watch(ctx context.Context, changes <-chan string, wanted func(string) bool, settle time.Duration, reload func(context.Context) error) error {
	logged := func() {
		if err := reload(ctx); err != nil && ctx.Err() == nil {
			log.Print(err)
		}
	}
	logged()
	for {
		if err := await(ctx, changes, wanted); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		timer := time.NewTimer(settle)
		for settled := false; !settled; {
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case _, ok := <-changes:
				if !ok {
					timer.Stop()
					return errClosed
				}
			case <-timer.C:
				settled = true
			}
		}
		logged()
	}
}

// errClosed is returned by Watch when the kernel's announcements end.
var errClosed = errors.New("the announcements of the network devices ended")

// await returns nil when a name for which wanted returns true arrives, ctx's error when ctx ends,
// and errClosed when changes closes.
func await(ctx context.Context, changes <-chan string, wanted func(string) bool) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case name, ok := <-changes:
			if !ok {
				return errClosed
			}
			if wanted(name) {
				return nil
			}
		}
	}
}

// Reloader returns the reload function for Watch. It runs systemctl try-reload-or-restart for each
// reconciler in units, which does nothing for one that does not run. A reconciler that failed is
// restarted, because a run that failed for one instance may have started another one whose gate has
// closed since. If one fails, the others still run, and all errors are returned.
//
// dir is the reconcilers' output directory. Without a gate, *.vrrp, in it, no instance depends on a
// virtual router, and nothing is reloaded.
func Reloader(run tool.Runner, dir string, units []string) func(context.Context) error {
	return func(ctx context.Context) error {
		if gates, err := filepath.Glob(filepath.Join(dir, "*"+services.GateExt)); err != nil || len(gates) == 0 {
			return err
		}
		var errs []error
		for _, u := range units {
			verb := "try-reload-or-restart"
			if _, err := run.Exec(ctx, tool.Cmd{Name: "systemctl", Args: []string{"is-failed", "--quiet", u}, Quiet: true}); err == nil {
				verb = "restart"
			}
			if _, err := tool.Run(ctx, run, "systemctl", verb, u); err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", verb, u, err))
			}
		}
		return errors.Join(errs...)
	}
}
