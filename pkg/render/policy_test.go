package render

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"
)

// policyDocs returns policyDocs0 with the NextHop b4, which has table 200 and is on wanb0.
func policyDocs(t *testing.T, routes ...string) map[string][]any {
	t.Helper()
	docs := policyDocs0(t, routes...)
	docs["NextHop"] = []any{hopDoc(t, "b4", "198.51.100.130", "wanb0", 200)}
	return docs
}

// hopDoc returns a NextHop document.
func hopDoc(t *testing.T, name, address, link string, table int) any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"address": address, "interface": link, "table": table})
	return routerDoc(t, "NextHop", name, string(b))
}

// nextHopRoute returns a PolicyRoute's spec with one rule that sends DSCP 46 to the NextHop.
func nextHopRoute(hop string) string {
	return `{"rules": [{"match": {"dscp": [46]}, "to": {"nextHop": "` + hop + `"}}]}`
}

// The firewall's renderer refuses more than 255 tables, which its marks cannot distinguish. Some
// values are only possible if a document bypasses the schemas, the rules, the reference check and
// the validator router. These are internal errors: values that would add syntax to the ruleset, a
// zone without links, whose empty set nftables would not load, a rule without a target, a missing
// NextHop, a NextHop's address with a zone, table 0, and the reply bit in the table of a NextHop
// that routes replies.
func TestPolicyRouteRefusals(t *testing.T) {
	nft := []string{"router-nftables", "50000"}
	dscp := `"rules": [{"match": {"dscp": [46]}, "to": {"vrf": "transit"}}]`
	for name, c := range map[string]struct {
		docs map[string][]any
		want string
	}{
		"an interface that ends a set": {policyDocs(t, "a", `{"in": {"zone": null, "interfaces": ["lan0\" } accept; iifname { \"x"]}, `+dscp+`}`), `internal error: PolicyRoute a: "lan0\" } accept; iifname { \"x" is no interface name or glob`},
		"a zone without links": {func() map[string][]any {
			d := policyDocs(t, "a", `{"in": {"zone": "core", "interfaces": []}, `+dscp+`}`)
			d["VRF"] = append(d["VRF"], routerDoc(t, "VRF", "core", `{"table": 400, "interfaces": []}`))
			d["FirewallZone"] = append(d["FirewallZone"], routerDoc(t, "FirewallZone", "core", `{"interfaces": [], "vrfs": ["core"]}`))
			return d
		}(), "internal error: PolicyRoute a: the zone core holds no link"},
		"no target":         {policyDocs(t, "a", `{"rules": [{"match": {"dscp": [46]}, "to": {}}]}`), "internal error: PolicyRoute a rule 1: to names no target"},
		"table 0":           {policyDocs(t, "a", `{"rules": [{"match": {"dscp": [46]}, "to": {"table": 0}}]}`), "internal error: PolicyRoute a rule 1: table 0 is no table"},
		"a missing NextHop": {policyDocs(t, "a", nextHopRoute("b6")), `internal error: PolicyRoute a rule 1: the input holds no NextHop "b6", which a reference names`},
		"a NextHop with a zone": {func() map[string][]any {
			d := policyDocs(t, "a", nextHopRoute("b4"))
			d["NextHop"] = []any{hopDoc(t, "b4", "fe80::1%wanb0", "wanb0", 200)}
			return d
		}(), `internal error: NextHop b4: spec.address: "fe80::1%wanb0" has a zone`},
		"a NextHop's table 0": {func() map[string][]any {
			d := policyDocs(t, "a", nextHopRoute("b4"))
			d["NextHop"] = []any{hopDoc(t, "b4", "198.51.100.130", "wanb0", 0)}
			return d
		}(), "internal error: NextHop b4: table 0 is no table"},
		"more than 255 tables": {func() map[string][]any {
			var rules []string
			for i := range 256 {
				rules = append(rules, `{"match": {"dscp": [46]}, "to": {"table": `+strconv.Itoa(1000+i)+`}}`)
			}
			return policyDocs(t, "a", `{"rules": [`+strings.Join(rules, ", ")+`]}`)
		}(), "PolicyRoute/a: spec.rules[255].to: the PolicyRoute documents send traffic to 256 tables, more than the 255 their marks tell apart"},
		"a 256th table of replies": {func() map[string][]any {
			var rules []string
			for i := range 255 {
				rules = append(rules, `{"match": {"dscp": [46]}, "to": {"table": `+strconv.Itoa(1000+i)+`}}`)
			}
			d := policyDocs(t, "a", `{"rules": [`+strings.Join(rules, ", ")+`]}`)
			d["NextHop"] = []any{routerDoc(t, "NextHop", "b4", `{"address": "198.51.100.130", "interface": "wanb0", "table": 200, "routeReplies": true}`)}
			return d
		}(), "NextHop/b4: spec.routeReplies: the PolicyRoute documents and the NextHops that route replies send traffic to more than the 255 tables their marks tell apart"},
		"two NextHops that route the replies on one link": {func() map[string][]any {
			d := policyDocs0(t)
			d["NextHop"] = []any{
				routerDoc(t, "NextHop", "b4", `{"address": "198.51.100.130", "interface": "wanb0", "table": 200, "routeReplies": true}`),
				routerDoc(t, "NextHop", "b6", `{"address": "2001:db8:b::2", "interface": "wanb0", "table": 201, "routeReplies": true}`),
				routerDoc(t, "NextHop", "c4", `{"address": "198.51.100.131", "interface": "wanb0", "table": 202, "routeReplies": true}`),
			}
			return d
		}(), "NextHop/c4: spec.routeReplies: NextHop b4 routes the replies of the connections on wanb0 of its family already; let one NextHop route them"},
		"the router's own traffic to a VRF": {policyDocs0(t, "a", `{"in": {"zone": "local"}, `+dscp+`}`), "PolicyRoute/a: spec.rules[0].to: the router's own traffic would leave through VRF transit, whose replies the sockets outside it do not take; send it to a target outside the VRFs"},
		"the router's own traffic to a NextHop on a VRF's link": {func() map[string][]any {
			d := policyDocs0(t, "a", `{"in": {"zone": "local"}, "rules": [{"match": {"dscp": [46]}, "to": {"nextHop": "t4"}}]}`)
			d["NextHop"] = []any{hopDoc(t, "t4", "203.0.113.2", "vt0", 300)}
			return d
		}(), "PolicyRoute/a: spec.rules[0].to: the router's own traffic would leave through VRF transit, whose replies the sockets outside it do not take; send it to a target outside the VRFs"},
		"a NextHop that routes the replies on a VRF's link": {func() map[string][]any {
			d := policyDocs0(t)
			d["NextHop"] = []any{routerDoc(t, "NextHop", "t4", `{"address": "203.0.113.2", "interface": "vt0", "table": 300, "routeReplies": true}`)}
			return d
		}(), "NextHop/t4: spec.routeReplies: the NextHop's link vt0 is in VRF transit, whose connections a mark would send past the VRF's rule; route the replies of links outside the VRFs"},
		"a rule's table with the highest bit": {policyDocs(t, "a", `{"rules": [{"match": {"dscp": [46]}, "to": {"table": 2147483848}}]}`), "PolicyRoute/a: spec.rules[0].to: the rule sends traffic to table 2147483848, whose highest bit the connections' marks keep for themselves; send it to a table below 2147483648"},
		"a NextHop's table of replies with the highest bit": {func() map[string][]any {
			d := policyDocs0(t)
			d["NextHop"] = []any{routerDoc(t, "NextHop", "b4", `{"address": "198.51.100.130", "interface": "wanb0", "table": 2147483848, "routeReplies": true}`)}
			return d
		}(), "NextHop/b4: spec.table: the NextHop routes replies with table 2147483848, whose highest bit the connections' marks keep for themselves; take a table below 2147483648"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, nft, c.docs, c.want) })
	}
}

