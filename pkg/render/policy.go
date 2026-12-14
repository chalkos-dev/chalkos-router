package render

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// Policy routing: the PolicyRoute documents' rules mark the packets they match in the chain
// policy-routing of the firewall, a mark per target table, and a rule of the kernel per mark sends
// the marked packets to the table. networkd keeps the kernel's rules and the NextHops' tables:
// router-networkd renders the rules and each NextHop table's unreachable default routes into the
// Network of lo, which never goes down, and the default route through a next hop into the Network
// of the next hop's link, which networkd adds again each time the link comes up.

const (
	// policyMarkMask are the bits of the packet mark that say a packet's target; Kubernetes,
	// which never shares an image with the router flavor, takes single bits outside them.
	policyMarkMask = 0x00ff0000
	// policyMarkShift places a target's number in the mask.
	policyMarkShift = 16
	// probeDiverted is set, outside the mask, in the packet mark of a connection's first packet
	// whose target router-probe took off, so the pass with a VRF's device meets no rule again.
	probeDiverted = 0x01000000
	// policyRulePriority places the kernel's rules of the targets before the l3mdev rule of the
	// VRFs, 1000, so that a policy sends traffic into and out of a VRF.
	policyRulePriority = 900
	// policyUnit names the Network that holds the rules and the unreachable defaults when no
	// Network of the config matches lo.
	policyUnit = "00-policy-routing"
	// connChose is set in the mark of a connection that the chain saw and no rule routed; its other
	// bits are the table of the NextHop that routes its replies, or 0. A rule keeps its target's
	// table, below the bit, as the mark of the connection it routes.
	connChose = 0x80000000
	// localZone is the zone of a PolicyRoute's in that is the router itself, whose own traffic the
	// route chain output-routing routes.
	localZone = "local"
)

// routeTarget is a table the PolicyRoute documents or a NextHop's replies send traffic to, the mark
// that sends it, and whether a rule targets it.
type routeTarget struct {
	table uint32
	mark  uint32
	ruled bool
}

// policyTargets gives each distinct table of the PolicyRoute documents' targets and of the NextHops
// that route replies, sorted by number, its mark, (index+1)<<16; rules that name one table share
// it. Other NextHops that no rule names take no mark. It refuses more than 255 tables, which the
// mark's 8 bits cannot tell apart, naming the rule whose target is the 256th table, a table whose
// highest bit, connChose, a connection's mark keeps for itself, two NextHops that route the
// replies on one link and family or on a VRF's link, and the router's own traffic to a VRF.
func policyTargets(d derive.Model, t derive.PolicyTables) ([]routeTarget, error) {
	// tables tells whether a rule targets each table.
	tables := map[uint32]bool{}
	// past and pastRule name the rule whose target is the 256th table, if any.
	past, pastRule := "", -1
	for _, p := range d.PolicyRoutes {
		for i, r := range p.Spec.Rules {
			if fromRouter(p) {
				vrf, err := targetVRF(d, t, r)
				if err != nil {
					return nil, render.Within(fmt.Sprintf("PolicyRoute %s rule %d", p.Name, i+1), err)
				}
				if vrf != derive.DefaultVRF {
					return nil, refusals.Errorf("PolicyRoute", p.Name, fmt.Sprintf("spec.rules[%d].to", i), "the router's own traffic would leave through VRF %s, whose replies the sockets outside it do not take; send it to a target outside the VRFs", vrf)
				}
			}
			table, err := t.Table(r)
			if err != nil {
				return nil, render.Within(fmt.Sprintf("PolicyRoute %s rule %d", p.Name, i+1), err)
			}
			if table&connChose != 0 {
				return nil, refusals.Errorf("PolicyRoute", p.Name, fmt.Sprintf("spec.rules[%d].to", i), "the rule sends traffic to table %d, whose highest bit the connections' marks keep for themselves; send it to a table below 2147483648", table)
			}
			if !tables[table] && len(tables) == 255 && pastRule < 0 {
				past, pastRule = p.Name, i
			}
			tables[table] = true
		}
	}
	if pastRule >= 0 {
		return nil, refusals.Errorf("PolicyRoute", past, fmt.Sprintf("spec.rules[%d].to", pastRule), "the PolicyRoute documents send traffic to %d tables, more than the 255 their marks tell apart", len(tables))
	}
	replying := map[string]string{}
	for _, h := range t.Hops {
		if !h.RouteReplies {
			continue
		}
		if h.Table&connChose != 0 {
			return nil, refusals.Errorf("NextHop", h.Name, "spec.table", "the NextHop routes replies with table %d, whose highest bit the connections' marks keep for themselves; take a table below 2147483648", h.Table)
		}
		on := h.Link + " " + family(h.Address)
		if other, ok := replying[on]; ok {
			return nil, refusals.Errorf("NextHop", h.Name, "spec.routeReplies", "NextHop %s routes the replies of the connections on %s of its family already; let one NextHop route them", other, h.Link)
		}
		replying[on] = h.Name
		vrf, err := d.Membership.LinkVRF(h.Link)
		if err != nil {
			return nil, render.Within("NextHop "+h.Name, err)
		}
		if vrf != derive.DefaultVRF {
			return nil, refusals.Errorf("NextHop", h.Name, "spec.routeReplies", "the NextHop's link %s is in VRF %s, whose connections a mark would send past the VRF's rule; route the replies of links outside the VRFs", h.Link, vrf)
		}
		if _, ok := tables[h.Table]; !ok {
			if len(tables) == 255 {
				return nil, refusals.Errorf("NextHop", h.Name, "spec.routeReplies", "the PolicyRoute documents and the NextHops that route replies send traffic to more than the 255 tables their marks tell apart")
			}
			tables[h.Table] = false
		}
	}
	targets := make([]routeTarget, 0, len(tables))
	for i, table := range slices.Sorted(maps.Keys(tables)) {
		targets = append(targets, routeTarget{table: table, mark: uint32(i+1) << policyMarkShift, ruled: tables[table]})
	}
	return targets, nil
}

