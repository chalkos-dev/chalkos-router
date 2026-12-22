package derive

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"

	frrrender "github.com/chalkos-dev/chalkos-router/pkg/frr/render"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// PeerGroupPrefix starts the name of each BGPPeer document's peer group in frr.conf. frr.service
// uses the name to fill in the password, and the router's hooks use it to find the document of a
// session that FRR reports.
const PeerGroupPrefix = frrrender.PeerGroupPrefix

// Session is a BGP session of a BGPPeer document. Its neighbour is named as in bgpd: the peer's
// address or, for a session on a link, the link's name.
type Session struct {
	Neighbour string
	OnLink    bool
}

// Sessions returns each BGPPeer's sessions by document name. A session's neighbour is the peer's
// address, its interface, or a link of its VRF that matches one of its globs. The Network documents
// list the links. A peer with a listen range has no sessions, because its neighbours open them.
//
// Sessions refuses each peer at its first fault. It then refuses sessions and listen ranges that
// two peers of a VRF share. It also returns an internal error for an invalid interface name,
// because frr.conf and the firewall write the name unquoted.
func (d Model) Sessions() (map[string][]Session, error) {
	out := map[string][]Session{}
	devices := d.Devices()
	var errs []error
	for _, p := range d.Peers {
		ss, err := d.sessions(p, devices)
		if render.IsInternal(err) {
			return nil, render.Within("BGPPeer "+p.Name, err)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out[p.Name] = ss
	}
	// owner has the peer of each session, by VRF and neighbour, to find duplicates.
	owner := map[string]string{}
	for _, p := range d.Peers {
		vrf := VRFOf(p.Spec.VRF)
		for _, s := range out[p.Name] {
			key := vrf + " " + s.Neighbour
			if other, ok := owner[key]; ok {
				errs = append(errs, refusals.Errorf("BGPPeer", p.Name, peerField(p.Spec), "BGPPeer %s and BGPPeer %s both name %s in the VRF %s; give each session one peer", other, p.Name, s.Neighbour, vrf))
				continue
			}
			owner[key] = p.Name
		}
	}
	// bgpd refuses a listen range that overlaps another one of its instance, and the whole reload
	// would fail. Refuse it here instead, at the field of the later peer.
	for i, p := range d.Peers {
		if p.Spec.Listen == nil {
			continue
		}
		vrf, r := VRFOf(p.Spec.VRF), p.Spec.Listen.Range.Masked()
		for _, q := range d.Peers[:i] {
			if q.Spec.Listen == nil || VRFOf(q.Spec.VRF) != vrf || !q.Spec.Listen.Range.Overlaps(r) {
				continue
			}
			errs = append(errs, refusals.Errorf("BGPPeer", p.Name, "spec.listen.range", "the listen range %s of BGPPeer %s overlaps %s of BGPPeer %s in the VRF %s; give each neighbour one peer", r, p.Name, q.Spec.Listen.Range.Masked(), q.Name, vrf))
			break
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// sessions returns the sessions of the peer p. Its interfaces must not match any of devices, the
// VRFs' devices. bgpd runs no session on such a device. The firewall's input hook sees it as the
// iifname of every packet from the VRF's links, so the peer's ports would be open on all of them.
func (d Model) sessions(p Named[PeerSpec], devices []string) ([]Session, error) {
	s, vrf := p.Spec, VRFOf(p.Spec.VRF)
	switch {
	case s.Listen != nil:
		return nil, nil
	case s.Address != nil:
		return []Session{{Neighbour: s.Address.String()}}, nil
	case s.Interface != nil:
		if !PlainInterface.MatchString(*s.Interface) {
			return nil, render.InternalErrorf("interface %q is no interface name", *s.Interface)
		}
		if dev, ok := deviceMatch(*s.Interface, devices); ok {
			return nil, refusals.Errorf("BGPPeer", p.Name, "spec.interface", "interface %s is the device of VRF %s", dev, dev)
		}
		// The BGPPeer's rules already refuse an interface named like an address. The link's VRF is
		// only known here.
		linkIn, err := d.Membership.LinkVRF(*s.Interface)
		if err != nil {
			return nil, err
		}
		if linkIn != vrf {
			return nil, refusals.Errorf("BGPPeer", p.Name, "spec.interface", "interface %s is in the VRF %s, not in the peer's VRF %s", *s.Interface, linkIn, vrf)
		}
		return []Session{{Neighbour: *s.Interface, OnLink: true}}, nil
	}
	if len(s.Interfaces) == 0 {
		return nil, render.InternalErrorf("interfaces names no interface")
	}
	for i, glob := range s.Interfaces {
		if !InterfaceName.MatchString(glob) {
			return nil, render.InternalErrorf("interfaces: %q is no interface name or glob", glob)
		}
		if dev, ok := deviceMatch(glob, devices); ok {
			return nil, refusals.Errorf("BGPPeer", p.Name, fmt.Sprintf("spec.interfaces[%d]", i), "%s matches %s, the device of VRF %s", glob, dev, dev)
		}
	}
	var out []Session
	// own and other count the links that each glob matches in the peer's VRF and in other VRFs.
	own, other := map[string]int{}, map[string]int{}
	for _, link := range d.Links {
		var globs []string
		for _, glob := range s.Interfaces {
			if MatchesGlob(glob, link) {
				globs = append(globs, glob)
			}
		}
		if len(globs) == 0 {
			continue
		}
		linkIn, err := d.Membership.LinkVRF(link)
		if err != nil {
			return nil, err
		}
		count := own
		if linkIn != vrf {
			count = other
		}
		for _, glob := range globs {
			count[glob]++
		}
		if linkIn != vrf {
			continue
		}
		// bgpd names a session on a link after the interface, so a link named like an address would
		// be ambiguous. The BGPPeer's rules already refuse such names, but cannot see the links
		// that a glob matches.
		if _, err := netip.ParseAddr(link); err == nil {
			return nil, refusals.Errorf("BGPPeer", p.Name, fmt.Sprintf("spec.interfaces[%d]", slices.Index(s.Interfaces, globs[0])), "interface %q is an address, which FRR cannot tell from a neighbour's", link)
		}
		out = append(out, Session{Neighbour: link, OnLink: true})
	}
	for i, glob := range s.Interfaces {
		if own[glob] == 0 && other[glob] > 0 {
			return nil, refusals.Errorf("BGPPeer", p.Name, fmt.Sprintf("spec.interfaces[%d]", i), "%s matches no link of VRF %s, only links of other VRFs", glob, vrf)
		}
	}
	return out, nil
}

// peerField returns the field of a BGPPeer that sets its sessions: address, interface or
// interfaces.
func peerField(s PeerSpec) string {
	switch {
	case s.Address != nil:
		return "spec.address"
	case s.Interface != nil:
		return "spec.interface"
	}
	return "spec.interfaces"
}
