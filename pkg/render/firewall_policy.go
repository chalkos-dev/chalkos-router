package render

import (
	"fmt"
	"net/netip"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
)

// A policyChain has its zones and the numbers of the source rules. A rule that is expanded into
// both families keeps the same number in the log.
type policyChain struct {
	name, from, to string
	rules          []policyRule
}

type policyRule struct {
	number int // one-based, or zero for the final default verdict
	derive.FirewallRule
}

func expandPolicy(p derive.Named[derive.PolicySpec], sets map[string]derive.AddressSetSpec) (policyChain, error) {
	chain := policyChain{name: p.Name, from: p.Spec.From, to: p.Spec.To}
	for i, rule := range p.Spec.Rules {
		matches, err := expandMatches(rule.TrafficMatch, sets, false)
		if err != nil {
			return policyChain{}, render.Within(fmt.Sprintf("FirewallPolicy %s rule %d", p.Name, i+1), err)
		}
		for _, match := range matches {
			rule.TrafficMatch = match
			chain.rules = append(chain.rules, policyRule{number: i + 1, FirewallRule: rule})
		}
	}
	chain.rules = append(chain.rules, policyRule{FirewallRule: derive.FirewallRule{Action: p.Spec.Default}})
	return chain, nil
}

// expandMatches resolves address sets and determines the families that both endpoints, the protocol
// and the explicit family allow. A match for both families stays one match, unless the caller needs
// separate headers for DSCP.
func expandMatches(m derive.TrafficMatch, sets map[string]derive.AddressSetSpec, separateFamilies bool) ([]derive.TrafficMatch, error) {
	family := m.Family
	if m.Protocol != nil && (*m.Protocol == "icmp" || *m.Protocol == "icmpv6") {
		f := derive.IPv4
		if *m.Protocol == "icmpv6" {
			f = derive.IPv6
		}
		if family != nil && *family != f {
			return nil, nil
		}
		family = &f
	}
	if family == nil && m.Source == nil && m.Destination == nil && !separateFamilies {
		return []derive.TrafficMatch{m}, nil
	}
	var matches []derive.TrafficMatch
	for _, fam := range []derive.Family{derive.IPv4, derive.IPv6} {
		if family != nil && *family != fam {
			continue
		}
		src, ok, err := addressesFor(fam, m.Source, sets)
		if err != nil {
			return nil, render.Within("source", err)
		}
		if !ok {
			continue
		}
		dst, ok, err := addressesFor(fam, m.Destination, sets)
		if err != nil {
			return nil, render.Within("destination", err)
		}
		if !ok {
			continue
		}
		match := m
		match.Family, match.Source, match.Destination = &fam, src, dst
		matches = append(matches, match)
	}
	return matches, nil
}

// addressesFor returns the addresses of a in the family fam. A nil endpoint matches every address.
// An endpoint that has no addresses in this family excludes the family.
func addressesFor(fam derive.Family, a *derive.Addresses, sets map[string]derive.AddressSetSpec) (*derive.Addresses, bool, error) {
	if a == nil {
		return nil, true, nil
	}
	if a.Set != nil {
		s, err := render.MustGet(sets, "AddressSet", *a.Set)
		return a, s.Family == fam, err
	}
	ranges := prefixesFor(fam, a.CIDRs)
	return &derive.Addresses{CIDRs: ranges}, len(ranges) > 0, nil
}

func prefixesFor(fam derive.Family, ranges []netip.Prefix) []netip.Prefix {
	var mine []netip.Prefix
	for _, p := range ranges {
		if derive.FamilyOf(p.Addr()) == fam {
			mine = append(mine, p)
		}
	}
	return mine
}
