package render

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	frrrender "github.com/chalkos-dev/chalkos-router/pkg/frr/render"
)

// ospfSpec returns an OSPF document's spec with the router ID 192.0.2.1, the given families and
// interfaces and explicit defaults for the other fields.
func ospfSpec(vrf, families, interfaces string) string {
	return `{"vrf": "` + vrf + `", "routerID": "192.0.2.1", "families": {` + families + `}, "maximumPaths": 64,
		"bfd": {"receiveMs": 300, "transmitMs": 300, "multiplier": 3}, "interfaces": [` + interfaces + `]}`
}

// ospfInterface returns an interface's entry with the given fields and explicit defaults for the
// others.
func ospfInterface(fields string) string {
	return `{"area": "0.0.0.0", "cost": null, "passive": false, "pointToPoint": false, "bfd": false, "authentication": null, ` + fields + `}`
}

// renderInput renders frr.conf of the input.
func renderInput(t *testing.T, in derive.Input) (string, error) {
	t.Helper()
	out := t.TempDir()
	if err := FRR(in, out); err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(out, frrrender.File))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), nil
}

// Without BGP, frr.conf has the PrefixList and RoutingPolicy of a redistribution, the interfaces'
// settings for each family, each family's instance with its paths, redistribution and default
// route, and the BFD profile with its timers. A key is the placeholder of the Secret's credential.
func TestFRROSPF(t *testing.T) {
	core := ospfInterface(`"name": "eth1", "cost": 10, "pointToPoint": true, "bfd": true, "authentication": {"secretRef": {"name": "ospf", "key": "core"}}`)
	lan := ospfInterface(`"name": "lan0", "area": "0.0.0.1", "passive": true`)
	spec := strings.Replace(ospfSpec("default", `"ipv4": {"redistribute": [{"from": "kernel", "policy": "statics"}], "defaultOriginate": "always"},
		"ipv6": {"redistribute": [{"from": "connected", "policy": null}], "defaultOriginate": "present"}`, core+", "+lan), `"maximumPaths": 64`, `"maximumPaths": 8`, 1)
	got, err := renderFRR(t, map[string]map[string]string{
		"OSPF":          {"ospf": spec},
		"PrefixList":    {"statics": `{"family": "ipv4", "entries": [{"prefix": "198.51.100.0/24", "action": "permit"}]}`},
		"RoutingPolicy": {"statics": `{"terms": [{"match": {"prefixList": "statics"}, "then": {"action": "accept", "med": 20}}], "default": "reject"}`},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "service integrated-vtysh-config\n!\n" +
		"ip prefix-list pl-statics seq 5 permit 198.51.100.0/24\n!\n" +
		"route-map rp-statics permit 10\n match ip address prefix-list pl-statics\n set metric 20\nexit\nroute-map rp-statics deny 65535\nexit\n!\n" +
		"interface eth1\n ip ospf area 0.0.0.0\n ip ospf cost 10\n ip ospf network point-to-point\n ip ospf bfd\n ip ospf bfd profile ospf\n" +
		" ip ospf authentication message-digest\n ip ospf message-digest-key 1 md5 @secret_ospf.core@\n" +
		" ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 cost 10\n ipv6 ospf6 network point-to-point\n ipv6 ospf6 bfd\n ipv6 ospf6 bfd profile ospf\n" +
		" ipv6 ospf6 authentication key-id 1 hash-algo hmac-sha-256 key @secret_ospf.core@\nexit\n!\n" +
		"interface lan0\n ip ospf area 0.0.0.1\n ip ospf passive\n ipv6 ospf6 area 0.0.0.1\n ipv6 ospf6 passive\nexit\n!\n" +
		"router ospf\n ospf router-id 192.0.2.1\n maximum-paths 8\n redistribute kernel route-map rp-statics\n default-information originate always\nexit\n!\n" +
		"router ospf6\n ospf6 router-id 192.0.2.1\n maximum-paths 8\n redistribute connected\n default-information originate\nexit\n!\n" +
		"bfd\n profile ospf\n  receive-interval 300\n  transmit-interval 300\n  detect-multiplier 3\n exit\nexit\n!\nend\n"
	if !strings.HasSuffix(got, want) || strings.Contains(got, "router bgp") {
		t.Errorf("frr.conf =\n%s\nwant it to end in\n%s", got, want)
	}

	got, err = renderFRR(t, map[string]map[string]string{"OSPF": {"ospf": ospfSpec("default", `"ipv6": {"redistribute": []}`, lan)}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "ip ospf") || strings.Contains(got, "router ospf\n") || !strings.Contains(got, "router ospf6\n") || strings.Contains(got, "maximum-paths") {
		t.Errorf("frr.conf of OSPFv3 alone =\n%s", got)
	}
}

// vrfInput returns the input of a router with the given OSPF documents by name. Its VRF tenant has
// the links swp1 and swp2, and the default VRF has eth1. Each has a Network document.
func vrfInput(t *testing.T, ospf map[string]string) derive.Input {
	docs := map[string][]any{
		"VRF": {routerDoc(t, "VRF", "tenant", `{"table": 100, "interfaces": ["swp1", "swp2"]}`)},
		"Network": {
			doc(t, "Network", "10-eth1", `{"match": {"name": "eth1"}}`),
			doc(t, "Network", "20-swp1", `{"match": {"name": "swp1"}}`),
			doc(t, "Network", "20-swp2", `{"match": {"name": "swp2"}}`),
		},
	}
	for _, name := range []string{"default", "tenant"} {
		if spec, ok := ospf[name]; ok {
			docs["OSPF"] = append(docs["OSPF"], routerDoc(t, "OSPF", name, spec))
		}
	}
	return inputOf(t, docs)
}

// Each VRF's instance runs on its own links. A glob covers the links of its VRF that have a Network
// document. The default VRF's instance comes first.
func TestFRROSPFVRF(t *testing.T) {
	got, err := renderInput(t, vrfInput(t, map[string]string{
		"default": ospfSpec("default", `"ipv4": {"redistribute": []}`, ospfInterface(`"name": "eth*"`)),
		"tenant":  ospfSpec("tenant", `"ipv4": {"redistribute": []}`, ospfInterface(`"name": "swp*", "bfd": true`)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := "interface eth1\n ip ospf area 0.0.0.0\nexit\n!\nrouter ospf\n ospf router-id 192.0.2.1\nexit\n!\n" +
		"interface swp1\n ip ospf area 0.0.0.0\n ip ospf bfd\n ip ospf bfd profile ospf-tenant\nexit\n!\n" +
		"interface swp2\n ip ospf area 0.0.0.0\n ip ospf bfd\n ip ospf bfd profile ospf-tenant\nexit\n!\n" +
		"router ospf vrf tenant\n ospf router-id 192.0.2.1\nexit\n!\nbfd\n profile ospf-tenant\n"
	if !strings.Contains(got, want) {
		t.Errorf("frr.conf =\n%s\nwant it to hold\n%s", got, want)
	}
}

// The renderer refuses an interface that is not a link of the instance's VRF and a link that two
// entries match. Invalid values that frr.conf would contain unquoted are internal errors.
func TestFRROSPFRefusals(t *testing.T) {
	v4 := `"ipv4": {"redistribute": []}`
	inVRF := func(name, iface string) derive.Input {
		return vrfInput(t, map[string]string{name: ospfSpec(name, v4, ospfInterface(iface))})
	}
	only := func(families, iface string) derive.Input {
		return docs(t, map[string]map[string]string{"OSPF": {"ospf": ospfSpec("default", families, ospfInterface(iface))}})
	}
	for name, c := range map[string]struct {
		in   derive.Input
		want string
	}{
		"a link of another VRF": {inVRF("default", `"name": "swp1"`),
			"OSPF/default: spec.interfaces[0].name: interface swp1 is in the VRF tenant, not in the instance's VRF default"},
		"a VRF's device": {inVRF("default", `"name": "tenant"`),
			"OSPF/default: spec.interfaces[0].name: tenant matches tenant, the device of VRF tenant"},
		"a glob of other VRFs' links": {inVRF("tenant", `"name": "eth*"`),
			"OSPF/tenant: spec.interfaces[0].name: eth* matches no link of VRF tenant, only links of other VRFs"},
		"a link of two entries": {vrfInput(t, map[string]string{"tenant": ospfSpec("tenant", v4, ospfInterface(`"name": "swp*"`)+", "+ospfInterface(`"name": "swp2", "passive": true`))}),
			"OSPF/tenant: spec.interfaces[1].name: swp2 matches swp2, which spec.interfaces[0] names already; give each link one entry"},
		"an IPv6 router ID": {docs(t, map[string]map[string]string{"OSPF": {"ospf": strings.Replace(ospfSpec("default", v4, ospfInterface(`"name": "eth1"`)), "192.0.2.1", "2001:db8::1", 1)}}),
			"internal error: OSPF ospf: routerID 2001:db8::1 is no IPv4 address"},
		"an interface that adds a command": {only(v4, `"name": "eth1\n ip ospf area 0.0.0.9"`),
			`internal error: OSPF ospf: interfaces: "eth1\n ip ospf area 0.0.0.9" is no interface name or glob`},
		"a key's Secret that adds a command": {only(v4, `"name": "eth1", "authentication": {"secretRef": {"name": "ospf@\n ip ospf area 0.0.0.9\n", "key": "k"}}`),
			"internal error: OSPF ospf: interface eth1: the password's Secret"},
		"a source that adds a command": {only(`"ipv4": {"redistribute": [{"from": "kernel route-map x"}]}`, `"name": "eth1"`),
			`internal error: OSPF ospf: families.ipv4: redistribute from "kernel route-map x", which is none of connected, kernel, bgp`},
		"a policy that adds a command": {only(`"ipv4": {"redistribute": [{"from": "bgp", "policy": "p\n default-information originate"}]}`, `"name": "eth1"`),
			`internal error: OSPF ospf: families.ipv4: redistribute from bgp: the input holds no RoutingPolicy`},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := renderInput(t, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q; frr.conf:\n%s", err, c.want, got)
			}
		})
	}
}

// OSPF's packets are accepted on the interfaces that are not passive, and BFD's on those with bfd,
// in the instance's VRF and for its families.
func TestOSPFOpenings(t *testing.T) {
	tenant := "tenant"
	v6 := derive.OSPFSpec{VRF: &tenant, Interfaces: []derive.OSPFInterface{{Name: "swp*", BFD: true}, {Name: "lan0", Passive: true, BFD: true}}}
	v6.Families.IPv6 = &derive.OSPFFamily{}
	both := derive.OSPFSpec{Interfaces: []derive.OSPFInterface{{Name: "eth1"}, {Name: "lan0", Passive: true}, {Name: "eth2"}}}
	both.Families.IPv4, both.Families.IPv6 = &derive.OSPFFamily{}, &derive.OSPFFamily{}
	got, err := ospfOpenings([]derive.Named[derive.OSPFSpec]{{Name: "core", Spec: both}, {Name: "tenant", Spec: v6}})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, o := range got {
		lines = append(lines, o.lines()...)
	}
	want := []string{
		`iifname { "eth1", "eth2" } meta l4proto 89 accept comment "OSPF core"`,
		`iifname "tenant" meta sdifname { "swp*" } meta nfproto ipv6 meta l4proto 89 accept comment "OSPF tenant"`,
		`iifname "tenant" meta sdifname { "swp*" } meta nfproto ipv6 udp dport { 3784, 3785 } accept comment "OSPF tenant"`,
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("lines =\n%q\nwant\n%q", lines, want)
	}
	passive := derive.OSPFSpec{Interfaces: []derive.OSPFInterface{{Name: "lan0", Passive: true}}}
	passive.Families.IPv4 = &derive.OSPFFamily{}
	if got, _ := ospfOpenings([]derive.Named[derive.OSPFSpec]{{Name: "ospf", Spec: passive}}); len(got) != 0 {
		t.Errorf("ospfOpenings of passive interfaces = %+v, want none", got)
	}
}
