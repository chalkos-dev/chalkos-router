package render

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Checks the firewall's rules for NAT64:
//
//   - The forward chain accepts the translated traffic of the NAT64 links before the policies. A VRF's
//     link is matched by sdifname. Out of a link it accepts the prefix's IPv6 and IPv4 from the pool or
//     the inner address. Into it, it accepts IPv6 to the prefix and IPv4 to an explicit pool.
//   - Destination NAT does not translate traffic out of a NAT64's link or to its prefix or explicit
//     pool.
//   - Source NAT does not translate traffic into a NAT64's link or from an explicit pool. It
//     masquerades the inner address of an empty pool, before the NATRules.
//   - A VRF's conntrack zone includes its NAT64's link, and a VRF's resolver only opens port 53 in its
//     own VRF.
//   - Without policies between zones, the forward chain accepts everything. Without NATRules, an
//     explicit pool needs no source NAT chain.
func TestNAT64Firewall(t *testing.T) {
	docs := map[string][]any{
		"VRF":            {routerDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["eth3", "eth4"], "conntrackZone": 1}`)},
		"Network":        {doc(t, "Network", "10-eth0", `{"match": {"name": "eth0"}}`), doc(t, "Network", "40-guest", `{"match": {"name": "eth3 eth4"}}`)},
		"FirewallZone":   {routerDoc(t, "FirewallZone", "lan", `{"interfaces": ["eth0"]}`), routerDoc(t, "FirewallZone", "wan", `{"interfaces": ["eth4"]}`)},
		"FirewallPolicy": {routerDoc(t, "FirewallPolicy", "lan-wan", `{"from": "lan", "to": "wan", "default": "accept", "rules": []}`)},
		"NATRule": {routerDoc(t, "NATRule", "out", `{"type": "masquerade", "family": "ipv4", "out": {"zone": "wan"}}`),
			routerDoc(t, "NATRule", "web", `{"type": "dnat", "family": "ipv4", "in": {"interface": "*"}, "match": {"protocol": "tcp", "destinationPorts": [80]}, "to": {"address": "192.0.2.80"}}`)},
		"NAT64": {
			routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": [{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": ["tcp", "udp", "icmp"]}]}`),
			routerDoc(t, "NAT64", "guest", `{"vrf": "guest", "prefix": "64:ff9b::/96", "pool4": []}`),
		},
		"Resolver": {routerDoc(t, "Resolver", "guest", `{"vrf": "guest", "listen": ["2001:db8:3::1"], "allow": ["2001:db8:3::/64"]}`)},
	}
	ruleset := func(docs map[string][]any) string {
		t.Helper()
		return renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile)
	}
	got := ruleset(docs)
	for _, want := range []string{
		"\t\ticmp type { destination-unreachable, time-exceeded, parameter-problem } accept\n" +
			"\t\tiifname \"n64-edge\" ip6 saddr 64:ff9b::/96 accept comment \"NAT64 edge\"\n" +
			"\t\tiifname \"n64-edge\" ip saddr { 192.0.2.8/30 } accept comment \"NAT64 edge\"\n" +
			"\t\toifname \"n64-edge\" ip6 daddr 64:ff9b::/96 accept comment \"NAT64 edge\"\n" +
			"\t\toifname \"n64-edge\" ip daddr { 192.0.2.8/30 } accept comment \"NAT64 edge\"\n" +
			"\t\tmeta sdifname \"n64-guest\" ip6 saddr 64:ff9b::/96 accept comment \"NAT64 guest\"\n" +
			"\t\tmeta sdifname \"n64-guest\" ip saddr 169.254.111.206 accept comment \"NAT64 guest\"\n" +
			"\t\toifname \"n64-guest\" ip6 daddr 64:ff9b::/96 accept comment \"NAT64 guest\"\n" +
			"\t\tct status dnat accept\n" +
			"\t\tiifname { \"eth0\" } oifname { \"eth4\" } jump policy-lan-wan\n",
		"\t\tiifname { \"eth3\", \"eth4\", \"n64-guest\" } ct zone set 1 comment \"VRF guest\"\n",
		"\t\toifname { \"eth3\", \"eth4\", \"n64-guest\" } ct zone set 1 comment \"VRF guest\"\n",
		"\t\ttype nat hook postrouting priority srcnat; policy accept;\n" +
			"\t\toifname \"n64-edge\" accept comment \"NAT64 edge\"\n" +
			"\t\tip6 saddr 64:ff9b::/96 accept comment \"NAT64 edge\"\n" +
			"\t\tip saddr { 192.0.2.8/30 } accept comment \"NAT64 edge\"\n" +
			"\t\toifname \"n64-guest\" accept comment \"NAT64 guest\"\n" +
			"\t\tip6 saddr 64:ff9b::/96 accept comment \"NAT64 guest\"\n" +
			"\t\tip saddr 169.254.111.206 meta l4proto { tcp, udp } masquerade to :61001-65535 comment \"NAT64 guest\"\n" +
			"\t\tip saddr 169.254.111.206 masquerade comment \"NAT64 guest\"\n" +
			"\t\tmeta nfproto ipv4 oifname { \"eth4\" } masquerade\n",
		// A DNAT rule does not apply to the translated IPv4 traffic from a NAT64's link or to an
		// explicit pool's addresses.
		"\t\ttype nat hook prerouting priority dstnat; policy accept;\n" +
			"\t\tiifname \"n64-edge\" accept comment \"NAT64 edge\"\n" +
			"\t\tip6 daddr 64:ff9b::/96 accept comment \"NAT64 edge\"\n" +
			"\t\tip daddr { 192.0.2.8/30 } accept comment \"NAT64 edge\"\n" +
			"\t\tiifname \"n64-guest\" accept comment \"NAT64 guest\"\n" +
			"\t\tip6 daddr 64:ff9b::/96 accept comment \"NAT64 guest\"\n" +
			"\t\tmeta nfproto ipv4 iifname { \"*\" } tcp dport { 80 } dnat ip to 192.0.2.80\n",
		"\t\tiifname \"guest\" ip6 saddr { 2001:db8:3::/64 } ip6 daddr { 2001:db8:3::1/128 } udp dport { 53 } accept comment \"Resolver guest\"\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the ruleset lacks\n%s\nin\n%s", want, got)
		}
	}
	open := maps.Clone(docs)
	delete(open, "FirewallPolicy")
	delete(open, "NATRule")
	open["NAT64"] = docs["NAT64"][:1]
	if got := ruleset(open); strings.Contains(got, "NAT64") {
		t.Errorf("a ruleset that forwards everything and translates nothing has NAT64 lines:\n%s", got)
	}
	open["NAT64"] = docs["NAT64"][1:]
	if got := ruleset(open); !strings.Contains(got, "\t\tip saddr 169.254.111.206 masquerade comment \"NAT64 guest\"\n") {
		t.Errorf("a ruleset without NATRules lacks the masquerade of an own pool:\n%s", got)
	}
	// Without a conntrack zone for the VRF, its NAT64's link is not in any zone. The forward chain
	// still matches the link by sdifname.
	zoneless := maps.Clone(docs)
	zoneless["VRF"] = []any{routerDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["eth3", "eth4"]}`)}
	got = ruleset(zoneless)
	if strings.Contains(got, "ct zone") {
		t.Errorf("a ruleset without conntrack zones sets one:\n%s", got)
	}
	if want := "\t\tmeta sdifname \"n64-guest\" ip6 saddr 64:ff9b::/96 accept comment \"NAT64 guest\"\n"; !strings.Contains(got, want) {
		t.Errorf("the ruleset lacks\n%s\nin\n%s", want, got)
	}
}

// If the destination of a dnat rule is wider than a NAT64's pool, the rule translates the
// connections that the NAT64 does not use. The validator router refuses a destination inside the
// pool or the prefix.
func TestNATRuleWiderThanNAT64Pool(t *testing.T) {
	nat64 := routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": [{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": ["tcp"]}]}`)
	zone := routerDoc(t, "FirewallZone", "wan", `{"interfaces": ["eth0"]}`)
	rule := routerDoc(t, "NATRule", "web", `{"type": "dnat", "family": "ipv4", "in": {"zone": "wan"}, "match": {"destination": ["192.0.2.0/24"]}, "to": {"address": "198.51.100.1"}}`)
	docs := map[string][]any{"NAT64": {nat64}, "FirewallZone": {zone}, "NATRule": {rule}}
	if got := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile); !strings.Contains(got, "ip daddr { 192.0.2.0/24 } dnat ip to 198.51.100.1") {
		t.Errorf("a dnat rule of a range wider than the pool is missing:\n%s", got)
	}
}

