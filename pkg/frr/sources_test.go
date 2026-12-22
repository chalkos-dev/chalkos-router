package frr

import (
	"net/netip"
	"slices"
	"testing"
)

// The protocol line of a route-map only stays if the line's VRF has the route-map's source address.
// The same address in another VRF does not count. Each missing source is returned once, in the
// config's order.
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
		got, missing, _ := WithoutMissingSources(text, c.held)
		if got != c.wantText || !slices.Equal(missing, c.wantMissing) {
			t.Errorf("WithoutMissingSources with %v held = %q, %v, want %q, %v", c.held, got, missing, c.wantText, c.wantMissing)
		}
	}
}

// A protocol line stays if its route-map does more than set a source, for example a flavor's filter
// that also sets one. Leaving the line out would drop the filter too. Its source still counts as
// missing, and the readiness probe waits for it.
func TestWithoutMissingSourcesKeepsFilters(t *testing.T) {
	src := netip.MustParseAddr("192.0.2.10")
	for name, maps := range map[string]string{
		"a deny entry": "route-map source-ipv4 permit 10\n set src 192.0.2.10\nexit\nroute-map source-ipv4 deny 20\nexit\n",
		"a match":      "route-map source-ipv4 permit 10\n match interface eth0\n set src 192.0.2.10\nexit\n",
		// A repeated header changes the entry's action. Parse keeps both in one context.
		"a repeated header": "route-map source-ipv4 permit 10\n set src 192.0.2.10\nexit\nroute-map source-ipv4 deny 10\nexit\n",
	} {
		text := maps + "ip protocol bgp route-map source-ipv4\n"
		if got, missing, _ := WithoutMissingSources(text, nil); got != text || !slices.Equal(missing, []netip.Addr{src}) {
			t.Errorf("%s: WithoutMissingSources = %q, %v, want the config whole and %v", name, got, missing, src)
		}
	}
}

// Commands of a route-map that are indented with a tab, which FRR's parser accepts, count like
// those indented with spaces.
func TestWithoutMissingSourcesTabs(t *testing.T) {
	const maps = "route-map src-default-ipv4 permit 10\n\tset src 192.0.2.10\nexit\n"
	got, missing, _ := WithoutMissingSources(maps+"ip protocol bgp route-map src-default-ipv4\n", nil)
	if got != maps || !slices.Equal(missing, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
		t.Errorf("WithoutMissingSources = %q, %v, want %q and the source", got, missing, maps)
	}
}

// Blank lines, comments and an indented exit are not commands, as in the reload's parser. Inside a
// route-map, they do not end it, and it still only sets its source.
func TestWithoutMissingSourcesStructure(t *testing.T) {
	for name, maps := range map[string]string{
		"an indented comment and exit": "route-map src-default-ipv4 permit 10\n ! the router's own address\n set src 192.0.2.10\n exit\n",
		"a whitespace-only line":       "route-map src-default-ipv4 permit 10\n \t \n set src 192.0.2.10\nexit\n",
		"a comment and a blank line":   "route-map src-default-ipv4 permit 10\n!\n\n set src 192.0.2.10\nexit\n",
	} {
		got, missing, _ := WithoutMissingSources(maps+"ip protocol bgp route-map src-default-ipv4\n", nil)
		if got != maps || !slices.Equal(missing, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
			t.Errorf("%s: WithoutMissingSources = %q, %v, want %q and the source", name, got, missing, maps)
		}
	}
}

// A route-map's commands are found by the context that the reload's parser reads, not by their
// indentation. A match without indentation still filters, so the line stays and the source counts
// as missing.
func TestWithoutMissingSourcesUnindented(t *testing.T) {
	const maps = "route-map source-ipv4 permit 10\n set src 192.0.2.10\nmatch interface eth0\nexit\n"
	text := maps + "ip protocol bgp route-map source-ipv4\n"
	if got, missing, _ := WithoutMissingSources(text, nil); got != text || !slices.Equal(missing, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
		t.Errorf("WithoutMissingSources = %q, %v, want the config whole and the source", got, missing)
	}
}

// Each source of a route-map counts, even if the address of another entry is present.
func TestWithoutMissingSourcesEachSource(t *testing.T) {
	const text = "route-map source-ipv4 permit 10\n match interface eth0\n set src 192.0.2.10\nexit\n" +
		"route-map source-ipv4 permit 20\n match interface eth1\n set src 192.0.2.11\nexit\nip protocol bgp route-map source-ipv4\n"
	held := map[string][]netip.Addr{"": {netip.MustParseAddr("192.0.2.11")}}
	if got, missing, _ := WithoutMissingSources(text, held); got != text || !slices.Equal(missing, []netip.Addr{netip.MustParseAddr("192.0.2.10")}) {
		t.Errorf("WithoutMissingSources = %q, %v, want the config whole and 192.0.2.10 missing", got, missing)
	}
}

// In an entry, only the last set src counts, because it replaces the ones before it.
func TestWithoutMissingSourcesReplaced(t *testing.T) {
	const text = "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n" +
		"route-map src-default-ipv4 permit 10\n set src 192.0.2.11\nexit\nip protocol bgp route-map src-default-ipv4\n"
	held := map[string][]netip.Addr{"": {netip.MustParseAddr("192.0.2.11")}}
	if got, missing, _ := WithoutMissingSources(text, held); got != text || missing != nil {
		t.Errorf("WithoutMissingSources = %q, %v, want the config whole and nothing missing", got, missing)
	}
}

// A config that the reload's parser cannot read is returned unchanged, because its sources cannot
// be checked. The reload could not apply it either.
func TestWithoutMissingSourcesUnparsed(t *testing.T) {
	const text = "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\nip protocol bgp route-map src-default-ipv4\nrouter rip\nexit\n"
	if got, missing, err := WithoutMissingSources(text, nil); got != text || missing != nil || err == nil {
		t.Errorf("WithoutMissingSources = %q, %v, %v, want the config whole, nothing missing and an error", got, missing, err)
	}
}

// WithoutMissingSources never panics on the config of any flavor or fallback, and only removes
// lines.
func FuzzWithoutMissingSources(f *testing.F) {
	f.Add("route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\nip protocol bgp route-map src-default-ipv4\n")
	f.Add("route-map m permit 10\n \t \n!\n set src 2001:db8::1\n exit\nvrf t\n ipv6 protocol bgp route-map m\nexit-vrf\n")
	f.Fuzz(func(t *testing.T, text string) {
		got, _, _ := WithoutMissingSources(text, nil)
		if len(got) > len(text) {
			t.Errorf("WithoutMissingSources(%q) = %q, longer than the config", text, got)
		}
	})
}
