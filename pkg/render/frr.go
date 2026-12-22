package render

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	frrrender "github.com/chalkos-dev/chalkos-router/pkg/frr/render"
	"github.com/chalkos-dev/chalkos-router/pkg/vrrp/track"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// These are the names in frr.conf for what the documents declare. Each kind has its own prefix,
// like frrrender.PeerGroupPrefix for a BGPPeer's peer group. A peer group named after a BGPPeer
// therefore cannot have the name of an interface or of another list.
const (
	prefixListPrefix = "pl-"
	communityPrefix  = "cl-"
	policyPrefix     = "rp-"
	// acceptAll is the route-map for a family of a peer without a policy.
	acceptAll = "accept-all"
	// bfdProfile has the BFD timers of the default VRF's BGP document. The profile of another VRF
	// is bfdProfile-<vrf>.
	bfdProfile = "router"
	// originatePrefix is for the route-map do-<list>, which sends a peer's default route while a
	// route in the PrefixList exists.
	originatePrefix = "do-"
	// trackPrefix is for the route-map track-<vrf>-<family>, through which an instance
	// redistributes the routes that its peers' defaults track. leakPrefix is for the route-map
	// leak-<vrf>-<family> of an import from a VRF that tracks routes of the family.
	trackPrefix = "track-"
	leakPrefix  = "leak-"
	// advertisePrefix and conditionPrefix are for the route-maps am-<peer>-<family> and
	// cm-<peer>-<family> of a peer family's conditional. The first selects its routes and the
	// second its condition.
	advertisePrefix = "am-"
	conditionPrefix = "cm-"
	// sourcePrefix is for the route-map src-<vrf>-<family>, which sets the source address of an
	// instance's routes.
	sourcePrefix = "src-"
	// trackedList is the name of the large-community list that matches trackedCommunity.
	trackedList = "router-tracked"
)

// trackedCommunity marks the routes that an instance only redistributes to track them. It is a
// large community of a private-use AS.
var trackedCommunity = derive.Community{Value: "4200000000:0:1", Large: true}

// FRR writes frr.conf to out. It contains:
//
//   - a BGP instance per BGP document and a peer group per BGPPeer,
//   - the PrefixList, CommunityList and RoutingPolicy documents as prefix-lists, community-lists and
//     route-maps,
//   - a BFD profile with each instance's timers,
//   - the interfaces and instances of the OSPF documents,
//   - the virtual routers of the VRRP documents on their links.
//
// A family with defaultOriginateWhen sends its default route while the instance has a route in the
// list. One with conditional sends the routes in its list while the instance has a route in the
// other list, or while it has none. Passwords and keys are placeholders, @secret_<secret>.<key>@,
// which frr.service replaces with its credentials. Without a BGP, OSPF or VRRP document, the node
// does not run that protocol.
func FRR(in derive.Input, out string) error {
	m, err := derive.Build(in)
	if err != nil {
		return err
	}
	text, err := frrConfig(m, in.Node.Name)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, frrrender.File), []byte(text), 0o644); err != nil {
		return err
	}
	tracked, err := trackedRouters(m)
	if err != nil || len(tracked) == 0 {
		return err
	}
	data, err := json.MarshalIndent(tracked, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, track.File), append(data, '\n'), 0o644)
}

// trackedRouters returns the virtual routers that track links or routes. chalkos-router vrrp track
// reads them from track.File next to frr.conf.
func trackedRouters(m derive.Model) ([]track.Router, error) {
	if len(m.VRRP) == 0 {
		return nil, nil
	}
	routers, err := m.VRRPRouters()
	if err != nil {
		return nil, err
	}
	var out []track.Router
	for _, r := range routers {
		t := r.Spec.Track
		if t == nil {
			continue
		}
		routes := make([]netip.Prefix, len(t.Routes))
		for i, p := range t.Routes {
			routes[i] = p.Masked()
		}
		out = append(out, track.Router{VRID: r.Spec.VRID, Table: r.Table, Links: t.Links, Routes: routes, Priority: t.Priority})
	}
	return out, nil
}

func frrConfig(m derive.Model, node string) (string, error) {
	var b strings.Builder
	frrrender.Header(&b, "chalkos-router render frr", node)
	switch {
	case len(m.BGP) == 0 && len(m.Peers) > 0:
		return "", render.InternalErrorf("the config holds BGPPeer documents but no BGP document")
	case len(m.BGP) == 0 && len(m.OSPF) == 0 && len(m.VRRP) == 0:
		b.WriteString("end\n")
		return b.String(), nil
	}
	c, err := newFRR(m)
	if err != nil {
		return "", err
	}
	ospf, err := newOSPF(m, c)
	if err != nil {
		return "", err
	}
	vrrp, err := m.VRRPRouters()
	if err != nil {
		return "", err
	}
	c.prefixLists(&b)
	c.communityLists(&b)
	c.routeMaps(&b)
	c.sources(&b)
	for _, in := range c.instances {
		c.router(&b, in)
	}
	for _, in := range ospf {
		in.write(&b)
	}
	writeVRRP(&b, vrrp)
	names, timers := c.bfd()
	ospfNames, ospfTimers := ospfBFD(ospf)
	frrrender.BFDProfiles(&b, append(names, ospfNames...), append(timers, ospfTimers...))
	b.WriteString("end\n")
	return b.String(), nil
}

