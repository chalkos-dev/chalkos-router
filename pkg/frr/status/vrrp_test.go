package status

import (
	"os"
	"reflect"
	"testing"
)

// Reads the virtual routers of each family that has addresses, in vrrpd's order, as recorded in the
// frr VM check. The VM has no link guest0, so that link's virtual router stays in Initialize. An
// empty answer has no virtual routers.
func TestParseVRRP(t *testing.T) {
	data, err := os.ReadFile("testdata/vrrp.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseVRRP(data)
	want := []*VRRPRouter{
		{Interface: "guest0", VRID: 2, Family: "ipv4", State: "Initialize", Priority: 100, Addresses: []string{"198.51.100.1"}},
		{Interface: "lan0", VRID: 1, Family: "ipv4", State: "Master", Priority: 200, Addresses: []string{"192.0.2.1"}},
		{Interface: "lan0", VRID: 1, Family: "ipv6", State: "Master", Priority: 200, Addresses: []string{"2001:db8:1::1"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ParseVRRP = %+v, %v", got, err)
	}
	if got, err := ParseVRRP([]byte("\n")); got != nil || err != nil {
		t.Errorf("ParseVRRP of an empty answer = %+v, %v", got, err)
	}
	if _, err := ParseVRRP([]byte("% Unknown command")); err == nil {
		t.Error("ParseVRRP of an error message succeeded")
	}
}
