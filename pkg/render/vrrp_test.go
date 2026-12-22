package render

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/vrrp/track"
)

// vrrpSpec returns a VRRP document's spec for the given link and VRID, with the given addresses and
// explicit defaults for the other fields.
func vrrpSpec(link string, vrid, priority int, preempt bool, addresses string) string {
	p := "false"
	if preempt {
		p = "true"
	}
	return `{"interface": "` + link + `", "vrid": ` + strconv.Itoa(vrid) + `, "priority": ` + strconv.Itoa(priority) + `, "preempt": ` + p +
		`, "advertisementIntervalMs": 1000, "addresses": [` + addresses + `]}`
}

// lanNetworks are the Networks of lan0, in the default VRF, and of tenant0, in the VRF tenant.
var lanNetworks = map[string]string{
	"30-lan0":    `{"match": {"name": "lan0"}, "network": {"address": ["192.0.2.2/24", "2001:db8:1::2/64"]}}`,
	"40-tenant0": `{"match": {"name": "tenant0"}, "network": {"address": ["198.51.100.2/24"]}}`,
}

// vrrpInput returns the input of a router with lanNetworks, the VRF tenant and the VRRP documents.
func vrrpInput(t *testing.T, vrrp map[string]string) derive.Input {
	t.Helper()
	return docs(t, map[string]map[string]string{
		"Network": lanNetworks,
		"VRF":     {"tenant": `{"table": 100, "interfaces": ["tenant0"], "conntrackZone": 100}`},
		"VRRP":    vrrp,
	})
}

