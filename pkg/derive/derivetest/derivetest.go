// Package derivetest has the fixtures for the DHCP tests of derive and render: a router's documents
// by kind, with the given subnets or relays.
package derivetest

import (
	"encoding/json"
	"strings"
	"testing"
)

// routerAPI is the API version of the router kinds. It repeats derive.Group, because derive's own
// tests use this package and an import would be a cycle.
const routerAPI = "router.chalkos.dev/v1alpha1"

// Doc returns a networkd document with its spec given in JSON. Numbers stay exact.
func Doc(t testing.TB, kind, name, spec string) any {
	t.Helper()
	return withSpec(t, "networkd.chalkos.dev/v1alpha1", kind, name, spec)
}

// RouterDoc returns a document of a router kind with its spec given in JSON. Numbers stay exact.
func RouterDoc(t testing.TB, kind, name, spec string) any {
	t.Helper()
	return withSpec(t, routerAPI, kind, name, spec)
}

func withSpec(t testing.TB, apiVersion, kind, name, spec string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(spec))
	dec.UseNumber()
	var s any
	if err := dec.Decode(&s); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": name}, "spec": s}
}

// SubnetDoc returns a DHCPSubnet document with the given spec and the schema's defaults.
func SubnetDoc(t testing.TB, name, spec string) any {
	t.Helper()
	var s map[string]any
	if err := json.Unmarshal([]byte(spec), &s); err != nil {
		t.Fatal(err)
	}
	full := map[string]any{"pools": []any{}, "gateway": nil, "dns": []any{}, "domain": nil, "leaseTime": "12h", "reservations": []any{}, "boot": nil, "prefixDelegation": nil}
	for k, v := range s {
		full[k] = v
	}
	data, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	return RouterDoc(t, "DHCPSubnet", name, string(data))
}

// KeaDocs returns the documents of a LAN router with the given DHCPSubnet documents. Its links are:
//
//   - lan0: 192.0.2.1/24 and 192.0.2.30/24
//   - lan1: 198.51.100.1/24 and 192.0.2.65/26
//   - vlan20, in the VRF guest: 192.0.2.1/24 as well
//   - lan2, in the VRF ghost, which has no VRF document: 203.0.113.1/24
//   - n64-edge, the link of the NAT64 edge
func KeaDocs(t testing.TB, subnets ...any) map[string][]any {
	t.Helper()
	return map[string][]any{
		"VRF":   {RouterDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["vlan20"]}`)},
		"NAT64": {RouterDoc(t, "NAT64", "edge", `{"vrf": null, "prefix": "64:ff9b::/96", "pool4": []}`)},
		"Network": {
			Doc(t, "Network", "10-lan0", `{"match": {"name": "lan0"}, "network": {"address": ["192.0.2.1/24", "192.0.2.30/24"]}}`),
			Doc(t, "Network", "11-lan1", `{"match": {"name": "lan1"}, "network": {"address": ["198.51.100.1/24", "192.0.2.65/26"]}}`),
			Doc(t, "Network", "12-lan2", `{"match": {"name": "lan2"}, "network": {"vrf": ["ghost"], "address": ["203.0.113.1/24"]}}`),
			Doc(t, "Network", "20-vlan20", `{"match": {"name": "vlan20"}, "network": {"address": ["192.0.2.1/24"]}}`),
		},
		"DHCPSubnet": subnets,
	}
}

// Kea6Docs returns the documents of a LAN router with the given DHCPSubnet documents. Its links
// are:
//
//   - lan0: 2001:db8:1::1/64 and 2001:db8:5::1/64, router advertisements with the Managed flag
//   - lan1: 2001:db8:2::1/64, router advertisements with the OtherInformation flag
//   - lan2: 2001:db8:3::1/64, no router advertisements
//   - lan3: 2001:db8:4::1/64, router advertisements without either flag
//   - vlan30, in the VRF guest: 2001:db8:1::1/64 as well, router advertisements with the Managed flag
func Kea6Docs(t testing.TB, subnets ...any) map[string][]any {
	t.Helper()
	ra := func(name, link, addresses, flags string) any {
		return Doc(t, "Network", name, `{"match": {"name": "`+link+`"}, "network": {"address": [`+addresses+`], "ipv6SendRA": "yes"}, "ipv6SendRA": `+flags+`}`)
	}
	return map[string][]any{
		"VRF": {RouterDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["vlan30"]}`)},
		"Network": {
			ra("10-lan0", "lan0", `"2001:db8:1::1/64", "2001:db8:5::1/64"`, `{"managed": true}`),
			ra("11-lan1", "lan1", `"2001:db8:2::1/64"`, `[{"managed": "no"}, {"otherInformation": ["off", " 1 "]}]`),
			Doc(t, "Network", "12-lan2", `{"match": {"name": "lan2"}, "network": {"address": ["2001:db8:3::1/64"]}, "ipv6SendRA": {"managed": true}}`),
			ra("13-lan3", "lan3", `"2001:db8:4::1/64"`, `{"managed": "maybe"}`),
			ra("30-vlan30", "vlan30", `"2001:db8:1::1/64"`, `{"managed": 1}`),
		},
		"DHCPSubnet": subnets,
	}
}

// RelayDocs returns a router's documents with the given DHCPRelay and DHCPSubnet documents. Its
// links are:
//
//   - lan0: 192.0.2.1/24, fe80::1/64 and 2001:db8:1::1/64
//   - lan1: only 198.51.100.1/24
//   - lan2, in the VRF guest: 2001:db8:2::1/64 and 203.0.113.1/24
//   - lan3, in the VRF dmz: 203.0.113.65/26
//   - lan4, in the VRF dmz: 2001:db8:4::1/64, router advertisements with the Managed flag
func RelayDocs(t testing.TB, relays []any, subnets ...any) map[string][]any {
	t.Helper()
	return map[string][]any{
		"VRF": {
			RouterDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["lan2"]}`),
			RouterDoc(t, "VRF", "dmz", `{"table": 400, "interfaces": ["lan3", "lan4"]}`),
		},
		"Network": {
			Doc(t, "Network", "10-lan0", `{"match": {"name": "lan0"}, "network": {"address": ["192.0.2.1/24", "fe80::1/64", "2001:db8:1::1/64"]}}`),
			Doc(t, "Network", "11-lan1", `{"match": {"name": "lan1"}, "network": {"address": ["198.51.100.1/24"]}}`),
			Doc(t, "Network", "12-lan2", `{"match": {"name": "lan2"}, "network": {"address": ["2001:db8:2::1/64", "203.0.113.1/24"]}}`),
			Doc(t, "Network", "13-lan3", `{"match": {"name": "lan3"}, "network": {"address": ["203.0.113.65/26"]}}`),
			Doc(t, "Network", "14-lan4", `{"match": {"name": "lan4"}, "network": {"address": ["2001:db8:4::1/64"], "ipv6SendRA": true}, "ipv6SendRA": {"managed": true}}`),
		},
		"DHCPRelay":  relays,
		"DHCPSubnet": subnets,
	}
}