// frr has the data for rendering frr.conf, after the documents have passed their checks.
type frr struct {
	// instances are the BGP documents, sorted by VRF with the default one first.
	instances   []*instance
	peers       []derive.Named[derive.PeerSpec]
	prefixes    []derive.Named[derive.PrefixListSpec]
	communities []derive.Named[derive.CommunityListSpec]
	policies    []derive.Named[derive.RoutingPolicySpec]
	// families has the family of each PrefixList by name. large tells by name whether a
	// CommunityList has large communities.
	families map[string]derive.Family
	large    map[string]bool
	// entries has each PrefixList's entries by name, as frr.conf writes them.
	entries map[string][]string
	// policyNames has the RoutingPolicy documents by name, so that MustGet can look up a reference.
	policyNames map[string]derive.RoutingPolicySpec
	// neighbours has the sessions of each peer by the peer's name.
	neighbours map[string][]derive.Session
	// prependAS has the AS number that a RoutingPolicy with prepends repeats, by the policy's name.
	prependAS map[string]uint32
	// tracked has the PrefixLists that the peers' defaults track, by VRF and family, sorted.
	tracked map[string]map[derive.Family][]string
}

// An instance is a BGP document, that is, the BGP instance of one VRF and the peers in that VRF.
type instance struct {
	name, vrf string
	spec      derive.BGPSpec
	peers     []derive.Named[derive.PeerSpec]
}

// served returns the instance of the VRF, or nil if it has no BGP document.
func (c *frr) served(vrf string) *instance {
	for _, in := range c.instances {
		if in.vrf == vrf {
			return in
		}
	}
	return nil
}

// leak returns what the instance imports for the family, or nil if nothing.
func (in *instance) leak(family derive.Family) *derive.LeakSpec {
	if family == derive.IPv4 {
		return in.spec.Import.IPv4
	}
	return in.spec.Import.IPv6
}

// source returns the source address of the instance's routes of the family, or nil if the kernel
// chooses it.
func (in *instance) source(family derive.Family) *netip.Addr {
	if family == derive.IPv4 {
		return in.spec.RouteSource.IPv4
	}
	return in.spec.RouteSource.IPv6
}

// profile returns the name of the BFD profile with the instance's timers: bfdProfile for the
// default VRF and bfdProfile-<vrf> for others.
func (in *instance) profile() string {
	if in.vrf == derive.DefaultVRF {
		return bfdProfile
	}
	return bfdProfile + "-" + in.vrf
}

// asPathRegex matches the asPath of a RoutingPolicy term as the schema accepts it. It does not
// allow spaces at the ends or several in a row, because FRR's parser would drop them.
var asPathRegex = regexp.MustCompile(`^[0-9_^$.*+?()|{},-]+( [0-9_^$.*+?()|{},-]+)*$`)

// password returns the placeholder of a BGPPeer's password. An error is an internal error with the
// field.
func password(r derive.SecretRef) (string, error) {
	p, err := frrrender.Password(r.SecretRef.Name, r.SecretRef.Key)
	if err != nil {
		return "", render.InternalErrorf("the password's %w", err)
	}
	return p, nil
}

// families are the address families in the order used in frr.conf.
var families = []derive.Family{derive.IPv4, derive.IPv6}

// peerFamily returns what the peer s exchanges for fam, or nil if nothing.
func peerFamily(s derive.PeerSpec, fam derive.Family) *derive.PeerFamily {
	if fam == derive.IPv6 {
		return s.Families.IPv6
	}
	return s.Families.IPv4
}

// description matches a BGPPeer's description as the schema accepts it: printable ASCII without
// spaces at the ends or several in a row, which FRR's parser would drop. It must not contain an @,
// so that it never contains a password placeholder. frr.conf writes it unquoted up to the end of
// the line, so it must not contain a line break either.
var description = regexp.MustCompile(`^[!-?A-~]+( [!-?A-~]+)*$`)

