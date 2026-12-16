package kernel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/chalkos-dev/chalkos-router/pkg/links"
)

// Link is a network device of the node's network namespace.
type Link struct {
	Name string
	// Kind is the device's rtnetlink kind, such as veth, vrf or wireguard; empty for a device of
	// none, such as a physical port.
	Kind string
	// Table is a VRF's routing table, 0 for other kinds.
	Table uint32
	// VRF is the VRF device the device is a link of; empty for a link of the default VRF.
	VRF string
}

// Links lists the network devices of the node's network namespace. A dump the kernel interrupts
// because the devices changed may lack devices, so Links dumps again, and fails once dumpTries
// dumps were interrupted: its callers remove devices they do not find and check the VRFs they do.
func Links() ([]Link, error) {
	links, err := completeDump(netlink.LinkList)
	if err != nil {
		return nil, fmt.Errorf("list the node's network devices: %w", err)
	}
	return fromNetlink(links)
}

// completeDump calls dump until the kernel does not interrupt it, dumpTries times at most.
func completeDump[T any](dump func() ([]T, error)) ([]T, error) {
	for range dumpTries {
		out, err := dump()
		if !errors.Is(err, netlink.ErrDumpInterrupted) {
			return out, err
		}
	}
	return nil, fmt.Errorf("the kernel interrupted %d dumps", dumpTries)
}

// fromNetlink converts netlink's devices, which name their masters by index; a master the devices
// lack is an error.
func fromNetlink(links []netlink.Link) ([]Link, error) {
	byIndex := map[int]netlink.Link{}
	for _, l := range links {
		byIndex[l.Attrs().Index] = l
	}
	out := make([]Link, 0, len(links))
	for _, l := range links {
		k := Link{Name: l.Attrs().Name, Kind: l.Type()}
		if i := l.Attrs().MasterIndex; i != 0 {
			m, ok := byIndex[i]
			if !ok {
				return nil, fmt.Errorf("list the node's network devices: the master %d of %s is not among them", i, k.Name)
			}
			if m.Type() == "vrf" {
				k.VRF = m.Attrs().Name
			}
		}
		switch v := l.(type) {
		case *netlink.Vrf:
			k.Table = v.Table
		case *netlink.Device:
			// netlink's type of a device without a kind.
			k.Kind = ""
		}
		out = append(out, k)
	}
	return out, nil
}

// Addr is an address of a network device.
type Addr struct {
	// Link is the device's name.
	Link string
	// Prefix is the address with the length of its subnet, as ip addr shows it.
	Prefix netip.Prefix
}

// IPv4Addrs lists the IPv4 addresses of the device link, or of every device of the node's network
// namespace when link is empty, in the kernel's order.
func IPv4Addrs(link string) ([]Addr, error) {
	var dev netlink.Link
	if link != "" {
		var err error
		if dev, err = netlink.LinkByName(link); err != nil {
			return nil, fmt.Errorf("find the network device %s: %w", link, err)
		}
	}
	addrs, err := netlink.AddrList(dev, netlink.FAMILY_V4)
	if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
		return nil, fmt.Errorf("list the node's IPv4 addresses: %w", err)
	}
	names := map[int]string{}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, i := range ifaces {
			names[i.Index] = i.Name
		}
	} else {
		return nil, fmt.Errorf("list the node's interfaces: %w", err)
	}
	out := make([]Addr, 0, len(addrs))
	for _, a := range addrs {
		ip, ok := netip.AddrFromSlice(a.IP)
		if !ok {
			return nil, fmt.Errorf("list the node's IPv4 addresses: an address %v", a.IP)
		}
		bits, _ := a.Mask.Size()
		out = append(out, Addr{Link: names[a.LinkIndex], Prefix: netip.PrefixFrom(ip.Unmap(), bits)})
	}
	return out, nil
}

// HeldAddrs lists the addresses of the node's network namespace that the kernel takes as a
// route's source, by the VRF of their devices, "" for the default one.
func HeldAddrs() (map[string][]netip.Addr, error) {
	links, err := completeDump(netlink.LinkList)
	if err != nil {
		return nil, fmt.Errorf("list the node's network devices: %w", err)
	}
	addrs, err := completeDump(func() ([]netlink.Addr, error) { return netlink.AddrList(nil, netlink.FAMILY_ALL) })
	if err != nil {
		return nil, fmt.Errorf("list the node's addresses: %w", err)
	}
	return held(links, addrs)
}