// Values that pass jool file check but that the kernel refuses when the instance is loaded are
// internal errors. So are values that would add to Jool's JSON if it were built from strings. The
// validator router refuses NAT64s that share a prefix, a pool's address or a link.
func TestJoolRefusals(t *testing.T) {
	nat64 := func(name, spec string) any { return routerDoc(t, "NAT64", name, spec) }
	pool := func(entries string) any { return nat64("edge", `{"prefix": "64:ff9b::/96", "pool4": [`+entries+`]}`) }
	const notPrefix = "is no IPv6 range of 32, 40, 48, 56, 64 or 96 bits whose bits 64 to 71 are zero; chalkd checks the config against the schemas, the rules and the validators before it renders"
	for name, c := range map[string]struct {
		docs []any
		want string
	}{
		// These pass jool file check, but the kernel refuses them when the instance is loaded.
		"a name of 12 characters": {[]any{nat64("abcdefghijkl", `{"prefix": "64:ff9b::/96", "pool4": []}`)},
			"internal error: NAT64 abcdefghijkl: its link n64-abcdefghijkl is longer than an interface name's 15 characters; chalkd checks the config against the schemas, the rules and the validators before it renders"},
		"a prefix of 95 bits": {[]any{nat64("edge", `{"prefix": "64:ff9b::/95", "pool4": []}`)}, `internal error: NAT64 edge: the prefix 64:ff9b::/95 ` + notPrefix},
		"an IPv4 prefix":      {[]any{nat64("edge", `{"prefix": "192.0.2.0/24", "pool4": []}`)}, `internal error: NAT64 edge: the prefix 192.0.2.0/24 ` + notPrefix},
		"bits 64 to 71 set":   {[]any{nat64("edge", `{"prefix": "2001:db8:0:0:ff00::/96", "pool4": []}`)}, `internal error: NAT64 edge: the prefix 2001:db8:0:0:ff00::/96 ` + notPrefix},
		"an IPv6 pool":        {[]any{pool(`{"prefix": "2001:db8::/64", "ports": "61001-65535", "protocols": ["tcp"]}`)}, `internal error: NAT64 edge: pool entry 1: 2001:db8::/64 is no IPv4 range of 16 bits or more`},
		"a pool of a /15":     {[]any{pool(`{"prefix": "198.18.0.0/15", "ports": "61001-65535", "protocols": ["tcp"]}`)}, `internal error: NAT64 edge: pool entry 1: 198.18.0.0/15 is no IPv4 range of 16 bits or more`},
		"ephemeral ports":     {[]any{pool(`{"prefix": "192.0.2.8/30", "ports": "1-65535", "protocols": ["tcp"]}`)}, "internal error: NAT64 edge: pool entry 1: the ports 1-65535 take the kernel's ephemeral ports, 32768 to 60999, which Jool refuses"},
		"one ephemeral port":  {[]any{pool(`{"prefix": "192.0.2.8/30", "ports": 40000, "protocols": ["icmp"]}`)}, "internal error: NAT64 edge: pool entry 1: the ports 40000 take the kernel's ephemeral ports"},
		// These would add to Jool's JSON if it were built from strings.
		"a prefix that adds a key": {[]any{nat64("edge", `{"prefix": "64:ff9b::/96\", \"framework\": \"iptables", "pool4": []}`)}, "internal error: NAT64 edge: netip.ParsePrefix"},
		"ports that add a key":     {[]any{pool(`{"prefix": "192.0.2.8/30", "ports": "61001-65535\", \"mark\": \"1", "protocols": ["tcp"]}`)}, "is no range of ports"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, []string{"jool"}, map[string][]any{"NAT64": c.docs}, c.want) })
	}
}

