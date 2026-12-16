package frr

import (
	"net/netip"
	"slices"
	"testing"
)

// The set src addresses of a config that no link holds are missing, each once, in the config's order.
func TestMissingSources(t *testing.T) {
	text := "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n" +
		"route-map src-tenant-ipv6 permit 10\n set src 2001:db8::10\nexit\nip protocol bgp route-map src-default-ipv4\n"
	v4, v6 := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10")
	for _, c := range []struct {
		held []netip.Addr
		want []netip.Addr
	}{
		{nil, []netip.Addr{v4, v6}},
		{[]netip.Addr{v6}, []netip.Addr{v4}},
		{[]netip.Addr{v4, v6}, nil},
	} {
		if got := MissingSources(text, c.held); !slices.Equal(got, c.want) {
			t.Errorf("MissingSources with %v held = %v, want %v", c.held, got, c.want)
		}
	}
}