// newFRR prepares the data for frr.conf. It checks what only FRR's config can show, takes each
// peer's sessions from Model.Sessions, which expands them to the links of the peer's VRF, and
// records the PrefixLists that each VRF's peers track. It relies on chalkd's checks before
// rendering. Values that could add a command to frr.conf, because they are written unquoted, or
// that would cause a panic are internal errors.
func newFRR(m derive.Model) (*frr, error) {
	c := &frr{
		peers:       m.Peers,
		prefixes:    m.Prefixes,
		communities: m.Communities,
		policies:    m.RoutingPolicies,
		families:    map[string]derive.Family{},
		large:       map[string]bool{},
		entries:     map[string][]string{},
		policyNames: render.ByName(m.RoutingPolicies),
		neighbours:  map[string][]derive.Session{},
		prependAS:   map[string]uint32{},
		tracked:     map[string]map[derive.Family][]string{},
	}
	for _, g := range m.BGP {
		in, err := newInstance(g, m.VRFs)
		if err != nil {
			return nil, err
		}
		c.instances = append(c.instances, in)
	}
	// FRR needs the default VRF's instance first.
	slices.SortStableFunc(c.instances, func(a, b *instance) int { return derive.CompareVRFs(a.vrf, b.vrf) })
	for _, l := range m.Prefixes {
		c.families[l.Name] = l.Spec.Family
		c.entries[l.Name] = prefixEntries(l.Spec)
	}
	// The CommunityList's rules only allow lists with either standard or large communities, so
	// checking the first one is enough.
	for _, l := range m.Communities {
		c.large[l.Name] = len(l.Spec.Communities) > 0 && l.Spec.Communities[0].Large
	}
	for _, p := range m.RoutingPolicies {
		if err := c.checkPolicy(p); err != nil {
			return nil, render.Within("RoutingPolicy "+p.Name, err)
		}
	}
	if err := m.CheckRouteSources(); err != nil {
		return nil, err
	}
	for _, in := range c.instances {
		if err := c.checkNetworks(in); err != nil {
			return nil, err
		}
		if err := c.checkImports(in); err != nil {
			return nil, err
		}
	}
	// Record who uses each neighbour's name in any VRF, so that none has the name of a peer group.
	peerSessions, err := m.Sessions()
	if err != nil {
		return nil, err
	}
	sessions := map[string]string{}
	for _, p := range m.Peers {
		vrf := derive.VRFOf(p.Spec.VRF)
		in := c.served(vrf)
		if in == nil {
			return nil, render.InternalErrorf("BGPPeer %s runs in the VRF %s, which no BGP document serves", p.Name, vrf)
		}
		if err := c.checkPeer(p); err != nil {
			return nil, render.Within("BGPPeer "+p.Name, err)
		}
		for _, s := range peerSessions[p.Name] {
			sessions[s.Neighbour] = p.Name
		}
		c.neighbours[p.Name] = peerSessions[p.Name]
		in.peers = append(in.peers, p)
		for _, fam := range families {
			if f := peerFamily(p.Spec, fam); f != nil && f.DefaultOriginateWhen != nil {
				c.track(vrf, fam, *f.DefaultOriginateWhen)
			}
		}
	}
	for _, p := range m.Peers {
		if peer, ok := sessions[frrrender.PeerGroup(p.Name)]; ok {
			return nil, refusals.Errorf("BGPPeer", p.Name, "metadata.name", "BGPPeer %s names %s, the peer group of BGPPeer %s; rename the document or the interface", peer, frrrender.PeerGroup(p.Name), p.Name)
		}
	}
	if err := c.prepends(); err != nil {
		return nil, err
	}
	return c, nil
}

// newInstance returns the instance of a BGP document. frr.conf contains the VRF's name and the
// router ID unquoted, so both are checked again. The VRF must be the default one or have a VRF
// document, and the router ID must be an IPv4 address.
func newInstance(g derive.Named[derive.BGPSpec], vrfs []derive.Named[derive.VRFSpec]) (*instance, error) {
	b := g.Spec
	in := &instance{name: g.Name, vrf: derive.VRFOf(b.VRF), spec: b}
	what := "BGP " + g.Name
	if in.vrf != derive.DefaultVRF {
		if _, err := render.MustGet(render.ByName(vrfs), "VRF", in.vrf); err != nil {
			return nil, render.Within(what, err)
		}
	}
	if !b.RouterID.Is4() {
		return nil, render.InternalErrorf("%s: routerID %s is no IPv4 address", what, b.RouterID)
	}
	if a := b.RouteSource.IPv4; a != nil && !a.Is4() {
		return nil, render.InternalErrorf("%s: routeSource.ipv4 %s is no IPv4 address", what, a)
	}
	if a := b.RouteSource.IPv6; a != nil && !a.Is6() {
		return nil, render.InternalErrorf("%s: routeSource.ipv6 %s is no IPv6 address", what, a)
	}
	return in, nil
}

// checkNetworks checks again that the policies of an instance's networks exist, because frr.conf
// contains their names unquoted.
func (c *frr) checkNetworks(in *instance) error {
	for _, n := range in.spec.Networks {
		if n.Policy != nil {
			if err := c.policy(*n.Policy); err != nil {
				return render.Within(fmt.Sprintf("BGP %s: network %s", in.name, n.Prefix), err)
			}
		}
	}
	return nil
}

// checkImports checks again that the VRFs of an instance's imports have an instance and that the
// policy exists, because frr.conf contains their names unquoted.
func (c *frr) checkImports(in *instance) error {
	for _, f := range []struct {
		family string
		leak   *derive.LeakSpec
	}{{"ipv4", in.spec.Import.IPv4}, {"ipv6", in.spec.Import.IPv6}} {
		if f.leak == nil {
			continue
		}
		what := fmt.Sprintf("BGP %s: import.%s", in.name, f.family)
		for _, v := range f.leak.VRFs {
			if c.served(v) == nil {
				return render.InternalErrorf("%s names the VRF %q, which no BGP document serves", what, v)
			}
		}
		if f.leak.Policy != nil {
			if err := c.policy(*f.leak.Policy); err != nil {
				return render.Within(what, err)
			}
		}
	}
	return nil
}

// track records once that a family of a peer in the VRF tracks a PrefixList.
func (c *frr) track(vrf string, family derive.Family, list string) {
	if c.tracked[vrf] == nil {
		c.tracked[vrf] = map[derive.Family][]string{}
	}
	if !slices.Contains(c.tracked[vrf][family], list) {
		c.tracked[vrf][family] = append(c.tracked[vrf][family], list)
		slices.Sort(c.tracked[vrf][family])
	}
}

