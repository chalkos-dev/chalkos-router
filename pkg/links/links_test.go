package links

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// Watch prepares each device once, by its index: a listed device as one that was there, also when
// the kernel announces it after the listing, a device announced again not again, and a device that
// went and came back as a new one.
func TestWatch(t *testing.T) {
	events := make(chan Event, 10)
	for _, e := range []Event{
		{Index: 1, Name: "eth0"},
		{Index: 5, Name: "vrrp4-1"},
		{Index: 5, Name: "vrrp4-1"},
		{Index: 6, Name: "eth1"},
		{Index: 5, Name: "vrrp4-1", Gone: true},
		{Index: 5, Name: "vrrp4-1"},
	} {
		events <- e
	}
	close(events)
	var added []string
	err := Watch(context.Background(), events, map[int]bool{1: true, 5: true}, func(_ context.Context, name string, new bool) {
		added = append(added, fmt.Sprintf("%s %v", name, new))
	})
	if !errors.Is(err, ErrClosed) {
		t.Errorf("Watch = %v", err)
	}
	if want := []string{"eth0 false", "vrrp4-1 false", "eth1 true", "vrrp4-1 true"}; !slices.Equal(added, want) {
		t.Errorf("prepared %q, want %q", added, want)
	}
}

// Watch returns nil once its context ends.
func TestWatchEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Watch(ctx, make(chan Event), map[int]bool{}, func(context.Context, string, bool) {}); err != nil {
		t.Errorf("Watch = %v", err)
	}
}

// Prepare holds a new virtual router's device down before it applies the device's sysctl.d keys,
// leaves one that was there as it is, and applies another device's keys alone; a failed step does
// not stop the other.
func TestPrepare(t *testing.T) {
	keys := func(name string) string {
		return "systemd-sysctl --prefix=/net/ipv4/conf/" + name + " --prefix=/net/ipv4/neigh/" + name + " --prefix=/net/ipv6/conf/" + name + " --prefix=/net/ipv6/neigh/" + name
	}
	r := &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "ip link set dev vrrp6-2", Err: errors.New("no device")}}}
	for _, c := range []struct {
		name string
		new  bool
	}{{"vrrp4-1", true}, {"vrrp4-3", false}, {"eth1", true}} {
		if err := Prepare(context.Background(), r, "systemd-sysctl", c.name, c.new); err != nil {
			t.Fatal(err)
		}
	}
	if err := Prepare(context.Background(), r, "systemd-sysctl", "vrrp6-2", true); err == nil {
		t.Error("Prepare of a device it could not hold down succeeded")
	}
	want := []string{"ip link set dev vrrp4-1 protodown on", keys("vrrp4-1"), keys("vrrp4-3"), keys("eth1"), "ip link set dev vrrp6-2 protodown on", keys("vrrp6-2")}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls %q, want %q", r.Calls, want)
	}
}
