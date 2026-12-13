package kernel

import (
	"reflect"
	"testing"

	"github.com/vishvananda/netlink"
)

// A device's VRF is its master's name while the master is a VRF device; a device without a master
// or with another kind of master is of the default VRF, and one whose master the devices lack, as
// in a dump the kernel interrupted, is an error rather than a device of the default VRF.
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
