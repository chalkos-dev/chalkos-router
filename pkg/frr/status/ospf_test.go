package status

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Reads the routes of show ip route ospf json and show ipv6 route ospf6 json, recorded from FRR
// 10.7.1 in the frr VM check. They are the peer's LAN prefix in each family, over the adjacency on
// veth0.
func TestParseOSPFRoutes(t *testing.T) {
	if _, err := ParseOSPFRoutes(nil); err == nil || !strings.Contains(err.Error(), "zebra did not answer") {
		t.Errorf("err of no answer = %v", err)
	}
	for file, want := range map[string]*OSPFRoute{
		"ospf-routes.json":  {Prefix: "198.18.0.0/24", Installed: true, Metric: 20, NextHops: []string{"192.0.2.2 on veth0"}},
		"ospf6-routes.json": {Prefix: "2001:db8:18::/64", Installed: true, Metric: 20, NextHops: []string{"fe80::9c5f:a0ff:fef2:99cc on veth0"}},
	} {
		data, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseOSPFRoutes(data)
		if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s: routes = %+v, %v; want %+v", file, got, err, want)
		}
	}
	if got, err := ParseOSPFRoutes([]byte("{}\n")); err != nil || len(got) != 0 {
		t.Errorf("routes without OSPF = %v, %v", got, err)
	}
}

func TestOSPFRoutesCommand(t *testing.T) {
	for _, c := range []struct {
		family string
		prefix netip.Prefix
		want   string
	}{
		{"ipv4", netip.Prefix{}, "show ip route ospf json"},
		{"ipv6", netip.MustParsePrefix("2001:db8::/32"), "show ipv6 route 2001:db8::/32 longer-prefixes ospf6 json"},
	} {
		if got := OSPFRoutesCommand(c.family, c.prefix); got != c.want {
			t.Errorf("OSPFRoutesCommand(%s, %v) = %q, want %q", c.family, c.prefix, got, c.want)
		}
	}
}

// Reads the neighbours of show ip ospf vrf all neighbor json and show ipv6 ospf6 vrf <name>
// neighbor json, recorded from FRR 10.7.1 in the frr VM check with instances in the default VRF and
// in tenant. ospfd's state is read without the role and its interface without the address. An empty
// answer, which ospf6d returns for a VRF without an instance, has no neighbours.
func TestParseOSPFNeighbors(t *testing.T) {
	read := func(file string) []byte {
		data, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	got, err := ParseOSPFNeighbors(read("ospf-neighbors.json"))
	SortOSPFNeighbors(got)
	want := []*OSPFNeighbor{
		{VRF: "default", Family: "ipv4", RouterID: "192.0.2.2", Interface: "veth0", State: "Full"},
		{VRF: "tenant", Family: "ipv4", RouterID: "192.0.2.2", Interface: "veth2", State: "Full"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ospfd's neighbours = %+v, %v", got, err)
	}
	got, err = ParseOSPF6Neighbors("tenant", read("ospf6-neighbors-tenant.json"))
	if want := (&OSPFNeighbor{VRF: "tenant", Family: "ipv6", RouterID: "192.0.2.2", Interface: "veth2", State: "Full"}); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], want) || !got[0].Up() {
		t.Errorf("ospf6d's neighbours = %+v, %v", got, err)
	}
	if got, err := ParseOSPF6Neighbors("other", nil); err != nil || got != nil {
		t.Errorf("ospf6d's neighbours without an instance = %+v, %v", got, err)
	}
	for state, up := range map[string]bool{"Full": true, "2-Way": true, "Twoway": true, "ExStart": false, "Init": false} {
		if (&OSPFNeighbor{State: state}).Up() != up {
			t.Errorf("Up of %s = %v", state, !up)
		}
	}
}
