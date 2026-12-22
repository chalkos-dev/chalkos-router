package render

import (
	"encoding/json"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

// testTrustAnchor and testZoneFile replace the store paths that the image passes to chalkos-router
// render unbound.
const (
	testTrustAnchor = "/etc/unbound/root.key"
	testZoneFile    = "/etc/unbound/ipv4only.arpa.zone"
)

// A Resolver opens DNS over UDP and TCP from its clients' ranges to the addresses it listens on.
// Values that would add to the ruleset, and an empty listen or allow, which would open the port
// further, are internal errors.
func TestResolverOpenings(t *testing.T) {
	got, err := resolverOpenings([]derive.Named[derive.ResolverSpec]{
		{Name: "resolver", Spec: derive.ResolverSpec{Listen: addrs("2001:db8:ffff::1", "192.0.2.1"), Allow: ranges("2001:db8::1/32", "192.0.2.0/24")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dns := opening{comment: "Resolver resolver", ports: []derive.PortRange{"53"}, sources: ranges("2001:db8::/32", "192.0.2.0/24"), destinations: ranges("2001:db8:ffff::1/128", "192.0.2.1/32")}
	udp, tcp := dns, dns
	udp.protocol, tcp.protocol = "udp", "tcp"
	if want := []opening{udp, tcp}; !reflect.DeepEqual(got, want) {
		t.Errorf("resolverOpenings =\n%+v\nwant\n%+v", got, want)
	}
	// A VRF's resolver opens its port on the VRF's device. resolverOpenings checks the VRF's name,
	// and the output unbound checks that a VRF document exists.
	got, err = resolverOpenings([]derive.Named[derive.ResolverSpec]{{Name: "guest", Spec: derive.ResolverSpec{VRF: new("guest"), Listen: addrs("2001:db8:3::1"), Allow: ranges("2001:db8:3::/64")}}})
	if err != nil || len(got) != 2 || got[0].vrf != "guest" || got[1].vrf != "guest" {
		t.Errorf("resolverOpenings of a VRF's resolver = %+v, %v", got, err)
	}
	if _, err := resolverOpenings([]derive.Named[derive.ResolverSpec]{{Name: "bad", Spec: derive.ResolverSpec{VRF: new("a b"), Listen: addrs("2001:db8:3::1"), Allow: ranges("2001:db8:3::/64")}}}); err == nil || !strings.Contains(err.Error(), `internal error: Resolver bad: the VRF "a b" is no VRF's name`) {
		t.Errorf("err = %v", err)
	}
	for spec, want := range map[string]string{
		`{"listen": ["fe80::1%eth0\" } accept"], "allow": ["2001:db8::/32"]}`:                         `internal error: Resolver resolver: spec.listen[0]: "fe80::1%eth0\" } accept" has a zone`,
		`{"listen": ["2001:db8:ffff::1"], "allow": ["2001:db8::/32\" } accept\n\t\tip6 saddr ::/0"]}`: `internal error: Resolver resolver: netip.ParsePrefix("2001:db8::/32\" } accept\n\t\tip6 saddr ::/0"): ParseAddr("2001:db8::/32\" } accept\n\t\tip6 saddr ::"): each colon-separated field must have at least one digit (at "/32\" } accept\n\t\tip6 saddr ::")`,
		`{"listen": [], "allow": ["2001:db8::/32"]}`:                                                  "internal error: Resolver resolver: listen names no address, so the firewall would accept DNS on every address of the router",
		`{"listen": ["2001:db8:ffff::1"], "allow": []}`:                                               "internal error: Resolver resolver: allow names no range, so the firewall would accept DNS from every client",
	} {
		refused(t, []string{"router-nftables", "50000"}, map[string][]any{"Resolver": {routerDoc(t, "Resolver", "resolver", spec)}}, want)
	}
}

// Unbound refuses every client that is not in allow. The allow lines come after the refusals. If
// two lines have the same range, the later one applies, so allow can open a whole family.
func TestUnboundAccessControl(t *testing.T) {
	for allow, want := range map[string]string{
		`["2001:db8::/32"]`: "  access-control: 0.0.0.0/0 refuse\n  access-control: ::/0 refuse\n  access-control: 2001:db8::/32 allow\n",
		`["::/0"]`:          "  access-control: 0.0.0.0/0 refuse\n  access-control: ::/0 refuse\n  access-control: ::/0 allow\n",
	} {
		var r derive.ResolverSpec
		if err := json.Unmarshal([]byte(`{"listen": ["2001:db8:ffff::1"], "allow": `+allow+`}`), &r); err != nil {
			t.Fatal(err)
		}
		text, err := unboundConfig("main", r, derive.DefaultVRF, testTrustAnchor, testZoneFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(text, "  interface: 2001:db8:ffff::1\n"+want+"  module-config:") {
			t.Errorf("allow %s renders\n%s\nwant\n%s", allow, text, want)
		}
	}
}

// A record's data is rendered as Unbound expects it: an address in its usual form, a name with the
// root's dot, and text between double quotes, in which a hash or semicolon does not start a
// comment.
func TestRecordValues(t *testing.T) {
	for _, c := range []struct{ typ, value, want string }{
		{"A", "192.0.2.1", "192.0.2.1"},
		{"AAAA", "2001:DB8:0::1", "2001:db8::1"},
		{"CNAME", "r1.lan.example.org", "r1.lan.example.org."},
		{"PTR", "r1.lan.example.org", "r1.lan.example.org."},
		{"MX", "10 mail.lan.example.org", "10 mail.lan.example.org."},
		{"SRV", "0 1 993 mail.lan.example.org", "0 1 993 mail.lan.example.org."},
		{"TXT", "v=spf1 -all # a; b [c] (d) @e", `"v=spf1 -all # a; b [c] (d) @e"`},
	} {
		got, err := recordValue(c.typ, c.value)
		if err != nil || got != c.want {
			t.Errorf("recordValue(%s, %q) = %q, %v, want %q", c.typ, c.value, got, err, c.want)
		}
	}
}

// The Unbound renderer refuses a duplicate record, and a CNAME for a name with another record, in
// any zone. The rules do not check this, because they would have to compare the records in pairs.
// Values that Unbound's config would read as syntax, an unknown zone type, which is written
// unquoted, and an empty listen or allow, which would open the firewall further, are internal
// errors. The output's unbound-checkconf refuses the rest of what Unbound cannot load.
func TestUnboundRefusals(t *testing.T) {
	resolver := func(more string) any {
		return routerDoc(t, "Resolver", "resolver", `{"listen": ["2001:db8:ffff::1"], "allow": ["2001:db8::/32"], "forwarders": [], "dnssec": true, "dns64": null`+more+`}`)
	}
	zone := func(z string) any { return resolver(`, "localZones": [` + z + `]`) }
	record := func(typ, value string) any {
		return zone(`{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org", "type": "` + typ + `", "value": ` + strconv.Quote(value) + `, "ttl": 3600}]}`)
	}
	// data returns the internal error for a record with data that does not match its type.
	data := func(typ, value string) string {
		return "internal error: Resolver resolver: local zone 1: lan.example.org: record 1: " + strconv.Quote(value) + " is no " + typ + " record's data; chalkd checks the config against the schemas, the rules and the validators before it renders"
	}
	args := []string{"unbound", testTrustAnchor, testZoneFile}
	for name, c := range map[string]struct {
		args []string
		docs []any
		want string
	}{
		"a record twice": {args, []any{zone(`{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org", "type": "AAAA", "value": "2001:db8::1", "ttl": 3600},
			{"name": "a.lan.example.org", "type": "AAAA", "value": "2001:DB8::1", "ttl": 300}]}`)}, "Resolver/resolver: spec.localZones[0].records[1]: a.lan.example.org. AAAA 2001:db8::1 appears twice; Unbound keeps one, so drop the other"},
		"a record in two zones": {args, []any{zone(`{"name": "example.org", "type": "transparent", "records": [{"name": "a.lan.example.org", "type": "A", "value": "192.0.2.1", "ttl": 3600}]},
			{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org", "type": "A", "value": "192.0.2.1", "ttl": 3600}]}`)}, "Resolver/resolver: spec.localZones[1].records[0]: a.lan.example.org. A 192.0.2.1 appears twice; Unbound keeps one, so drop the other"},
		"a CNAME beside another record": {args, []any{zone(`{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org", "type": "A", "value": "192.0.2.1", "ttl": 3600},
			{"name": "a.lan.example.org", "type": "CNAME", "value": "r1.lan.example.org", "ttl": 3600}]}`)}, "Resolver/resolver: spec.localZones[0].records[1]: a.lan.example.org holds a CNAME record and another record; a CNAME's name holds it alone"},
		"two CNAMEs of one name": {args, []any{zone(`{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org", "type": "CNAME", "value": "r1.lan.example.org", "ttl": 3600},
			{"name": "a.lan.example.org", "type": "CNAME", "value": "r2.lan.example.org", "ttl": 3600}]}`)}, "Resolver/resolver: spec.localZones[0].records[1]: a.lan.example.org holds a CNAME record and another record"},
		"a CNAME in two zones": {args, []any{zone(`{"name": "example.org", "type": "transparent", "records": [{"name": "a.lan.example.org", "type": "CNAME", "value": "r1.lan.example.org", "ttl": 3600}]},
			{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org", "type": "TXT", "value": "x", "ttl": 3600}]}`)}, "Resolver/resolver: spec.localZones[1].records[0]: a.lan.example.org holds a CNAME record and another record"},
		// The image's files, whose paths the config contains between quotes.
		"a relative trust anchor":            {[]string{"unbound", "root.key", testZoneFile}, []any{resolver("")}, `"root.key" is no absolute path`},
		"a trust anchor with a dot dot":      {[]string{"unbound", "/etc/../root.key", testZoneFile}, []any{resolver("")}, `"/etc/../root.key" is no absolute path`},
		"a trust anchor that adds an option": {[]string{"unbound", "/etc/root.key\"\n  include: \"/etc/passwd", testZoneFile}, []any{resolver("")}, "is no absolute path"},
		"a trust anchor of a hash":           {[]string{"unbound", "/etc/root.key#x", testZoneFile}, []any{resolver("")}, "is no absolute path"},
		// Values that would open the firewall further.
		"no address": {args, []any{routerDoc(t, "Resolver", "resolver", `{"listen": [], "allow": ["2001:db8::/32"]}`)},
			"internal error: Resolver resolver: listen names no address, so the firewall would accept DNS on every address of the router"},
		"no client": {args, []any{routerDoc(t, "Resolver", "resolver", `{"listen": ["2001:db8:ffff::1"], "allow": []}`)},
			"internal error: Resolver resolver: allow names no range, so the firewall would accept DNS from every client"},
		// Values that Unbound's config would read as syntax, and an unknown zone type, which is
		// written unquoted.
		"an address with a zone": {args, []any{routerDoc(t, "Resolver", "resolver", `{"listen": ["fe80::1%eth0"], "allow": ["2001:db8::/32"]}`)},
			`internal error: Resolver resolver: spec.listen[0]: "fe80::1%eth0" has a zone`},
		"an address that adds an option": {args, []any{routerDoc(t, "Resolver", "resolver", `{"listen": ["2001:db8:ffff::1\n  interface: 0.0.0.0"], "allow": ["2001:db8::/32"]}`)}, `internal error: Resolver resolver: ParseAddr("2001:db8:ffff::1\n  interface: 0.0.0.0"): unexpected character, want colon (at "\n  interface: 0.0.0.0")`},
		"a client that adds an option":   {args, []any{routerDoc(t, "Resolver", "resolver", `{"listen": ["2001:db8:ffff::1"], "allow": ["2001:db8::/32 allow\naccess-control: ::/0"]}`)}, `internal error: Resolver resolver: netip.ParsePrefix("2001:db8::/32 allow\naccess-control: ::/0"): ParseAddr("2001:db8::/32 allow\naccess-control: ::"): each colon-separated field must have at least one digit (at "/32 allow\naccess-control: ::")`},
		"a client of a hash":             {args, []any{routerDoc(t, "Resolver", "resolver", `{"listen": ["2001:db8:ffff::1"], "allow": ["2001:db8::/32#x"]}`)}, `internal error: Resolver resolver: netip.ParsePrefix("2001:db8::/32#x"): bad bits after slash: "32#x"`},
		"a forwarder that adds a server": {args, []any{resolver(`, "forwarders": ["192.0.2.53\nserver:\n  do-not-query-localhost: no"]`)}, `internal error: Resolver resolver: ParseAddr("192.0.2.53\nserver:\n  do-not-query-localhost: no"): unexpected character (at "\nserver:\n  do-not-query-localhost: no")`},
		"a DNS64 prefix of 95 bits": {args, []any{resolver(`, "dns64": {"prefix": "64:ff9b::/95"}`)},
			`internal error: Resolver resolver: dns64: the prefix 64:ff9b::/95 is no IPv6 range of 32, 40, 48, 56, 64 or 96 bits whose bits 64 to 71 are zero`},
		"a DNS64 prefix that adds an option": {args, []any{resolver(`, "dns64": {"prefix": "64:ff9b::/96\nserver:\n  do-not-query-localhost: no"}`)}, `internal error: Resolver resolver: netip.ParsePrefix("64:ff9b::/96\nserver:\n  do-not-query-localhost: no"): bad bits after slash: "96\nserver:\n  do-not-query-localhost: no"`},
		"a zone in capitals": {args, []any{zone(`{"name": "Lan.example.org", "type": "static", "records": []}`)},
			`internal error: Resolver resolver: local zone 1: "Lan.example.org" is no DNS name in lower case without the root's dot`},
		"a zone that adds an option":       {args, []any{zone(`{"name": "lan.example.org.\" static\n  local-zone: \"x", "type": "static", "records": []}`)}, "is no DNS name"},
		"a zone that adds a server option": {args, []any{zone(`{"name": "lan.example.org\nserver:\n  do-not-query-localhost: no", "type": "static", "records": []}`)}, "is no DNS name"},
		"a zone of a hash":                 {args, []any{zone(`{"name": "lan.example.org#x", "type": "static", "records": []}`)}, "is no DNS name"},
		"an unknown zone type": {args, []any{zone(`{"name": "lan.example.org", "type": "inform", "records": []}`)},
			`internal error: Resolver resolver: "inform" is none of static, transparent, typetransparent, redirect, refuse, deny, always_nxdomain`},
		"a zone type that adds an option": {args, []any{zone(`{"name": "lan.example.org", "type": "static\n  verbosity: 5", "records": []}`)}, "is none of static"},
		"a record's name that adds data": {args, []any{zone(`{"name": "lan.example.org", "type": "static", "records": [{"name": "a.lan.example.org. 1 IN A 192.0.2.9'\n  local-data: 'b.lan.example.org", "type": "A", "value": "192.0.2.1", "ttl": 3600}]}`)},
			"internal error: Resolver resolver: local zone 1: lan.example.org: record 1: \"a.lan.example.org. 1 IN A 192.0.2.9'\\n  local-data: 'b.lan.example.org\" is no DNS name"},
		"an A record of IPv6":              {args, []any{record("A", "2001:db8::1")}, data("A", "2001:db8::1")},
		"an IPv4-mapped AAAA record":       {args, []any{record("AAAA", "::ffff:192.0.2.1")}, data("AAAA", "::ffff:192.0.2.1")},
		"an A record that adds data":       {args, []any{record("A", "192.0.2.1'\n  local-data: 'b.lan.example.org. A 192.0.2.2")}, data("A", "192.0.2.1'\n  local-data: 'b.lan.example.org. A 192.0.2.2")},
		"an AAAA record of a hash":         {args, []any{record("AAAA", "2001:db8::1 # x")}, data("AAAA", "2001:db8::1 # x")},
		"a CNAME that adds data":           {args, []any{record("CNAME", "b.lan.example.org.'\n  local-data: 'c")}, data("CNAME", "b.lan.example.org.'\n  local-data: 'c")},
		"a CNAME of the root's dot":        {args, []any{record("CNAME", "mail.lan.example.org.")}, data("CNAME", "mail.lan.example.org.")},
		"a PTR in capitals":                {args, []any{record("PTR", "Mail.lan.example.org")}, data("PTR", "Mail.lan.example.org")},
		"an MX record without a name":      {args, []any{record("MX", "10")}, data("MX", "10")},
		"an MX record that adds a server":  {args, []any{record("MX", "10 mail.lan.example.org.'\nserver:\n  do-not-query-localhost: no")}, data("MX", "10 mail.lan.example.org.'\nserver:\n  do-not-query-localhost: no")},
		"an MX record of a leading zero":   {args, []any{record("MX", "010 mail.lan.example.org")}, data("MX", "010 mail.lan.example.org")},
		"an SRV record of a big port":      {args, []any{record("SRV", "0 1 65536 mail.lan.example.org")}, data("SRV", "0 1 65536 mail.lan.example.org")},
		"an SRV record of two spaces":      {args, []any{record("SRV", "0 1  993 mail.lan.example.org")}, data("SRV", "0 1  993 mail.lan.example.org")},
		"a TXT record of a backslash":      {args, []any{record("TXT", `a\b`)}, data("TXT", `a\b`)},
		"a TXT record that ends the quote": {args, []any{record("TXT", "x' \n  include: '/etc/passwd")}, data("TXT", "x' \n  include: '/etc/passwd")},
		"a TXT record of a line break":     {args, []any{record("TXT", "a\nb")}, data("TXT", "a\nb")},
		"a TXT record that adds a server":  {args, []any{record("TXT", "x\"'\nserver:\n  do-not-query-localhost: no")}, data("TXT", "x\"'\nserver:\n  do-not-query-localhost: no")},
		"a TXT record of a quote":          {args, []any{record("TXT", `say "hi"`)}, data("TXT", `say "hi"`)},
		"a TXT record of a single quote":   {args, []any{record("TXT", "it's")}, data("TXT", "it's")},
		"a TXT record past 255 characters": {args, []any{record("TXT", strings.Repeat("x", 256))}, data("TXT", strings.Repeat("x", 256))},
		"an unknown record type":           {args, []any{record("NS", "ns.lan.example.org")}, data("NS", "ns.lan.example.org")},
	} {
		t.Run(name, func(t *testing.T) { refused(t, c.args, map[string][]any{"Resolver": c.docs}, c.want) })
	}
}

// Each VRF's resolver renders its own config, unbound-<vrf>.conf, with its own control socket. The
// default VRF's is unbound.conf. A listen address that a link in the resolver's VRF has is
// accepted, even if another VRF has it too.
func TestUnboundPerVRF(t *testing.T) {
	docs := func(listen string) map[string][]any {
		return map[string][]any{
			"VRF": {routerDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["eth3"]}`)},
			"Network": {
				doc(t, "Network", "10-eth0", `{"match": {"name": "eth0"}, "network": {"address": ["2001:db8:ffff::1/128", "2001:db8:3::9/64"]}}`),
				doc(t, "Network", "40-guest", `{"match": {"name": "eth3"}, "network": {"address": ["2001:db8:3::1/64", "2001:db8:3::9/64"]}}`),
			},
			"Resolver": {
				routerDoc(t, "Resolver", "guest", `{"vrf": "guest", "listen": ["`+listen+`"], "allow": ["2001:db8:3::/64"], "forwarders": [], "dnssec": false, "dns64": {"prefix": "64:ff9b::/96"}, "localZones": []}`),
				routerDoc(t, "Resolver", "resolver", `{"listen": ["2001:db8:ffff::1"], "allow": ["2001:db8::/32"], "forwarders": [], "dnssec": false, "dns64": null, "localZones": []}`),
			},
		}
	}
	args := []string{"unbound", testTrustAnchor, testZoneFile}
	for _, listen := range []string{"2001:db8:3::1", "2001:db8:3::9"} {
		got, err := unitFiles(t, args, docs(listen))
		if err != nil {
			t.Fatal(err)
		}
		guest := got["unbound-guest.conf"]
		for _, want := range []string{
			"# Unbound's config, rendered by chalkos-router render unbound from the Resolver of VRF guest.\n",
			"  interface: " + listen + "\n",
			"  dns64-prefix: 64:ff9b::/96\n",
			"remote-control:\n  control-enable: yes\n  control-interface: /run/unbound-guest/unbound.ctl\n",
		} {
			if !strings.Contains(guest, want) {
				t.Errorf("unbound-guest.conf lacks %q:\n%s", want, guest)
			}
		}
		if !strings.Contains(got["unbound.conf"], "  control-interface: /run/unbound/unbound.ctl\n") || len(got) != 2 {
			t.Errorf("files = %v", got)
		}
	}
}

// addrs parses the addresses l.
func addrs(l ...string) []netip.Addr {
	out := make([]netip.Addr, len(l))
	for i, s := range l {
		out[i] = netip.MustParseAddr(s)
	}
	return out
}

// ranges parses the address ranges l.
func ranges(l ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(l))
	for i, s := range l {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}