// held are addrs by the VRF of their devices among links, a VRF device's own for its addresses,
// but the tentative ones and those whose duplicate address detection failed, which the kernel
// refuses as a route's source, and those of a device the links lack, which a later call finds.
func held(links []netlink.Link, addrs []netlink.Addr) (map[string][]netip.Addr, error) {
	devices, err := fromNetlink(links)
	if err != nil {
		return nil, err
	}
	vrfs := map[int]string{}
	for i, d := range devices {
		if d.Kind == "vrf" {
			d.VRF = d.Name
		}
		vrfs[links[i].Attrs().Index] = d.VRF
	}
	out := map[string][]netip.Addr{}
	for _, a := range addrs {
		if a.Flags&(unix.IFA_F_TENTATIVE|unix.IFA_F_DADFAILED) != 0 {
			continue
		}
		vrf, known := vrfs[a.LinkIndex]
		if ip, ok := netip.AddrFromSlice(a.IP); ok && known {
			out[vrf] = append(out[vrf], ip.Unmap())
		}
	}
	return out, nil
}

// TableRoute is a route's table and destination.
type TableRoute struct {
	Table       uint32
	Destination netip.Prefix
}

// ProtocolRoutes lists the routes of protocol proto of family, netlink.FAMILY_V4 or FAMILY_V6, in
// every table.
func ProtocolRoutes(family, proto int) ([]TableRoute, error) {
	var out []TableRoute
	var convErr error
	err := netlink.RouteListFilteredIter(family, &netlink.Route{Table: unix.RT_TABLE_UNSPEC, Protocol: netlink.RouteProtocol(proto)}, netlink.RT_FILTER_TABLE|netlink.RT_FILTER_PROTOCOL, func(r netlink.Route) bool {
		if r.Dst == nil {
			convErr = errors.New("list the node's routes: a route without a destination")
			return false
		}
		dst, ok := netip.AddrFromSlice(r.Dst.IP)
		if !ok {
			convErr = fmt.Errorf("list the node's routes: a route to %v", r.Dst)
			return false
		}
		if family == netlink.FAMILY_V4 {
			dst = dst.Unmap()
		}
		bits, _ := r.Dst.Mask.Size()
		p, err := dst.Prefix(bits)
		if err != nil {
			convErr = fmt.Errorf("list the node's routes: a route to %v: %w", r.Dst, err)
			return false
		}
		out = append(out, TableRoute{Table: uint32(r.Table), Destination: p})
		return true
	})
	if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
		return nil, fmt.Errorf("list the node's routes: %w", err)
	}
	return out, convErr
}

// LinkChanges sends the name of each network device of the node's network namespace that the
// kernel announces anew, as on a change of its state, until ctx ends; the channel closes then, or
// when the kernel's socket fails, whose error goes to onError first.
func LinkChanges(ctx context.Context, onError func(error)) (<-chan string, error) {
	updates := make(chan netlink.LinkUpdate)
	if err := netlink.LinkSubscribeWithOptions(updates, ctx.Done(), netlink.LinkSubscribeOptions{
		ErrorCallback: onError,
	}); err != nil {
		return nil, fmt.Errorf("subscribe to the node's network devices: %w", err)
	}
	names := make(chan string)
	go func() {
		defer close(names)
		for u := range updates {
			select {
			case names <- u.Attrs().Name:
			case <-ctx.Done():
				return
			}
		}
	}()
	return names, nil
}

// LinkEvents announces the network devices the kernel adds, changes and removes, from the time it
// subscribed, until ctx ends, and returns the indexes of the devices it listed after it subscribed;
// a device added in between is among both. It reports the errors of the subscription to onError.
func LinkEvents(ctx context.Context, onError func(error)) (<-chan links.Event, map[int]bool, error) {
	updates := make(chan netlink.LinkUpdate)
	if err := netlink.LinkSubscribeWithOptions(updates, ctx.Done(), netlink.LinkSubscribeOptions{
		ErrorCallback: onError,
	}); err != nil {
		return nil, nil, fmt.Errorf("subscribe to the node's network devices: %w", err)
	}
	existing, err := netlink.LinkList()
	if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
		return nil, nil, fmt.Errorf("list the node's network devices: %w", err)
	}
	seen := map[int]bool{}
	for _, l := range existing {
		seen[l.Attrs().Index] = true
	}
	events := make(chan links.Event)
	go func() {
		defer close(events)
		for u := range updates {
			e := links.Event{Index: int(u.Index), Name: u.Attrs().Name, Gone: u.Header.Type == unix.RTM_DELLINK}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return events, seen, nil
}
