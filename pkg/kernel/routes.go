package kernel

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// tables are the routing tables for which the kernel has names.
var tables = map[string]uint32{"default": 253, "main": 254, "local": 255}

// protocols are the route protocols with the names that iproute2 uses. Two are the router's own:
// nat64 for the routes to its NAT64 prefixes, and dhcp-pd for the prefixes that its DHCPv6 servers
// delegate.
var protocols = map[uint8]string{
	1: "redirect", 2: "kernel", 3: "boot", 4: "static", 8: "gated", 9: "ra", 10: "mrt", 11: "zebra", 12: "bird",
	13: "dnrouted", 14: "xorp", 15: "ntk", 16: "dhcp", 17: "mrouted", 18: "keepalived", 42: "babel", 64: "nat64", 65: "dhcp-pd",
	99: "openr", 186: "bgp", 187: "isis", 188: "ospf", 189: "rip", 192: "eigrp",
}

// routeTypes are the kernel's route types, by number.
var routeTypes = []string{"unspec", "unicast", "local", "broadcast", "anycast", "multicast", "blackhole", "unreachable", "prohibit", "throw"}

// protocolName returns the name of a route protocol, or its number if it has none.
func protocolName(p uint8) string {
	if name, ok := protocols[p]; ok {
		return name
	}
	return strconv.Itoa(int(p))
}

// typeName returns the name of a route type, or its number if it has none.
func typeName(t uint8) string {
	if int(t) < len(routeTypes) {
		return routeTypes[t]
	}
	return strconv.Itoa(int(t))
}

// Filter selects the routes for a Routes request: those within a prefix and, for the kernel's
// routes, those of one protocol and of one or all tables.
type Filter struct {
	prefix    netip.Prefix
	protocol  string
	table     uint32
	allTables bool
}

// NewFilter reads the prefix, protocol and table of a Routes request. An empty prefix or protocol
// matches all, and an empty table means the main table.
func NewFilter(prefix, protocol, table string) (Filter, error) {
	f := Filter{protocol: protocol, table: tables["main"]}
	if prefix != "" {
		p, err := netip.ParsePrefix(prefix)
		if err != nil {
			return f, fmt.Errorf("prefix %q is no address range, such as 2001:db8::/32", prefix)
		}
		f.prefix = p.Masked()
	}
	if protocol != "" && !slices.Contains(slices.Collect(maps.Values(protocols)), protocol) {
		n, err := strconv.ParseUint(protocol, 10, 8)
		if err != nil {
			return f, fmt.Errorf("protocol %q is none the kernel names, such as kernel, static, ra, dhcp or bgp, nor a number from 0 to 255", protocol)
		}
		// The kernel's routes have the protocol's name if there is one.
		f.protocol = protocolName(uint8(n))
	}
	switch {
	case table == "" || table == "main":
	case table == "all":
		f.allTables = true
	default:
		if n, ok := tables[table]; ok {
			f.table = n
			break
		}
		n, err := strconv.ParseUint(table, 10, 32)
		if err != nil {
			return f, fmt.Errorf("table %q is none of main, local, default and all, nor a table's number", table)
		}
		f.table = uint32(n)
	}
	return f, nil
}

// Within reports whether the address range d lies within the filter's prefix.
func (f Filter) Within(d string) bool {
	if !f.prefix.IsValid() {
		return true
	}
	p, err := netip.ParsePrefix(d)
	return err == nil && p.Addr().Is4() == f.prefix.Addr().Is4() && p.Bits() >= f.prefix.Bits() && f.prefix.Contains(p.Addr())
}

// Keeps reports whether the kernel route matches the filter.
func (f Filter) Keeps(r *KernelRoute) bool {
	return (f.allTables || r.Table == f.table) && (f.protocol == "" || r.Protocol == f.protocol) && f.Within(r.Destination)
}

// Kernel returns the kernel routes that match the filter.
func (f Filter) Kernel(routes []*KernelRoute) []*KernelRoute {
	var kept []*KernelRoute
	for _, r := range routes {
		if f.Keeps(r) {
			kept = append(kept, r)
		}
	}
	return kept
}

// Families returns the address families, ipv4 and ipv6, of the routes that the filter matches. With
// a prefix, that is only the prefix's family.
func (f Filter) Families() []string {
	switch {
	case !f.prefix.IsValid():
		return []string{"ipv4", "ipv6"}
	case f.prefix.Addr().Is4():
		return []string{"ipv4"}
	}
	return []string{"ipv6"}
}

// Prefix returns the filter's address range. It is invalid if the filter matches all ranges.
func (f Filter) Prefix() netip.Prefix { return f.prefix }

// WantsBGP reports whether the filter matches BGP's paths, which is the case for the protocol bgp
// or no protocol.
func (f Filter) WantsBGP() bool {
	return f.protocol == "" || f.protocol == "bgp"
}

// sortKernel sorts kernel routes by table, family, destination and metric.
func sortKernel(routes []*KernelRoute) {
	slices.SortStableFunc(routes, func(a, b *KernelRoute) int {
		if c := cmp.Compare(a.Table, b.Table); c != 0 {
			return c
		}
		if c := comparePrefixes(a.Destination, b.Destination); c != 0 {
			return c
		}
		return cmp.Compare(a.Metric, b.Metric)
	})
}

// comparePrefixes sorts address ranges by family, address and length, and other strings after them.
func comparePrefixes(a, b string) int {
	pa, errA := netip.ParsePrefix(a)
	pb, errB := netip.ParsePrefix(b)
	switch {
	case errA != nil || errB != nil:
		return strings.Compare(a, b)
	case pa.Addr() != pb.Addr():
		return pa.Addr().Compare(pb.Addr())
	}
	return pa.Bits() - pb.Bits()
}
