package render

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

func TestExpandPolicy(t *testing.T) {
	const v4 = "192.0.2.0/24"
	const v6 = "2001:db8::/32"
	src := &derive.Addresses{CIDRs: ranges(v6, v4)}
	p := derive.Named[derive.PolicySpec]{Name: "edge", Spec: derive.PolicySpec{
		From: "wan", To: "local", Default: "reject",
		Rules: []derive.FirewallRule{
			{TrafficMatch: derive.TrafficMatch{Source: src, Protocol: new(derive.Protocol("tcp")), DestinationPorts: []derive.PortRange{"443"}}, Action: "accept", Log: true},
			{TrafficMatch: derive.TrafficMatch{Source: src, Destination: &derive.Addresses{Set: new("office")}}, Action: "drop"},
			{TrafficMatch: derive.TrafficMatch{Protocol: new(derive.Protocol("udp"))}, Action: "accept"},
		},
	}}
	chain, err := expandPolicy(p, map[string]derive.AddressSetSpec{"office": {Family: derive.IPv6}})
	if err != nil {
		t.Fatal(err)
	}
	if chain.name != "edge" || chain.from != "wan" || chain.to != "local" {
		t.Fatalf("chain = %+v", chain)
	}
	first := p.Spec.Rules[0]
	first.Family = new(derive.IPv4)
	first.Source = &derive.Addresses{CIDRs: ranges(v4)}
	second := first
	second.Family = new(derive.IPv6)
	second.Source = &derive.Addresses{CIDRs: ranges(v6)}
	third := p.Spec.Rules[1]
	third.Family = new(derive.IPv6)
	third.Source = second.Source
	want := []policyRule{
		{number: 1, FirewallRule: first},
		{number: 1, FirewallRule: second},
		{number: 2, FirewallRule: third},
		{number: 3, FirewallRule: p.Spec.Rules[2]},
		{FirewallRule: derive.FirewallRule{Action: "reject"}},
	}
	if !reflect.DeepEqual(chain.rules, want) {
		t.Errorf("rules = %+v, want %+v", chain.rules, want)
	}
	if !slices.Equal(src.CIDRs, ranges(v6, v4)) || p.Spec.Rules[0].Family != nil {
		t.Fatal("expansion modified the input")
	}
}

func TestEmptyPolicyDefault(t *testing.T) {
	p := derive.Named[derive.PolicySpec]{Name: "empty", Spec: derive.PolicySpec{Default: "drop"}}
	chain, err := expandPolicy(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(chain.rules, []policyRule{{FirewallRule: derive.FirewallRule{Action: "drop"}}}) {
		t.Errorf("rules = %+v", chain.rules)
	}
}

func TestMatchFamilies(t *testing.T) {
	for _, tc := range []struct {
		name  string
		match derive.TrafficMatch
		split bool
		want  []derive.Family
	}{
		{"IPv4", derive.TrafficMatch{Family: new(derive.IPv4)}, false, []derive.Family{derive.IPv4}},
		{"IPv6", derive.TrafficMatch{Family: new(derive.IPv6)}, false, []derive.Family{derive.IPv6}},
		{"ICMP", derive.TrafficMatch{Protocol: new(derive.Protocol("icmp"))}, false, []derive.Family{derive.IPv4}},
		{"ICMPv6", derive.TrafficMatch{Protocol: new(derive.Protocol("icmpv6"))}, false, []derive.Family{derive.IPv6}},
		{"DSCP", derive.TrafficMatch{}, true, []derive.Family{derive.IPv4, derive.IPv6}},
		{"disjoint endpoints", derive.TrafficMatch{Source: &derive.Addresses{CIDRs: ranges("192.0.2.0/24")}, Destination: &derive.Addresses{CIDRs: ranges("2001:db8::/32")}}, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matches, err := expandMatches(tc.match, nil, tc.split)
			if err != nil {
				t.Fatal(err)
			}
			var got []derive.Family
			for _, m := range matches {
				if m.Family == nil {
					t.Fatal("unexpected family-neutral match")
				}
				got = append(got, *m.Family)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("families = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPolicyRuleErrorLocation(t *testing.T) {
	missing := &derive.Addresses{Set: new("missing")}
	for side, m := range map[string]derive.TrafficMatch{"source": {Source: missing}, "destination": {Destination: missing}} {
		p := derive.Named[derive.PolicySpec]{Name: "edge", Spec: derive.PolicySpec{Rules: []derive.FirewallRule{
			{TrafficMatch: derive.TrafficMatch{Source: &derive.Addresses{CIDRs: ranges("192.0.2.0/24", "2001:db8::/32")}}, Action: "accept"},
			{TrafficMatch: m, Action: "drop"},
		}}}
		chain, err := expandPolicy(p, nil)
		want := "internal error: FirewallPolicy edge rule 2: " + side + `: the input holds no AddressSet "missing"`
		if err == nil || !strings.HasPrefix(err.Error(), want) || len(chain.rules) != 0 {
			t.Errorf("%s: rules = %v, err = %v", side, chain.rules, err)
		}
	}
}