// targetVRF is the VRF a rule's target sends traffic into: its VRF, its NextHop link's VRF, or
// DefaultVRF for a table.
func targetVRF(d derive.Model, t derive.PolicyTables, r derive.PolicyRule) (string, error) {
	to := r.To
	switch {
	case to.VRF != nil:
		return *to.VRF, nil
	case to.NextHop != nil:
		h, err := render.MustGet(t.NextHops, "NextHop", *to.NextHop)
		if err != nil {
			return "", err
		}
		return d.Membership.LinkVRF(h.Link)
	}
	return derive.DefaultVRF, nil
}

// family is the nfproto of an address.
func family(a netip.Addr) string {
	if a.Is6() {
		return "ipv6"
	}
	return "ipv4"
}

// markOf is the mark of the table of a rule's target among the targets.
func markOf(targets []routeTarget, table uint32) uint32 {
	for _, t := range targets {
		if t.table == table {
			return t.mark
		}
	}
	return 0
}

// policyLines are the lines of the chain policy-routing. A packet another pass marked keeps its
// mark, and so, on a VRF device's pass, does one whose target router-probe took off. A packet of
// a connection whose first packet a rule routed takes that rule's target again in the original
// direction, a reply to a connection that came in on the link of a NextHop that routes replies
// takes the NextHop's, and other replies take no mark. A connection with a mark
// takes no mark past its first packet, also while conntrack still calls it new for want of a
// reply; only the second pass of the first packet, with a VRF's device, before conntrack confirmed
// the connection, meets the rules again. A connection opened before the chain existed has no mark and meets the rules once. A
// new connection keeps connChose, with the table of the NextHop that routes the replies on its
// link and family, if any; connChose is set only on a connection without a mark, so the VRF
// device's pass keeps the link's NextHop. A packet to an address of the router in the VRF of its
// link takes no mark; the line follows the NextHops' replies, as a port forward's packets are
// still to an address of the router before DNAT. Then each rule of each PolicyRoute document in
// order marks the packets it matches with the mark of its target, keeps the target's table as the
// connection's mark, and ends the chain, counting them. A document's in matches the links
// themselves, the pass whose mark the routing decision after the VRF's pass keeps.
//
// The connection's mark is the target's table, not its packet mark, which a delivery that adds or
// removes a target renumbers: a connection keeps its table, and one whose table no rule targets
// any longer takes the main table. Nothing else on the router marks connections.
//
// The kernel puts the local routes of a VRF's links and device into the VRF's table, where the
// rule of the local table at priority 0 does not see them, and a mark's rule at 900 would send
// the packet past the VRF's rule at 1000. fib without iif looks the address up in the table of
// the VRF of the packet's link, on the link's pass and on the VRF device's alike; with iif it
// would find local only an address of that very link.
func (f *firewall) policyLines(d derive.Model) ([]string, error) {
	lines := []string{fmt.Sprintf("meta mark & 0x%08x != 0 return", policyMarkMask)}
	if len(f.vrfDevices) > 0 && slices.ContainsFunc(f.tables.Hops, func(h derive.NextHop) bool { return len(h.Probes) > 0 }) {
		lines = append(lines, fmt.Sprintf("iifname %s meta mark & 0x%08x != 0 return", interfaceSet(f.vrfDevices), probeDiverted))
	}
	var replying []string
	for _, h := range f.tables.Hops {
		if h.RouteReplies {
			replying = append(replying, fmt.Sprintf("meta nfproto %s iifname %s counter ct mark set 0x%08x comment %q", family(h.Address), interfaceSet(f.withDevices([]string{h.Link})), h.Table|connChose, h.Name+" replies"))
		}
	}
	if m := f.originalMarks(); m != "" {
		lines = append(lines, "ct direction original meta mark set "+m+" return")
	}
	if m := f.replyMarks(); m != "" {
		lines = append(lines, "ct direction reply meta mark set "+m+" return")
	}
	lines = append(lines, "ct direction reply return")
	if len(f.vrfDevices) > 0 {
		lines = append(lines, "iifname != "+interfaceSet(f.vrfDevices)+" ct mark != 0 return", "ct status confirmed ct mark != 0 return")
	} else {
		lines = append(lines, "ct mark != 0 return")
	}
	lines = append(lines, fmt.Sprintf("ct mark 0 ct mark set 0x%08x", connChose))
	lines = append(lines, replying...)
	lines = append(lines, "fib daddr type local return")
	rules, err := f.policyRuleLines(slices.DeleteFunc(slices.Clone(d.PolicyRoutes), fromRouter))
	if err != nil {
		return nil, err
	}
	return append(lines, rules...), nil
}

