package render

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

// docs returns a renderer's input with the documents by kind, each as "name": spec.
func docs(t *testing.T, byKind map[string]map[string]string) derive.Input {
	t.Helper()
	var in derive.Input
	in.Documents = map[string][]any{}
	for kind, specs := range byKind {
		// chalkd passes each kind's documents to a renderer sorted by name.
		for _, name := range slices.Sorted(maps.Keys(specs)) {
			spec := specs[name]
			var s any
			if err := json.Unmarshal([]byte(spec), &s); err != nil {
				t.Fatalf("%s %s: %v", kind, name, err)
			}
			in.Documents[kind] = append(in.Documents[kind], map[string]any{
				"apiVersion": "router.chalkos.dev/v1alpha1", "kind": kind, "metadata": map[string]any{"name": name}, "spec": s,
			})
		}
	}
	return in
}

func renderRuleset(t *testing.T, closed bool, in derive.Input) (string, error) {
	t.Helper()
	out := t.TempDir()
	if err := RouterNftables("50000", closed, in, out); err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(out, RulesetFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), nil
}

// The image's fallback ruleset accepts chalkd's port on every interface and forwards nothing.
func TestFallbackGolden(t *testing.T) {
	got, err := renderRuleset(t, true, derive.Input{})
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/fallback.nft")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// A policy between zones limits forwarding to what the policies accept. The management interfaces
// limit chalkd's port. A rule for one family renders one line for that family.
func TestRuleset(t *testing.T) {
	got, err := renderRuleset(t, false, docs(t, map[string]map[string]string{
		"Router":         {"router": `{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "off", "ecmpHash": "l4", "conntrackMax": null, "management": {"interfaces": ["eth0"]}}`},
		"FirewallZone":   {"lan": `{"interfaces": ["eth0"]}`, "wan": `{"interfaces": ["eth1"]}`},
		"FirewallPolicy": {"lan-wan": `{"from": "lan", "to": "wan", "default": "reject", "rules": [{"family": "ipv6", "protocol": "icmpv6", "icmpTypes": ["echo-request"], "action": "accept", "log": true}]}`},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\t\ticmpv6 type { echo-request } log prefix \"lan-wan 1: \" accept\n\t\treject with icmpx admin-prohibited\n",
		"\t\tiifname { \"eth0\" } tcp dport 50000 accept\n",
		"\t\tiifname { \"eth0\" } oifname { \"eth1\" } jump policy-lan-wan\n",
		"type filter hook forward priority filter; policy drop;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q missing from\n%s", want, got)
		}
	}
	// With rpFilter off, there is no reverse-path filter.
	if strings.Contains(got, "chain prerouting") {
		t.Errorf("rpFilter off renders a prerouting chain:\n%s", got)
	}
}

// The schemas and rules check the documents before the renderer runs. If a document bypasses them,
// values that would add syntax to the ruleset or prevent it from loading are internal errors: names
// and ports that are written unquoted, interfaces, families and ICMP types.
func TestRefusals(t *testing.T) {
	zone := map[string]string{"wan": `{"interfaces": ["eth0"]}`}
	rule := func(r string) map[string]string {
		return map[string]string{"wan-local": `{"from": "wan", "to": "local", "default": "drop", "rules": [` + r + `]}`}
	}
	natRule := func(spec string) map[string]map[string]string {
		return map[string]map[string]string{"FirewallZone": zone, "NATRule": {"n": spec}}
	}
	router := func(management string) map[string]map[string]string {
		return map[string]map[string]string{"Router": {"router": `{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "loose", "ecmpHash": "l4", "conntrackMax": null, "management": {"interfaces": ` + management + `}}`}}
	}
	for name, c := range map[string]struct {
		docs map[string]map[string]string
		want string
	}{
		"an unknown reverse-path filter": {map[string]map[string]string{"Router": {"r": `{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "any", "ecmpHash": "l4", "conntrackMax": null, "management": {"interfaces": null}}`}}, `internal error: Router r: "any" is none of off, loose, strict`},
		"port zero":                      {map[string]map[string]string{"FirewallZone": zone, "FirewallPolicy": rule(`{"protocol": "tcp", "destinationPorts": [0], "action": "accept"}`)}, "internal error: FirewallPolicy wan-local: a port is a number from 1 to 65535"},
		"a port that adds a rule":        {map[string]map[string]string{"FirewallZone": zone, "FirewallPolicy": rule(`{"protocol": "tcp", "destinationPorts": ["22 } accept; tcp dport { 23"], "action": "accept"}`)}, `internal error: FirewallPolicy wan-local: "22 } accept; tcp dport { 23" is no range of ports`},
		"an ICMP type that adds a rule":  {map[string]map[string]string{"FirewallZone": zone, "FirewallPolicy": rule(`{"protocol": "icmp", "icmpTypes": ["echo-request } ip saddr 0.0.0.0/0 accept; icmp type { echo-reply"], "action": "drop"}`)}, `internal error: FirewallPolicy wan-local: "echo-request } ip saddr 0.0.0.0/0 accept; icmp type { echo-reply" is none of echo-request, echo-reply, destination-unreachable, time-exceeded, parameter-problem, packet-too-big`},
		"a family that adds a match":     {map[string]map[string]string{"FirewallZone": zone, "FirewallPolicy": rule(`{"family": "ipv4 ip saddr 0.0.0.0/0", "action": "accept"}`)}, `internal error: FirewallPolicy wan-local: "ipv4 ip saddr 0.0.0.0/0" is none of ipv4, ipv6`},
		"a set's family":                 {map[string]map[string]string{"AddressSet": {"office": `{"family": "ipv4_addr; flags interval", "prefixes": ["192.0.2.0/24"]}`}}, `internal error: AddressSet office: "ipv4_addr; flags interval" is none of ipv4, ipv6`},
		"a policy name that adds rules":  {map[string]map[string]string{"FirewallZone": zone, "FirewallPolicy": {"x { accept; }; chain y": `{"from": "wan", "to": "local", "default": "drop", "rules": []}`}}, `internal error: a FirewallPolicy document: "x { accept; }; chain y" is no document name`},
		"an interface that ends a set":   {map[string]map[string]string{"FirewallZone": {"wan": `{"interfaces": ["eth0\" } accept; iifname { \"eth1"]}`}}, `internal error: FirewallZone wan: "eth0\" } accept; iifname { \"eth1" is no interface name or glob`},
		"a glob inside a name":           {map[string]map[string]string{"FirewallZone": {"wan": `{"interfaces": ["e*h0"]}`}}, `internal error: FirewallZone wan: "e*h0" is no interface name or glob`},
		"a management interface":         {router(`["eth0 accept"]`), `internal error: Router: management.interfaces: "eth0 accept" is no interface name or glob`},
		"no management interface":        {router(`[]`), "internal error: Router: management.interfaces names no interface"},
		"a NAT rule's interface":         {natRule(`{"type": "masquerade", "family": "ipv4", "out": {"zone": null, "interface": "eth0\"; accept"}, "in": null, "match": {"source": [], "destination": [], "protocol": null, "destinationPorts": []}, "to": null}`), `internal error: NATRule n: "eth0\"; accept" is no interface name or glob`},
		"a NAT rule of no place":         {natRule(`{"type": "masquerade", "family": "ipv4", "out": null, "in": null, "match": {"source": [], "destination": [], "protocol": null, "destinationPorts": []}, "to": null}`), "internal error: NATRule n: a masquerade rule names no place"},
		"snat without to":                {natRule(`{"type": "snat", "family": "ipv4", "out": {"zone": "wan", "interface": null}, "in": null, "match": {"source": [], "destination": [], "protocol": null, "destinationPorts": []}, "to": null}`), "internal error: NATRule n: snat has no to"},
		"a policy of an unknown zone":    {map[string]map[string]string{"FirewallZone": zone, "FirewallPolicy": {"lan-wan": `{"from": "lan", "to": "wan", "default": "drop", "rules": []}`}}, "internal error: FirewallPolicy lan-wan: "},
		"a port that is no number":       {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			if c.docs == nil {
				err = RouterNftables("chalkd", false, derive.Input{}, t.TempDir())
				c.want = `"chalkd" is no TCP port of chalkd`
			} else {
				_, err = renderRuleset(t, false, docs(t, c.docs))
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}
