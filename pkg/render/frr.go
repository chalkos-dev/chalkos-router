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

// The names frr.conf gives what the documents declare, each kind with a prefix of its own, as
// frrrender.PeerGroupPrefix starts a BGPPeer's peer group, so a peer group named after a BGPPeer
// never takes the name of an interface or of another list.
const (
	prefixListPrefix = "pl-"
	communityPrefix  = "cl-"
	policyPrefix     = "rp-"
	// acceptAll is the route-map of a peer's family without a policy.
	acceptAll = "accept-all"
	// bfdProfile holds the BFD timers of the default VRF's BGP document; another VRF's profile
	// is bfdProfile-<vrf>.
	bfdProfile = "router"
	// originatePrefix names the route-map do-<list> that sends a peer's default route while a
	// route of the PrefixList exists.
	originatePrefix = "do-"
	// trackPrefix names the route-map track-<vrf>-<family> through which an instance
	// redistributes the routes its peers' defaults track, and leakPrefix the route-map
	// leak-<vrf>-<family> of an import from a VRF that tracks routes of the family.
	trackPrefix = "track-"
	leakPrefix  = "leak-"
	// advertisePrefix and conditionPrefix name the route-maps am-<peer>-<family> and
	// cm-<peer>-<family> of a peer family's conditional: its routes and its condition.
	advertisePrefix = "am-"
	conditionPrefix = "cm-"
	// sourcePrefix names the route-map src-<vrf>-<family> that sets the source of an instance's
	// routes.
	sourcePrefix = "src-"
	// trackedList is the large-community list that matches trackedCommunity.
	trackedList = "router-tracked"
)

// trackedCommunity marks the routes an instance redistributes to track them, a large community of
// a private-use AS.
var trackedCommunity = derive.Community{Value: "4200000000:0:1", Large: true}

// FRR writes frr.conf to out: a BGP instance per BGP document, a peer group per BGPPeer, the
// PrefixList, CommunityList and RoutingPolicy documents as prefix-lists, community-lists and
// route-maps, a BFD profile of each instance's timers, the OSPF documents' interfaces and
// instances, and the VRRP documents' virtual routers on their links. A family with
// defaultOriginateWhen sends its default route while the instance holds a route of the list, and
// one with conditional the routes of its list while the instance holds a route of the other, or
// none. A password or key is a placeholder, @secret_<secret>.<key>@, that frr.service fills in from
// its credentials. Without a BGP document the node runs no BGP, without an OSPF document no OSPF,
// and without a VRRP document no VRRP.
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

// trackedRouters are the virtual routers that track links or routes, as chalkos-router vrrp track
// reads them from track.File beside frr.conf.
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

// frr is what frr.conf is rendered from once the documents passed their checks.
type frr struct {
	// instances are the BGP documents, the default VRF's first and the others by VRF.
	instances   []*instance
	peers       []derive.Named[derive.PeerSpec]
	prefixes    []derive.Named[derive.PrefixListSpec]
	communities []derive.Named[derive.CommunityListSpec]
	policies    []derive.Named[derive.RoutingPolicySpec]
	// families are the PrefixList documents' families, and large whether a CommunityList holds
	// large communities, by name.
	families map[string]derive.Family
	large    map[string]bool
	// entries are each PrefixList's entries as frr.conf writes them, by name.
	entries map[string][]string
	// policyNames holds the RoutingPolicy documents by name, which MustGet finds a reference in.
	policyNames map[string]derive.RoutingPolicySpec
	// neighbours are the sessions of each peer, by peer name.
	neighbours map[string][]derive.Session
	// prependAS is the AS number the prepends of each RoutingPolicy with one repeat, by name.
	prependAS map[string]uint32
	// tracked are the PrefixLists the peers' defaults track, by VRF and family, sorted.
	tracked map[string]map[derive.Family][]string
}

// An instance is a BGP document: the BGP instance of one VRF, and the peers in that VRF.
type instance struct {
	name, vrf string
	spec      derive.BGPSpec
	peers     []derive.Named[derive.PeerSpec]
}

// served is the instance of the VRF, nil when no BGP document serves it.
func (c *frr) served(vrf string) *instance {
	for _, in := range c.instances {
		if in.vrf == vrf {
			return in
		}
	}
	return nil
}

// leak is what the instance imports of the family, nil for nothing.
func (in *instance) leak(family derive.Family) *derive.LeakSpec {
	if family == derive.IPv4 {
		return in.spec.Import.IPv4
	}
	return in.spec.Import.IPv6
}

// source is the source address of the instance's routes of the family, nil for the kernel's choice.
func (in *instance) source(family derive.Family) *netip.Addr {
	if family == derive.IPv4 {
		return in.spec.RouteSource.IPv4
	}
	return in.spec.RouteSource.IPv6
}