// outputLines are the lines of the route chain output-routing, which routes the router's own
// packets again when it changes their mark: the replies of a NextHop that routes replies, the later
// packets of a connection whose table a rule of any document targets, and, with PolicyRoute
// documents from local, the rules of those documents for the first packet of the router's own
// connections, which conntrack has not confirmed yet, except the probes of router-probe; a later
// packet, of a connection opened before the chain too, keeps its path. A packet from a socket in a
// VRF passes output with the VRF's device, untracked, then with the link; neither pass meets the
// rules, whose mark would send it past the VRF's rule.
func (f *firewall) outputLines(d derive.Model) ([]string, error) {
	local := slices.DeleteFunc(slices.Clone(d.PolicyRoutes), func(p derive.Named[derive.PolicyRouteSpec]) bool { return !fromRouter(p) })
	replies, originals := f.replyMarks(), f.originalMarks()
	if replies == "" && originals == "" {
		return nil, nil
	}
	lines := []string{fmt.Sprintf("meta mark & 0x%08x != 0 return", policyMarkMask)}
	if replies != "" {
		lines = append(lines, "ct direction reply meta mark set "+replies+" return")
	}
	if len(local) > 0 {
		vrfs := slices.Clone(f.vrfDevices)
		for _, v := range f.vrfDevices {
			links, err := f.vrfLinks(d, v)
			if err != nil {
				return nil, err
			}
			for _, l := range links {
				vrfs = appendNew(vrfs, l)
			}
		}
		if len(vrfs) > 0 {
			lines = append(lines, "oifname "+interfaceSet(vrfs)+" return")
		}
	}
	if originals != "" {
		lines = append(lines, "ct direction original meta mark set "+originals+" return")
	}
	if len(local) == 0 {
		return lines, nil
	}
	lines = append(lines, "ct state != new return", "ct status confirmed return", "fib daddr type local return")
	lines = append(lines, f.probeLines()...)
	rules, err := f.policyRuleLines(local)
	if err != nil {
		return nil, err
	}
	return append(lines, rules...), nil
}

// probeLines end output-routing for the probes of router-probe, a line per family with probe
// addresses, so the main table's route through their next hop takes them and no rule from local
// sends them through another uplink.
func (f *firewall) probeLines() []string {
	var v4, v6 []string
	for _, h := range f.tables.Hops {
		for _, a := range h.Probes {
			if a.Is6() {
				v6 = append(v6, a.String())
			} else {
				v4 = append(v4, a.String())
			}
		}
	}
	var lines []string
	if len(v4) > 0 {
		lines = append(lines, "ip daddr "+set(v4)+" return")
	}
	if len(v6) > 0 {
		lines = append(lines, "ip6 daddr "+set(v6)+" return")
	}
	return lines
}

