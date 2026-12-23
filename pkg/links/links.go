// The comments // --8<-- mark the section the docs include.

// Package links prepares network devices for a router on the container platform. On a machine, udev
// does this, but there is no udev in a container.
//
// chalkos-router links watch prepares each device that the kernel adds. It holds down a virtual
// router's device, like the udev rule for VRRP does before networkd brings the device up. It also
// applies the device's sysctl.d keys, like systemd's udev rule does.
package links

import (
	"context"
	"errors"
	"fmt"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Event is a network device that the kernel announces, with its index and name. Gone is set if it
// was removed.
type Event struct {
	Index int
	Name  string
	Gone  bool
}

// ErrClosed is returned by Watch when the kernel's announcements end.
var ErrClosed = errors.New("the announcements of the network devices ended")

// Watch calls added once for each device in events, identified by its index. The argument new is
// false for the devices in listed. Those are the devices that existed after events began, so some
// may also be in events. A device that was removed and comes back is new. Watch returns ErrClosed
// when events closes, and nil when ctx ends.
func Watch(ctx context.Context, events <-chan Event, listed map[int]bool, added func(ctx context.Context, name string, new bool)) error {
	seen := map[int]bool{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-events:
			if !ok {
				return ErrClosed
			}
			switch {
			case e.Gone:
				delete(seen, e.Index)
				delete(listed, e.Index)
			case !seen[e.Index]:
				seen[e.Index] = true
				added(ctx, e.Name, !listed[e.Index])
			}
		}
	}
}

// --8<-- [start:prepare]

// Prepare applies the sysctl.d keys of the device name with systemd-sysctl, whose path is sysctl.
// This can be repeated for an existing device.
//
// Before that, it holds the device down if it is a new device of a virtual router, because vrrpd
// brings up the master's device. An existing one may be a master's, so it is not changed. Prepare
// returns the errors of the steps that failed.
func Prepare(ctx context.Context, run tool.Runner, sysctl, name string, new bool) error {
	var errs []error
	if new && derive.IsVRRPDevice(name) {
		if _, err := tool.Run(ctx, run, "ip", "link", "set", "dev", name, "protodown", "on"); err != nil {
			errs = append(errs, fmt.Errorf("hold %s down: %w", name, err))
		}
	}
	var prefixes []string
	for _, p := range []string{"ipv4/conf", "ipv4/neigh", "ipv6/conf", "ipv6/neigh"} {
		prefixes = append(prefixes, "--prefix=/net/"+p+"/"+name)
	}
	if _, err := tool.Run(ctx, run, sysctl, prefixes...); err != nil {
		errs = append(errs, fmt.Errorf("apply the sysctl.d keys of %s: %w", name, err))
	}
	return errors.Join(errs...)
}

// --8<-- [end:prepare]