// leaksTracked reports whether the instance imports routes of the family from a VRF whose instance
// tracks routes of that family. The import must leave out the tracked routes, or the kernel would
// install them in the importing VRF's table.
func (c *frr) leaksTracked(in *instance, family derive.Family) bool {
	l := in.leak(family)
	return l != nil && slices.ContainsFunc(l.VRFs, func(v string) bool { return len(c.tracked[v][family]) > 0 })
}

// trackMap and leakMap return the names of an instance's route-maps for a family.
func trackMap(vrf string, family derive.Family) string {
	return trackPrefix + vrf + "-" + string(family)
}
func leakMap(vrf string, family derive.Family) string {
	return leakPrefix + vrf + "-" + string(family)
}

// prepends finds the AS number that each RoutingPolicy's prepend repeats. This is the AS of the BGP
// instances whose networks, peers or imports use the policy. For the export policy of a peer with
// localAS, it is that AS, which only that neighbour sees.
//
// All uses of a policy share one route-map. A policy with a prepend is therefore refused if its
// uses have different AS numbers. A policy that no instance uses repeats the first instance's AS.
// Without a BGP instance, for example if only OSPF uses the policies, nothing is prepended.
func (c *frr) prepends() error {
	uses := map[string]map[uint32]bool{}
	use := func(policy *string, asn uint32) {
		if policy == nil {
			return
		}
		if uses[*policy] == nil {
			uses[*policy] = map[uint32]bool{}
		}
		uses[*policy][asn] = true
	}
	for _, in := range c.instances {
		asn := in.spec.ASN
		for _, n := range in.spec.Networks {
			use(n.Policy, asn)
		}
		for _, fam := range families {
			if l := in.leak(fam); l != nil {
				use(l.Policy, asn)
			}
		}
		for _, p := range in.peers {
			shown := asn
			if p.Spec.LocalAS != nil {
				shown = *p.Spec.LocalAS
			}
			for _, f := range []*derive.PeerFamily{p.Spec.Families.IPv4, p.Spec.Families.IPv6} {
				if f != nil {
					use(f.Import, asn)
					use(f.Export, shown)
				}
			}
		}
	}
	for _, p := range c.policies {
		// first is the first term with a prepend, for the refusal's message.
		first := -1
		for i, t := range p.Spec.Terms {
			if first < 0 && t.Then.Prepend != nil {
				first = i
			}
		}
		if first < 0 {
			continue
		}
		switch asns := slices.Sorted(maps.Keys(uses[p.Name])); len(asns) {
		case 0:
			if len(c.instances) > 0 {
				c.prependAS[p.Name] = c.instances[0].spec.ASN
			}
		case 1:
			c.prependAS[p.Name] = asns[0]
		default:
			return refusals.Errorf("RoutingPolicy", p.Name, fmt.Sprintf("spec.terms[%d].then.prepend", first), "RoutingPolicy %s prepends the router's AS number, which is %d for some of its uses and %d for others; give each AS a policy of its own", p.Name, asns[0], asns[1])
		}
	}
	return nil
}

// checkPolicy checks that bgpd can compile a RoutingPolicy's AS paths, which no rule can check. It
// also checks again the values that frr.conf contains unquoted, which are the lists of a term and
// its AS path, and the prepend's count, which determines the size of a list.
func (c *frr) checkPolicy(p derive.Named[derive.RoutingPolicySpec]) error {
	for i, t := range p.Spec.Terms {
		term := fmt.Sprintf("term %d", i+1)
		if l := t.Match.PrefixList; l != nil {
			if _, err := render.MustGet(c.families, "PrefixList", *l); err != nil {
				return render.Within(term, err)
			}
		}
		if l := t.Match.CommunityList; l != nil {
			if _, err := render.MustGet(c.large, "CommunityList", *l); err != nil {
				return render.Within(term, err)
			}
		}
		if r := t.Match.ASPath; r != nil {
			if !asPathRegex.MatchString(*r) {
				return render.InternalErrorf("%s: asPath %q holds more than digits, single spaces and _^$.*+?()|{},-", term, *r)
			}
			if err := frrrender.CheckASPath(*r); err != nil {
				return refusals.Errorf("RoutingPolicy", p.Name, fmt.Sprintf("spec.terms[%d].match.asPath", i), "asPath %q is no regular expression bgpd compiles: %v", *r, err)
			}
		}
		th := t.Then
		// The count is the length of the list of AS numbers that routeMaps writes. A negative one
		// would panic, and a very large one would use up the memory.
		if th.Prepend != nil && (*th.Prepend < 1 || *th.Prepend > 10) {
			return render.InternalErrorf("%s: prepend %d lies outside 1 to 10", term, *th.Prepend)
		}
	}
	return nil
}

// policy checks again that a RoutingPolicy with this name exists, because frr.conf contains the
// name unquoted in the route-map's. Build has checked the names of the documents.
func (c *frr) policy(name string) error {
	_, err := render.MustGet(c.policyNames, "RoutingPolicy", name)
	return err
}