// fromRouter tells whether a PolicyRoute routes the router's own traffic.
func fromRouter(p derive.Named[derive.PolicyRouteSpec]) bool {
	return p.Spec.In != nil && p.Spec.In.Zone != nil && *p.Spec.In.Zone == localZone
}

// policyRuleLines are the lines of the documents' rules in order: each marks the packets it
// matches with the mark of its target, keeps the target's table as the connection's mark, and ends
// the chain, counting them.
func (f *firewall) policyRuleLines(docs []derive.Named[derive.PolicyRouteSpec]) ([]string, error) {
	var lines []string
	for _, p := range docs {
		head, err := f.policyHead(p)
		if err != nil {
			return nil, err
		}
		for i, r := range p.Spec.Rules {
			what := fmt.Sprintf("PolicyRoute %s rule %d", p.Name, i+1)
			matches, err := f.policyMatches(r)
			if err != nil {
				return nil, render.Within(what, err)
			}
			table, err := f.tables.Table(r)
			if err != nil {
				return nil, render.Within(what, err)
			}
			mark := markOf(f.targets, table)
			set := fmt.Sprintf("counter meta mark set meta mark & 0x%08x | 0x%08x ct mark set 0x%08x return comment %q", ^uint32(policyMarkMask), mark, table, fmt.Sprintf("%s %d", p.Name, i+1))
			for _, m := range matches {
				lines = append(lines, joinWords(head, m, set))
			}
		}
	}
	return lines, nil
}

// policyHead matches where a PolicyRoute's traffic comes in, as prerouting sees it: the links of
// its zone, its interfaces or, without in or from local, every packet. It guards a zone of no
// link, whose empty set nftables would not load.
func (f *firewall) policyHead(p derive.Named[derive.PolicyRouteSpec]) (string, error) {
	what := "PolicyRoute " + p.Name
	in := p.Spec.In
	switch {
	case in == nil || fromRouter(p):
		return "", nil
	case in.Zone != nil:
		z, err := render.MustGet(f.zones, "FirewallZone", *in.Zone)
		if err != nil {
			return "", render.Within(what, err)
		}
		if len(z.links) == 0 {
			return "", render.InternalErrorf("%s: the zone %s holds no link", what, *in.Zone)
		}
		return "iifname " + interfaceSet(z.links), nil
	default:
		if err := checkInterfaces(what, in.Interfaces); err != nil {
			return "", err
		}
		return "iifname " + interfaceSet(f.withDevices(in.Interfaces)), nil
	}
}

// policyMatches are a rule's matches, one per family as a firewall rule's, with its DSCP values
// in front, which nftables matches in each family by its own word. A rule with a next hop matches
// the NextHop's family alone. The kind's rules check that the match has a term, that it leaves a
// family, and that the NextHop's family is one the match leaves.
func (f *firewall) policyMatches(r derive.PolicyRule) ([]string, error) {
	m := r.Match
	fr := derive.FirewallRule{TrafficMatch: m.TrafficMatch}
	if name := r.To.NextHop; name != nil {
		h, err := render.MustGet(f.tables.NextHops, "NextHop", *name)
		if err != nil {
			return nil, err
		}
		fam := derive.FamilyOf(h.Address)
		fr.Family = &fam
	}
	dscp := make([]string, len(m.DSCP))
	for i, v := range m.DSCP {
		dscp[i] = strconv.Itoa(v)
	}
	matches, err := f.matchLines(fr)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, fm := range matches {
		if len(dscp) == 0 {
			out = append(out, fm.match)
			continue
		}
		families := []derive.Family{fm.family}
		if fm.family == "" {
			families = []derive.Family{derive.IPv4, derive.IPv6}
		}
		for _, fam := range families {
			rest := strings.TrimPrefix(fm.match, "meta nfproto "+string(fam))
			out = append(out, joinWords(familyWords[fam]+" dscp "+set(dscp), strings.TrimSpace(rest)))
		}
	}
	return out, nil
}

