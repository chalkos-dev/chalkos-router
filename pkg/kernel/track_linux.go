package kernel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// LinkUp reports whether the link is up and has a carrier. A missing link counts as down.
func LinkUp(name string) (bool, error) {
	l, err := netlink.LinkByName(name)
	if _, ok := errors.AsType[netlink.LinkNotFoundError](err); ok {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the link %s: %w", name, err)
	}
	const up = unix.IFF_UP | unix.IFF_RUNNING
	return l.Attrs().RawFlags&up == up, nil
}

// HasRoute reports whether the table has a unicast route for the prefix with a next hop that is
// neither dead nor on a link without a carrier. If the kernel interrupts a dump because the routes
// changed, a missing route may still exist, so HasRoute tries again. It fails after dumpTries
// interrupted dumps.
//
// The dump contains the next hops' flags while net.ipv4.nexthop_compat_mode is 1, the default. This
// includes zebra's routes with nexthop objects.
func HasRoute(table uint32, p netip.Prefix) (bool, error) {
	family := netlink.FAMILY_V4
	if p.Addr().Is6() {
		family = netlink.FAMILY_V6
	}
	for range dumpTries {
		found := false
		err := netlink.RouteListFilteredIter(family, &netlink.Route{Table: int(table)}, netlink.RT_FILTER_TABLE, func(r netlink.Route) bool {
			found = r.Type == unix.RTN_UNICAST && prefixOf(r.Dst) == p && usable(r)
			return !found
		})
		switch {
		case found:
			return true, nil
		case err == nil:
			return false, nil
		case !errors.Is(err, netlink.ErrDumpInterrupted):
			return false, fmt.Errorf("list the routes of table %d: %w", table, err)
		}
	}
	return false, fmt.Errorf("list the routes of table %d: the kernel interrupted %d dumps", table, dumpTries)
}

// dumpTries is how often HasRoute and Links repeat a dump that the kernel interrupts.
const dumpTries = 3

// unusable are the flags of a next hop that cannot carry traffic.
const unusable = unix.RTNH_F_DEAD | unix.RTNH_F_LINKDOWN

// usable reports whether a next hop of the route can carry traffic.
func usable(r netlink.Route) bool {
	if len(r.MultiPath) == 0 {
		return r.Flags&unusable == 0
	}
	return slices.ContainsFunc(r.MultiPath, func(n *netlink.NexthopInfo) bool { return n.Flags&unusable == 0 })
}

// prefixOf returns the route's destination as a prefix, or an invalid one if it has none.
func prefixOf(d *net.IPNet) netip.Prefix {
	if d == nil {
		return netip.Prefix{}
	}
	a, ok := netip.AddrFromSlice(d.IP)
	if !ok {
		return netip.Prefix{}
	}
	ones, _ := d.Mask.Size()
	return netip.PrefixFrom(a.Unmap(), ones)
}

// RouteChanges announces each change of a route for which keep returns true, as "<table>
// <destination>".
func RouteChanges(ctx context.Context, keep func(table uint32, dst netip.Prefix) bool, onError func(error)) (<-chan string, error) {
	updates := make(chan netlink.RouteUpdate)
	if err := netlink.RouteSubscribeWithOptions(updates, ctx.Done(), netlink.RouteSubscribeOptions{
		ErrorCallback: onError,
	}); err != nil {
		return nil, fmt.Errorf("subscribe to the node's routes: %w", err)
	}
	changes := make(chan string)
	go func() {
		defer close(changes)
		for u := range updates {
			dst := prefixOf(u.Dst)
			if !keep(uint32(u.Table), dst) {
				continue
			}
			select {
			case changes <- fmt.Sprintf("%d %s", u.Table, dst):
			case <-ctx.Done():
				return
			}
		}
	}()
	return changes, nil
}

// View answers a VRRP tracker's questions with the kernel's state.
type View struct{}

// LinkUp calls the package's LinkUp.
func (View) LinkUp(name string) (bool, error) { return LinkUp(name) }

// HasRoute calls the package's HasRoute.
func (View) HasRoute(table uint32, p netip.Prefix) (bool, error) { return HasRoute(table, p) }