// The chain policy-routing keeps an existing mark, gives a connection's later packets their target
// again or no mark, and does not mark a packet to an address of the router. Each rule sets the mark
// of its target's table, (index+1)<<16 in the order of the tables. Rules with the same table share
// the mark, for example two documents with the same NextHop. A NextHop without a rule has no mark.
// A rule with an IPv4 NextHop only marks IPv4.
//
// The reverse-path filter accepts a marked packet on the VRFs' devices. Without PolicyRoute
// documents, the ruleset marks nothing.
func TestPolicyRouteChain(t *testing.T) {
	docs := policyDocs(t,
		"a", `{"rules": [{"match": {"dscp": [46]}, "to": {"nextHop": "b4"}}, {"match": {"source": {"cidrs": ["192.0.2.0/24"]}}, "to": {"vrf": "transit"}}]}`,
		"b", `{"in": {"zone": "lan", "interfaces": []}, "rules": [{"match": {"dscp": [10]}, "to": {"nextHop": "b4"}}]}`)
	docs["NextHop"] = append(docs["NextHop"], hopDoc(t, "spare", "198.51.100.131", "wanb0", 150))
	ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile)
	for _, want := range []string{
		"\t\ttype filter hook prerouting priority mangle + 10; policy drop;\n" +
			"\t\tiifname { \"transit\" } meta mark & 0x00ff0000 != 0 accept\n\t\tmeta nfproto ipv4 udp sport",
		"\tchain policy-routing {\n\t\ttype filter hook prerouting priority mangle + 20; policy accept;\n" +
			"\t\tmeta mark & 0x00ff0000 != 0 return\n" +
			"\t\tct direction original meta mark set ct mark map { 0x00000064 : 0x00010000, 0x000000c8 : 0x00020000 } return\n" +
			"\t\tct direction reply return\n" +
			"\t\tiifname != { \"transit\" } ct mark != 0 return\n" +
			"\t\tct status confirmed ct mark != 0 return\n" +
			"\t\tct mark 0 ct mark set 0x80000000\n" +
			"\t\tfib daddr type local return\n" +
			"\t\tip dscp { 46 } counter meta mark set meta mark & 0xff00ffff | 0x00020000 ct mark set 0x000000c8 return comment \"a 1\"\n" +
			"\t\tip saddr { 192.0.2.0/24 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x00000064 return comment \"a 2\"\n" +
			"\t\tiifname { \"lan0\" } ip dscp { 10 } counter meta mark set meta mark & 0xff00ffff | 0x00020000 ct mark set 0x000000c8 return comment \"b 1\"\n\t}\n",
	} {
		if !strings.Contains(ruleset, want) {
			t.Errorf("the ruleset lacks %q:\n%s", want, ruleset)
		}
	}
	if strings.Contains(ruleset, "ip6 dscp") {
		t.Errorf("a NextHop of IPv4 marks IPv6:\n%s", ruleset)
	}
	delete(docs, "PolicyRoute")
	if ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile); strings.Contains(ruleset, "meta mark") || strings.Contains(ruleset, "policy-routing") {
		t.Errorf("a ruleset without PolicyRoute documents marks packets:\n%s", ruleset)
	}
}

