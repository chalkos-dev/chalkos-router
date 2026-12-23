// The comments // --8<-- mark the section the docs include.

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

// Policy routing: in the firewall's chain policy-routing, the rules of the PolicyRoute documents
// mark the packets they match. There is one mark per target table, and for each mark a kernel rule
// that sends the packets to that table.
//
// networkd manages the kernel's rules and the tables of the NextHops. router-networkd renders the
// rules and the unreachable default routes of each NextHop's table into the Network of lo, which
// never goes down. The default route through a next hop is in the Network of the next hop's link,
// so networkd adds it again each time the link comes up.

// --8<-- [start:marks]
const (
	// policyMarkMask are the bits of the packet mark that contain a packet's target. Kubernetes
	// uses single bits outside them, although it never shares an image with the router flavor.
	policyMarkMask = 0x00ff0000
	// policyMarkShift is the position of a target's number in the mask.
	policyMarkShift = 16
	// probeDiverted is set, outside the mask, in the packet mark of a connection's first packet if
	// router-probe has removed its target. The pass with a VRF's device then does not apply the
	// rules again.
	probeDiverted = 0x01000000
	// policyRulePriority puts the kernel's rules for the targets before the VRFs' l3mdev rule at
	// 1000, so that a policy can send traffic into and out of a VRF.
	policyRulePriority = 900
	// policyUnit is the Network with the rules and the unreachable defaults, if no Network of the
	// config matches lo.
	policyUnit = "00-policy-routing"
	// connChose is set in the mark of a connection that the chain has seen but no rule has routed.
	// The other bits are the table of the NextHop that routes its replies, or 0. For a connection
	// that a rule has routed, the mark is the target's table, without this bit.
	connChose = 0x80000000
	// localZone is the zone in a PolicyRoute's in that stands for the router itself. Its own
	// traffic is routed by the route chain output-routing.
	localZone = "local"
)

// --8<-- [end:marks]

// routeTarget is a table to which the PolicyRoute documents or a NextHop's replies send traffic,
// with its mark and whether a rule targets it.
type routeTarget struct {
	table uint32
	mark  uint32
	ruled bool
}