// checkPeer checks again the values of a peer that frr.conf contains unquoted: its password's
// Secret and key, its description, and the RoutingPolicy and PrefixList documents of its families.
func (c *frr) checkPeer(p derive.Named[derive.PeerSpec]) error {
	s := p.Spec
	if s.Password != nil {
		if _, err := password(*s.Password); err != nil {
			return err
		}
	}
	if s.Description != nil && !description.MatchString(*s.Description) {
		return render.InternalErrorf("the description is printable ASCII characters but @, with single spaces between words")
	}
	for _, fam := range families {
		f := peerFamily(s, fam)
		if f == nil {
			continue
		}
		for _, policy := range []*string{f.Import, f.Export} {
			if policy != nil {
				if err := c.policy(*policy); err != nil {
					return render.Within("families."+string(fam), err)
				}
			}
		}
		if l := f.DefaultOriginateWhen; l != nil {
			if _, err := render.MustGet(c.families, "PrefixList", *l); err != nil {
				return render.Within(fmt.Sprintf("families.%s: defaultOriginateWhen", fam), err)
			}
		}
		if cd := f.Conditional; cd != nil {
			if (cd.When == nil) == (cd.Unless == nil) {
				return render.InternalErrorf("families.%s: conditional names when or unless, one of them", fam)
			}
			for _, l := range []string{cd.Routes, conditionOf(f).list} {
				if _, err := render.MustGet(c.families, "PrefixList", l); err != nil {
					return render.Within(fmt.Sprintf("families.%s: conditional", fam), err)
				}
			}
		}
	}
	return nil
}

// condition is the PrefixList of a conditional and the keyword of FRR's advertise-map that tests
// it.
type condition struct{ list, word string }

// conditionOf returns the condition of a family's conditional, or nil if there is none. checkPeer
// has checked that the conditional has when or unless.
func conditionOf(f *derive.PeerFamily) *condition {
	switch {
	case f == nil || f.Conditional == nil:
		return nil
	case f.Conditional.When != nil:
		return &condition{*f.Conditional.When, "exist-map"}
	case f.Conditional.Unless != nil:
		return &condition{*f.Conditional.Unless, "non-exist-map"}
	}
	return nil
}

// routeMapAction is the action of a route-map entry that accepts or rejects a route.
var routeMapAction = map[derive.RouteAction]string{"accept": "permit", "reject": "deny"}

// ipWord returns the keyword for a family in FRR's commands.
func ipWord(family derive.Family) string {
	if family == derive.IPv4 {
		return "ip"
	}
	return "ipv6"
}

// prefixEntries returns a PrefixList's entries as frr.conf writes them after the sequence number:
// the action, the masked prefix, ge and le.
func prefixEntries(l derive.PrefixListSpec) []string {
	var entries []string
	for _, e := range l.Entries {
		match := e.Prefix.Masked().String()
		if e.GE != nil {
			match += fmt.Sprintf(" ge %d", *e.GE)
		}
		if e.LE != nil {
			match += fmt.Sprintf(" le %d", *e.LE)
		}
		entries = append(entries, string(e.Action)+" "+match)
	}
	return entries
}

// prefixLists renders each PrefixList as a prefix-list of its family. The entries' sequence numbers
// follow their positions. A new entry therefore changes the numbers of those after it, and
// chalkos-router-frr reload writes them again.
func (c *frr) prefixLists(b *strings.Builder) {
	for _, l := range c.prefixes {
		for i, e := range c.entries[l.Name] {
			fmt.Fprintf(b, "%s prefix-list %s%s seq %d %s\n", ipWord(l.Spec.Family), prefixListPrefix, l.Name, 5*(i+1), e)
		}
	}
	if len(c.prefixes) > 0 {
		b.WriteString("!\n")
	}
}

// communityList returns the community-list line for a standard or large community, as FRR shows it.
func communityList(name string, seq int, value derive.Community) string {
	kind := "community-list"
	if value.Large {
		kind = "large-community-list"
	}
	return fmt.Sprintf("bgp %s standard %s seq %d permit %s\n", kind, name, seq, value)
}

// communityLists renders FRR's lists for each CommunityList, for the communities that a term
// removes and for a term's AS path. If an import has to leave out tracked routes, it also renders
// the list with the tracked community.
func (c *frr) communityLists(b *strings.Builder) {
	written := false
	for _, l := range c.communities {
		for i, v := range l.Spec.Communities {
			b.WriteString(communityList(communityPrefix+l.Name, 5*(i+1), v))
			written = true
		}
	}
	for _, p := range c.policies {
		for i, t := range p.Spec.Terms {
			for j, v := range t.Then.RemoveCommunities {
				b.WriteString(communityList(removeList(p.Name, i), 5*(j+1), v))
				written = true
			}
			if t.Match.ASPath != nil {
				fmt.Fprintf(b, "bgp as-path access-list %s seq 5 permit %s\n", asPathList(p.Name, i), *t.Match.ASPath)
				written = true
			}
		}
	}
	if slices.ContainsFunc(c.instances, func(in *instance) bool { return c.leaksTracked(in, "ipv4") || c.leaksTracked(in, "ipv6") }) || c.conditionsTracked() {
		b.WriteString(communityList(trackedList, 5, trackedCommunity))
		written = true
	}
	if written {
		b.WriteString("!\n")
	}
}

