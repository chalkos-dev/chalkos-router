// Package links does for a router on the container platform what udev does for one on a machine
// of its own, which a container runs no udev for: chalkos-router links watch prepares each network
// device the kernel adds. It holds a virtual router's device down, as the VRRP rule of udev does
// before networkd brings the device up, and applies the device's keys of sysctl.d, as systemd's
// rule of udev does.
package links

import (
	"context"
	"errors"
	"fmt"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Event is a network device the kernel announces, by its index and name, and whether it went.
type Event struct {
	Index int
	Name  string
	Gone  bool
}

// ErrClosed is Watch's error once the kernel's announcements end.
var ErrClosed = errors.New("the announcements of the network devices ended")

// Watch calls added once for each device of events by its index: new for a device it had not seen,
// and not new for one of listed, the devices the kernel listed once events began, which may have
// been added between the two; a device that went and comes again is new. It returns ErrClosed once
// events closes, and nil once ctx ends.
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

// Prepare holds the device name down when it is a new virtual router's device, as vrrpd lets the
// master's up, and then applies its keys of sysctl.d with systemd-sysctl, the program at that path,
// which a device that was there may take again. A virtual router's device that was there may be a
// master's, so it stays as it is. It returns what failed.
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