// The units' renderer refuses a NextHop's link that no Network matches or whose Network also
// matches other links, whether or not a rule uses the NextHop. It refuses a Network that may match
// lo by other [Match] keys, if it sorts before the policy routing's unit or its Name= matches lo.
// It also refuses a Network with the name of the policy routing's unit.
func TestPolicyRouteUnitRefusals(t *testing.T) {
	networkd := []string{"router-networkd", networkFixture}
	dscp := `{"rules": [{"match": {"dscp": [46]}, "to": {"vrf": "transit"}}]}`
	// withoutHops returns docs without the NextHop documents.
	withoutHops := func(d map[string][]any) map[string][]any {
		delete(d, "NextHop")
		return d
	}
	for name, c := range map[string]struct {
		docs map[string][]any
		want string
	}{
		"a NextHop's link without a Network": {func() map[string][]any {
			d := policyDocs(t, "a", nextHopRoute("b4"))
			d["NextHop"] = []any{hopDoc(t, "b4", "198.51.100.130", "wanc0", 200)}
			return d
		}(), "NextHop/b4: spec.interface: NextHop b4 is on wanc0, which no Network document names"},
		"a link without a Network of a NextHop no rule names": {func() map[string][]any {
			d := policyDocs(t, "a", dscp)
			d["NextHop"] = []any{hopDoc(t, "b4", "198.51.100.130", "wanc0", 200)}
			return d
		}(), "NextHop/b4: spec.interface: NextHop b4 is on wanc0, which no Network document names"},
		"a Network of the NextHop's link and others": {func() map[string][]any {
			d := policyDocs(t, "a", nextHopRoute("b4"))
			d["Network"][1] = doc(t, "Network", "21-wanb", `{"match": {"name": "wan*"}}`)
			return d
		}(), "Network/21-wanb: spec.match.name: Network 21-wanb matches wanb0 and other links, which would take its policy routing too"},
		"a Network word of the NextHop's link and others": {func() map[string][]any {
			d := policyDocs(t, "a", nextHopRoute("b4"))
			d["Network"][1] = doc(t, "Network", "21-wanb", `{"match": [{"name": ["wanb0", "wan*"]}]}`)
			return d
		}(), "Network/21-wanb: spec.match[0].name[1]: Network 21-wanb matches wanb0 and other links, which would take its policy routing too"},
		"a Network of lo by other keys": {func() map[string][]any {
			d := withoutHops(policyDocs(t, "a", dscp))
			d["Network"] = append(d["Network"], doc(t, "Network", "05-loopback", `{"match": {"name": "lo", "type": "loopback"}}`))
			return d
		}(), "Network/05-loopback: spec.match: Network 05-loopback may match lo by other [Match] keys"},
		"a Network of lo by other keys, PolicyRoutes and a NextHop": {func() map[string][]any {
			d := policyDocs(t, "a", dscp, "b", `{"rules": []}`, "c", dscp)
			d["Network"] = append(d["Network"], doc(t, "Network", "05-loopback", `{"match": {"name": "lo", "type": "loopback"}}`))
			return d
		}(), "Network/05-loopback: spec.match: Network 05-loopback may match lo by other [Match] keys"},
		"a Network of lo by other keys and a NextHop alone": {func() map[string][]any {
			d := policyDocs(t)
			d["Network"] = append(d["Network"], doc(t, "Network", "05-loopback", `{"match": {"name": "lo", "type": "loopback"}}`))
			return d
		}(), "Network/05-loopback: spec.match: Network 05-loopback may match lo by other [Match] keys"},
		"a Network of other keys alone before the unit": {func() map[string][]any {
			d := withoutHops(policyDocs(t, "a", `{"rules": [{"match": {"dscp": [46]}, "to": {"table": 300}}]}`))
			delete(d, "VRF")
			d["Network"] = append(d["Network"], doc(t, "Network", "00-nic", `{"match": {"macAddress": "02:00:00:00:00:01"}}`))
			return d
		}(), "Network/00-nic: spec.match: Network 00-nic may match lo by other [Match] keys"},
		"a Network of the unit's name": {func() map[string][]any {
			d := policyDocs(t, "a", dscp)
			d["Network"] = append(d["Network"], doc(t, "Network", "00-policy-routing", `{"match": {"name": "dummy0"}}`))
			return d
		}(), "Network/00-policy-routing: metadata.name: Network 00-policy-routing takes the name of the policy routing's unit"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, networkd, c.docs, c.want) })
	}
}

