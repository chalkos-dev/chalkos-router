package kernel

import (
	"strings"
	"testing"
)

// A filter matches the routes within its prefix, with its protocol and in its table, which is main
// by default. BGP's paths match with the protocol bgp or none, if they are within the prefix.
func TestFilter(t *testing.T) {
	kernel := []*KernelRoute{
		{Destination: "::/0", Protocol: "bgp", Table: 254},
		{Destination: "2001:db8:1::/64", Protocol: "kernel", Table: 254},
		{Destination: "2001:db8:1::1/128", Protocol: "kernel", Table: 255},
		{Destination: "192.0.2.0/24", Protocol: "static", Table: 254},
		{Destination: "198.51.100.0/24", Protocol: "bgp", Table: 100},
		{Destination: "64:ff9b::/96", Type: "unreachable", Protocol: protocolName(64), Table: 254},
	}
	bgp := []string{"::/0", "2001:db8:1::/48", "192.0.2.0/24"}
	for _, c := range []struct {
		prefix, protocol, table string
		kernel, bgp             []string
	}{
		{"", "", "", []string{"::/0", "2001:db8:1::/64", "192.0.2.0/24", "64:ff9b::/96"}, []string{"::/0", "2001:db8:1::/48", "192.0.2.0/24"}},
		{"2001:db8::/32", "", "", []string{"2001:db8:1::/64"}, []string{"2001:db8:1::/48"}},
		{"::/0", "", "", []string{"::/0", "2001:db8:1::/64", "64:ff9b::/96"}, []string{"::/0", "2001:db8:1::/48"}},
		{"0.0.0.0/0", "bgp", "all", []string{"198.51.100.0/24"}, []string{"192.0.2.0/24"}},
		{"", "kernel", "local", []string{"2001:db8:1::1/128"}, nil},
		{"", "static", "254", []string{"192.0.2.0/24"}, nil},
		// A protocol can be given by its number.
		{"", "4", "", []string{"192.0.2.0/24"}, nil},
		{"0.0.0.0/0", "186", "all", []string{"198.51.100.0/24"}, []string{"192.0.2.0/24"}},
		// The routes to the NAT64 prefixes have the protocol nat64, number 64.
		{"", "nat64", "", []string{"64:ff9b::/96"}, nil},
		{"", "64", "", []string{"64:ff9b::/96"}, nil},
		{"192.0.2.1/32", "", "", nil, nil},
	} {
		f, err := NewFilter(c.prefix, c.protocol, c.table)
		if err != nil {
			t.Fatal(err)
		}
		var gotKernel, gotBGP []string
		for _, r := range f.Kernel(kernel) {
			gotKernel = append(gotKernel, r.Destination)
		}
		if f.WantsBGP() {
			for _, r := range bgp {
				if f.Within(r) {
					gotBGP = append(gotBGP, r)
				}
			}
		}
		if strings.Join(gotKernel, " ") != strings.Join(c.kernel, " ") || strings.Join(gotBGP, " ") != strings.Join(c.bgp, " ") {
			t.Errorf("%q %q %q: kernel %v, bgp %v; want %v, %v", c.prefix, c.protocol, c.table, gotKernel, gotBGP, c.kernel, c.bgp)
		}
	}
}

// NewFilter refuses values that no route can have.
func TestFilterRefusals(t *testing.T) {
	for _, c := range []struct{ prefix, protocol, table, want string }{
		{"2001:db8::", "", "", `prefix "2001:db8::" is no address range`},
		{"", "frr", "", `protocol "frr" is none the kernel names`},
		{"", "", "mine", `table "mine" is none of main, local, default and all`},
	} {
		if _, err := NewFilter(c.prefix, c.protocol, c.table); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
