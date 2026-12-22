package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

// syncInput returns the input of a router with the given ConntrackSync. Its link sync0 has
// 192.0.2.253/30 and its LAN 198.51.100.1/24. The link tenant0 is in the VRF tenant.
func syncInput(t *testing.T, spec string) derive.Input {
	t.Helper()
	return docs(t, map[string]map[string]string{
		"Network": {
			"30-lan0":    `{"match": {"name": "lan0"}, "network": {"address": ["198.51.100.1/24", "2001:db8:1::1/64"]}}`,
			"40-tenant0": `{"match": {"name": "tenant0"}, "network": {"address": ["203.0.113.1/30"]}}`,
			"80-sync0":   `{"match": {"name": "sync0"}, "network": {"address": ["192.0.2.253/30"]}}`,
		},
		"VRF":           {"tenant": `{"table": 100, "interfaces": ["tenant0"]}`},
		"ConntrackSync": {"sync": spec},
	})
}

// conntrackd synchronises over UDP from the link's address in the peer's network and writes the
// peer's connections to the kernel's table immediately. It leaves out connections of the router's
// own, virtual, link-local, multicast and broadcast addresses.
func TestConntrackd(t *testing.T) {
	out := t.TempDir()
	in := syncInput(t, `{"interface": "sync0", "peer": "192.0.2.254"}`)
	in.Documents["VRRP"] = docs(t, map[string]map[string]string{"VRRP": {
		"lan": vrrpSpec("lan0", 1, 100, true, `"198.51.100.254/24", "2001:db8:1::fe/64"`),
	}}).Documents["VRRP"]
	if err := Conntrackd(in, out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, ConntrackdFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "# conntrackd's config, rendered by chalkos-router render conntrackd.\n" +
		"Sync {\n\tMode FTFW {\n\t\tDisableExternalCache yes\n\t\tStartupResync yes\n\t}\n" +
		"\tUDP {\n\t\tIPv4_address 192.0.2.253\n\t\tIPv4_Destination_Address 192.0.2.254\n\t\tPort 3780\n\t\tInterface sync0\n\t\tChecksum yes\n\t}\n}\n" +
		"General {\n\tSystemd yes\n\tSyslog yes\n\tLockFile /run/conntrackd/lock\n\tUNIX {\n\t\tPath /run/conntrackd/ctl\n\t}\n" +
		"\tFilter From Kernelspace {\n\t\tAddress Ignore {\n" +
		"\t\t\tIPv4_address 127.0.0.1\n\t\t\tIPv4_address 192.0.2.253\n\t\t\tIPv4_address 198.51.100.1\n\t\t\tIPv4_address 198.51.100.254\n" +
		"\t\t\tIPv4_address 203.0.113.1\n\t\t\tIPv4_address 224.0.0.0/4\n\t\t\tIPv4_address 255.255.255.255\n" +
		"\t\t\tIPv6_address ::1\n\t\t\tIPv6_address 2001:db8:1::1\n\t\t\tIPv6_address 2001:db8:1::fe\n\t\t\tIPv6_address fe80::/10\n" +
		"\t\t\tIPv6_address ff00::/8\n\t\t}\n\t}\n}\n"
	if string(got) != want {
		t.Errorf("%s =\n%s\nwant\n%s", ConntrackdFile, got, want)
	}

	empty := t.TempDir()
	if err := Conntrackd(docs(t, nil), empty); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Errorf("without a ConntrackSync it wrote %v", entries)
	}
}