// A Network of the config that only matches lo gets the kernel's rules and the NextHops'
// unreachable defaults after its own sections. A NextHop's route goes into the Network of its link.
// Two rules with the same NextHop render one rule, one table and one route.
//
// Without a Network for lo, 00-policy-routing has these sections, even if there is a Network that
// sorts after it and only matches by other [Match] keys. A NextHop without a rule keeps its table
// and route but has no kernel rule. Without PolicyRoute and NextHop documents, only the VRFs' units
// are added.
func TestPolicyRouteUnits(t *testing.T) {
	docs := policyDocs(t,
		"a", `{"rules": [{"match": {"dscp": [46]}, "to": {"nextHop": "b4"}}, {"match": {"source": {"cidrs": ["192.0.2.0/24"]}}, "to": {"vrf": "transit"}}]}`,
		"b", `{"rules": [{"match": {"dscp": [10]}, "to": {"nextHop": "b4"}}]}`)
	units := func() string {
		t.Helper()
		return renderedFiles(t, []string{"router-networkd", networkFixture}, inputOf(t, docs))
	}
	rules := "[RoutingPolicyRule]\nFamily=both\nFirewallMark=0x10000/0xff0000\nPriority=900\nTable=100\n\n" +
		"[RoutingPolicyRule]\nFamily=both\nFirewallMark=0x20000/0xff0000\nPriority=900\nTable=200\n\n"
	unreachable := "[Route]\nDestination=0.0.0.0/0\nMetric=4278198272\nTable=200\nType=unreachable\n\n" +
		"[Route]\nDestination=::/0\nMetric=4278198272\nTable=200\nType=unreachable\n\n"
	hop := "# 21-wanb.network\n[Match]\nName=wanb0\n\n[Route]\nGateway=198.51.100.130\nTable=200\n\n"
	got := units()
	if !strings.Contains(got, "# 00-policy-routing.network\n[Match]\nName=lo\n\n"+unreachable+rules+"#") || !strings.Contains(got, hop+"#") {
		t.Errorf("the units without a Network of lo:\n%s", got)
	}
	docs["Network"] = append(docs["Network"], doc(t, "Network", "50-nic", `{"match": {"macAddress": "02:00:00:00:00:01"}}`))
	if got := units(); !strings.Contains(got, "# 00-policy-routing.network\n[Match]\nName=lo\n\n"+unreachable+rules) {
		t.Errorf("the units with a Network of other keys alone after 00-policy-routing:\n%s", got)
	}
	docs["Network"] = append(docs["Network"], doc(t, "Network", "05-lo", `{"match": {"name": "lo"}, "address": {"address": "192.0.2.255/32"}}`))
	if got := units(); !strings.Contains(got, "# 05-lo.network\n[Match]\nName=lo\n\n[Address]\nAddress=192.0.2.255/32\n\n"+unreachable+rules) ||
		!strings.Contains(got, hop) || strings.Contains(got, "00-policy-routing") {
		t.Errorf("the units with a Network of lo:\n%s", got)
	}
	delete(docs, "PolicyRoute")
	if got := units(); !strings.Contains(got, "# 05-lo.network\n[Match]\nName=lo\n\n[Address]\nAddress=192.0.2.255/32\n\n"+unreachable+"#") ||
		!strings.Contains(got, hop) || strings.Contains(got, "RoutingPolicyRule") {
		t.Errorf("the units of a NextHop no rule names:\n%s", got)
	}
	delete(docs, "NextHop")
	if got := units(); strings.Contains(got, "RoutingPolicyRule") || strings.Contains(got, "Gateway=") || strings.Contains(got, "Table=200") {
		t.Errorf("the units without PolicyRoute and NextHop documents:\n%s", got)
	}
}

