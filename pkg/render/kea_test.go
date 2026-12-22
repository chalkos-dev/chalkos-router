package render

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/derive/derivetest"
	"github.com/chalkos-dev/chalkos-router/pkg/keaconf"
)

// testPDHook is the program with which the tests' DHCPv6 servers record delegated prefixes.
const testPDHook = "/run/current-system/sw/bin/chalkos-router-dhcp6-pd"

// Values that pass Kea's check but would make the renderer panic or be read by Kea's option data as
// several values are internal errors. The validator router refuses errors that span documents, the
// rules refuse other errors of a subnet, and Kea's check refuses what Kea cannot load.
func TestKeaRefusals(t *testing.T) {
	office := func(more string) any {
		return derivetest.SubnetDoc(t, "office", `{"interfaces": ["lan0"], "subnet": "192.0.2.0/24"`+more+`}`)
	}
	const checked = "; chalkd checks the config against the schemas, the rules and the validators before it renders"
	for name, c := range map[string]struct {
		subnets []any
		want    string
	}{
		"a gateway of no address":     {[]any{office(`, "gateway": "router"`)}, `internal error: DHCPSubnet office: ParseAddr("router"): unable to parse IP`},
		"a boot server of no address": {[]any{office(`, "boot": {"server": "tftp", "bios": "undionly.kpxe", "uefi": null, "ipxe": null}`)}, `internal error: DHCPSubnet office: ParseAddr("tftp"): unable to parse IP`},
		"a DNS server of a zone":      {[]any{office(`, "dns": ["fe80::53%lan0,192.0.2.66"]`)}, `internal error: DHCPSubnet office: spec.dns[0]: "fe80::53%lan0,192.0.2.66" has a zone`},
		"a domain of a comma":         {[]any{office(`, "domain": "lan.example.org,evil.example.org"`)}, `internal error: DHCPSubnet office: "lan.example.org,evil.example.org" is no domain` + checked},
		"a lease with a space":        {[]any{office(`, "leaseTime": "12 h"`)}, `internal error: DHCPSubnet office: leaseTime "12 h" is no number and s, m, h or d` + checked},
	} {
		t.Run(name, func(t *testing.T) {
			refused(t, []string{"kea", testPDHook}, derivetest.KeaDocs(t, c.subnets...), c.want)
		})
	}
}

// Each VRF's subnets render their own server, kea-dhcp4-<vrf>.json, with its own control socket and
// lease file. It is separate from the default VRF's kea-dhcp4.json, so two VRFs can use the same
// range. A server answers on its subnets' links. A subnet's number in Kea is its first address.
func TestKeaPerVRF(t *testing.T) {
	files, err := unitFiles(t, []string{"kea", testPDHook}, derivetest.KeaDocs(t,
		derivetest.SubnetDoc(t, "office", `{"interfaces": ["lan1", "lan0"], "subnet": "192.0.2.0/24", "pools": [{"first": "192.0.2.100", "last": "192.0.2.199"}]}`),
		derivetest.SubnetDoc(t, "guests", `{"interfaces": ["vlan20"], "subnet": "192.0.2.0/24", "leaseTime": "1h"}`),
	))
	if err != nil {
		t.Fatal(err)
	}
	if names := slices.Sorted(maps.Keys(files)); !slices.Equal(names, []string{"kea-dhcp4-guest.json", "kea-dhcp4.json"}) {
		t.Fatalf("files = %v", names)
	}
	for file, want := range map[string]struct {
		links          []string
		socket, leases string
		lifetime       uint64
	}{
		"kea-dhcp4.json":       {[]string{"lan0", "lan1"}, "/run/kea/dhcp4.sock", "/var/lib/kea/dhcp4.leases", 43200},
		"kea-dhcp4-guest.json": {[]string{"vlan20"}, "/run/kea/dhcp4-guest.sock", "/var/lib/kea/dhcp4-guest.leases", 3600},
	} {
		d := decodeKea(t, files[file]).Dhcp4
		if d == nil || !slices.Equal(d.InterfacesConfig.Interfaces, want.links) || len(d.ControlSockets) != 1 || d.ControlSockets[0].SocketName != want.socket || d.LeaseDatabase.Name != want.leases ||
			len(d.Subnet4) != 1 || d.Subnet4[0].ID != 3221225984 || d.Subnet4[0].Subnet.Subnet != "192.0.2.0/24" || d.Subnet4[0].ValidLifetime != want.lifetime {
			t.Errorf("%s = %s", file, files[file])
		}
	}
}