// removeList and asPathList return the names of the lists for term i of a policy.
func removeList(policy string, i int) string { return fmt.Sprintf("rm-%s-%d", policy, termSeq(i)) }
func asPathList(policy string, i int) string { return fmt.Sprintf("asp-%s-%d", policy, termSeq(i)) }

// termSeq returns the route-map sequence number of term i. The default has 65535. The numbers
// follow the terms' positions. A new term therefore changes the numbers of those after it, and
// chalkos-router-frr reload writes them again.
func termSeq(i int) int { return 10 * (i + 1) }

// routeMaps renders each RoutingPolicy as a route-map with an entry per term and its default as the
// last entry. A prepend repeats the AS number from prepends. routeMaps also renders the route-map
// that accepts every route, if a peer's family needs it, and those of the defaults that are sent
// while a route exists.
func (c *frr) routeMaps(b *strings.Builder) {
	for _, p := range c.policies {
		for i, t := range p.Spec.Terms {
			action := routeMapAction[t.Then.Action]
			fmt.Fprintf(b, "route-map %s%s %s %d\n", policyPrefix, p.Name, action, termSeq(i))
			if l := t.Match.PrefixList; l != nil {
				fmt.Fprintf(b, " match %s address prefix-list %s%s\n", ipWord(c.families[*l]), prefixListPrefix, *l)
			}
			if l := t.Match.CommunityList; l != nil {
				kind := "community"
				if c.large[*l] {
					kind = "large-community"
				}
				fmt.Fprintf(b, " match %s %s%s\n", kind, communityPrefix, *l)
			}
			if t.Match.ASPath != nil {
				fmt.Fprintf(b, " match as-path %s\n", asPathList(p.Name, i))
			}
			th := t.Then
			if th.LocalPref != nil {
				fmt.Fprintf(b, " set local-preference %d\n", *th.LocalPref)
			}
			if th.MED != nil {
				fmt.Fprintf(b, " set metric %d\n", *th.MED)
			}
			var standard, large []string
			for _, v := range th.AddCommunities {
				if v.Large {
					large = append(large, v.Value)
				} else {
					standard = append(standard, v.Value)
				}
			}
			if len(standard) > 0 {
				fmt.Fprintf(b, " set community %s additive\n", strings.Join(standard, " "))
			}
			if len(large) > 0 {
				fmt.Fprintf(b, " set large-community %s additive\n", strings.Join(large, " "))
			}
			var removeStandard, removeLarge bool
			for _, v := range th.RemoveCommunities {
				if v.Large {
					removeLarge = true
				} else {
					removeStandard = true
				}
			}
			if removeStandard {
				fmt.Fprintf(b, " set comm-list %s delete\n", removeList(p.Name, i))
			}
			if removeLarge {
				fmt.Fprintf(b, " set large-comm-list %s delete\n", removeList(p.Name, i))
			}
			if as, ok := c.prependAS[p.Name]; th.Prepend != nil && ok {
				asn := strconv.FormatUint(uint64(as), 10)
				fmt.Fprintf(b, " set as-path prepend %s\n", strings.Join(slices.Repeat([]string{asn}, *th.Prepend), " "))
			}
			b.WriteString("exit\n")
		}
		fmt.Fprintf(b, "route-map %s%s %s 65535\nexit\n", policyPrefix, p.Name, routeMapAction[p.Spec.Default])
	}
	if c.needsAcceptAll() {
		fmt.Fprintf(b, "route-map %s permit 10\nexit\n", acceptAll)
	}
	tracking := c.trackingMaps(b)
	conditional := c.conditionalMaps(b)
	if len(c.policies) > 0 || c.needsAcceptAll() || tracking || conditional {
		b.WriteString("!\n")
	}
}

// sources renders the route-map for each instance's routeSource and the lines with which zebra
// applies it to BGP's routes of the family in the instance's VRF. These lines are at the top level
// for the default VRF and under vrf <name> for others.
func (c *frr) sources(b *strings.Builder) {
	for _, in := range c.instances {
		indent := ""
		if in.vrf != derive.DefaultVRF {
			indent = " "
		}
		var protocols strings.Builder
		for _, fam := range families {
			if a := in.source(fam); a != nil {
				name := sourcePrefix + in.vrf + "-" + string(fam)
				fmt.Fprintf(b, "route-map %s permit 10\n set src %s\nexit\n", name, a)
				fmt.Fprintf(&protocols, "%s%s protocol bgp route-map %s\n", indent, ipWord(fam), name)
			}
		}
		switch {
		case protocols.Len() == 0:
		case in.vrf == derive.DefaultVRF:
			b.WriteString(protocols.String() + "!\n")
		default:
			fmt.Fprintf(b, "vrf %s\n%sexit-vrf\n!\n", in.vrf, protocols.String())
		}
	}
}