// A NextHop that routes replies has a mark even if no rule uses it. A new connection of its family
// that arrives on its link, or on the devices of virtual routers there, gets its table with
// connChose. This line comes before the one for the router's addresses, because the packets of a
// port forward are addressed to the router.
//
// Replies to such a connection get the NextHop's mark. The route chain output-routing does this for
// the router's own replies. No rule targets the table, so packets in the original direction get no
// mark.
func TestPolicyRouteReplies(t *testing.T) {
	docs := policyDocs0(t)
	docs["NextHop"] = []any{routerDoc(t, "NextHop", "b4", `{"address": "198.51.100.130", "interface": "wanb0", "table": 200, "routeReplies": true}`)}
	units, err := unitFiles(t, []string{"router-networkd", networkFixture}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if lo := units["00-policy-routing.network"]; !strings.Contains(lo, "FirewallMark=0x10000/0xff0000\n") || !strings.Contains(lo, "Table=200\n") {
		t.Errorf("the rule of the NextHop's mark:\n%s", lo)
	}
	docs["Network"][1] = doc(t, "Network", "21-wanb", `{"match": {"name": "wanb0"}, "network": {"address": ["198.51.100.2/24"]}}`)
	docs["VRRP"] = []any{routerDoc(t, "VRRP", "wanb", vrrpSpec("wanb0", 7, 100, true, `"198.51.100.1/24"`))}
	ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile)
	want := "\t\tmeta mark & 0x00ff0000 != 0 return\n" +
		"\t\tct direction reply meta mark set ct mark map { 0x800000c8 : 0x00010000 } return\n" +
		"\t\tct direction reply return\n" +
		"\t\tiifname != { \"transit\" } ct mark != 0 return\n" +
		"\t\tct status confirmed ct mark != 0 return\n" +
		"\t\tct mark 0 ct mark set 0x80000000\n" +
		"\t\tmeta nfproto ipv4 iifname { \"wanb0\", \"vrrp4-7\" } counter ct mark set 0x800000c8 comment \"b4 replies\"\n" +
		"\t\tfib daddr type local return\n\t}\n"
	if !strings.Contains(ruleset, "\tchain output-routing {\n\t\ttype route hook output priority mangle; policy accept;\n\t\tmeta mark & 0x00ff0000 != 0 return\n"+
		"\t\tct direction reply meta mark set ct mark map { 0x800000c8 : 0x00010000 } return\n\t}\n") {
		t.Errorf("the ruleset lacks the chain output-routing:\n%s", ruleset)
	}
	if !strings.Contains(ruleset, want) {
		t.Errorf("the ruleset lacks %q:\n%s", want, ruleset)
	}
}

