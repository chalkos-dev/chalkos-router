package derive

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// CheckListeners refuses, each document at its first fault, an address of listen of a Resolver
// that Network documents give only to links of other VRFs than the resolver's: its sockets are
// bound to its VRF and never see its queries. An address the documents do not give, such as one
// from DHCP, passes. The set check has refused two resolvers of one VRF.
func (d Model) CheckListeners() error {
	var errs []error
	for _, r := range d.Resolvers {
		errs = append(errs, d.checkListen("Resolver", r.Name, "the resolver", VRFOf(r.Spec.VRF), r.Spec.Listen))
	}
	return errors.Join(errs...)
}

// CheckTimeServerListeners refuses, as CheckListeners does for a Resolver, an address of listen
// of a TimeServer that Network documents give only to links of VRFs: chrony runs in the default
// VRF.
func (d Model) CheckTimeServerListeners() error {
	var errs []error
	for _, s := range d.TimeServers {
		errs = append(errs, d.checkListen("TimeServer", s.Name, "the time server", DefaultVRF, s.Spec.Listen))
	}
	return errors.Join(errs...)
}

// CheckRouteSources refuses, each document at its first fault, an address of a BGP document's
// routeSource that no Network document gives to a link of its VRF, as the kernel refuses a route
// whose source the VRF does not hold.
func (d Model) CheckRouteSources() error {
	var errs []error
	for _, g := range d.BGP {
		vrf := VRFOf(g.Spec.VRF)
		for _, s := range []struct {
			field string
			addr  *netip.Addr
		}{{"ipv4", g.Spec.RouteSource.IPv4}, {"ipv6", g.Spec.RouteSource.IPv6}} {
			if s.addr != nil && !slices.ContainsFunc(d.Addresses, func(n NetworkAddress) bool { return n.Prefix.Addr() == *s.addr && d.vrfOfNetwork(n.Network) == vrf }) {
				errs = append(errs, refusals.Errorf("BGP", g.Name, "spec.routeSource."+s.field, "no Network document gives the address %s to a link of VRF %s, and the kernel installs no route whose source its VRF does not hold; give it to a link of the VRF, such as a dummy one", *s.addr, vrf))
				break
			}
		}
	}
	return errors.Join(errs...)
}

// checkListen refuses the first address of listen, of the service of the document kind/name in
// the VRF vrf, that Network documents give only to links of other VRFs.
func (d Model) checkListen(kind, name, service, vrf string, listen []netip.Addr) error {
	for i, a := range listen {
		var others []string
		mine := false
		for _, n := range d.Addresses {
			if n.Prefix.Addr() != a {
				continue
			}
			if v := d.vrfOfNetwork(n.Network); v == vrf {
				mine = true
			} else if other := "Network " + n.Network + " in VRF " + v; !slices.Contains(others, other) {
				others = append(others, other)
			}
		}
		if !mine && len(others) > 0 {
			return refusals.Errorf(kind, name, fmt.Sprintf("spec.listen[%d]", i), "the address %s of listen belongs to links of %s alone, so %s of VRF %s never receives its queries; listen on an address of the VRF's links", a, strings.Join(others, " and "), service, vrf)
		}
	}
	return nil
}
