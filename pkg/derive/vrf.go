package derive

import (
	"cmp"
	"errors"
	"fmt"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// This file finds the VRF of each link like networkd does: through VRF= of the .network unit that
// networkd uses for the link. The networkd output adds VRF= to the Networks of a VRF's links.
//
// The interfaces of VRF and BGPPeer documents are names, or a prefix followed by *. The words of a
// Network's Name= are fnmatch globs. The model keeps the two apart and compares them with
// path.Match.

// DefaultVRF is the name, in FRR and the router kinds, of the VRF of every link that is in no other
// VRF.
const DefaultVRF = "default"

// VRFDevice returns the device of vrf: its name, or "" for the default VRF, which has none. Sorting
// by device puts the default VRF first and the others in the order of their names.
func VRFDevice(vrf string) string {
	if vrf == DefaultVRF {
		return ""
	}
	return vrf
}

// CompareVRFs orders the default VRF first, then the VRFs by name.
func CompareVRFs(a, b string) int { return strings.Compare(VRFDevice(a), VRFDevice(b)) }

// VRFUnitPrefix starts the names of a VRF device's units, so that its .network sorts before most of
// the node's own. vrfLinks refuses a Network that still sorts before it and may match the device.
const VRFUnitPrefix = "00-vrf-"

// Membership has the VRF of each Network document, the units that put links in VRFs, and the globs
// of each VRF's links. vrfLinks creates it.
type Membership struct {
	// Networks maps the name of a Network document to the VRF of the links it is the first to
	// match. A Network without links in a VRF is not in the map.
	Networks map[string]string
	// Units are the .network units that networkd reads, in networkd's order. It is empty if there
	// are no VRF documents and no VRF=; use Model.Units in that case.
	Units []Unit
	// Members are the interfaces of the VRF documents and the words of Name= in Networks with their
	// own VRF=. vrfLinks has checked that each Network in a VRF only matches links that these
	// cover, so they cover all links that networkd puts in each VRF.
	Members []Member
}

// LinkVRF returns the VRF that networkd puts the link in: that of the .network unit it uses, or the
// default VRF. If a unit has other [Match] keys, networkd may not use it for the link. If only such
// units put the link in a VRF, LinkVRF returns a refusal, unless that VRF is the default one.
func (m Membership) LinkVRF(link string) (string, error) {
	cs := Candidates(m.Units, link)
	if len(cs) == 0 {
		return DefaultVRF, nil
	}
	unitVRF := func(u Unit) string {
		if vrf, ok := m.Networks[u.Name]; ok {
			return vrf
		}
		return DefaultVRF
	}
	vrf := unitVRF(cs[0])
	for _, u := range cs[1:] {
		if other := unitVRF(u); other != vrf {
			return "", refusals.Errorf("Network", u.Name, "spec.match", "Network %s and Network %s may each be the first to match %s, which puts it in VRF %s or in VRF %s", cs[0].Name, u.Name, link, vrf, other)
		}
	}
	if last := cs[len(cs)-1]; last.Narrowed && vrf != DefaultVRF {
		return "", refusals.Errorf("Network", last.Name, "spec.match", "networkd puts %s in VRF %s only if the other [Match] keys of Network %s match it; give the link a Network that matches it by Name= alone", link, vrf, last.Name)
	}
	return vrf, nil
}

// Links returns the VRF's links as names and globs for nftables: its members without duplicates and
// without those that another member covers. It refuses a word of a Network's Name= that is neither
// a name nor a prefix followed by *, because nftables cannot match it.
func (m Membership) Links(vrf string) ([]string, error) {
	var globs []string
	for _, mem := range m.Members {
		if mem.VRF != vrf {
			continue
		}
		if mem.Text == "" || !InterfaceName.MatchString(mem.Text) {
			return nil, refusals.Errorf("Network", mem.Network, mem.Path, "VRF %s holds the links of Network %s's Name=%s, which nftables cannot match; name them by a name or a prefix and *", vrf, mem.Network, mem.Text)
		}
		globs = append(globs, mem.Text)
	}
	slices.Sort(globs)
	globs = slices.Compact(globs)
	return slices.DeleteFunc(slices.Clone(globs), func(g string) bool {
		return slices.ContainsFunc(globs, func(o string) bool { return o != g && globContains(o, g) })
	}), nil
}

// InterfaceVRFs returns the VRFs, sorted, that the links of a zone's interface or glob i may be in.
// DefaultVRF stands for links in no VRF. A plain name is in the VRF where networkd puts it. A glob
// may match links of each VRF with an overlapping member, and also links in no VRF, unless a member
// covers the whole glob.
func (m Membership) InterfaceVRFs(i string) ([]string, error) {
	if isLiteral(i) {
		vrf, err := m.LinkVRF(i)
		if err != nil {
			return nil, err
		}
		return []string{vrf}, nil
	}
	in, covered := map[string]bool{}, false
	for _, mem := range m.Members {
		if globsOverlap(mem.Glob, i) {
			in[mem.VRF] = true
		}
		covered = covered || globContains(mem.Glob, i)
	}
	if !covered {
		in[DefaultVRF] = true
	}
	return slices.Sorted(maps.Keys(in)), nil
}

// Member is a glob of links in a VRF: an interface of its document, or a word of Name= in the
// Network document Network with its own VRF=. Text is the glob as written in the document. Path is
// the field that contains it, for refusals: the VRF document's spec.interfaces[i], or the Network
// document's value of Name=. If Name= only has negated words, Path is spec.match. VRFPath is the
// field of the Network's VRF=.
type Member struct {
	VRF, Glob, Text, Network, Path, VRFPath string
}

// Unit is a .network unit. For each link, networkd uses the first one by file name whose [Match]
// matches. vrfLinks can only evaluate Name=. It cannot evaluate other keys, because the documents
// do not contain a link's MAC address, driver or other properties, so it only records whether there
// are any.
type Unit struct {
	Name  string
	Match NameMatch
	// VRF is the unit's own VRF=, from the field VRFPath of the Network document. Device is set for
	// the unit of a VRF device.
	VRF, VRFPath string
	Device       bool
	// Narrowed is set if [Match] has other keys. The unit may then not match a link although its
	// Name= does.
	Narrowed bool
}

// nameUnit returns a unit that matches link and has no other [Match] keys.
func nameUnit(name, link string) Unit {
	return Unit{Name: name, Match: NameMatch{Words: []NameWord{{Glob: link, Text: link}}}}
}

// SortUnits sorts units by file name, as networkd does. The names are compared with .network
// appended, so a-b.network sorts before a.network.
func SortUnits(units []Unit) {
	slices.SortStableFunc(units, func(a, b Unit) int { return strings.Compare(a.Name+".network", b.Name+".network") })
}

// sortsBefore returns the refusal of the Network u, which sorts before the unit own and may match
// what own configures, a VRF's device or a WireGuard's link.
func sortsBefore(u Unit, what, own string) error {
	if u.Narrowed {
		return refusals.Errorf("Network", u.Name, "metadata.name", "Network %s may match %s before %s, should its other [Match] keys match it; rename it to sort after %s", u.Name, what, own, own)
	}
	return refusals.Errorf("Network", u.Name, "metadata.name", "Network %s matches %s before %s; rename it to sort after %s", u.Name, what, own, own)
}

// vrfLinks checks the VRF documents against the Network documents and returns the VRF of each
// Network. A VRF contains the links in its interfaces and the links of Networks whose VRF= names
// it. A Network is in the VRF of the links that it may be the first to match. It must not match
// links outside that VRF, so that its VRF= puts exactly the VRF's links there. The WireGuards in
// wireguards join a VRF through their own vrf field. Without VRFs, every link is in the default VRF
// and nothing is checked.
//
// Each step reports all of its refusals. A step only runs if the previous ones passed, because it
// uses their results.
func vrfLinks(vrfs []Named[VRFSpec], links, wireguards []string, docs []Named[map[string]any]) (Membership, error) {
	var none Membership
	if len(vrfs) == 0 && !anyNetworkVRF(docs) {
		return none, nil
	}
	var errs []error
	var members []Member
	for _, v := range vrfs {
		what := "VRF " + v.Name
		// The VRF's rules already refuse these names and tables. networkd could not load a .netdev
		// with either name, because it is not a valid interface name, or with table 0.
		if v.Name == DefaultVRF || len(v.Name) > 15 {
			return none, render.InternalErrorf("%s: a VRF is named as its device, in 15 characters at most, and not %s", what, DefaultVRF)
		}
		if v.Spec.Table == 0 {
			return none, render.InternalErrorf("%s: table 0 is no table of a VRF", what)
		}
		if slices.Contains(links, v.Name) {
			errs = append(errs, refusals.Errorf("VRF", v.Name, "metadata.name", "a Network document names the link %s, the VRF's device", v.Name))
		}
		for j, i := range v.Spec.Interfaces {
			if !InterfaceName.MatchString(i) {
				return none, render.InternalErrorf("%s: %q is no interface name or glob", what, i)
			}
			members = append(members, Member{VRF: v.Name, Glob: i, Text: i, Path: fmt.Sprintf("spec.interfaces[%d]", j)})
		}
	}
	for _, m := range members {
		for _, v := range vrfs {
			if ok, _ := path.Match(m.Glob, v.Name); ok {
				errs = append(errs, refusals.Errorf("VRF", m.VRF, m.Path, "VRF %s's %s covers the device of VRF %s", m.VRF, m.Glob, v.Name))
			}
		}
	}
	units, err := networkUnits(vrfs, docs)
	if err != nil {
		return none, errors.Join(append(errs, err)...)
	}
	for _, u := range units {
		if u.VRF != "" {
			for _, w := range u.Match.Positives() {
				members = append(members, Member{VRF: u.VRF, Glob: w.Glob, Text: w.Text, Network: u.Name, Path: cmp.Or(w.Path, "spec.match"), VRFPath: u.VRFPath})
			}
		}
	}
	errs = append(errs, checkVRFMembers(members)...)
	for _, v := range vrfs {
		if u, own := Candidates(units, v.Name)[0], VRFUnitPrefix+v.Name; u.Name != own {
			errs = append(errs, sortsBefore(u, "the device of VRF "+v.Name, own))
		}
	}
	for _, m := range members {
		if m.Network == "" && slices.Contains(wireguards, m.Glob) {
			errs = append(errs, refusals.Errorf("VRF", m.VRF, m.Path, "VRF %s names %s, the interface of WireGuard %s; set the WireGuard's vrf instead", m.VRF, m.Glob, m.Glob))
			continue
		}
		if cs := Candidates(units, m.Glob); m.Network == "" && isLiteral(m.Glob) && (len(cs) == 0 || cs[len(cs)-1].Narrowed) {
			errs = append(errs, refusals.Errorf("VRF", m.VRF, m.Path, "VRF %s names the interface %s, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so give it one", m.VRF, m.Glob))
		}
	}
	if len(errs) > 0 {
		return none, errors.Join(errs...)
	}
	networks, errs := firstNetworks(units, members)
	if len(errs) > 0 {
		return none, errors.Join(errs...)
	}
	for _, u := range units {
		errs = append(errs, checkNetworkVRF(u, members, networks))
	}
	if err := errors.Join(errs...); err != nil {
		return none, err
	}
	return Membership{Networks: networks, Units: units, Members: members}, nil
}

// anyNetworkVRF reports whether a Network document sets VRF=, even to a value that NetworkVRF
// refuses.
func anyNetworkVRF(networks []Named[map[string]any]) bool {
	for _, n := range networks {
		if vrf, _, err := NetworkVRF("", n.Spec); vrf != "" || err != nil {
			return true
		}
	}
	return false
}

// Units returns the .network units of the model's Network and VRF documents. See networkUnits.
func (d Model) Units() ([]Unit, error) {
	return networkUnits(d.VRFs, d.networkDocs)
}

// networkUnits returns the .network units that networkd reads: those of the Network documents and
// of the VRFs' devices, sorted by file name.
func networkUnits(vrfs []Named[VRFSpec], networks []Named[map[string]any]) ([]Unit, error) {
	var units []Unit
	var errs []error
	for _, n := range networks {
		name, spec := n.Name, n.Spec
		vrf, vrfPath, err := NetworkVRF(name, spec)
		match, matchErr := parseNameMatch(name, spec)
		if err != nil || matchErr != nil {
			errs = append(errs, err, matchErr)
			continue
		}
		narrowed := otherMatchKeys(spec)
		if len(match.Words) == 0 && !narrowed {
			// networkd ignores a .network whose [Match] is empty.
			continue
		}
		units = append(units, Unit{Name: name, Match: match, VRF: vrf, VRFPath: vrfPath, Narrowed: narrowed})
	}
	for _, v := range vrfs {
		u := nameUnit(VRFUnitPrefix+v.Name, v.Name)
		u.Device = true
		units = append(units, u)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	SortUnits(units)
	return units, nil
}

// otherMatchKeys reports whether a Network document's spec sets [Match] keys besides Name=. An
// empty value resets a key in systemd, so a key whose last value is empty does not count.
func otherMatchKeys(spec map[string]any) bool {
	given := map[string]bool{}
	for _, s := range render.OneOrMany(spec["match"]) {
		section, _ := s.(map[string]any)
		for k, v := range section {
			if k == "name" {
				continue
			}
			for _, value := range render.OneOrMany(v) {
				if value == nil {
					continue
				}
				text, isText := value.(string)
				given[k] = !isText || strings.Trim(text, unitWhitespace) != ""
			}
		}
	}
	for _, g := range given {
		if g {
			return true
		}
	}
	return false
}

// Candidates returns the units that networkd may use for the link: those whose Name= matches it, up
// to and including the first without other [Match] keys. units must be sorted.
func Candidates(units []Unit, link string) []Unit {
	var cs []Unit
	for _, u := range units {
		if u.Match.Matches(link) {
			cs = append(cs, u)
			if !u.Narrowed {
				break
			}
		}
	}
	return cs
}

// checkVRFMembers refuses each pair of globs in different VRFs that may match the same link.
func checkVRFMembers(members []Member) []error {
	var errs []error
	for i, a := range members {
		for _, b := range members[i+1:] {
			if a.VRF == b.VRF || !globsOverlap(a.Glob, b.Glob) {
				continue
			}
			switch {
			case a.Network == "" && b.Network == "" && (isLiteral(a.Glob) || isLiteral(b.Glob)):
				link := a.Glob
				if !isLiteral(link) {
					link = b.Glob
				}
				errs = append(errs, refusals.Errorf("VRF", b.VRF, b.Path, "the link %s is in VRF %s and in VRF %s", link, a.VRF, b.VRF))
			case a.Network == "" && b.Network == "":
				errs = append(errs, refusals.Errorf("VRF", b.VRF, b.Path, "VRF %s's %s and VRF %s's %s may hold one link", a.VRF, a.Glob, b.VRF, b.Glob))
			case a.Network == "" || b.Network == "":
				n, v := a, b
				if n.Network == "" {
					n, v = b, a
				}
				errs = append(errs, refusals.Errorf("Network", n.Network, n.VRFPath, "Network %s gives its links VRF=%s, but VRF %s holds them", n.Network, n.VRF, v.VRF))
			default:
				errs = append(errs, refusals.Errorf("Network", b.Network, b.Path, "Network %s gives VRF=%s and Network %s VRF=%s to links both may match", a.Network, a.VRF, b.Network, b.VRF))
			}
		}
	}
	return errs
}

// firstNetworks returns the Network documents that may be the first unit to match a member's links,
// by name, with the member's VRF.
//
// For a plain name, these are its candidates. For a glob, they are the units that may match some of
// its links, up to the first unit that matches all of them. A unit is left out if the units before
// it already match all the links that it shares with the glob.
//
// A unit with other [Match] keys never matches a link for certain. It therefore does not end the
// search and does not hide links from later units. Each member is refused at the first unit that
// causes a refusal.
func firstNetworks(units []Unit, members []Member) (map[string]string, []error) {
	networks := map[string]string{}
	var errs []error
	take := func(u Unit, m Member, after bool) error {
		if u.Device {
			return nil
		}
		if m.Network != "" && u.Name != m.Network && u.VRF != m.VRF {
			return shadowsVRF(units, u, m, after)
		}
		if other, ok := networks[u.Name]; ok && other != m.VRF {
			in := []string{other, m.VRF}
			slices.Sort(in)
			return refusals.Errorf("Network", u.Name, "spec.match", "Network %s matches links of %s; the links of one Network are in one VRF", u.Name, vrfList(in))
		}
		networks[u.Name] = m.VRF
		return nil
	}
	for _, m := range members {
		after := false
		if isLiteral(m.Glob) {
			for _, u := range Candidates(units, m.Glob) {
				if err := take(u, m, after); err != nil {
					errs = append(errs, err)
					break
				}
				after = after || u.Name == m.Network
			}
			continue
		}
		var before []NameMatch
		for _, u := range units {
			if u.Match.MayMatch(m.Glob) && !shadowed(u.Match, m.Glob, before) {
				if err := take(u, m, after); err != nil {
					errs = append(errs, err)
					break
				}
			}
			after = after || u.Name == m.Network
			if u.Narrowed {
				continue
			}
			if u.Match.Covers(m.Glob) {
				break
			}
			before = append(before, u.Match)
		}
	}
	return networks, errs
}

// shadowsVRF returns the refusal of the unit u, which is not in m's VRF but may be the first to
// match links of m, a member from a Network's own VRF=. u either sorts before that Network, or
// after it if that Network's other [Match] keys or negated words may leave links to u. Adding VRF=
// to u automatically would put links in the VRF that networkd does not put there, so this is
// refused.
func shadowsVRF(units []Unit, u Unit, m Member, after bool) error {
	var owner Unit
	if i := slices.IndexFunc(units, func(o Unit) bool { return o.Name == m.Network }); i >= 0 {
		owner = units[i]
	}
	// An empty Text means that Name= is missing or only has negated words.
	links, them := "links of "+m.Text, "them"
	switch {
	case isLiteral(m.Glob):
		links, them = m.Glob, "it"
	case m.Text != "":
	case len(owner.Match.Words) == 0:
		links = "links Network " + m.Network + " may match"
	case after && !owner.Narrowed:
		links = "links Network " + m.Network + "'s Name= negates"
	default:
		links = "links Network " + m.Network + "'s Name= does not negate"
	}
	if after {
		when := "Network " + m.Network + " does not"
		if owner.Narrowed {
			when = "the other [Match] keys of Network " + m.Network + " do not"
		}
		return refusals.Errorf("Network", u.Name, "spec.match", "Network %s matches %s when %s, and networkd then does not apply %s's VRF=%s to %s; give %s VRF=%s", u.Name, links, when, m.Network, m.VRF, them, u.Name, m.VRF)
	}
	first, applies := "is the first", "never applies"
	if u.Narrowed {
		first, applies = "may be the first", "may not apply"
	}
	// u sorts after a Network whose other [Match] keys may not match, so it can still be the first
	// match.
	fix := fmt.Sprintf("give %s VRF=%s, rename it to sort after %s, or drop %s's VRF=", u.Name, m.VRF, m.Network, m.Network)
	if owner.Narrowed {
		fix = fmt.Sprintf("give %s VRF=%s or drop %s's VRF=", u.Name, m.VRF, m.Network)
	}
	return refusals.Errorf("Network", u.Name, "spec.match", "Network %s %s to match %s, so networkd %s Network %s's VRF=%s to %s; %s", u.Name, first, links, applies, m.Network, m.VRF, them, fix)
}

// shadowed reports whether the units before one with the Name= m match every link that m shares
// with the glob. m is then never the first to match one of them.
func shadowed(m NameMatch, glob string, before []NameMatch) bool {
	for _, w := range m.Positives() {
		if globsOverlap(w.Glob, glob) && !slices.ContainsFunc(before, func(b NameMatch) bool { return b.Covers(w.Glob) }) {
			return false
		}
	}
	return true
}

// checkNetworkVRF refuses the unit u of a Network in a VRF if it may match links outside that VRF
// or if its own VRF= names another one.
func checkNetworkVRF(u Unit, members []Member, networks map[string]string) error {
	vrf, ok := networks[u.Name]
	if !ok {
		return nil
	}
	if u.VRF != "" && u.VRF != vrf {
		return refusals.Errorf("Network", u.Name, u.VRFPath, "Network %s gives its links VRF=%s, but VRF %s holds them", u.Name, u.VRF, vrf)
	}
	for _, w := range u.Match.Positives() {
		if slices.ContainsFunc(members, func(m Member) bool { return m.VRF == vrf && globContains(m.Glob, w.Glob) }) {
			continue
		}
		switch {
		case len(u.Match.Words) == 0:
			return refusals.Errorf("Network", u.Name, "spec.match", "Network %s matches by its other [Match] keys alone, as its Name= holds no word networkd takes, so it may match links of VRF %s and links outside it; name its links", u.Name, vrf)
		case w.Text == "":
			return refusals.Errorf("Network", u.Name, "spec.match", "Network %s matches every link its Name= does not negate, links of VRF %s and links outside it; name its links", u.Name, vrf)
		case isLiteral(w.Glob):
			in := []string{"", vrf}
			for _, m := range members {
				if ok, _ := path.Match(m.Glob, w.Glob); ok {
					in[0] = m.VRF
				}
			}
			slices.Sort(in)
			return refusals.Errorf("Network", u.Name, "spec.match", "Network %s matches links of %s; the links of one Network are in one VRF", u.Name, vrfList(in))
		default:
			return refusals.Errorf("Network", u.Name, w.Path, "Network %s's Name=%s may match links of VRF %s and links outside it; name its links", u.Name, w.Text, vrf)
		}
	}
	return nil
}

// vrfList lists VRFs for a message. "" stands for no VRF.
func vrfList(vrfs []string) string {
	names := make([]string, len(vrfs))
	for i, v := range vrfs {
		names[i] = "VRF " + v
		if v == "" {
			names[i] = "no VRF"
		}
	}
	return strings.Join(names, " and ")
}

// NetworkVRF returns the VRF= in the [Network] sections of a Network document, or "" if there is
// none, and the field of its last value, such as spec.network.vrf. An empty VRF= discards the one
// before it, as in systemd.
func NetworkVRF(name string, spec map[string]any) (string, string, error) {
	vrf, at := "", ""
	for si, s := range render.OneOrMany(spec["network"]) {
		section, _ := s.(map[string]any)
		values := render.ItemPath("spec.network", spec["network"], si) + ".vrf"
		for vi, v := range render.OneOrMany(section["vrf"]) {
			if v == nil {
				continue
			}
			if v == "" {
				vrf, at = "", ""
				continue
			}
			value, ok := v.(string)
			if !ok || !PlainInterface.MatchString(value) || vrf != "" && value != vrf {
				return "", "", refusals.Errorf("Network", name, render.ItemPath(values, section["vrf"], vi), "VRF= names one VRF by its name, not %q", fmt.Sprint(v))
			}
			vrf, at = value, render.ItemPath(values, section["vrf"], vi)
		}
	}
	return vrf, at, nil
}