// withPolicyRoutes is docs with the kernel's rules of the PolicyRoute targets, every NextHop
// table's unreachable defaults and an unreachable route of each probe address in the Network of lo,
// and each NextHop's default route and the routes of its probe addresses through it in its link's
// Network. A NextHop that no rule names gets its table too, so the units do not depend on the
// rules. A Network that matches lo or the link alone by Name= takes them; without one for lo, a
// Network 00-policy-routing holds them. It refuses a NextHop link no Network matches, a Network
// that may match it or lo by other [Match] keys or matches other links too, and a Network document
// named 00-policy-routing. Without PolicyRoute and NextHop documents it changes nothing.
func withPolicyRoutes(d derive.Model, docs map[string]any) (map[string]any, error) {
	tables, err := d.PolicyTables()
	if err != nil {
		return nil, err
	}
	targets, err := policyTargets(d, tables)
	if err != nil || len(targets) == 0 && len(tables.Hops) == 0 {
		return docs, err
	}
	units, err := d.Units()
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(units, func(u derive.Unit) bool { return u.Name == policyUnit }) {
		return nil, refusals.Errorf("Network", policyUnit, "metadata.name", "Network %s takes the name of the policy routing's unit; rename the document", policyUnit)
	}
	networks, _ := docs["Network"].([]any)
	networks = slices.Clone(networks)
	// add appends the sections, if any, to the key of the Network document of that name.
	add := func(name, key string, sections []any) {
		if len(sections) == 0 {
			return
		}
		for i, n := range networks {
			doc, _ := n.(map[string]any)
			if got, _ := render.DocumentName("Network", doc); got == name {
				networks[i] = withSections(doc, key, sections)
				return
			}
		}
	}
	var rules, unreachable []any
	for _, t := range targets {
		rules = append(rules, map[string]any{
			"firewallMark": fmt.Sprintf("0x%x/0x%x", t.mark, policyMarkMask),
			"table":        number(t.table),
			"priority":     json.Number(strconv.Itoa(policyRulePriority)),
			"family":       "both",
		})
	}
	for _, h := range tables.Hops {
		unreachable = append(unreachable, unreachableDefaults(h.Table)...)
		// A probe address loses its route through the next hop while the link is down; this keeps
		// its probes from answering through another uplink then.
		for _, a := range h.Probes {
			unreachable = append(unreachable, map[string]any{
				"type":        "unreachable",
				"destination": netip.PrefixFrom(a, a.BitLen()).String(),
				"metric":      json.Number(vrfDefaultMetric),
			})
		}
	}
	lo, err := loNetwork(units)
	if err != nil {
		return nil, render.Within(policyDocuments(d), err)
	}
	if lo == "" {
		spec := map[string]any{"match": map[string]any{"name": "lo"}}
		if len(rules) > 0 {
			spec["routingPolicyRule"] = rules
		}
		if len(unreachable) > 0 {
			spec["route"] = unreachable
		}
		networks = append(networks, map[string]any{"metadata": map[string]any{"name": policyUnit}, "spec": spec})
	} else {
		add(lo, "routingPolicyRule", rules)
		add(lo, "route", unreachable)
	}
	for _, h := range tables.Hops {
		link, err := soleNetwork(units, h.Link, "NextHop", h.Name, "spec.interface")
		if err != nil {
			return nil, render.Within("NextHop "+h.Name, err)
		}
		if link == "" {
			return nil, refusals.Errorf("NextHop", h.Name, "spec.interface", "NextHop %s is on %s, which no Network document names; give the link one, which gets the next hop's route", h.Name, h.Link)
		}
		routes := []any{map[string]any{
			"gateway": h.Address.String(),
			"table":   number(h.Table),
		}}
		if len(h.Probes) > 0 {
			vrf, err := d.Membership.LinkVRF(h.Link)
			if err != nil {
				return nil, err
			}
			if vrf != derive.DefaultVRF {
				return nil, refusals.Errorf("NextHop", h.Name, "spec.probe", "NextHop %s probes through %s, which is in VRF %s, whose table the probes' routes would go into; probe next hops on links outside the VRFs", h.Name, h.Link, vrf)
			}
		}
		for _, a := range h.Probes {
			routes = append(routes, map[string]any{
				"destination": netip.PrefixFrom(a, a.BitLen()).String(),
				"gateway":     h.Address.String(),
			})
		}
		add(link, "route", routes)
	}
	out := maps.Clone(docs)
	out["Network"] = networks
	return out, nil
}

// policyDocuments names the documents whose sections go into the Network of lo: the PolicyRoute
// documents with rules, whose targets' rules go there, and the NextHop documents, whose tables'
// unreachable defaults do, as "PolicyRoute a, b and NextHop c".
func policyDocuments(d derive.Model) string {
	var routes, hops []string
	for _, p := range d.PolicyRoutes {
		if len(p.Spec.Rules) > 0 {
			routes = append(routes, p.Name)
		}
	}
	for _, h := range d.NextHops {
		hops = append(hops, h.Name)
	}
	var parts []string
	if len(routes) > 0 {
		parts = append(parts, "PolicyRoute "+strings.Join(routes, ", "))
	}
	if len(hops) > 0 {
		parts = append(parts, "NextHop "+strings.Join(hops, ", "))
	}
	return strings.Join(parts, " and ")
}

