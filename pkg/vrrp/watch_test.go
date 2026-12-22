package vrrp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// Watch reloads at the start and once after the announcements of a virtual router's devices have
// settled. Other devices cause no reload. It ends when the announcements do.
func TestWatch(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		changes := make(chan string)
		reloads := make(chan struct{}, 10)
		done := make(chan error)
		go func() {
			done <- Watch(context.Background(), changes, derive.IsVRRPDevice, 50*time.Millisecond, func(context.Context) error {
				reloads <- struct{}{}
				return nil
			})
		}()
		count := func() int {
			time.Sleep(200 * time.Millisecond)
			return len(reloads)
		}
		if n := count(); n != 1 {
			t.Fatalf("%d reloads at start", n)
		}
		changes <- "eth0"
		if n := count(); n != 1 {
			t.Fatalf("%d reloads after another device's announcement", n)
		}
		changes <- "vrrp4-1"
		changes <- "vrrp6-1"
		if n := count(); n != 2 {
			t.Fatalf("%d reloads after a transition", n)
		}
		close(changes)
		if err := <-done; !errors.Is(err, errClosed) {
			t.Errorf("Watch = %v", err)
		}
	})
}

// Watch continues after a failed reload until the announcements end, and returns nil when its
// context ends.
func TestWatchEnds(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		changes := make(chan string)
		reloads := 0
		done := make(chan error)
		go func() {
			done <- Watch(context.Background(), changes, derive.IsVRRPDevice, time.Millisecond, func(context.Context) error {
				reloads++
				return errors.New("router-dhcp.service is not loaded")
			})
		}()
		changes <- "vrrp4-1"
		// The settle time passes in the bubble's virtual time, and the second reload fails too.
		time.Sleep(10 * time.Millisecond)
		close(changes)
		if err := <-done; !errors.Is(err, errClosed) || reloads != 2 {
			t.Errorf("Watch with a failing reload = %v after %d reloads", err, reloads)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Watch(ctx, make(chan string), derive.IsVRRPDevice, time.Millisecond, func(context.Context) error { return nil }); err != nil {
		t.Errorf("Watch of an ended context = %v", err)
	}
}

// The reload function reloads a reconciler that runs and restarts one that failed. After a failure,
// it continues with the others and returns the error. Without a gate in the output's directory, it
// reloads nothing.
func TestReloader(t *testing.T) {
	dir := t.TempDir()
	units := []string{"router-dhcp.service", "router-dhcp-relays.service"}
	idle := &tooltest.Runner{}
	if err := Reloader(idle, dir, units)(context.Background()); err != nil || len(idle.Calls) != 0 {
		t.Errorf("reload without a gate: %v, calls %q", err, idle.Calls)
	}
	if err := os.WriteFile(filepath.Join(dir, "kea-dhcp4.vrrp"), []byte("vrrp4-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "systemctl is-failed --quiet router-dhcp.service", Err: errors.New("exit status 1")},
		{Prefix: "systemctl try-reload-or-restart router-dhcp.service", Err: errors.New("exit status 1")},
	}}
	err := Reloader(r, dir, units)(context.Background())
	want := []string{
		"systemctl is-failed --quiet router-dhcp.service",
		"systemctl try-reload-or-restart router-dhcp.service",
		"systemctl is-failed --quiet router-dhcp-relays.service",
		"systemctl restart router-dhcp-relays.service",
	}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls = %q, want %q", r.Calls, want)
	}
	if err == nil || !strings.Contains(err.Error(), "try-reload-or-restart router-dhcp.service") {
		t.Errorf("error %v", err)
	}
}