// Jool's instance only gets protocols that the schema allows. A pool entry renders one entry per
// protocol with Jool's names and ignores others in the document. An entry without any valid
// protocol is an internal error, so it is not dropped silently.
func TestJoolProtocols(t *testing.T) {
	nat64 := func(protocols string) map[string][]any {
		return map[string][]any{"NAT64": {routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": [{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": [`+protocols+`]}]}`)}}
	}
	out, err := renderDir(t, []string{"jool"}, inputOf(t, nat64(`"icmp", "tcp\", \"mark\": \"1", "tcp"`)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "edge.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got joolInstance
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := []joolPool4{{Protocol: "TCP", Prefix: "192.0.2.8/30", PortRange: "61001-65535"}, {Protocol: "ICMP", Prefix: "192.0.2.8/30", PortRange: "61001-65535"}}
	if !slices.Equal(got.Pool4, want) {
		t.Errorf("pool4 = %v, want %v", got.Pool4, want)
	}
	refused(t, []string{"jool"}, nat64(`"tcp\", \"mark\": \"1"`), "internal error: NAT64 edge: pool entry 1 names no protocol Jool takes")
}

// Each NAT64 renders Jool's file and its link's file. An explicit pool's prefixes are routed to the
// inner end. An empty pool4 uses the inner address with the ports 61001-65535. The /30 of a NAT64's
// link only depends on the hash of its name, so it stays the same when other NAT64s are added or
// removed. The file of a NAT64 in a VRF contains the VRF and its table.
func TestNAT64Links(t *testing.T) {
	edge := routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": [{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": ["tcp", "udp"]}, {"prefix": "192.0.2.8/30", "ports": "1-1000", "protocols": ["icmp"]}]}`)
	guest := routerDoc(t, "NAT64", "guest", `{"vrf": "guest", "prefix": "64:ff9b::/96", "pool4": []}`)
	vrf := map[string][]any{
		"VRF":     {routerDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["eth3"]}`)},
		"Network": {doc(t, "Network", "40-guest", `{"match": {"name": "eth3"}}`)},
	}
	// rendered renders the output jool for the given NAT64 documents and the VRF guest.
	rendered := func(nat64 ...any) string {
		t.Helper()
		docs := map[string][]any{"NAT64": nat64}
		maps.Copy(docs, vrf)
		out, err := renderDir(t, []string{"jool"}, inputOf(t, docs))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	read := func(out, name string, v any) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]nat64Link{
		"edge":  {Table: 254, Outer: "169.254.96.241/30", Inner: "169.254.96.242/30", Routes: []string{"192.0.2.8/30"}},
		"guest": {VRF: new("guest"), Table: 300, Outer: "169.254.111.205/30", Inner: "169.254.111.206/30", Routes: []string{}},
	}
	both := rendered(edge, guest)
	for name, want := range links {
		var got nat64Link
		read(both, name+".veth", &got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s.veth = %+v, want %+v", name, got, want)
		}
	}
	var g joolInstance
	read(both, "guest.json", &g)
	want := []joolPool4{{Protocol: "TCP", Prefix: "169.254.111.206/32", PortRange: "61001-65535"}, {Protocol: "UDP", Prefix: "169.254.111.206/32", PortRange: "61001-65535"}, {Protocol: "ICMP", Prefix: "169.254.111.206/32", PortRange: "61001-65535"}}
	if !slices.Equal(g.Pool4, want) {
		t.Errorf("guest's pool4 = %v, want %v", g.Pool4, want)
	}
	// guest keeps the same link without edge.
	var alone nat64Link
	read(rendered(guest), "guest.veth", &alone)
	if !reflect.DeepEqual(alone, links["guest"]) {
		t.Errorf("guest.veth alone = %+v, want %+v", alone, links["guest"])
	}
}

// router-networkd leaves each NAT64's link unmanaged, also without VRFs, with a .network that
// networkd uses before the node's own. It refuses a Network that networkd would use first, a
// Network with the unit's name and a NetDev that creates a device with the link's name.
func TestNAT64Units(t *testing.T) {
	nat64 := func(name string) any {
		return routerDoc(t, "NAT64", name, `{"prefix": "64:ff9b::/96", "pool4": []}`)
	}
	got, err := unitFiles(t, []string{"router-networkd", networkFixture}, map[string][]any{
		"NAT64":   {nat64("edge")},
		"Network": {doc(t, "Network", "10-all", `{"match": {"name": "*"}, "network": {"dhcp": "yes"}}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"00-n64-edge.network": "[Match]\nName=n64-edge\n\n[Link]\nUnmanaged=yes\n\n",
		"10-all.network":      "[Match]\nName=*\n\n[Network]\nDHCP=yes\n\n",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("units:\n%q\nwant:\n%q", got, want)
	}
	args := []string{"router-networkd", networkFixture}
	refused(t, args, map[string][]any{"NAT64": {nat64("edge")}, "Network": {doc(t, "Network", "00-a", `{"match": {"name": "n64-*"}}`)}},
		"Network 00-a matches the link n64-edge of NAT64 edge before 00-n64-edge; rename it to sort after 00-n64-edge")
	refused(t, args, map[string][]any{"NAT64": {nat64("edge")}, "Network": {doc(t, "Network", "00-a", `{"match": {"name": "n64-*", "macAddress": "02:00:00:00:00:01"}}`)}},
		"Network 00-a may match the link n64-edge of NAT64 edge before 00-n64-edge, should its other [Match] keys match it")
	refused(t, args, map[string][]any{"NAT64": {nat64("edge")}, "Network": {doc(t, "Network", "00-n64-edge", `{"match": {"name": "eth0"}}`)}},
		"Network 00-n64-edge takes the name of NAT64 edge's unit; rename the document")
	refused(t, args, map[string][]any{"NAT64": {nat64("edge")}, "NetDev": {doc(t, "NetDev", "10-dummy", `{"netDev": {"kind": "dummy", "name": "n64-edge"}}`)}},
		"NetDev 10-dummy creates the device n64-edge, the link of NAT64 edge; give the device another name")
	// The NAT64's rules refuse a name whose link's name would be too long for an interface.
	refused(t, args, map[string][]any{"NAT64": {nat64("abcdefghijkl")}},
		"internal error: NAT64 abcdefghijkl: its link n64-abcdefghijkl is no interface name of 15 characters; chalkd checks the config against the schemas, the rules and the validators before it renders")
	// A .netdev with the unit's name does not conflict with the unit's .network.
	if _, err := unitFiles(t, args, map[string][]any{"NAT64": {nat64("edge")}, "NetDev": {doc(t, "NetDev", "00-n64-edge", `{"netDev": {"kind": "dummy", "name": "d0"}}`)}}); err != nil {
		t.Errorf("a NetDev of the unit's name: %v", err)
	}
}