// policyTargets returns the distinct tables of the PolicyRoute documents' targets and of the
// NextHops that route replies, sorted by number. Each has the mark (index+1)<<16, which all rules
// with the same table share. Other NextHops without a rule get no mark. policyTargets refuses:
//
//   - more than 255 tables, which the mark's 8 bits cannot distinguish. The refusal is for the rule
//     whose target is the 256th table.
//   - a table with the highest bit, connChose, which is reserved in a connection's mark.
//   - two NextHops that route the replies on the same link and family, or one on a VRF's link.
//   - the router's own traffic to a VRF.
func policyTargets(d derive.Model, t derive.PolicyTables) ([]routeTarget, error) {
	// tables tells for each table whether a rule targets it.
	tables := map[uint32]bool{}
	// past and pastRule are the document and the rule whose target is the 256th table, if any.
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

// targetVRF returns the VRF into which a rule's target sends traffic: the target's VRF, the VRF of
// its NextHop's link, or DefaultVRF for a table.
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

// family returns the nfproto of an address.
func family(a netip.Addr) string {
	if a.Is6() {
		return "ipv6"
	}
	return "ipv4"
}

// markOf returns the mark of the given table in targets.
func markOf(targets []routeTarget, table uint32) uint32 {
	for _, t := range targets {
		if t.table == table {
			return t.mark
		}
	}
	return 0
}

// policyLines returns the lines of the chain policy-routing, in this order:
//
//   - A packet that is already marked keeps its mark. The pass with a VRF's device also ends here for
//     a packet whose target router-probe has removed.
//   - A packet of a connection that a rule has routed gets that rule's target again in the original
//     direction. A reply to a connection that arrived on the link of a NextHop that routes replies
//     gets the NextHop's target. Other replies get no mark.
//   - Later packets of a connection that has a mark get no packet mark, even while conntrack still
//     calls it new because there was no reply. Only the first packet's second pass, with a VRF's
//     device, continues to the rules, because conntrack has not confirmed the connection yet. A
//     connection that is older than the chain has no mark, so the rules apply to it once.
//   - A new connection gets the mark connChose. If a NextHop routes the replies on its link and
//     family, that NextHop's table is added. connChose is only set on a connection without a mark, so
//     the pass with the VRF's device keeps the link's NextHop.
//   - A packet to an address of the router in the VRF of its link gets no mark. This line comes after
//     the NextHops' replies, because before DNAT the packets of a port forward are still addressed to
//     the router.
//   - The rules of the PolicyRoute documents follow in order. Each counts and marks the packets it
//     matches, stores the target's table as the connection's mark and ends the chain. A document's in
//     matches the links themselves, so the mark is set in the first pass. The routing decision after
//     the VRF's pass uses it.
//
// The connection's mark is the target's table and not its packet mark, because the packet marks
// change when a delivery adds or removes a target. A connection therefore keeps its table. If no
// rule targets that table any more, it uses the main table. Nothing else on the router sets
// connection marks.
//
// The kernel puts the local routes of a VRF's links and device into the VRF's table, where the rule
// for the local table at priority 0 does not find them. A mark's rule at 900 would then route the
// packet before the VRF's rule at 1000. fib without iif looks up the address in the table of the
// VRF of the packet's link, in both passes. With iif, it would only accept addresses of that link
// as local.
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

// outputLines returns the lines of the route chain output-routing. The kernel routes the router's
// own packets again if this chain changes their mark. It marks:
//
//   - the replies for a NextHop that routes replies.
//   - later packets of a connection whose table a rule of any document targets.
//   - the first packet of the router's own connections, by the rules of the PolicyRoute documents from
//     local. conntrack has not confirmed these connections yet. The probes of router-probe are
//     excluded. Later packets keep their path, also those of connections that are older than the
//     chain.
//
// A packet from a socket in a VRF passes output twice, first with the VRF's device, untracked, and
// then with the link. The rules apply to neither pass, because a mark would route the packet before
// the VRF's rule.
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

// probeLines end output-routing for the probes of router-probe, with a line per family that has
// probe addresses. The probes then use the main table's route through their next hop, and no rule
// from local sends them through another uplink.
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

// fromRouter reports whether a PolicyRoute applies to the router's own traffic.
func fromRouter(p derive.Named[derive.PolicyRouteSpec]) bool {
	return p.Spec.In != nil && p.Spec.In.Zone != nil && *p.Spec.In.Zone == localZone
}

// policyRuleLines returns the lines of the documents' rules in order. Each counts the packets it
// matches, sets their mark to that of its target, stores the target's table as the connection's
// mark and ends the chain.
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

// policyHead returns the match for where a PolicyRoute's traffic arrives, as prerouting sees it:
// the links of its zone, its interfaces, or every packet without in or with from local. A zone
// without links is an internal error, because nftables would not load its empty set.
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

// policyMatches returns a rule's matches, one per family like for a firewall rule. DSCP values come
// first, because nftables has a separate keyword for them in each family. A rule with a next hop
// only matches the NextHop's family. The kind's rules check that the match has a term, that at
// least one family remains, and that the NextHop's family is one of them.
func (f *firewall) policyMatches(r derive.PolicyRule) ([]string, error) {
	m := r.Match
	match := m.TrafficMatch
	if name := r.To.NextHop; name != nil {
		h, err := render.MustGet(f.tables.NextHops, "NextHop", *name)
		if err != nil {
			return nil, err
		}
		fam := derive.FamilyOf(h.Address)
		match.Family = &fam
	}
	dscp := make([]string, len(m.DSCP))
	for i, v := range m.DSCP {
		dscp[i] = strconv.Itoa(v)
	}
	matches, err := expandMatches(match, f.sets, len(dscp) > 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matches {
		out = append(out, matchLine(m, nil, dscp))
	}
	return out, nil
}

// withPolicyRoutes returns docs with the units for policy routing. The Network of lo gets the
// kernel's rules for the PolicyRoute targets, the unreachable defaults of every NextHop's table and
// an unreachable route for each probe address. The Network of each NextHop's link gets the default
// route through the next hop and the routes to its probe addresses. A NextHop without a rule also
// gets its table, so the units do not depend on the rules.
//
// The sections go into a Network whose Name= only matches lo or the link. If there is none for lo,
// they go into a new Network 00-policy-routing. withPolicyRoutes refuses:
//
//   - a NextHop's link that no Network matches,
//   - a Network that may match the link or lo by other [Match] keys, or that also matches other links,
//   - a Network document named 00-policy-routing.
//
// Without PolicyRoute and NextHop documents, it changes nothing.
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
	// add appends the sections, if any, to the key of the Network document with the given name.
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
		// While the link is down, a probe address has no route through the next hop. This route
		// then prevents its probes from being answered through another uplink.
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

// policyDocuments names the documents whose sections go into the Network of lo, as "PolicyRoute a,
// b and NextHop c". These are the PolicyRoute documents with rules, because of the rules for their
// targets, and the NextHop documents, because of their tables' unreachable defaults.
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

// loNetwork returns the Network that networkd uses for lo, or "" if the policy-routing unit is
// needed for its sections. That unit is needed if no Network matches lo by Name= only. It is then
// added to the units in networkd's order. A Network with other [Match] keys is therefore only
// refused if it sorts first and may match lo before the unit, or if its Name= matches lo. If a
// device named lo is refused, it belongs to a VRF with that name.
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

// soleNetwork returns the Network document that networkd uses for the link, or "" if none matches
// it. It refuses:
//
//   - a VRF's device, as a refusal for the field path of the document kind/name that contains the link,
//   - a Network whose other [Match] keys may not match the link, as a refusal for the Network,
//   - a Network whose Name= may match other links, which would get the same settings, also as a refusal
//     for the Network.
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

// withSections returns a copy of the Network document doc with the sections added after the
// existing ones of the key.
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

// originalMarks returns the map from the table that a rule stores as a connection's mark to the
// table's packet mark. It is empty without rules.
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

// replyMarks returns the map from the mark of a connection that arrived on the link of a NextHop
// that routes replies to the NextHop's packet mark. It is empty without such NextHops. The lines
// that use these maps set the whole packet mark, because nftables cannot combine a map's value with
// the existing mark. Nothing else on the router marks packets.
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