// loNetwork is the Network that networkd picks for lo, "" when the policy-routing unit holds its
// sections. Without a Network that matches lo by Name= alone, that unit joins the units in
// networkd's order, so a Network of other [Match] keys refuses only when it sorts first, which it
// may shadow, or when its Name= matches lo. A device named lo is a VRF's of that name.
func loNetwork(units []derive.Unit) (string, error) {
	if slices.ContainsFunc(units, func(u derive.Unit) bool { return !u.Narrowed && u.Match.Matches("lo") }) {
		return soleNetwork(units, "lo", "VRF", "lo", "metadata.name")
	}
	own := derive.Unit{Name: policyUnit, Match: derive.NameMatch{Words: []derive.NameWord{{Glob: "lo", Text: "lo"}}}}
	units = append(slices.Clone(units), own)
	derive.SortUnits(units)
	if _, err := soleNetwork(units, "lo", "VRF", "lo", "metadata.name"); err != nil {
		return "", err
	}
	for _, u := range units {
		if u.Narrowed && len(u.Match.Words) > 0 && u.Match.Matches("lo") {
			return "", refusals.Errorf("Network", u.Name, "spec.match", "Network %s may match lo by other [Match] keys; name lo in a Network that its Name= alone matches", u.Name)
		}
	}
	return "", nil
}

// soleNetwork is the Network document networkd picks for the link, "" when none matches it. It
// refuses a VRF's device, as a refusal of the field path of the document kind/name that names the
// link, a Network that other [Match] keys may keep from the link, and one whose Name= may match
// other links, which would get what the link gets, both as refusals of the Network.
func soleNetwork(units []derive.Unit, link, kind, name, path string) (string, error) {
	cs := derive.Candidates(units, link)
	if len(cs) == 0 {
		return "", nil
	}
	u := cs[0]
	switch {
	case u.Device:
		return "", refusals.Errorf(kind, name, path, "%s is the device of VRF %s, which gets no next hop", link, link)
	case u.Narrowed:
		return "", refusals.Errorf("Network", u.Name, "spec.match", "Network %s may match %s by other [Match] keys; name %s in a Network that its Name= alone matches", u.Name, link, link)
	}
	for _, w := range u.Match.Positives() {
		if w.Glob != link {
			return "", refusals.Errorf("Network", u.Name, cmp.Or(w.Path, "spec.match"), "Network %s matches %s and other links, which would take its policy routing too; give %s a Network of its own", u.Name, link, link)
		}
	}
	return u.Name, nil
}

// withSections is a copy of the Network document doc with the sections after those of its key.
func withSections(doc map[string]any, key string, sections []any) map[string]any {
	spec, _ := doc["spec"].(map[string]any)
	spec = maps.Clone(spec)
	if spec == nil {
		spec = map[string]any{}
	}
	var have []any
	if v, ok := spec[key]; ok && v != nil {
		have = slices.Clone(render.OneOrMany(v))
	}
	spec[key] = append(have, sections...)
	out := maps.Clone(doc)
	out["spec"] = spec
	return out
}

// originalMarks maps the table a rule keeps as a connection's mark to the table's packet mark, or
// is empty without rules.
func (f *firewall) originalMarks() string {
	var originals []string
	for _, t := range f.targets {
		if t.ruled {
			originals = append(originals, fmt.Sprintf("0x%08x : 0x%08x", t.table, t.mark))
		}
	}
	if len(originals) == 0 {
		return ""
	}
	return "ct mark map { " + strings.Join(originals, ", ") + " }"
}

// replyMarks maps the mark of a connection that came in on the link of a NextHop that routes
// replies to the NextHop's packet mark, or is empty without such NextHops. The restores set the
// whole packet mark: nftables cannot merge a map's value into it, and nothing else on the router
// marks packets.
func (f *firewall) replyMarks() string {
	var replies []string
	for _, h := range f.tables.Hops {
		if h.RouteReplies {
			replies = append(replies, fmt.Sprintf("0x%08x : 0x%08x", h.Table|connChose, markOf(f.targets, h.Table)))
		}
	}
	if len(replies) == 0 {
		return ""
	}
	return "ct mark map { " + strings.Join(replies, ", ") + " }"
}
