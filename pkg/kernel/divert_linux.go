package kernel

import (
	"errors"
	"fmt"
	"net"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// DivertProtocol is the protocol of the routes that divert a next hop's table to the main table.
const DivertProtocol = 66

// Divert diverts and restores next hops' tables by throw routes of the two halves of the address
// space, which the lookup takes before the table's default routes, so it goes on with the rules
// after the table's, to the main table.
type Divert struct{}

// halves are the throw routes' destinations of a family.
func halves(v6 bool) []*net.IPNet {
	if v6 {
		return []*net.IPNet{{IP: net.IPv6zero, Mask: net.CIDRMask(1, 128)}, {IP: net.ParseIP("8000::"), Mask: net.CIDRMask(1, 128)}}
	}
	return []*net.IPNet{{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(1, 32)}, {IP: net.IPv4(128, 0, 0, 0).To4(), Mask: net.CIDRMask(1, 32)}}
}

func throw(table uint32, dst *net.IPNet) *netlink.Route {
	return &netlink.Route{Table: int(table), Dst: dst, Type: unix.RTN_THROW, Protocol: DivertProtocol}
}

// Divert adds the throw routes of the family to the table.
func (Divert) Divert(table uint32, v6 bool) error {
	for _, dst := range halves(v6) {
		if err := netlink.RouteReplace(throw(table, dst)); err != nil {
			return fmt.Errorf("add a throw route to %v to table %d: %w", dst, table, err)
		}
	}
	return nil
}

// Restore removes the throw routes of the family from the table.
func (Divert) Restore(table uint32, v6 bool) error {
	for _, dst := range halves(v6) {
		if err := netlink.RouteDel(throw(table, dst)); err != nil && !errors.Is(err, unix.ESRCH) {
			return fmt.Errorf("remove the throw route to %v from table %d: %w", dst, table, err)
		}
	}
	return nil
}

// Reset removes the throw routes from every table.
func (Divert) Reset() error {
	for _, family := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		routes, err := thrown(family)
		if err != nil {
			return err
		}
		for _, r := range routes {
			if err := netlink.RouteDel(&r); err != nil && !errors.Is(err, unix.ESRCH) {
				return fmt.Errorf("remove the throw route to %v from table %d: %w", r.Dst, r.Table, err)
			}
		}
	}
	return nil
}

// thrown lists the routes of DivertProtocol of the family in every table, again while the kernel
// interrupts the dump, whose routes may then be incomplete.
func thrown(family int) ([]netlink.Route, error) {
	filter := &netlink.Route{Table: unix.RT_TABLE_UNSPEC, Protocol: DivertProtocol}
	for range 5 {
		routes, err := netlink.RouteListFiltered(family, filter, netlink.RT_FILTER_TABLE|netlink.RT_FILTER_PROTOCOL)
		if !errors.Is(err, netlink.ErrDumpInterrupted) {
			return routes, err
		}
	}
	return nil, errors.New("list the throw routes: the kernel interrupted each of 5 dumps")
}