// A PolicyRoute from local routes the router's own traffic in the route chain output-routing. This
// excludes the VRFs' devices and links, including those of their NAT64s. policy-routing has none of
// its rules, but still restores its tables for forwarded connections that a rule routed earlier.
func TestPolicyRouteLocal(t *testing.T) {
	docs := policyDocs0(t, "router", `{"in": {"zone": "local"}, "rules": [{"match": {"destination": {"cidrs": ["203.0.113.0/24"]}}, "to": {"table": 300}}]}`)
	docs["NAT64"] = []any{routerDoc(t, "NAT64", "t", `{"vrf": "transit", "prefix": "64:ff9b::/96", "pool4": []}`)}
	ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile)
	want := "\tchain output-routing {\n\t\ttype route hook output priority mangle; policy accept;\n" +
		"\t\tmeta mark & 0x00ff0000 != 0 return\n" +
		"\t\toifname { \"transit\", \"vt0\", \"n64-t\" } return\n" +
		"\t\tct direction original meta mark set ct mark map { 0x0000012c : 0x00010000 } return\n" +
		"\t\tct state != new return\n" +
		"\t\tct status confirmed return\n" +
		"\t\tfib daddr type local return\n" +
		"\t\tip daddr { 203.0.113.0/24 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x0000012c return comment \"router 1\"\n\t}\n"
	if !strings.Contains(ruleset, want) {
		t.Errorf("the ruleset lacks %q:\n%s", want, ruleset)
	}
	prerouting := ruleset[strings.Index(ruleset, "chain policy-routing"):strings.Index(ruleset, "chain output-routing")]
	if !strings.Contains(prerouting, "ct direction original meta mark set ct mark map { 0x0000012c : 0x00010000 } return\n") || strings.Contains(prerouting, "router 1") {
		t.Errorf("policy-routing restores no table or holds the rule from local:\n%s", prerouting)
	}
}

// Without a document from local, output-routing still sets the mark of later packets of the
// router's own connections while a rule targets the connection's table.
func TestPolicyRouteOutputRestore(t *testing.T) {
	docs := policyDocs0(t, "a", `{"rules": [{"match": {"dscp": [46]}, "to": {"table": 300}}]}`)
	ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile)
	want := "\tchain output-routing {\n\t\ttype route hook output priority mangle; policy accept;\n" +
		"\t\tmeta mark & 0x00ff0000 != 0 return\n" +
		"\t\tct direction original meta mark set ct mark map { 0x0000012c : 0x00010000 } return\n\t}\n"
	if !strings.Contains(ruleset, want) {
		t.Errorf("the ruleset lacks %q:\n%s", want, ruleset)
	}
}

// probedHop returns a NextHop document with a probe of the given addresses.
func probedHop(t *testing.T, name, address, link string, table int, probes ...string) any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"address": address, "interface": link, "table": table, "probe": map[string]any{"addresses": probes}})
	return routerDoc(t, "NextHop", name, string(b))
}

