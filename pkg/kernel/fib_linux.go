package kernel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// KernelRoutes lists the routes that match the filter, sorted by table, family and destination. It
// returns at most limit routes, or all with a limit of 0. It only asks the kernel for the filter's
// families and drops other routes while reading.
//
// zebra installs routes with nexthop objects. The kernel adds their next hops to the dump while
// net.ipv4.nexthop_compat_mode is 1, the default. RTA_NH_ID is not resolved here. If the kernel
// interrupts a dump because the routes changed, the routes received so far are returned.
func KernelRoutes(f Filter, limit int) ([]*KernelRoute, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list the node's interfaces: %w", err)
	}
	names := map[int]string{}
	for _, i := range ifaces {
		names[i.Index] = i.Name
	}
	var routes []*KernelRoute
	families := map[string]int{"ipv4": netlink.FAMILY_V4, "ipv6": netlink.FAMILY_V6}
	for _, name := range f.Families() {
		var convErr error
		err := netlink.RouteListFilteredIter(families[name], &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE, func(r netlink.Route) bool {
			k, err := kernelRoute(r, names)
			if err != nil {
				convErr = err
				return false
			}
			if f.Keeps(k) {
				routes = append(routes, k)
			}
			return limit == 0 || len(routes) < limit
		})
		if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
			return nil, fmt.Errorf("list the node's routes: %w", err)
		}
		if convErr != nil {
			return nil, convErr
		}
		if limit != 0 && len(routes) >= limit {
			break
		}
	}
	sortKernel(routes)
	return routes, nil
}

// kernelRoute converts a route from netlink. names has the interfaces' names by index.
func kernelRoute(r netlink.Route, names map[int]string) (*KernelRoute, error) {
	k := &KernelRoute{Table: uint32(r.Table), Metric: uint32(r.Priority), Protocol: protocolName(uint8(r.Protocol)), Type: typeName(uint8(r.Type))}
	// netlink sets Dst on every route, including default routes. This check is in case that
	// changes.
	if r.Dst == nil {
		return nil, errors.New("list the node's routes: a route without a destination")
	}
	dst, ok := netip.AddrFromSlice(r.Dst.IP)
	if !ok {
		return nil, fmt.Errorf("list the node's routes: a route to %v", r.Dst)
	}
	// For an IPv4 default route, netlink returns the 16 bytes of net.IPv4zero.
	if r.Family == netlink.FAMILY_V4 {
		dst = dst.Unmap()
	}
	bits, _ := r.Dst.Mask.Size()
	p, err := dst.Prefix(bits)
	if err != nil {
		return nil, fmt.Errorf("list the node's routes: a route to %v: %w", r.Dst, err)
	}
	k.Destination = p.String()
	for _, h := range r.MultiPath {
		k.NextHops = append(k.NextHops, &NextHop{Gateway: gateway(h.Gw, h.Via), Interface: names[h.LinkIndex], Weight: uint32(h.Hops) + 1})
	}
	if hop := (NextHop{Gateway: gateway(r.Gw, r.Via), Interface: names[r.LinkIndex]}); hop.Interface != "" || hop.Gateway != "" {
		k.NextHops = append(k.NextHops, &hop)
	}
	return k, nil
}

// gateway returns a next hop's gateway. It can be of another family than the route (RTA_VIA), for
// example for an IPv4 route over an IPv6 next hop. It is empty for a route without a gateway.
func gateway(gw net.IP, via netlink.Destination) string {
	if v, ok := via.(*netlink.Via); ok {
		gw = v.Addr
	}
	if ip, ok := netip.AddrFromSlice(gw); ok {
		return ip.String()
	}
	return ""
}
