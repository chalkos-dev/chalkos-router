package render

import (
	"reflect"
	"testing"
)

// router-networkd renders a VRF's device with its table, and the .network that brings it up and
// ends the table with unreachable default routes for both families. It adds VRF= to the Networks of
// the VRF's links, which are given by name or by glob. VRF= goes into the first [Network] section,
// which is created if there is none. The other units are rendered as networkd's renderer does.
func TestRouterNetworkd(t *testing.T) {
	got, err := unitFiles(t, []string{"router-networkd", networkFixture}, map[string][]any{
		"VRF": {routerDoc(t, "VRF", "tenant", `{"table": 100, "interfaces": ["eth2", "swp*"]}`)},
		"Network": {
			doc(t, "Network", "10-eth0", `{"match": {"name": "eth0"}, "network": {"dhcp": "yes"}}`),
			doc(t, "Network", "20-eth2", `{"match": {"name": "eth2"}, "network": [{"address": ["192.0.2.1/24"]}, {"dns": "192.0.2.53"}]}`),
			doc(t, "Network", "30-swp", `{"match": {"name": "swp1 swp2"}}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"00-vrf-tenant.netdev": "[NetDev]\nKind=vrf\nName=tenant\n\n[VRF]\nTable=100\n\n",
		"00-vrf-tenant.network": "[Match]\nName=tenant\n\n[Link]\nRequiredForOnline=no\n\n" +
			"[Route]\nDestination=0.0.0.0/0\nMetric=4278198272\nTable=100\nType=unreachable\n\n" +
			"[Route]\nDestination=::/0\nMetric=4278198272\nTable=100\nType=unreachable\n\n",
		"10-eth0.network": "[Match]\nName=eth0\n\n[Network]\nDHCP=yes\n\n",
		"20-eth2.network": "[Match]\nName=eth2\n\n[Network]\nAddress=192.0.2.1/24\nVRF=tenant\n\n[Network]\nDNS=192.0.2.53\n\n",
		"30-swp.network":  "[Match]\nName=swp1 swp2\n\n[Network]\nVRF=tenant\n\n",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("units:\n%q\nwant:\n%q", got, want)
	}
}

// A Network gets VRF= once if its Name= matches a VRF's members or its own VRF= is that VRF. A
// Network that never applies, because an earlier one matches the member first, gets none. An empty
// VRF= discards the values before it.
func TestRouterNetworkdMembers(t *testing.T) {
	got, err := unitFiles(t, []string{"router-networkd", networkFixture}, map[string][]any{
		"VRF": {
			routerDoc(t, "VRF", "blue", `{"table": 200}`),
			routerDoc(t, "VRF", "tenant", `{"table": 100, "interfaces": ["swp*", "eth3"]}`),
		},
		"Network": {
			doc(t, "Network", "10-swp", `{"match": {"name": "swp[0-9]"}}`),
			doc(t, "Network", "20-swp", `{"match": {"name": "swp*"}}`),
			doc(t, "Network", "30-eth1", `{"match": {"name": "eth1"}, "network": {"vrf": "blue"}}`),
			doc(t, "Network", "40-eth3", `{"match": {"name": "eth3"}, "network": {"vrf": ["blue", ""]}}`),
			doc(t, "Network", "90-eth3", `{"match": {"name": "eth3"}}`),
			doc(t, "Network", "99-all", `{"match": {"name": "*"}, "network": {"dhcp": "yes"}}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"10-swp.network":  "[Match]\nName=swp[0-9]\n\n[Network]\nVRF=tenant\n\n",
		"20-swp.network":  "[Match]\nName=swp*\n\n[Network]\nVRF=tenant\n\n",
		"30-eth1.network": "[Match]\nName=eth1\n\n[Network]\nVRF=blue\n\n",
		"40-eth3.network": "[Match]\nName=eth3\n\n[Network]\nVRF=blue\nVRF=\nVRF=tenant\n\n",
		"90-eth3.network": "[Match]\nName=eth3\n\n",
		"99-all.network":  "[Match]\nName=*\n\n[Network]\nDHCP=yes\n\n",
	} {
		if got[name] != want {
			t.Errorf("%s:\n%q\nwant:\n%q", name, got[name], want)
		}
	}
}

// Without VRF documents, router-networkd renders the same as networkd's renderer, including a
// Network's own VRF=.
func TestRouterNetworkdWithoutVRFs(t *testing.T) {
	docs := map[string][]any{"Network": {
		doc(t, "Network", "10-eth0", `{"match": {"name": "eth0"}, "network": {"dhcp": "yes"}}`),
		doc(t, "Network", "20-eth1", `{"match": {"name": "eth1"}, "network": {"vrf": "mgmt"}}`),
	}}
	plain, err := plainNetworkd(t, networkFixture, docs)
	if err != nil {
		t.Fatal(err)
	}
	router, err := unitFiles(t, []string{"router-networkd", networkFixture}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain, router) {
		t.Errorf("router-networkd:\n%q\nnetworkd:\n%q", router, plain)
	}
}

// Without VRF documents and VRF=, router-networkd and frr accept a Name= that the VRF checks cannot
// read, for example with a backslash or an unclosed bracket. Router images did so before VRFs.
func TestRouterWithoutVRFsTakesAnyName(t *testing.T) {
	docs := map[string][]any{"Network": {
		doc(t, "Network", "10-eth1", `{"match": {"name": "eth\\x31"}}`),
		doc(t, "Network", "20-eth", `{"match": {"name": "eth["}}`),
	}}
	plain, err := plainNetworkd(t, networkFixture, docs)
	if err != nil {
		t.Fatal(err)
	}
	router, err := unitFiles(t, []string{"router-networkd", networkFixture}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain, router) {
		t.Errorf("router-networkd:\n%q\nnetworkd:\n%q", router, plain)
	}
	if _, err := unitFiles(t, []string{"frr"}, docs); err != nil {
		t.Errorf("frr: %v", err)
	}
}

// The renderer refuses a Network with the name of a VRF's unit and a NetDev that creates a VRF's
// device in any [NetDev] section. The renderer adds these units itself, and the validator router
// does not read NetDev documents. The model refuses other conflicts, as derive's tests show.
func TestVRFRefusals(t *testing.T) {
	vrf := func(name, spec string) any { return routerDoc(t, "VRF", name, spec) }
	net := func(name, spec string) any { return doc(t, "Network", name, spec) }
	link := func(name string) any { return net("20-"+name, `{"match": {"name": "`+name+`"}}`) }
	args := []string{"router-networkd", networkFixture}
	for name, c := range map[string]struct {
		docs map[string][]any
		want string
	}{
		"a NetDev of a VRF's device in a list of names": {map[string][]any{"VRF": {vrf("a", `{"table": 100}`)}, "Network": {link("eth0")}, "NetDev": {doc(t, "NetDev", "20-a", `{"netDev": {"kind": "dummy", "name": ["x", "a"]}}`)}},
			"NetDev 20-a creates the device a, which VRF a creates; rename the VRF or the NetDev"},
		"a NetDev of a VRF's device": {map[string][]any{"VRF": {vrf("a", `{"table": 100}`)}, "Network": {link("eth0")}, "NetDev": {doc(t, "NetDev", "20-a", `{"netDev": {"kind": "dummy", "name": "a"}}`)}},
			"NetDev 20-a creates the device a, which VRF a creates; rename the VRF or the NetDev"},
		"a NetDev of a VRF's device in a second section": {map[string][]any{"VRF": {vrf("a", `{"table": 100}`)}, "Network": {link("eth0")}, "NetDev": {doc(t, "NetDev", "20-a", `{"netDev": [{"kind": "dummy", "name": "x"}, {"kind": "dummy", "name": "a"}]}`)}},
			"NetDev 20-a creates the device a, which VRF a creates; rename the VRF or the NetDev"},
		"a document of a VRF unit's name": {map[string][]any{"VRF": {vrf("a", `{"table": 100}`)}, "Network": {net("00-vrf-a", `{"match": {"name": "eth0"}}`)}},
			"Network 00-vrf-a takes the name of VRF a's units"},
	} {
		t.Run(name, func(t *testing.T) { refused(t, args, c.docs, c.want) })
	}
}

// A Network with other [Match] keys may or may not match the links that its Name= matches. It gets
// VRF= for a VRF's links, and so do later Networks that match them. A Network without a valid
// [Match], which networkd ignores, gets none.
func TestRouterNetworkdNarrowedMatch(t *testing.T) {
	mac := `, "macAddress": "02:00:00:00:00:01"`
	got, err := unitFiles(t, []string{"router-networkd", networkFixture}, map[string][]any{
		"VRF": {routerDoc(t, "VRF", "tenant", `{"table": 100, "interfaces": ["eth1", "swp*"]}`)},
		"Network": {
			doc(t, "Network", "05-none", `{"match": {"name": "eth1:0"}}`),
			doc(t, "Network", "10-eth1", `{"match": {"name": "eth1"`+mac+`}}`),
			doc(t, "Network", "10-swp1", `{"match": {"name": "swp1"`+mac+`}}`),
			doc(t, "Network", "20-eth1", `{"match": {"name": "eth1"}}`),
			doc(t, "Network", "20-swp1", `{"match": {"name": "swp1"}}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"05-none.network": "[Match]\nName=eth1:0\n\n",
		"10-eth1.network": "[Match]\nMACAddress=02:00:00:00:00:01\nName=eth1\n\n[Network]\nVRF=tenant\n\n",
		"10-swp1.network": "[Match]\nMACAddress=02:00:00:00:00:01\nName=swp1\n\n[Network]\nVRF=tenant\n\n",
		"20-eth1.network": "[Match]\nName=eth1\n\n[Network]\nVRF=tenant\n\n",
		"20-swp1.network": "[Match]\nName=swp1\n\n[Network]\nVRF=tenant\n\n",
	} {
		if got[name] != want {
			t.Errorf("%s:\n%q\nwant:\n%q", name, got[name], want)
		}
	}
}