// A NextHop's probe addresses get routes through the next hop, in the main table and in the Network
// of its link, and an unreachable route in the Network of lo.
//
// The output router-probe lists the probed NextHops by table. It also has the nftables table whose
// chain removes the target of a first packet if its table is in the set down, and marks the packet
// as diverted. Without a probe there are no files. With a VRF, the chain policy-routing returns for
// a diverted packet, so the pass with the VRF's device does not apply the rules.
//
// A probe is refused if its table has the bit connChose. It is also refused on a link of a VRF,
// because its routes would go into the VRF's table.
func TestNextHopProbe(t *testing.T) {
	docs := policyDocs(t, "a", nextHopRoute("b4"))
	docs["NextHop"] = []any{
		probedHop(t, "b6", "2001:db8:b::2", "wanb0", 201, "2001:db8:ffff::53"),
		probedHop(t, "b4", "198.51.100.130", "wanb0", 200, "192.0.2.53", "192.0.2.54"),
		hopDoc(t, "spare", "198.51.100.131", "wanb0", 150),
	}
	units := renderedFiles(t, []string{"router-networkd", networkFixture}, inputOf(t, docs))
	routes := "[Route]\nDestination=192.0.2.53/32\nGateway=198.51.100.130\n\n[Route]\nDestination=192.0.2.54/32\nGateway=198.51.100.130\n\n"
	if !strings.Contains(units, "[Route]\nGateway=198.51.100.130\nTable=200\n\n"+routes) ||
		!strings.Contains(units, "[Route]\nDestination=2001:db8:ffff::53/128\nGateway=2001:db8:b::2\n") ||
		strings.Count(units, "Destination=192.0.2.53/32\nGateway") != 1 {
		t.Errorf("the units of probed NextHops:\n%s", units)
	}
	want := `[
  {
    "name": "b4",
    "table": 200,
    "addresses": [
      "192.0.2.53",
      "192.0.2.54"
    ]
  },
  {
    "name": "b6",
    "table": 201,
    "addresses": [
      "2001:db8:ffff::53"
    ]
  }
]
`
	chain := "\tchain prerouting {\n\t\ttype filter hook prerouting priority mangle + 21; policy accept;\n" +
		"\t\tct status ! confirmed ct mark @down counter meta mark set meta mark & 0xff00ffff | 0x01000000 ct mark set 0x80000000\n\t}\n"
	if got := renderedFiles(t, []string{"router-probe"}, inputOf(t, docs)); !strings.HasPrefix(got, "# probe.json\n"+want+"# probe.nft\n") || !strings.Contains(got, chain) {
		t.Errorf("router-probe:\n%s\nwant\n%s", got, want)
	}
	if got := renderedFiles(t, []string{"router-probe"}, inputOf(t, policyDocs(t))); got != "" {
		t.Errorf("router-probe without a probe:\n%s", got)
	}
	if !strings.Contains(units, "[Route]\nDestination=192.0.2.53/32\nMetric=4278198272\nType=unreachable\n") {
		t.Errorf("the units lack the unreachable route of a probe address:\n%s", units)
	}
	diverted := "\t\tmeta mark & 0x00ff0000 != 0 return\n\t\tiifname { \"transit\" } meta mark & 0x01000000 != 0 return\n"
	if ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile); !strings.Contains(ruleset, diverted) {
		t.Errorf("the chain policy-routing with a VRF lacks %q:\n%s", diverted, ruleset)
	}
	noVRF := maps.Clone(docs)
	delete(noVRF, "VRF")
	if ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, noVRF), RulesetFile); strings.Contains(ruleset, "0x01000000 != 0") {
		t.Errorf("the chain policy-routing without a VRF tests the diverted bit:\n%s", ruleset)
	}
	docs["NextHop"] = []any{probedHop(t, "b4", "198.51.100.130", "wanb0", 2147483848, "192.0.2.53")}
	refused(t, []string{"router-probe"}, docs, "NextHop/b4: spec.table: NextHop b4 probes with table 2147483848, whose highest bit the connections' marks keep for themselves; take a table below 2147483648")
	docs["NextHop"] = []any{probedHop(t, "b4", "203.0.113.2", "vt0", 200, "192.0.2.53")}
	refused(t, []string{"router-networkd", networkFixture}, docs, "NextHop/b4: spec.probe: NextHop b4 probes through vt0, which is in VRF transit, whose table the probes' routes would go into; probe next hops on links outside the VRFs")
}

// The router's own probes leave output-routing before the rules of the documents from local, for
// each family with probe addresses. A rule that matches a probe address therefore does not affect
// them, and they use the main table's route through their next hop.
func TestNextHopProbeOutput(t *testing.T) {
	docs := policyDocs0(t, "router", `{"in": {"zone": "local"}, "rules": [{"match": {"destination": {"cidrs": ["0.0.0.0/0"]}}, "to": {"table": 300}}]}`)
	docs["NextHop"] = []any{probedHop(t, "b4", "198.51.100.130", "wanb0", 200, "192.0.2.53", "192.0.2.54")}
	ruleset := renderedFile(t, []string{"router-nftables", "50000"}, inputOf(t, docs), RulesetFile)
	want := "\t\tfib daddr type local return\n" +
		"\t\tip daddr { 192.0.2.53, 192.0.2.54 } return\n" +
		"\t\tip daddr { 0.0.0.0/0 } counter"
	if !strings.Contains(ruleset, want) || strings.Contains(ruleset, "ip6 daddr { }") {
		t.Errorf("the ruleset lacks %q:\n%s", want, ruleset)
	}
}