// frr.conf has each virtual router on its link: its version, its addresses of each family, its
// priority and interval if they differ from vrrpd's defaults, and a no preempt line if it does not
// preempt.
func TestFRRVRRP(t *testing.T) {
	got, err := renderInput(t, vrrpInput(t, map[string]string{
		"lan":    vrrpSpec("lan0", 1, 200, true, `"192.0.2.1/24", "2001:db8:1::1/64"`),
		"tenant": strings.Replace(vrrpSpec("tenant0", 2, 100, false, `"198.51.100.1/24"`), `"advertisementIntervalMs": 1000`, `"advertisementIntervalMs": 500`, 1),
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := "interface lan0\n vrrp 1 version 3\n vrrp 1 priority 200\n vrrp 1 ip 192.0.2.1\n vrrp 1 ipv6 2001:db8:1::1\nexit\n!\n" +
		"interface tenant0\n vrrp 2 version 3\n vrrp 2 advertisement-interval 500\n vrrp 2 ip 198.51.100.1\n no vrrp 2 preempt\nexit\n!\nend\n"
	if !strings.HasSuffix(got, want) || strings.Contains(got, "router bgp") {
		t.Errorf("frr.conf =\n%s\nwant it to end in\n%s", got, want)
	}
}

// Each virtual router has a macvlan device per family with its virtual MAC address, in the VRF of
// its link. The device keeps its addresses whether it is up or down. The link's Network lists the
// devices.
func TestVRRPUnits(t *testing.T) {
	in := vrrpInput(t, map[string]string{
		"lan":    vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24", "2001:db8:1::1/64"`),
		"tenant": vrrpSpec("tenant0", 2, 100, true, `"198.51.100.1/24"`),
	})
	d, err := derive.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]any{}
	for kind, l := range in.Documents {
		byKind[kind] = l
	}
	got, err := withVRRPUnits(d, byKind, byKind)
	if err != nil {
		t.Fatal(err)
	}
	specs := map[string]any{}
	for _, kind := range []string{"NetDev", "Network"} {
		l, _ := got[kind].([]any)
		for _, doc := range l {
			m := doc.(map[string]any)
			specs[kind+" "+m["metadata"].(map[string]any)["name"].(string)] = m["spec"]
		}
	}
	want := map[string]any{
		"NetDev 00-vrrp6-1": map[string]any{
			"netDev":  map[string]any{"kind": "macvlan", "name": "vrrp6-1", "macAddress": "00:00:5e:00:02:01"},
			"macvlan": map[string]any{"mode": "bridge"},
		},
		"Network 00-vrrp4-1": map[string]any{
			"match": map[string]any{"name": "vrrp4-1"},
			"network": map[string]any{"address": []any{"192.0.2.1/24"}, "configureWithoutCarrier": "yes", "ignoreCarrierLoss": "yes",
				"linkLocalAddressing": "no"},
			"link": map[string]any{"requiredForOnline": "no"},
		},
		"Network 00-vrrp6-1": map[string]any{
			"match": map[string]any{"name": "vrrp6-1"},
			"network": map[string]any{"address": []any{"2001:db8:1::1/64"}, "configureWithoutCarrier": "yes", "ignoreCarrierLoss": "yes",
				"linkLocalAddressing": "ipv6", "ipv6LinkLocalAddressGenerationMode": "random", "ipv6AcceptRA": "no"},
			"link": map[string]any{"requiredForOnline": "no"},
		},
		"Network 00-vrrp4-2": map[string]any{
			"match": map[string]any{"name": "vrrp4-2"},
			"network": map[string]any{"address": []any{"198.51.100.1/24"}, "configureWithoutCarrier": "yes", "ignoreCarrierLoss": "yes",
				"linkLocalAddressing": "no", "vrf": "tenant"},
			"link": map[string]any{"requiredForOnline": "no"},
		},
	}
	for name, w := range want {
		if !reflect.DeepEqual(specs[name], w) {
			t.Errorf("%s = %#v, want %#v", name, specs[name], w)
		}
	}
	lan, _ := specs["Network 30-lan0"].(map[string]any)["network"].(map[string]any)
	if !reflect.DeepEqual(lan["macvlan"], []any{"vrrp4-1", "vrrp6-1"}) {
		t.Errorf("30-lan0's [Network] = %v", lan)
	}
}

// The renderers refuse:
//
//   - a virtual router on a VRF's device,
//   - a link that no Network matches, or whose Network may not match it, leaves it unmanaged or gives
//     it no IPv4 address for an IPv4 virtual router,
//   - an address that a Network or another virtual router has,
//   - a Network that uses the name of a device's unit or may match a device first.
func TestVRRPRefusals(t *testing.T) {
	for _, c := range []struct {
		name     string
		networks map[string]string
		vrrp     map[string]string
		want     string
	}{
		{"vrf device", nil, map[string]string{"lan": vrrpSpec("tenant", 1, 100, true, `"192.0.2.1/24"`)},
			"tenant is the device of VRF tenant, which holds no virtual router; give a link of the VRF"},
		{"no network", nil, map[string]string{"lan": vrrpSpec("lan9", 1, 100, true, `"192.0.2.1/24"`)},
			"no Network matches lan9, whose Network takes the virtual router's devices; give the link a Network"},
		{"narrowed", map[string]string{"30-lan9": `{"match": {"name": "lan9", "type": "ether"}}`}, map[string]string{"lan": vrrpSpec("lan9", 1, 100, true, `"192.0.2.1/24"`)},
			"networkd picks Network 30-lan9 for lan9, the link of VRRP lan, only if its other [Match] keys match it"},
		{"virtual router device", nil, map[string]string{"lan": vrrpSpec("vrrp4-2", 1, 100, true, `"192.0.2.1/24"`)},
			"vrrp4-2 is a name of the virtual routers' devices, which hold no virtual router; give the link they are on"},
		{"network address", nil, map[string]string{"lan": vrrpSpec("lan0", 1, 100, true, `"192.0.2.2/24"`)},
			"Network 30-lan0 gives a link the address 192.0.2.2, which the virtual router holds; drop it from the Network"},
		{"held twice", nil, map[string]string{"a": vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24"`), "b": vrrpSpec("lan0", 2, 100, true, `"192.0.2.1/24"`)},
			"VRRP a holds 192.0.2.1 already; give each virtual address to one virtual router"},
		{"unit name", map[string]string{"00-vrrp4-1": `{"match": {"name": "lan7"}}`}, map[string]string{"lan": vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24"`)},
			"Network 00-vrrp4-1 takes the name of the unit of VRRP lan's device vrrp4-1; rename the document"},
		{"shared network", map[string]string{"30-lan0": `{"match": {"name": "lan*"}}`}, map[string]string{"lan": vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24"`)},
			"Network 30-lan0 may match other links than lan0, the link of VRRP lan, and networkd would put the virtual router's devices on each; give lan0 a Network of its own"},
		{"unmanaged", map[string]string{"30-lan0": `{"match": {"name": "lan0"}, "network": {"address": ["192.0.2.2/24"]}, "link": {"unmanaged": "yes"}}`}, map[string]string{"lan": vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24"`)},
			"Network 30-lan0 leaves lan0, the link of VRRP lan, unmanaged, so networkd creates none of the virtual router's devices"},
		{"no IPv4 address", map[string]string{"30-lan0": `{"match": {"name": "lan0"}, "network": {"address": ["2001:db8:1::2/64"], "dhcp": "ipv6"}}`}, map[string]string{"lan": vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24"`)},
			"Network 30-lan0 gives lan0, the link of VRRP lan, no IPv4 address, which vrrpd sends the virtual router's IPv4 advertisements from"},
		{"sorts before", map[string]string{"00-all": `{"match": {"name": "vrrp*"}}`}, map[string]string{"lan": vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24"`)},
			"Network 00-all matches the device vrrp4-1 of a virtual router before 00-vrrp4-1; rename it to sort after 00-vrrp4-1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			networks := map[string]string{}
			for k, v := range lanNetworks {
				networks[k] = v
			}
			for k, v := range c.networks {
				networks[k] = v
			}
			in := docs(t, map[string]map[string]string{
				"Network": networks,
				"VRF":     {"tenant": `{"table": 100, "interfaces": ["tenant0"], "conntrackZone": 100}`},
				"VRRP":    c.vrrp,
			})
			d, err := derive.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			byKind := map[string]any{}
			for kind, l := range in.Documents {
				byKind[kind] = l
			}
			if _, err := withVRRPUnits(d, byKind, byKind); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %v, want %q", err, c.want)
			}
		})
	}
}

// A Network that gets the link's IPv4 address by DHCP is enough for an IPv4 virtual router. An IPv6
// virtual router needs no IPv4 address.
func TestVRRPNetworkWithoutStaticIPv4(t *testing.T) {
	for _, c := range []struct{ name, network, addresses string }{
		{"dhcp", `{"match": {"name": "lan0"}, "network": {"dhcp": "ipv4"}}`, `"192.0.2.1/24"`},
		{"dhcp yes", `{"match": {"name": "lan0"}, "network": {"dhcp": true}}`, `"192.0.2.1/24"`},
		{"ipv6", `{"match": {"name": "lan0"}, "network": {"address": ["2001:db8:1::2/64"]}}`, `"2001:db8:1::1/64"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := docs(t, map[string]map[string]string{
				"Network": {"30-lan0": c.network},
				"VRRP":    {"lan": vrrpSpec("lan0", 1, 100, true, c.addresses)},
			})
			d, err := derive.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			byKind := map[string]any{}
			for kind, l := range in.Documents {
				byKind[kind] = l
			}
			if _, err := withVRRPUnits(d, byKind, byKind); err != nil {
				t.Error(err)
			}
		})
	}
}

// The firewall accepts VRRP on each virtual router's link, for its families and in its VRF. It adds
// the devices to the zone of their link or VRF and to the VRF's conntrack zone. The strict
// reverse-path filter checks a device's packets against its link's routes.
func TestRulesetVRRP(t *testing.T) {
	in := vrrpInput(t, map[string]string{
		"lan":    vrrpSpec("lan0", 1, 100, true, `"192.0.2.1/24", "2001:db8:1::1/64"`),
		"tenant": vrrpSpec("tenant0", 2, 100, true, `"198.51.100.1/24"`),
	})
	in.Documents["FirewallZone"] = docs(t, map[string]map[string]string{"FirewallZone": {
		"lan":    `{"interfaces": ["lan*"], "vrfs": []}`,
		"tenant": `{"interfaces": [], "vrfs": ["tenant"]}`,
	}}).Documents["FirewallZone"]
	in.Documents["FirewallPolicy"] = docs(t, map[string]map[string]string{"FirewallPolicy": {
		"lan-tenant": `{"from": "lan", "to": "tenant", "default": "accept", "rules": []}`,
	}}).Documents["FirewallPolicy"]
	in.Documents["Router"] = docs(t, map[string]map[string]string{"Router": {
		"router": `{"forwarding": {"ipv4": true, "ipv6": true}, "rpFilter": "strict", "ecmpHash": "l4", "conntrackMax": null, "management": {"interfaces": null}}`,
	}}).Documents["Router"]
	got, err := renderRuleset(t, false, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`iifname { "lan0" } meta l4proto 112 accept comment "VRRP lan"`,
		`iifname "tenant" meta sdifname { "tenant0" } meta nfproto ipv4 meta l4proto 112 accept comment "VRRP tenant"`,
		`iifname { "lan*", "vrrp4-1", "vrrp6-1" }`,
		`{ "tenant0", "vrrp4-2" } ct zone set 100`,
		`iifname "vrrp4-1" fib saddr . mark oifname "lan0" accept`,
		`iifname "vrrp6-1" fib saddr . mark oifname "lan0" accept`,
		`iifname "vrrp4-2" fib saddr . mark oifname "tenant0" accept`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the ruleset lacks %s:\n%s", want, got)
		}
	}
}

// A virtual router's link and devices only answer ARP for their own addresses. The link's name is
// written as sysctl.d expects it. The routes of a device are not used while vrrpd holds it down.
func TestSysctlVRRP(t *testing.T) {
	out := t.TempDir()
	in := docs(t, map[string]map[string]string{"VRRP": {
		"a": vrrpSpec("lan0.10", 1, 100, true, `"192.0.2.1/24", "2001:db8:1::1/64"`),
		"b": vrrpSpec("lan0.10", 2, 100, true, `"192.0.2.254/24"`),
	}})
	if err := RouterSysctl(in, out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, SysctlFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "-net.ipv4.conf.lan0/10.arp_ignore = 1\n" +
		"-net.ipv4.conf.vrrp4-1.arp_ignore = 1\n-net.ipv4.conf.vrrp4-1.ignore_routes_with_linkdown = 1\n" +
		"-net.ipv4.conf.vrrp6-1.arp_ignore = 1\n-net.ipv6.conf.vrrp6-1.ignore_routes_with_linkdown = 1\n" +
		"-net.ipv4.conf.vrrp4-2.arp_ignore = 1\n-net.ipv4.conf.vrrp4-2.ignore_routes_with_linkdown = 1\n"
	if !strings.HasSuffix(string(b), want) {
		t.Errorf("%s =\n%s\nwant it to end in\n%s", SysctlFile, b, want)
	}
}

// An interface or glob in a NATRule or PolicyRoute also covers the devices of the virtual routers
// on the links it matches.
func TestWithDevices(t *testing.T) {
	f := &firewall{vrrp: []derive.VRRPRouter{
		{Spec: derive.VRRPSpec{Interface: "lan0"}, Devices: []derive.VRRPDevice{{Name: "vrrp4-1"}, {Name: "vrrp6-1"}}},
		{Spec: derive.VRRPSpec{Interface: "wan0"}, Devices: []derive.VRRPDevice{{Name: "vrrp4-2"}}},
	}}
	if got := f.withDevices([]string{"lan*", "eth0"}); !reflect.DeepEqual(got, []string{"lan*", "eth0", "vrrp4-1", "vrrp6-1"}) {
		t.Errorf("withDevices = %q", got)
	}
}

// The output frr has a file next to frr.conf that lists the virtual routers that track links or
// routes, each with its VRF's table and its masked routes. Without such a virtual router, there is
// no file.
func TestFRRVRRPTrack(t *testing.T) {
	lan := strings.Replace(vrrpSpec("lan0", 1, 200, true, `"192.0.2.1/24"`), `"addresses"`, `"track": {"links": ["wan0"], "routes": [], "priority": 50}, "addresses"`, 1)
	tenant := strings.Replace(vrrpSpec("tenant0", 2, 100, true, `"198.51.100.1/24"`), `"addresses"`, `"track": {"links": [], "routes": ["10.1.2.3/0"], "priority": 20}, "addresses"`, 1)
	out := t.TempDir()
	if err := FRR(vrrpInput(t, map[string]string{"lan": lan, "tenant": tenant}), out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, track.File))
	if err != nil {
		t.Fatal(err)
	}
	var got []track.Router
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := []track.Router{
		{VRID: 1, Table: 254, Links: []string{"wan0"}, Routes: []netip.Prefix{}, Priority: 50},
		{VRID: 2, Table: 100, Links: []string{}, Routes: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, Priority: 20},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", track.File, got, want)
	}

	out = t.TempDir()
	if err := FRR(vrrpInput(t, map[string]string{"lan": vrrpSpec("lan0", 1, 200, true, `"192.0.2.1/24"`)}), out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, track.File)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s without tracking: %v", track.File, err)
	}
}
