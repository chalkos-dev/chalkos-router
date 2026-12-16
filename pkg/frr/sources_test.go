package frr

import (
	"net/netip"
	"slices"
	"testing"
)

// A source address is missing while its route-map's VRF does not hold it, each once in the
// config's order; another VRF's copy of the address does not stand in for it.
func TestMissingSources(t *testing.T) {
	text := "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n" +
		"route-map src-tenant-ipv6 permit 10\n set src 2001:db8::10\nexit\n" +
		"ip protocol bgp route-map src-default-ipv4\n!\nvrf tenant\n ipv6 protocol bgp route-map src-tenant-ipv6\nexit-vrf\n"
	v4, v6 := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10")
	for _, c := range []struct {
		held map[string][]netip.Addr
		want []netip.Addr
	}{
		{nil, []netip.Addr{v4, v6}},
		{map[string][]netip.Addr{"tenant": {v6}}, []netip.Addr{v4}},
		{map[string][]netip.Addr{"": {v4, v6}}, []netip.Addr{v6}},
		{map[string][]netip.Addr{"": {v4}, "tenant": {v6}}, nil},
	} {
		if got := MissingSources(text, c.held); !slices.Equal(got, c.want) {
			t.Errorf("MissingSources with %v held = %v, want %v", c.held, got, c.want)
		}
	}
}