// trackingMaps renders the route-maps of the defaults that are sent while a route exists. It
// reports whether it rendered any.
//
// Blackhole routes, including the unreachable defaults of the VRFs' tables, do not count. zebra
// reads their kernel metric as a distance and a metric, so the route-maps match them by type.
//
// A tracked path gets distance 255. A path from a peer for the same prefix then stays the best one,
// which bgpd installs, announces and leaks. The tracked path also gets weight 0, because bgpd does
// not compare distances with a network of the instance. The network has weight 32768 and therefore
// stays the best path, even if its policy prepends or lowers the local preference.
func (c *frr) trackingMaps(b *strings.Builder) bool {
	lists := map[string]bool{}
	for _, byFamily := range c.tracked {
		for _, ls := range byFamily {
			for _, l := range ls {
				lists[l] = true
			}
		}
	}
	for _, l := range slices.Sorted(maps.Keys(lists)) {
		fmt.Fprintf(b, "route-map %s%s permit 10\n match %s address prefix-list %s%s\nexit\n", originatePrefix, l, ipWord(c.families[l]), prefixListPrefix, l)
	}
	written := len(lists) > 0
	for _, in := range c.instances {
		for _, fam := range families {
			if ls := c.tracked[in.vrf][fam]; len(ls) > 0 {
				name := trackMap(in.vrf, fam)
				fmt.Fprintf(b, "route-map %s deny 5\n match %s next-hop type blackhole\nexit\n", name, ipWord(fam))
				for i, l := range ls {
					fmt.Fprintf(b, "route-map %s permit %d\n match %s address prefix-list %s%s\n set community no-advertise additive\n set distance 255\n set large-community %s additive\n set weight 0\nexit\n",
						name, 10*(i+1), ipWord(fam), prefixListPrefix, l, trackedCommunity)
				}
			}
			if c.leaksTracked(in, fam) {
				name := leakMap(in.vrf, fam)
				fmt.Fprintf(b, "route-map %s deny 5\n match large-community %s\nexit\nroute-map %s permit 10\n", name, trackedList, name)
				if p := in.leak(fam).Policy; p != nil {
					fmt.Fprintf(b, " call %s%s\n", policyPrefix, *p)
				}
				b.WriteString("exit\n")
				written = true
			}
		}
	}
	return written
}

// conditionalMaps renders the route-maps of the peers' conditionals. It reports whether it rendered
// any.
//
// bgpd's scanner sends the routes of an advertise-map without applying the peer's route-map out, so
// am-<peer>-<family> calls the export policy itself. cm-<peer>-<family> denies the paths that a
// default of the family tracks. These have no-advertise, and bgpd does not react when such a path
// disappears.
func (c *frr) conditionalMaps(b *strings.Builder) bool {
	written := false
	for _, in := range c.instances {
		for _, p := range in.peers {
			for _, fam := range families {
				f := peerFamily(p.Spec, fam)
				cd := conditionOf(f)
				if cd == nil {
					continue
				}
				am, cm := conditionalMap(advertisePrefix, p.Name, fam), conditionalMap(conditionPrefix, p.Name, fam)
				fmt.Fprintf(b, "route-map %s permit 10\n match %s address prefix-list %s%s\n", am, ipWord(fam), prefixListPrefix, f.Conditional.Routes)
				if f.Export != nil {
					fmt.Fprintf(b, " call %s%s\n", policyPrefix, *f.Export)
				}
				b.WriteString("exit\n")
				if len(c.tracked[in.vrf][fam]) > 0 {
					fmt.Fprintf(b, "route-map %s deny 5\n match large-community %s\nexit\n", cm, trackedList)
				}
				fmt.Fprintf(b, "route-map %s permit 10\n match %s address prefix-list %s%s\nexit\n", cm, ipWord(fam), prefixListPrefix, cd.list)
				written = true
			}
		}
	}
	return written
}

