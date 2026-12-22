package derive

import (
	"strings"
	"testing"
)

// A virtual router's devices are named vrrp4-<vrid> and vrrp6-<vrid>. They have the virtual MAC
// addresses of their address families and are in the VRF of the link. A device with the name of a
// VRF or a WireGuard, an address that a WireGuard has, and a NAT64's link are refused.
func TestVRRPRouters(t *testing.T) {
	vrrp := `{"interface": "eth2", "vrid": 7, "priority": 100, "preempt": true, "advertisementIntervalMs": 1000, "addresses": ["192.0.2.1/24", "2001:db8::1/64"]}`
	docs := wireGuardDocs(t, "default", nil, map[string][]any{"VRRP": {routerDoc(t, "VRRP", "lan", vrrp)}})
	m, err := Build(inputOf(docs))
	if err != nil {
		t.Fatal(err)
	}
	routers, err := m.VRRPRouters()
	if err != nil || len(routers) != 1 {
		t.Fatalf("VRRPRouters = %+v, %v", routers, err)
	}
	r := routers[0]
	if r.VRF != "tenant" || len(r.Devices) != 2 ||
		r.Devices[0].Name != "vrrp4-7" || r.Devices[0].MAC != "00:00:5e:00:01:07" || r.Devices[0].Addresses[0].String() != "192.0.2.1/24" ||
		r.Devices[1].Name != "vrrp6-7" || r.Devices[1].MAC != "00:00:5e:00:02:07" || r.Devices[1].Addresses[0].String() != "2001:db8::1/64" {
		t.Errorf("router = %+v", r)
	}

	for _, c := range []struct {
		more map[string][]any
		want string
	}{
		{map[string][]any{
			"VRRP":      {routerDoc(t, "VRRP", "lan", strings.Replace(vrrp, `"vrid": 7`, `"vrid": 1`, 1))},
			"WireGuard": {routerDoc(t, "WireGuard", "vrrp4-1", `{"listenPort": 51822, "addresses": ["fd00:f2::1/64"], "privateKey": {"secretRef": {"name": "wg", "key": "wg2"}}, "vrf": "default"}`)},
		}, "the virtual router's device vrrp4-1 takes the name of a VRF or WireGuard vrrp4-1"},
		{map[string][]any{
			"VRRP": {routerDoc(t, "VRRP", "lan", strings.Replace(vrrp, `"2001:db8::1/64"`, `"fd00:f0::1/128"`, 1))},
		}, "WireGuard wg0 has the address fd00:f0::1, which the virtual router holds"},
		{map[string][]any{
			"VRRP":  {routerDoc(t, "VRRP", "lan", strings.Replace(vrrp, `"eth2"`, `"n64-edge"`, 1))},
			"NAT64": {routerDoc(t, "NAT64", "edge", `{"prefix": "64:ff9b::/96", "pool4": []}`)},
		}, "n64-edge is the link of NAT64 edge, which networkd leaves alone"},
	} {
		m, err := Build(inputOf(wireGuardDocs(t, "default", nil, c.more)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.VRRPRouters(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("error %v, want %q", err, c.want)
		}
	}
}

// IsVRRPDevice only matches the device names of the VRIDs 1 to 255.
func TestIsVRRPDevice(t *testing.T) {
	for name, want := range map[string]bool{
		"vrrp4-1": true, "vrrp6-99": true, "vrrp4-199": true, "vrrp6-249": true, "vrrp4-255": true,
		"vrrp4-0": false, "vrrp6-01": false, "vrrp4-256": false, "vrrp6-300": false, "vrrp5-1": false, "vrrp4-": false,
	} {
		if got := IsVRRPDevice(name); got != want {
			t.Errorf("IsVRRPDevice(%q) = %v, want %v", name, got, want)
		}
	}
}