// For each NAT64, the output tayga has TAYGA's config with the prefix and the dynamic pool, the
// source NAT of its namespace and the link's file. The source NAT masquerades the pool as the inner
// address with the ports 61001-65535, or translates it to an explicit pool's addresses. A pool with
// several entries or with other ports or protocols than the defaults is an internal error.
func TestTayga(t *testing.T) {
	guest := routerDoc(t, "NAT64", "guest", `{"prefix": "2001:db8:64::/96", "pool4": []}`)
	edge := routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": [{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": ["tcp", "udp", "icmp"]}]}`)
	out, err := renderDir(t, []string{"tayga"}, inputOf(t, map[string][]any{"NAT64": {guest, edge}}))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got, want := read("guest.conf"), "# TAYGA's config of NAT64 guest, rendered by chalkos-router render tayga.\ntun-device tayga\nipv4-addr 198.18.0.1\nprefix 2001:db8:64::/96\nwkpf-strict no\ndynamic-pool 198.18.0.0/16\n"; got != want {
		t.Errorf("guest.conf = %q, want %q", got, want)
	}
	for name, want := range map[string]string{
		"guest.nft": "\t\toifname \"nat64\" ip saddr 198.18.0.0/16 meta l4proto { tcp, udp } masquerade to :61001-65535\n\t\toifname \"nat64\" ip saddr 198.18.0.0/16 masquerade\n",
		"edge.nft":  "\t\toifname \"nat64\" ip saddr 198.18.0.0/16 snat to 192.0.2.8-192.0.2.11\n",
	} {
		if got := read(name); !strings.Contains(got, "table ip nat64\ndelete table ip nat64\n") || !strings.Contains(got, want) {
			t.Errorf("%s = %q, want the table anew with %q", name, got, want)
		}
	}
	var link nat64Link
	if err := json.Unmarshal([]byte(read("edge.veth")), &link); err != nil || !slices.Equal(link.Routes, []string{"192.0.2.8/30"}) {
		t.Errorf("edge.veth = %+v, %v", link, err)
	}
	pool := func(entries string) map[string][]any {
		return map[string][]any{"NAT64": {routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": `+entries+`}`)}}
	}
	refused(t, []string{"tayga"}, pool(`[{"prefix": "192.0.2.8/30", "ports": "1-1000", "protocols": ["tcp", "udp", "icmp"]}]`), "internal error: NAT64 edge: pool entry 1 sets ports or protocols, which TAYGA does not take")
	refused(t, []string{"tayga"}, pool(`[{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": ["tcp"]}]`), "internal error: NAT64 edge: pool entry 1 sets ports or protocols, which TAYGA does not take")
	refused(t, []string{"tayga"}, pool(`[{"prefix": "192.0.2.8/30", "ports": "61001-65535", "protocols": ["tcp", "udp", "icmp"]}, {"prefix": "192.0.2.16/30", "ports": "61001-65535", "protocols": ["tcp", "udp", "icmp"]}]`), "internal error: NAT64 edge: the pool has 2 entries, and TAYGA takes one")
}
