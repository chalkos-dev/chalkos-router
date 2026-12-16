package frr

import (
	"net/netip"
	"slices"
	"testing"
)

// The config keeps the protocol line of a route-map only while the line's VRF holds the
// route-map's source address, and names each source it leaves out once, in the config's order;
// another VRF's copy of the address does not stand in for it.
func TestWithoutMissingSources(t *testing.T) {
	const (
		maps = "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n" +
			"route-map src-tenant-ipv6 permit 10\n set src 2001:db8::10\nexit\n"
		v4Line = "ip protocol bgp route-map src-default-ipv4\n"
		v6Line = " ipv6 protocol bgp route-map src-tenant-ipv6\n"
	)
	text := maps + v4Line + "!\nvrf tenant\n" + v6Line + "exit-vrf\n"
	v4, v6 := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10")
	for _, c := range []struct {
		held        map[string][]netip.Addr
		wantText    string
		wantMissing []netip.Addr
	}{
		{nil, maps + "!\nvrf tenant\nexit-vrf\n", []netip.Addr{v4, v6}},
		{map[string][]netip.Addr{"tenant": {v6}}, maps + "!\nvrf tenant\n" + v6Line + "exit-vrf\n", []netip.Addr{v4}},
		{map[string][]netip.Addr{"": {v4, v6}}, maps + v4Line + "!\nvrf tenant\nexit-vrf\n", []netip.Addr{v6}},
		{map[string][]netip.Addr{"": {v4}, "tenant": {v6}}, text, nil},
	} {
		got, missing := WithoutMissingSources(text, c.held)
		if got != c.wantText || !slices.Equal(missing, c.wantMissing) {
			t.Errorf("WithoutMissingSources with %v held = %q, %v, want %q, %v", c.held, got, missing, c.wantText, c.wantMissing)
		}
	}
}

// A protocol line stays while its route-map does more than set a source, as a flavor's filter
// that also sets one: leaving it out would drop the filter too. Its source still counts as
// missing, which the readiness probe waits for.
func TestWithoutMissingSourcesKeepsFilters(t *testing.T) {
	src := netip.MustParseAddr("192.0.2.10")
	for name, maps := range map[string]string{
		"a deny entry": "route-map source-ipv4 permit 10\n set src 192.0.2.10\nexit\nroute-map source-ipv4 deny 20\nexit\n",
		"a match":      "route-map source-ipv4 permit 10\n match interface eth0\n set src 192.0.2.10\nexit\n",
	} {
		text := maps + "ip protocol bgp route-map source-ipv4\n"
		if got, missing := WithoutMissingSources(text, nil); got != text || !slices.Equal(missing, []netip.Addr{src}) {
			t.Errorf("%s: WithoutMissingSources = %q, %v, want the config whole and %v", name, got, missing, src)
		}
	}
}

// A route-map's commands indented with a tab, as FRR's parser takes them, count as with spaces.
func TestWithoutMissingSourcesTabs(t *testing.T) {
	const maps = "route-map src-default-ipv4 permit 10\n\tset src 192.0.2.10\nexit\n"
	got, missing := WithoutMissingSources(maps+"ip protocol bgp route-map src-default-ipv4\n", nil)
	if got != maps || !slices.Equal(missing, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
		t.Errorf("WithoutMissingSources = %q, %v, want %q and the source", got, missing, maps)
	}
}

// Blank lines, comments and an indented exit are structure, not commands, as the reload's parser
// reads them: inside a route-map they neither end it nor make it do more than set its source.
func TestWithoutMissingSourcesStructure(t *testing.T) {
	for name, maps := range map[string]string{
		"an indented comment and exit": "route-map src-default-ipv4 permit 10\n ! the router's own address\n set src 192.0.2.10\n exit\n",
		"a whitespace-only line":       "route-map src-default-ipv4 permit 10\n \t \n set src 192.0.2.10\nexit\n",
		"a comment and a blank line":   "route-map src-default-ipv4 permit 10\n!\n\n set src 192.0.2.10\nexit\n",
	} {
		got, missing := WithoutMissingSources(maps+"ip protocol bgp route-map src-default-ipv4\n", nil)
		if got != maps || !slices.Equal(missing, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
			t.Errorf("%s: WithoutMissingSources = %q, %v, want %q and the source", name, got, missing, maps)
		}
	}
}

// WithoutMissingSources reads any flavor's or fallback's config without panicking, and leaves out
// lines alone.
func FuzzWithoutMissingSources(f *testing.F) {
	f.Add("route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\nip protocol bgp route-map src-default-ipv4\n")
	f.Add("route-map m permit 10\n \t \n!\n set src 2001:db8::1\n exit\nvrf t\n ipv6 protocol bgp route-map m\nexit-vrf\n")
	f.Fuzz(func(t *testing.T, text string) {
		got, _ := WithoutMissingSources(text, nil)
		if len(got) > len(text) {
			t.Errorf("WithoutMissingSources(%q) = %q, longer than the config", text, got)
		}
	})
}