// A subnet's boot files become client classes that Kea evaluates after it has chosen the subnet.
// iPXE comes first, then UEFI and BIOS. The last two only exclude iPXE's clients if there is an
// iPXE file. BIOS and UEFI files use the boot server as next server. An iPXE script with an HTTP
// URL needs none.
func TestKeaBootClasses(t *testing.T) {
	render := func(boot string) string {
		t.Helper()
		files, err := unitFiles(t, []string{"kea", testPDHook}, derivetest.KeaDocs(t,
			derivetest.SubnetDoc(t, "office", `{"interfaces": ["lan0"], "subnet": "192.0.2.0/24", "boot": `+boot+`}`),
		))
		if err != nil {
			t.Fatal(err)
		}
		return files["kea-dhcp4.json"]
	}
	config := render(`{"server": "192.0.2.5", "bios": "undionly.kpxe", "uefi": "ipxe.efi", "ipxe": null}`)
	for _, want := range []string{
		`"evaluate-additional-classes": [
          "office-uefi",
          "office-bios"
        ]`,
		`"test": "(option[93].hex == 0x0007 or option[93].hex == 0x0009)"`,
		`"test": "option[93].hex == 0x0000"`,
		`"next-server": "192.0.2.5"`,
	} {
		if !strings.Contains(config, want) {
			t.Errorf("kea-dhcp4.json lacks %s:\n%s", want, config)
		}
	}
	if strings.Contains(config, "office-ipxe") {
		t.Errorf("kea-dhcp4.json has an iPXE class:\n%s", config)
	}
	config = render(`{"server": null, "bios": null, "uefi": null, "ipxe": "http://192.0.2.5/boot.ipxe"}`)
	if !strings.Contains(config, `"test": "substring(option[77].hex, 0, 4) == 'iPXE'"`) || strings.Contains(config, "next-server") {
		t.Errorf("kea-dhcp4.json lacks the iPXE class or has a next server:\n%s", config)
	}
}

// decodeKea decodes a rendered Kea config.
func decodeKea(t *testing.T, data string) keaconf.Config {
	t.Helper()
	var c keaconf.Config
	if err := json.Unmarshal([]byte(data), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// If a virtual router in a VRF has dhcp, the VRF's servers get a gate next to their configs. It
// contains the virtual router's device, so that they only run on the master. A server in another
// VRF gets none. Two virtual routers with dhcp in one VRF are refused.
func TestKeaGate(t *testing.T) {
	vrrp := func(name, link string, vrid int, addresses string) any {
		return derivetest.RouterDoc(t, "VRRP", name, `{"interface": "`+link+`", "vrid": `+strconv.Itoa(vrid)+`, "priority": 100, "preempt": true, "dhcp": true, "advertisementIntervalMs": 1000, "addresses": [`+addresses+`]}`)
	}
	docs := derivetest.KeaDocs(t,
		derivetest.SubnetDoc(t, "office", `{"interfaces": ["lan0"], "subnet": "192.0.2.0/24"}`),
		derivetest.SubnetDoc(t, "guests", `{"interfaces": ["vlan20"], "subnet": "192.0.2.0/24"}`),
	)
	docs["VRRP"] = []any{vrrp("lan", "lan0", 1, `"192.0.2.254/24", "2001:db8::1/64"`)}
	files, err := unitFiles(t, []string{"kea", testPDHook}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if got := files["kea-dhcp4.vrrp"]; got != "vrrp4-1\n" {
		t.Errorf("kea-dhcp4.vrrp = %q", got)
	}
	if _, ok := files["kea-dhcp4-guest.vrrp"]; ok {
		t.Error("the server of the VRF guest got a gate")
	}
	docs["VRRP"] = append(docs["VRRP"], vrrp("lan1", "lan1", 2, `"198.51.100.254/24"`))
	refused(t, []string{"kea", testPDHook}, docs, "VRRP lan runs the DHCP servers of VRF default on its master already; give dhcp to one virtual router of a VRF")
}

// A server's gate contains the virtual router's device for the server's family, or the other
// family's device if the virtual router only has addresses of that family.
func TestKeaGateDevice(t *testing.T) {
	both := derive.VRRPRouter{Devices: []derive.VRRPDevice{{Name: "vrrp4-1", Family: derive.IPv4}, {Name: "vrrp6-1", Family: derive.IPv6}}}
	v6 := derive.VRRPRouter{Devices: []derive.VRRPDevice{{Name: "vrrp6-2", Family: derive.IPv6}}}
	for _, c := range []struct {
		r    derive.VRRPRouter
		v6   bool
		want string
	}{{both, false, "vrrp4-1"}, {both, true, "vrrp6-1"}, {v6, false, "vrrp6-2"}} {
		if got := gateDevice(c.r, keaServer{v6: c.v6}); got != c.want {
			t.Errorf("gateDevice(%v, v6 %v) = %s, want %s", c.r.Devices, c.v6, got, c.want)
		}
	}
}
