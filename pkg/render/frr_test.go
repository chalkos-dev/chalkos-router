package render

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	frrrender "github.com/chalkos-dev/chalkos-router/pkg/frr/render"
)

// bgpSpec returns the spec of a BGP document with AS 64512, the kind's defaults and the given
// networks.
func bgpSpec(networks string) string {
	return `{"asn": 64512, "routerID": "192.0.2.1", "multipath": {"ebgp": 1, "ibgp": 1, "asPathRelax": false},
		"bfd": {"receiveMs": 300, "transmitMs": 300, "multiplier": 3}, "gracefulRestart": false, "networks": [` + networks + `]}`
}

// renderFRR renders frr.conf of the documents.
func renderFRR(t *testing.T, byKind map[string]map[string]string) (string, error) {
	t.Helper()
	out := t.TempDir()
	if err := FRR(docs(t, byKind), out); err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(out, frrrender.File))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), nil
}

// Without a BGP document the node does not run BGP, and frr.conf only has the header.
func TestFRRWithoutBGP(t *testing.T) {
	got, err := renderFRR(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "service integrated-vtysh-config\n!\nend\n") || strings.Contains(got, "router bgp") {
		t.Errorf("frr.conf without BGP:\n%s", got)
	}
}

// A default route in networks is announced like any other network.
func TestFRRDefaultRouteNetwork(t *testing.T) {
	got, err := renderFRR(t, map[string]map[string]string{"BGP": {"bgp": bgpSpec(`{"prefix": "0.0.0.0/0"}, {"prefix": "::/0"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  network 0.0.0.0/0\n", "  network ::/0\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("frr.conf lacks %q:\n%s", want, got)
		}
	}
}

// defaultOriginateWhen of a peer's family sends the default route through the route-map do-<list>,
// one per list. The instance redistributes the kernel's routes and the links' prefixes of the
// family that match its peers' lists, through track-default-<family>. Blackhole routes are left
// out, and the others get no-advertise and the tracked large community. A family that tracks
// nothing is rendered as without defaultOriginateWhen.
func TestFRRDefaultOriginateWhen(t *testing.T) {
	list := func(prefix string) string {
		return `{"family": "ipv6", "entries": [{"prefix": "` + prefix + `", "action": "permit"}]}`
	}
	peer := func(address, when string) string {
		return `{"address": "` + address + `", "remoteAS": "external", "families": {"ipv4": {"defaultOriginate": true}, "ipv6": {"defaultOriginate": true` + when + `}}}`
	}
	byKind := map[string]map[string]string{
		"BGP":        {"bgp": bgpSpec("")},
		"PrefixList": {"uplink": list("::/0"), "wan": list("2001:db8:fff0::/48")},
		"BGPPeer": {
			"spine":  peer("2001:db8::9", `, "defaultOriginateWhen": "wan"`),
			"spine2": peer("2001:db8::10", `, "defaultOriginateWhen": "uplink"`),
		},
	}
	got, err := renderFRR(t, byKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"route-map accept-all permit 10\nexit\n" +
			"route-map do-uplink permit 10\n match ipv6 address prefix-list pl-uplink\nexit\n" +
			"route-map do-wan permit 10\n match ipv6 address prefix-list pl-wan\nexit\n" +
			"route-map track-default-ipv6 deny 5\n match ipv6 next-hop type blackhole\nexit\n" +
			"route-map track-default-ipv6 permit 10\n match ipv6 address prefix-list pl-uplink\n set community no-advertise additive\n set distance 255\n set large-community 4200000000:0:1 additive\n set weight 0\nexit\n" +
			"route-map track-default-ipv6 permit 20\n match ipv6 address prefix-list pl-wan\n set community no-advertise additive\n set distance 255\n set large-community 4200000000:0:1 additive\n set weight 0\nexit\n!\n",
		// IPv4 tracks nothing, so its default is still sent unconditionally.
		" address-family ipv4 unicast\n  maximum-paths 1\n  maximum-paths ibgp 1\n  neighbor peer-spine activate\n  neighbor peer-spine default-originate\n",
		" address-family ipv6 unicast\n  redistribute kernel route-map track-default-ipv6\n  redistribute connected route-map track-default-ipv6\n  maximum-paths 1\n",
		"  neighbor peer-spine default-originate route-map do-wan\n",
		"  neighbor peer-spine2 default-originate route-map do-uplink\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("frr.conf lacks %q:\n%s", want, got)
		}
	}
	byKind["BGPPeer"] = map[string]string{"spine": peer("2001:db8::9", "")}
	plain, err := renderFRR(t, byKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"route-map do-", "track-", "redistribute", "default-originate route-map"} {
		if strings.Contains(plain, gone) {
			t.Errorf("frr.conf without defaultOriginateWhen holds %q:\n%s", gone, plain)
		}
	}
}

// conditional of a peer's family sends the routes in its list through each session's advertise-map
// am-<peer>-<family>, which calls the export policy. The condition cm-<peer>-<family> is used with
// exist-map for when and non-exist-map for unless. It denies the paths that a default of the family
// tracks. The conditional itself tracks nothing.
func TestFRRConditional(t *testing.T) {
	list := func(prefix string) string {
		return `{"family": "ipv4", "entries": [{"prefix": "` + prefix + `", "action": "permit"}]}`
	}
	peer := func(address, family string) string {
		return `{"address": "` + address + `", "remoteAS": "external", "families": {"ipv4": ` + family + `}}`
	}
	byKind := map[string]map[string]string{
		"BGP":           {"bgp": bgpSpec("")},
		"PrefixList":    {"backup": list("203.0.113.0/24"), "primary": list("198.51.100.0/24")},
		"RoutingPolicy": {"out": `{"terms": [{"then": {"action": "accept"}}], "default": "reject"}`},
		"BGPPeer": {
			"a": peer("192.0.2.9", `{"export": "out", "conditional": {"routes": "backup", "when": "primary"}}`),
			"b": peer("192.0.2.10", `{"conditional": {"routes": "backup", "unless": "primary"}}`),
		},
	}
	got, err := renderFRR(t, byKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"route-map am-a-ipv4 permit 10\n match ip address prefix-list pl-backup\n call rp-out\nexit\n" +
			"route-map cm-a-ipv4 permit 10\n match ip address prefix-list pl-primary\nexit\n" +
			"route-map am-b-ipv4 permit 10\n match ip address prefix-list pl-backup\nexit\n" +
			"route-map cm-b-ipv4 permit 10\n match ip address prefix-list pl-primary\nexit\n",
		"  neighbor 192.0.2.9 advertise-map am-a-ipv4 exist-map cm-a-ipv4\n",
		"  neighbor 192.0.2.10 advertise-map am-b-ipv4 non-exist-map cm-b-ipv4\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("frr.conf lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"track-", "redistribute", "router-tracked"} {
		if strings.Contains(got, gone) {
			t.Errorf("frr.conf holds %q:\n%s", gone, got)
		}
	}
	byKind["BGPPeer"]["b"] = peer("192.0.2.10", `{"defaultOriginate": true, "defaultOriginateWhen": "primary", "conditional": {"routes": "backup", "unless": "primary"}}`)
	tracked, err := renderFRR(t, byKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"bgp large-community-list standard router-tracked seq 5 permit 4200000000:0:1\n",
		"route-map cm-b-ipv4 deny 5\n match large-community router-tracked\nexit\nroute-map cm-b-ipv4 permit 10\n",
	} {
		if !strings.Contains(tracked, want) {
			t.Errorf("frr.conf with a tracked default lacks %q:\n%s", want, tracked)
		}
	}
}

// routeSource sets the source address of the routes that BGP installs, through the route-map
// src-<vrf>-<family>. zebra applies it to BGP's routes of the family: at the top level for the
// default VRF and under vrf <name> for others. A family without an address has no route-map.
func TestFRRRouteSource(t *testing.T) {
	got, err := renderFRR(t, map[string]map[string]string{
		"BGP": {
			"bgp":    `{"asn": 64512, "routerID": "192.0.2.1", "routeSource": {"ipv4": "192.0.2.10", "ipv6": "2001:db8::10"}}`,
			"tenant": `{"vrf": "tenant", "asn": 64512, "routerID": "192.0.2.1", "routeSource": {"ipv4": "198.51.100.10"}}`,
		},
		"VRF": {"tenant": `{"table": 100, "interfaces": ["src1"]}`},
		"Network": {
			"10-src0": `{"match": {"name": "src0"}, "network": {"address": ["192.0.2.10/32", "2001:db8::10/128"]}}`,
			"20-src1": `{"match": {"name": "src1"}, "network": {"address": ["198.51.100.10/32"]}}`,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n" +
		"route-map src-default-ipv6 permit 10\n set src 2001:db8::10\nexit\n" +
		"ip protocol bgp route-map src-default-ipv4\nipv6 protocol bgp route-map src-default-ipv6\n!\n" +
		"route-map src-tenant-ipv4 permit 10\n set src 198.51.100.10\nexit\n" +
		"vrf tenant\n ip protocol bgp route-map src-tenant-ipv4\nexit-vrf\n!\n"
	if !strings.Contains(got, want) {
		t.Errorf("frr.conf lacks %q:\n%s", want, got)
	}
	if strings.Contains(got, "src-tenant-ipv6") {
		t.Errorf("frr.conf sets an IPv6 source in VRF tenant:\n%s", got)
	}
}

// A prepend repeats the instance's AS number as often as its count says.
func TestFRRPrepend(t *testing.T) {
	got, err := renderFRR(t, map[string]map[string]string{
		"BGP":           {"bgp": bgpSpec("")},
		"RoutingPolicy": {"p": `{"terms": [{"then": {"action": "accept", "prepend": 3}}], "default": "reject"}`},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "route-map rp-p permit 10\n set as-path prepend 64512 64512 64512\nexit\nroute-map rp-p deny 65535\nexit\n") {
		t.Errorf("frr.conf:\n%s", got)
	}
}

// With localAS, the neighbour sees another AS than the instance's. The prepend of an export policy
// repeats that AS to the neighbour, while that of an import policy repeats the instance's.
func TestFRRLocalAS(t *testing.T) {
	policy := `{"terms": [{"then": {"action": "accept", "prepend": 2}}], "default": "reject"}`
	byKind := map[string]map[string]string{
		"BGP": {"bgp": bgpSpec("")},
		"BGPPeer": {
			"transit": `{"address": "198.51.100.1", "remoteAS": 64496, "localAS": 64511, "families": {"ipv4": {"import": "in", "export": "out"}}}`,
			"fabric":  `{"interface": "eth1", "remoteAS": "external", "families": {"ipv6": {"export": "fabric"}}}`,
		},
		"RoutingPolicy": {"in": policy, "out": policy, "fabric": policy},
	}
	got, err := renderFRR(t, byKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		" neighbor peer-transit peer-group\n neighbor peer-transit remote-as 64496\n neighbor peer-transit local-as 64511 no-prepend replace-as\n",
		"route-map rp-out permit 10\n set as-path prepend 64511 64511\n",
		"route-map rp-in permit 10\n set as-path prepend 64512 64512\n",
		"route-map rp-fabric permit 10\n set as-path prepend 64512 64512\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("frr.conf lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "peer-fabric local-as") {
		t.Errorf("frr.conf gives the peer without localAS a local-as:\n%s", got)
	}
	byKind["BGPPeer"]["fabric"] = `{"interface": "eth1", "remoteAS": "external", "families": {"ipv6": {"export": "out"}}}`
	const want = "RoutingPolicy/out: spec.terms[0].then.prepend: RoutingPolicy out prepends the router's AS number, which is 64511 for some of its uses and 64512 for others; give each AS a policy of its own"
	if _, err := renderFRR(t, byKind); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// The renderer refuses what only FRR's config can show to be wrong. Values that FRR would read as
// further commands or arguments are internal errors.
func TestFRRRefusals(t *testing.T) {
	bgp := map[string]string{"bgp": bgpSpec("")}
	peerOf := func(spec string) map[string]map[string]string {
		return map[string]map[string]string{"BGP": bgp, "BGPPeer": {"a": spec}}
	}
	policy := func(terms string) map[string]map[string]string {
		return map[string]map[string]string{"BGP": bgp, "RoutingPolicy": {"p": `{"terms": [` + terms + `], "default": "reject"}`}}
	}
	description := func(d string) map[string]map[string]string {
		return peerOf(`{"interface": "eth1", "remoteAS": "external", "description": ` + strconv.Quote(d) + `, "families": {"ipv6": {}}}`)
	}
	const notDescription = "internal error: BGPPeer a: the description is printable ASCII characters but @, with single spaces between words"
	for name, c := range map[string]struct {
		docs map[string]map[string]string
		want string
	}{
		"an interface of a peer group's name": {map[string]map[string]string{"BGP": bgp, "BGPPeer": {
			"fabric": `{"interface": "eth1", "remoteAS": "external", "families": {"ipv6": {}}}`,
			"x":      `{"interface": "peer-fabric", "remoteAS": "external", "families": {"ipv6": {}}}`}}, "BGPPeer/fabric: metadata.name: BGPPeer x names peer-fabric, the peer group of BGPPeer fabric"},
		// AS paths that bgpd's regcomp refuses. The term would then match no route.
		"an AS path that does not compile": {policy(`{"match": {"asPath": "(1"}, "then": {"action": "accept"}}`), `RoutingPolicy/p: spec.terms[0].match.asPath: asPath "(1" is no regular expression bgpd compiles`},
		"a peer without a BGP document": {map[string]map[string]string{"BGPPeer": {"a": `{"interface": "eth1", "remoteAS": "external", "families": {"ipv6": {}}}`}},
			"internal error: the config holds BGPPeer documents but no BGP document"},
		"a BGP of a VRF without a document": {map[string]map[string]string{"BGP": {"a": `{"asn": 64512, "routerID": "192.0.2.1", "vrf": "tenant"}`}}, `internal error: BGP a: the input holds no VRF "tenant"`},
		// Values that FRR would read as further commands or arguments of the config.
		"an IPv6 router ID": {map[string]map[string]string{"BGP": {"bgp": `{"asn": 64512, "routerID": "2001:db8::1"}`}}, `internal error: BGP bgp: routerID 2001:db8::1 is no IPv4 address`},
		"a router ID that adds a command": {map[string]map[string]string{"BGP": {"bgp": `{"asn": 64512, "routerID": "192.0.2.1\n neighbor 192.0.2.9 remote-as 64999"}`}},
			`internal error: BGP bgp: ParseAddr("192.0.2.1\n neighbor 192.0.2.9 remote-as 64999")`},
		"a remote AS that adds a neighbour": {peerOf(`{"interface": "eth1", "remoteAS": "external\n neighbor 192.0.2.9 remote-as 64999", "families": {"ipv6": {}}}`),
			"internal error: BGPPeer a: remoteAS is external, internal or an AS number"},
		"an AS path that adds a command": {policy(`{"match": {"asPath": "^1$\n neighbor x shutdown"}, "then": {"action": "accept"}}`),
			`internal error: RoutingPolicy p: term 1: asPath "^1$\n neighbor x shutdown" holds more than digits, single spaces and _^$.*+?()|{},-`},
		"a description that adds a neighbour": {description("x\n neighbor 192.0.2.9 remote-as 64999"), notDescription},
		// The fill replaces a placeholder in a password line, and vtysh shows a description to
		// every reader.
		"a description that holds a placeholder": {description("x password @secret_bgp.fabric@"), notDescription},
		"a password's key with a space": {peerOf(`{"interface": "eth1", "remoteAS": "external", "password": {"secretRef": {"name": "bgp", "key": "fab ric"}}, "families": {"ipv6": {}}}`),
			`internal error: BGPPeer a: the password's Secret "bgp" and key "fab ric" are letters, digits, '.', '_' and '-' alone`},
		"a password that adds a command": {peerOf(`{"interface": "eth1", "remoteAS": "external", "password": {"secretRef": {"name": "bgp@\n neighbor 192.0.2.9 remote-as 64999\n", "key": "k"}}, "families": {"ipv6": {}}}`),
			"internal error: BGPPeer a: the password's Secret"},
		"a network that adds an argument": {map[string]map[string]string{"BGP": {"bgp": bgpSpec(`{"prefix": "192.0.2.0/24 route-map x"}`)}},
			`internal error: BGP bgp: netip.ParsePrefix("192.0.2.0/24 route-map x")`},
		"a prefix that adds an argument": {map[string]map[string]string{"BGP": bgp, "PrefixList": {"l": `{"family": "ipv4", "entries": [{"prefix": "192.0.2.0/24 le 32", "action": "permit"}]}`}},
			`internal error: PrefixList l: netip.ParsePrefix("192.0.2.0/24 le 32")`},
		"a list a term names that adds a command": {policy(`{"match": {"prefixList": "v4\n set metric 1"}, "then": {"action": "accept"}}`),
			`internal error: RoutingPolicy p: term 1: the input holds no PrefixList "v4\n set metric 1"`},
		"a policy a family names that adds a command": {peerOf(`{"interface": "eth1", "remoteAS": "external", "families": {"ipv6": {"import": "p in\n neighbor 192.0.2.9 remote-as 64999"}}}`),
			`internal error: BGPPeer a: families.ipv6: the input holds no RoutingPolicy "p in\n neighbor 192.0.2.9 remote-as 64999"`},
		"a network's policy that adds a command": {map[string]map[string]string{"BGP": {"bgp": bgpSpec(`{"prefix": "192.0.2.0/24", "policy": "p\n neighbor 192.0.2.9 remote-as 64999"}`)}},
			`internal error: BGP bgp: network 192.0.2.0/24: the input holds no RoutingPolicy`},
		"a tracked list that adds a command": {peerOf(`{"interface": "eth1", "remoteAS": "external", "families": {"ipv6": {"defaultOriginate": true, "defaultOriginateWhen": "v6\n neighbor 192.0.2.9 remote-as 64999"}}}`),
			"internal error: BGPPeer a: families.ipv6: defaultOriginateWhen: the input holds no PrefixList"},
		// The kernel does not install a route whose source address is missing in the route's VRF.
		"a route source no Network gives": {map[string]map[string]string{"BGP": {"bgp": `{"asn": 64512, "routerID": "192.0.2.1", "routeSource": {"ipv6": "2001:db8::10"}}`}},
			"BGP/bgp: spec.routeSource.ipv6: no Network document gives the address 2001:db8::10 to a link of VRF default"},
		"a route source of another VRF's Network": {map[string]map[string]string{
			"BGP":     {"bgp": `{"asn": 64512, "routerID": "192.0.2.1", "routeSource": {"ipv4": "198.51.100.10"}}`},
			"VRF":     {"tenant": `{"table": 100, "interfaces": ["src1"]}`},
			"Network": {"20-src1": `{"match": {"name": "src1"}, "network": {"address": ["198.51.100.10/32"]}}`},
		}, "BGP/bgp: spec.routeSource.ipv4: no Network document gives the address 198.51.100.10 to a link of VRF default"},
		"an IPv6 route source of the ipv4 field": {map[string]map[string]string{"BGP": {"bgp": `{"asn": 64512, "routerID": "192.0.2.1", "routeSource": {"ipv4": "2001:db8::10"}}`}},
			"internal error: BGP bgp: routeSource.ipv4 2001:db8::10 is no IPv4 address"},
		// A prepend's count is the length of a list. A negative one would panic, and a very large
		// one would use up the memory.
		"a prepend of 11":     {policy(`{"then": {"action": "accept", "prepend": 11}}`), "internal error: RoutingPolicy p: term 1: prepend 11 lies outside 1 to 10"},
		"a prepend below one": {policy(`{"then": {"action": "accept", "prepend": -1}}`), "internal error: RoutingPolicy p: term 1: prepend -1 lies outside 1 to 10"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := renderFRR(t, c.docs); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// Each BGPPeer opens TCP 179 on its interfaces, or from its address or listen range. With bfd, it
// also opens BFD's ports, including the multi-hop port for an address or a listen range.
func TestBGPOpenings(t *testing.T) {
	addr, link := netip.MustParseAddr("192.0.2.9"), "eth1"
	got, err := bgpOpenings([]derive.Named[derive.PeerSpec]{
		{Name: "far", Spec: derive.PeerSpec{Address: &addr, BFD: true}},
		{Name: "near", Spec: derive.PeerSpec{Interface: &link, BFD: true}},
		{Name: "plain", Spec: derive.PeerSpec{Interfaces: []string{"swp*"}}},
		{Name: "hosts", Spec: derive.PeerSpec{Listen: &derive.PeerListen{Range: netip.MustParsePrefix("2001:db8:1::/64")}, BFD: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	one := func(s string) []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix(s)} }
	want := []opening{
		{comment: "BGPPeer far", protocol: "tcp", ports: []derive.PortRange{"179"}, sources: one("192.0.2.9/32")},
		{comment: "BGPPeer far", protocol: "udp", ports: []derive.PortRange{"3784", "3785", "4784"}, sources: one("192.0.2.9/32")},
		{comment: "BGPPeer near", protocol: "tcp", ports: []derive.PortRange{"179"}, interfaces: []string{"eth1"}},
		{comment: "BGPPeer near", protocol: "udp", ports: []derive.PortRange{"3784", "3785"}, interfaces: []string{"eth1"}},
		{comment: "BGPPeer plain", protocol: "tcp", ports: []derive.PortRange{"179"}, interfaces: []string{"swp*"}},
		{comment: "BGPPeer hosts", protocol: "tcp", ports: []derive.PortRange{"179"}, sources: one("2001:db8:1::/64")},
		{comment: "BGPPeer hosts", protocol: "udp", ports: []derive.PortRange{"3784", "3785", "4784"}, sources: one("2001:db8:1::/64")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bgpOpenings =\n%+v\nwant\n%+v", got, want)
	}
	lines := append(want[0].lines(), want[3].lines()...)
	wantLines := []string{
		`ip saddr { 192.0.2.9/32 } tcp dport { 179 } accept comment "BGPPeer far"`,
		`iifname { "eth1" } udp dport { 3784, 3785 } accept comment "BGPPeer near"`,
	}
	if !reflect.DeepEqual(lines, wantLines) {
		t.Errorf("lines =\n%q\nwant\n%q", lines, wantLines)
	}
}