// profile is the BFD profile of the instance's timers: bfdProfile for the default VRF's, and
// bfdProfile-<vrf> for another's.
func (in *instance) profile() string {
	if in.vrf == derive.DefaultVRF {
		return bfdProfile
	}
	return bfdProfile + "-" + in.vrf
}

// asPathRegex is a RoutingPolicy term's asPath as the schema takes it, without the spaces at its
// ends or in a row that FRR's parser would drop.
var asPathRegex = regexp.MustCompile(`^[0-9_^$.*+?()|{},-]+( [0-9_^$.*+?()|{},-]+)*$`)

// password is the placeholder of a BGPPeer's password, an internal error about the field.
func password(r derive.SecretRef) (string, error) {
	p, err := frrrender.Password(r.SecretRef.Name, r.SecretRef.Key)
	if err != nil {
		return "", render.InternalErrorf("the password's %w", err)
	}
	return p, nil
}

// families are the address families in the order frr.conf takes them.
var families = []derive.Family{derive.IPv4, derive.IPv6}

// peerFamily is what the peer s exchanges of fam, nil for nothing.
func peerFamily(s derive.PeerSpec, fam derive.Family) *derive.PeerFamily {
	if fam == derive.IPv6 {
		return s.Families.IPv6
	}
	return s.Families.IPv4
}

// description is a BGPPeer's description as the schema takes it: printable ASCII without the
// spaces at its ends or in a row that FRR's parser would drop, and without an @, so that it never
// holds a password placeholder. frr.conf writes it to the end of its line, which a line break
// would end.
var description = regexp.MustCompile(`^[!-?A-~]+( [!-?A-~]+)*$`)

// newFRR checks what FRR's config alone sees, takes each peer's sessions from the model, which
// Model.Sessions expands against the links of its VRF, and notes the PrefixLists each VRF's peers
// track. It trusts what chalkd checked before it renders, and guards with an internal error what
// frr.conf writes unquoted, which a value could add a command to, and what would panic.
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
	// FRR takes the default VRF's instance first.
	slices.SortStableFunc(c.instances, func(a, b *instance) int { return derive.CompareVRFs(a.vrf, b.vrf) })
	for _, l := range m.Prefixes {
		c.families[l.Name] = l.Spec.Family
		c.entries[l.Name] = prefixEntries(l.Spec)
	}
	// The CommunityList's rules make a list's communities all standard or all large ones, so the
	// first tells which.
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
	// Who names each neighbour in any VRF, so none takes a peer group's name.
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

// newInstance takes a BGP document. frr.conf writes the VRF's name and the router ID unquoted, so
// it guards both: the VRF is a VRF document's unless it is the default one, and the router ID is an
// IPv4 address.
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

// checkNetworks guards an instance's networks: a policy that names no RoutingPolicy, whose name
// frr.conf writes unquoted.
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

// checkImports guards an instance's imports, whose VRFs and policy frr.conf writes unquoted: each
// VRF must be an instance's and the policy a RoutingPolicy's.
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

// track notes a PrefixList that a family of a peer in the VRF tracks, once.
func (c *frr) track(vrf string, family derive.Family, list string) {
	if c.tracked[vrf] == nil {
		c.tracked[vrf] = map[derive.Family][]string{}
	}
	if !slices.Contains(c.tracked[vrf][family], list) {
		c.tracked[vrf][family] = append(c.tracked[vrf][family], list)
		slices.Sort(c.tracked[vrf][family])
	}
}

// leaksTracked reports whether the instance imports routes of the family from a VRF whose
// instance tracks routes of that family, which the import keeps out: the kernel would install
// them in the importing VRF's table.
func (c *frr) leaksTracked(in *instance, family derive.Family) bool {
	l := in.leak(family)
	return l != nil && slices.ContainsFunc(l.VRFs, func(v string) bool { return len(c.tracked[v][family]) > 0 })
}

// trackMap and leakMap name an instance's route-maps of a family.
func trackMap(vrf string, family derive.Family) string {
	return trackPrefix + vrf + "-" + string(family)
}
func leakMap(vrf string, family derive.Family) string {
	return leakPrefix + vrf + "-" + string(family)
}

// prepends finds the AS number each RoutingPolicy's prepend repeats: that of the BGP instances
// whose networks, peers or imports use the policy, or a peer's localAS for its export, which that
// neighbour alone sees. A route-map serves every use, so a policy with a prepend that uses of two
// AS numbers share is refused; one that no instance uses repeats the first instance's. Without a
// BGP instance, as when OSPF alone uses the policies, a route-map prepends nothing.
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
		// first is the first term that prepends, which a refusal names.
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

// checkPolicy checks a RoutingPolicy's AS paths as bgpd compiles them, which no rule can, and
// guards what frr.conf writes unquoted: the lists a term names and its AS path. It guards the
// prepend's count too, which sizes a list.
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
		// The count sizes the list of AS numbers routeMaps writes: one below 0 would panic, and a
		// large one would take the memory.
		if th.Prepend != nil && (*th.Prepend < 1 || *th.Prepend > 10) {
			return render.InternalErrorf("%s: prepend %d lies outside 1 to 10", term, *th.Prepend)
		}
	}
	return nil
}

