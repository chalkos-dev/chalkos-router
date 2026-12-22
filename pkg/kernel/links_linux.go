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
	// Kind is the device's rtnetlink kind, such as veth, vrf or wireguard. It is empty for a device
	// without a kind, such as a physical port.
	Kind string
	// Table is a VRF's routing table. It is 0 for other kinds.
	Table uint32
	// VRF is the VRF device that the device belongs to. It is empty for a link in the default VRF.
	VRF string
}

// Links lists the network devices of the node's network namespace. If the kernel interrupts a dump
// because the devices changed, the dump may be incomplete, so Links tries again. It fails after
// dumpTries interrupted dumps, because its callers remove devices that are not in the list and
// check the VRFs of those that are.
func Links() ([]Link, error) {
	links, err := completeDump(netlink.LinkList)
	if err != nil {
		return nil, fmt.Errorf("list the node's network devices: %w", err)
	}
	return fromNetlink(links)
}

// completeDump calls dump until the kernel does not interrupt it, at most dumpTries times.
func completeDump[T any](dump func() ([]T, error)) ([]T, error) {
	for range dumpTries {
		out, err := dump()
		if !errors.Is(err, netlink.ErrDumpInterrupted) {
			return out, err
		}
	}
	return nil, fmt.Errorf("the kernel interrupted %d dumps", dumpTries)
}

// fromNetlink converts devices from netlink, which refers to their masters by index. A master that
// is not in links is an error.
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
			// netlink returns this type for a device without a kind.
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

// IPv4Addrs lists the IPv4 addresses of the device link in the kernel's order. If link is empty, it
// lists those of all devices of the node's network namespace.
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

// HeldAddrs lists the addresses of the node's network namespace that the kernel accepts as a
// route's source, by the VRF of their devices, with "" for the default one.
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

// held returns addrs by the VRF of their devices in links. The addresses of a VRF device belong to
// that VRF. Tentative addresses and those whose duplicate address detection failed are left out,
// because the kernel refuses them as a route's source. Addresses of a device that is not in links
// are left out too; a later call finds them.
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

// ProtocolRoutes lists the routes with the protocol proto in all tables. family is
// netlink.FAMILY_V4 or FAMILY_V6.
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

// LinkChanges sends the name of a network device of the node's network namespace whenever the
// kernel announces it, for example because its state changed. The channel closes when ctx ends or
// the kernel's socket fails. In the second case, onError gets the error first.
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

// LinkEvents announces the network devices that the kernel adds, changes and removes, until ctx
// ends. It also returns the indexes of the devices that exist after it subscribed. A device added
// in between can be in both. Errors of the subscription go to onError.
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