// conditionsTracked reports whether a peer family's conditional denies the paths a default tracks.
func (c *frr) conditionsTracked() bool {
	for _, in := range c.instances {
		for _, p := range in.peers {
			for _, fam := range families {
				if conditionOf(peerFamily(p.Spec, fam)) != nil && len(c.tracked[in.vrf][fam]) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// conditionalMap returns the name of a route-map for a peer family's conditional.
func conditionalMap(prefix, peer string, family derive.Family) string {
	return prefix + peer + "-" + string(family)
}

// needsAcceptAll reports whether a family of a peer has no import or no export policy.
func (c *frr) needsAcceptAll() bool {
	for _, p := range c.peers {
		for _, f := range []*derive.PeerFamily{p.Spec.Families.IPv4, p.Spec.Families.IPv6} {
			if f != nil && (f.Import == nil || f.Export == nil) {
				return true
			}
		}
	}
	return false
}

// router renders a BGP instance: its settings, a peer group for each peer in its VRF with its
// sessions or its listen range, and both address families. An address family has the networks, the
// redistribution of the routes that its peers' defaults track, each peer's policies and the routes
// that the instance imports from other VRFs.
func (c *frr) router(b *strings.Builder, in *instance) {
	g := in.spec
	if in.vrf == derive.DefaultVRF {
		fmt.Fprintf(b, "router bgp %d\n", g.ASN)
	} else {
		fmt.Fprintf(b, "router bgp %d vrf %s\n", g.ASN, in.vrf)
	}
	fmt.Fprintf(b, " bgp router-id %s\n no bgp default ipv4-unicast\n", g.RouterID)
	if g.Multipath.ASPathRelax {
		b.WriteString(" bgp bestpath as-path multipath-relax\n")
	}
	if g.GracefulRestart {
		b.WriteString(" bgp graceful-restart\n")
	}
	for _, p := range in.peers {
		group := frrrender.PeerGroup(p.Name)
		s := p.Spec
		fmt.Fprintf(b, " neighbor %s peer-group\n neighbor %s remote-as %s\n", group, group, s.RemoteAS)
		if s.LocalAS != nil {
			fmt.Fprintf(b, " neighbor %s local-as %d no-prepend replace-as\n", group, *s.LocalAS)
		}
		if s.Description != nil {
			fmt.Fprintf(b, " neighbor %s description %s\n", group, *s.Description)
		}
		if s.Password != nil {
			// checkPeer has checked the credential.
			placeholder, _ := password(*s.Password)
			fmt.Fprintf(b, " neighbor %s password %s\n", group, placeholder)
		}
		if s.BFD {
			fmt.Fprintf(b, " neighbor %s bfd\n neighbor %s bfd profile %s\n", group, group, in.profile())
		}
		if s.ExtendedNextHop {
			fmt.Fprintf(b, " neighbor %s capability extended-nexthop\n", group)
		}
		if s.Shutdown {
			fmt.Fprintf(b, " neighbor %s shutdown\n", group)
		}
		if s.Listen != nil {
			fmt.Fprintf(b, " bgp listen range %s peer-group %s\n", s.Listen.Range.Masked(), group)
		}
		for _, n := range c.neighbours[p.Name] {
			if n.OnLink {
				fmt.Fprintf(b, " neighbor %s interface peer-group %s\n", n.Neighbour, group)
			} else {
				fmt.Fprintf(b, " neighbor %s peer-group %s\n", n.Neighbour, group)
			}
		}
	}
	for _, fam := range families {
		fmt.Fprintf(b, " !\n address-family %s unicast\n", fam)
		for _, n := range g.Networks {
			if derive.FamilyOf(n.Prefix.Addr()) != fam {
				continue
			}
			line := "  network " + n.Prefix.Masked().String()
			if n.Policy != nil {
				line += " route-map " + policyPrefix + *n.Policy
			}
			b.WriteString(line + "\n")
		}
		if len(c.tracked[in.vrf][fam]) > 0 {
			m := trackMap(in.vrf, fam)
			fmt.Fprintf(b, "  redistribute kernel route-map %s\n  redistribute connected route-map %s\n", m, m)
		}
		fmt.Fprintf(b, "  maximum-paths %d\n  maximum-paths ibgp %d\n", g.Multipath.EBGP, g.Multipath.IBGP)
		for _, p := range in.peers {
			f := peerFamily(p.Spec, fam)
			if f == nil {
				continue
			}
			group := frrrender.PeerGroup(p.Name)
			fmt.Fprintf(b, "  neighbor %s activate\n", group)
			switch {
			case f.DefaultOriginate && f.DefaultOriginateWhen != nil:
				fmt.Fprintf(b, "  neighbor %s default-originate route-map %s%s\n", group, originatePrefix, *f.DefaultOriginateWhen)
			case f.DefaultOriginate:
				fmt.Fprintf(b, "  neighbor %s default-originate\n", group)
			}
			// Each session has its own advertise-map. bgpd does not count the sessions that later
			// inherit one from the peer group. Removing it could therefore drop bgpd's count to 0
			// and stop its scanner.
			if cd := conditionOf(f); cd != nil {
				for _, n := range c.neighbours[p.Name] {
					fmt.Fprintf(b, "  neighbor %s advertise-map %s %s %s\n", n.Neighbour, conditionalMap(advertisePrefix, p.Name, fam), cd.word, conditionalMap(conditionPrefix, p.Name, fam))
				}
			}
			for _, dir := range []struct {
				policy *string
				word   string
			}{{f.Import, "in"}, {f.Export, "out"}} {
				routeMap := acceptAll
				if dir.policy != nil {
					routeMap = policyPrefix + *dir.policy
				}
				fmt.Fprintf(b, "  neighbor %s route-map %s %s\n", group, routeMap, dir.word)
			}
			if f.MaxPrefix != nil {
				fmt.Fprintf(b, "  neighbor %s maximum-prefix %d\n", group, *f.MaxPrefix)
			}
		}
		if l := in.leak(fam); l != nil {
			switch {
			case c.leaksTracked(in, fam):
				fmt.Fprintf(b, "  import vrf route-map %s\n", leakMap(in.vrf, fam))
			case l.Policy != nil:
				fmt.Fprintf(b, "  import vrf route-map %s%s\n", policyPrefix, *l.Policy)
			}
			for _, v := range l.VRFs {
				fmt.Fprintf(b, "  import vrf %s\n", v)
			}
		}
		b.WriteString(" exit-address-family\n")
	}
	b.WriteString("exit\n!\n")
}

// bfd returns the BFD profiles, with their timers, of the instances that have a peer with bfd.
func (c *frr) bfd() ([]string, []frrrender.BFDTimers) {
	var names []string
	var timers []frrrender.BFDTimers
	for _, in := range c.instances {
		if !slices.ContainsFunc(in.peers, func(p derive.Named[derive.PeerSpec]) bool { return p.Spec.BFD }) {
			continue
		}
		t := in.spec.BFD
		names = append(names, in.profile())
		timers = append(timers, frrrender.BFDTimers{ReceiveMs: t.ReceiveMs, TransmitMs: t.TransmitMs, Multiplier: t.Multiplier})
	}
	return names, timers
}