// policy guards a reference to a RoutingPolicy, whose name frr.conf writes unquoted in the
// route-map's: it names a RoutingPolicy document, whose name Build checked.
func (c *frr) policy(name string) error {
	_, err := render.MustGet(c.policyNames, "RoutingPolicy", name)
	return err
}

// checkPeer guards what frr.conf writes of a peer unquoted, its password's Secret and key and its
// description, and the RoutingPolicy and PrefixList documents its families name.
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

// condition is a conditional's PrefixList and the word of FRR's advertise-map that tests it.
type condition struct{ list, word string }

// conditionOf is the condition of a family's conditional, nil without one; checkPeer checked that
// it names when or unless.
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

// routeMapAction is the action of a route-map entry that takes or refuses a route.
var routeMapAction = map[derive.RouteAction]string{"accept": "permit", "reject": "deny"}

// ipWord is the word of FRR's IPv4 or IPv6 commands for a family.
func ipWord(family derive.Family) string {
	if family == derive.IPv4 {
		return "ip"
	}
	return "ipv6"
}

// prefixEntries returns each of a PrefixList's entries as frr.conf writes it after the sequence
// number: its action, its masked prefix, and its ge and le.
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

// prefixLists renders each PrefixList as a prefix-list of its family, an entry a sequence number.
// The numbers follow the entries' positions, so an entry put before others renumbers those after
// it, which chalkos-router-frr reload then rewrites.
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

// communityList is the community-list line of a community, standard or large, as FRR writes it.
func communityList(name string, seq int, value derive.Community) string {
	kind := "community-list"
	if value.Large {
		kind = "large-community-list"
	}
	return fmt.Sprintf("bgp %s standard %s seq %d permit %s\n", kind, name, seq, value)
}

// communityLists renders each CommunityList, the communities a term removes, a term's AS path and,
// for the imports that keep tracked routes out, the tracked community, as FRR's lists.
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

// removeList and asPathList name the lists of term i of a policy.
func removeList(policy string, i int) string { return fmt.Sprintf("rm-%s-%d", policy, termSeq(i)) }
func asPathList(policy string, i int) string { return fmt.Sprintf("asp-%s-%d", policy, termSeq(i)) }

// termSeq is the route-map sequence number of term i; the default is 65535. The numbers follow
// the terms' positions, so a term put before others renumbers those after it, which
// chalkos-router-frr reload then rewrites.
func termSeq(i int) int { return 10 * (i + 1) }

// routeMaps renders each RoutingPolicy as a route-map: an entry per term, and its default last,
// the route-map that accepts every route when a peer's family needs it, and those of the defaults
// sent while a route exists. A prepend repeats the AS number of the instances that use it.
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

// sources renders the route-map of each instance's routeSource and the lines by which zebra applies
// it to BGP's routes of the family in the instance's VRF: at the top level for the default VRF,
// under vrf <name> for another.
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

// trackingMaps renders the route-maps of the defaults sent while a route exists and reports whether
// it rendered any. Blackhole routes, the VRF tables' unreachable defaults among them, count for
// nothing: zebra reads their kernel metric as a distance and a metric of its own, so the route-maps
// match their type. A tracked path takes distance 255, so a path a peer sends for the same prefix
// stays the best one, which bgpd installs, announces and leaks. It takes weight 0 too: bgpd
// compares no distance against a network of the instance, whose weight of 32768 would keep it the
// best path even when its policy prepends or lowers its local preference.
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

// conditionalMaps renders the route-maps of the peers' conditionals and reports whether it
// rendered any. bgpd's scanner sends the routes of an advertise-map past the peer's route-map out,
// so am-<peer>-<family> calls the export policy itself. cm-<peer>-<family> denies the paths that a
// default of the family tracks: bgpd takes no notice when such a path, of no-advertise, goes.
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

// conditionalMap names a peer family's route-map of its conditional.
func conditionalMap(prefix, peer string, family derive.Family) string {
	return prefix + peer + "-" + string(family)
}

// needsAcceptAll reports whether a peer's family names no import or export policy.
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

// router renders a BGP instance: its settings, a peer group per peer of its VRF with its sessions
// or its listen range, and both address families with the networks, the redistribution of the
// routes its peers' defaults track, each peer's policies and the routes the instance imports from
// other VRFs.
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
			// checkPeer checked the credential.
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
			// Each session takes its own advertise-map: one of the peer group, which later sessions
			// inherit uncounted, can drop bgpd's count to 0 when it goes and stop its scanner.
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

// bfd are the BFD profiles of the instances with a peer of bfd, and their timers.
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