// The renderer refuses a link whose name conntrackd reads as another word, a link in a VRF, a link
// that no Network matches, and a link without an address in the peer's network.
func TestConntrackdRefusals(t *testing.T) {
	for spec, want := range map[string]string{
		`{"interface": "tenant0", "peer": "203.0.113.2"}`: "tenant0 is a link of VRF tenant, while conntrackd synchronises in the default VRF; give a link of the default VRF",
		`{"interface": "sync9", "peer": "192.0.2.254"}`:   "no Network matches sync9, whose Network gives it its address; give the link a Network",
		`{"interface": "sync0", "peer": "192.0.2.1"}`:     "Network 80-sync0 gives sync0 no address in the network of 192.0.2.1; give the link one",
		`{"interface": "sync0", "peer": "192.0.2.255"}`:   "192.0.2.255 is the network or broadcast address of 192.0.2.252/30",
		`{"interface": "sync0", "peer": "192.0.2.252"}`:   "192.0.2.252 is the network or broadcast address of 192.0.2.252/30",
		`{"interface": "UDP", "peer": "192.0.2.254"}`:     "conntrackd reads UDP as another word than a link's name",
		`{"interface": "cafe", "peer": "192.0.2.254"}`:    "conntrackd reads cafe as another word than a link's name",
		`{"interface": "vlan:1", "peer": "192.0.2.254"}`:  "conntrackd reads vlan:1 as another word than a link's name",
		`{"interface": "On", "peer": "192.0.2.254"}`:      "conntrackd reads On as another word than a link's name",
	} {
		if err := Conntrackd(syncInput(t, spec), t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", spec, err, want)
		}
	}
}

// A WireGuard between the routers can carry the synchronisation. Its address is used as the source,
// in the firewall's rule and in the ignored addresses.
func TestConntrackdWireGuard(t *testing.T) {
	in := docs(t, map[string]map[string]string{
		"WireGuard":     {"wg-sync": `{"listenPort": 51821, "addresses": ["fd00:ff::1/64"], "privateKey": {"secretRef": {"name": "wg", "key": "private"}}}`},
		"ConntrackSync": {"sync": `{"interface": "wg-sync", "peer": "fd00:ff::2"}`},
	})
	out := t.TempDir()
	if err := Conntrackd(in, out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, ConntrackdFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\t\tIPv6_address fd00:ff::1\n\t\tIPv6_Destination_Address fd00:ff::2\n", "\t\tInterface wg-sync\n", "\t\t\tIPv6_address fd00:ff::1\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("%s lacks %q:\n%s", ConntrackdFile, want, got)
		}
	}
	in.Documents["ConntrackSync"] = docs(t, map[string]map[string]string{"ConntrackSync": {"sync": `{"interface": "wg-sync", "peer": "fd00:fe::2"}`}}).Documents["ConntrackSync"]
	if err := Conntrackd(in, t.TempDir()); err == nil || !strings.Contains(err.Error(), "WireGuard wg-sync has no address in the network of fd00:fe::2") {
		t.Errorf("error %v", err)
	}
}

// The firewall only accepts conntrackd's port on the link and from the peer.
func TestRulesetConntrackSync(t *testing.T) {
	got, err := renderRuleset(t, false, syncInput(t, `{"interface": "sync0", "peer": "192.0.2.254"}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `iifname { "sync0" } ip saddr { 192.0.2.254/32 } udp dport { 3780 } accept comment "ConntrackSync sync"`; !strings.Contains(got, want) {
		t.Errorf("the ruleset lacks %s:\n%s", want, got)
	}
}

// If a link's Network has other [Match] keys than Name=, the link may get its address from another
// Network. The renderer refuses this.
func TestConntrackdNarrowedNetwork(t *testing.T) {
	in := docs(t, map[string]map[string]string{
		"Network":       {"80-sync0": `{"match": {"name": "sync0", "type": "ether"}, "network": {"address": ["192.0.2.253/30"]}}`},
		"ConntrackSync": {"sync": `{"interface": "sync0", "peer": "192.0.2.254"}`},
	})
	const want = "networkd picks Network 80-sync0 for sync0, the link of ConntrackSync sync, only if its other [Match] keys match it"
	if err := Conntrackd(in, t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}

// A link with two addresses in the peer's network may send from the one on which conntrackd does
// not listen. The renderer refuses this.
func TestConntrackdTwoAddresses(t *testing.T) {
	in := docs(t, map[string]map[string]string{
		"Network":       {"80-sync0": `{"match": {"name": "sync0"}, "network": {"address": ["192.0.2.249/29", "192.0.2.250/29"]}}`},
		"ConntrackSync": {"sync": `{"interface": "sync0", "peer": "192.0.2.254"}`},
	})
	const want = "Network 80-sync0 gives sync0 more than one address in the network of 192.0.2.254"
	if err := Conntrackd(in, t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}
}
