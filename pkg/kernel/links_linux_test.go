package kernel

import (
	"errors"
	"net"
	"net/netip"
	"reflect"
	"testing"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// A device's VRF is the name of its master if the master is a VRF device. A device without a master
// or with another kind of master is in the default VRF. If the master is missing from the list,
// that is an error, and the device is not treated as one in the default VRF.
func TestFromNetlink(t *testing.T) {
	attrs := func(index int, name string, master int) netlink.LinkAttrs {
		return netlink.LinkAttrs{Index: index, Name: name, MasterIndex: master}
	}
	tenant := &netlink.Vrf{LinkAttrs: attrs(5, "tenant", 0), Table: 100}
	got, err := fromNetlink([]netlink.Link{
		&netlink.Device{LinkAttrs: attrs(1, "lo", 0)},
		tenant,
		&netlink.Bridge{LinkAttrs: attrs(6, "br0", 0)},
		&netlink.Device{LinkAttrs: attrs(2, "lan0", 5)},
		&netlink.Device{LinkAttrs: attrs(3, "guest0", 6)},
	})
	want := []Link{{Name: "lo"}, {Name: "tenant", Kind: "vrf", Table: 100}, {Name: "br0", Kind: "bridge"},
		{Name: "lan0", VRF: "tenant"}, {Name: "guest0"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("fromNetlink = %+v, %v, want %+v", got, err, want)
	}

	if got, err := fromNetlink([]netlink.Link{&netlink.Device{LinkAttrs: attrs(1, "lo", 0)}, &netlink.Device{LinkAttrs: attrs(2, "lan0", 5)}}); err == nil {
		t.Errorf("fromNetlink of a device without its master = %+v, want an error", got)
	}
}

// A dump that the kernel interrupts may be incomplete, so it is repeated. After dumpTries
// interrupted dumps it fails. Other errors fail at once.
func TestCompleteDump(t *testing.T) {
	interrupted := 0
	dump := func(n int) func() ([]string, error) {
		return func() ([]string, error) {
			if interrupted++; interrupted <= n {
				return []string{"partial"}, netlink.ErrDumpInterrupted
			}
			return []string{"lo", "lan0"}, nil
		}
	}
	if got, err := completeDump(dump(dumpTries - 1)); err != nil || !reflect.DeepEqual(got, []string{"lo", "lan0"}) {
		t.Errorf("completeDump after %d interrupted dumps = %v, %v", dumpTries-1, got, err)
	}
	interrupted = 0
	if got, err := completeDump(dump(dumpTries)); err == nil {
		t.Errorf("completeDump of %d interrupted dumps = %v, want an error", dumpTries, got)
	}
	failed := errors.New("netlink: no buffer space")
	calls := 0
	if _, err := completeDump(func() ([]string, error) { calls++; return nil, failed }); !errors.Is(err, failed) || calls != 1 {
		t.Errorf("completeDump of a failing dump = %v after %d calls", err, calls)
	}
}

// held returns the addresses that the kernel accepts as a route's source, by the VRF of their
// device, with "" for the default one. The addresses of a VRF device belong to that VRF. Tentative
// addresses, those whose duplicate address detection failed and those of an unknown device are left
// out.
func TestHeld(t *testing.T) {
	addr := func(s string, link, flags int) netlink.Addr {
		a := netip.MustParseAddr(s)
		return netlink.Addr{IPNet: &net.IPNet{IP: a.AsSlice(), Mask: net.CIDRMask(a.BitLen(), a.BitLen())}, LinkIndex: link, Flags: flags}
	}
	links := []netlink.Link{
		&netlink.Device{LinkAttrs: netlink.LinkAttrs{Index: 1, Name: "lo"}},
		&netlink.Vrf{LinkAttrs: netlink.LinkAttrs{Index: 5, Name: "tenant"}, Table: 100},
		&netlink.Device{LinkAttrs: netlink.LinkAttrs{Index: 2, Name: "lan0", MasterIndex: 5}},
	}
	got, err := held(links, []netlink.Addr{
		addr("192.0.2.10", 1, 0),
		addr("2001:db8::10", 2, unix.IFA_F_NODAD),
		addr("2001:db8::11", 2, unix.IFA_F_TENTATIVE),
		addr("2001:db8::12", 2, unix.IFA_F_DADFAILED|unix.IFA_F_TENTATIVE),
		addr("198.51.100.1", 5, 0),
		// The device was added after the links were listed. A later call finds it.
		addr("203.0.113.1", 9, 0),
	})
	want := map[string][]netip.Addr{"": {netip.MustParseAddr("192.0.2.10")}, "tenant": {netip.MustParseAddr("2001:db8::10"), netip.MustParseAddr("198.51.100.1")}}
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("held = %v, want %v", got, want)
	}
}
