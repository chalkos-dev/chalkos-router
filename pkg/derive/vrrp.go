package derive

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// VRRPDevice is the macvlan device with a virtual router's addresses of one address family. It has
// the virtual MAC address of that family, by which vrrpd finds it on the virtual router's link.
type VRRPDevice struct {
	Name      string
	Family    Family
	MAC       string
	Addresses []netip.Prefix
}

// VRRPRouter is a VRRP document with the VRF of its link and one device per address family of its
// addresses, IPv4 first.
type VRRPRouter struct {
	Name string
	Spec VRRPSpec
	VRF  string
	// Table is the routing table of the VRF. For the default VRF it is 254, the main table.
	Table   uint32
	Devices []VRRPDevice
}

// VRRPDeviceName returns the name of a virtual router's device for the family: vrrp4-<vrid> or
// vrrp6-<vrid>.
func VRRPDeviceName(f Family, vrid int) string {
	if f == IPv6 {
		return fmt.Sprintf("vrrp6-%d", vrid)
	}
	return fmt.Sprintf("vrrp4-%d", vrid)
}

// vrrpMAC returns the virtual MAC address of a virtual router for the family, as defined by RFC
// 5798.
func vrrpMAC(f Family, vrid int) string {
	if f == IPv6 {
		return fmt.Sprintf("00:00:5e:00:02:%02x", vrid)
	}
	return fmt.Sprintf("00:00:5e:00:01:%02x", vrid)
}

// VRRPRouters returns the VRRP documents with their VRFs and devices. It refuses, reporting each
// fault once:
//
//   - a link that is the device of a VRF or of a virtual router,
//   - a link of a WireGuard, which has no MAC address,
//   - a link of a NAT64, which networkd does not manage,
//   - an address that a Network gives a link, a WireGuard has or two virtual routers share,
//   - a device with the name of a VRF or a WireGuard.
//
// An invalid interface name is an internal error, because frr.conf writes it unquoted.
func (d Model) VRRPRouters() ([]VRRPRouter, error) {
	devices := d.Devices()
	held := map[netip.Addr]string{}
	var errs []error
	tables := d.vrfTables()
	out := make([]VRRPRouter, 0, len(d.VRRP))
	for _, v := range d.VRRP {
		link := v.Spec.Interface
		if !PlainInterface.MatchString(link) {
			return nil, render.InternalErrorf("VRRP %s: its interface %q is no interface name", v.Name, link)
		}
		switch {
		case slices.Contains(devices, link):
			errs = append(errs, refusals.Errorf("VRRP", v.Name, "spec.interface", "%s is the device of VRF %s, which holds no virtual router; give a link of the VRF", link, link))
			continue
		case IsVRRPDevice(link):
			errs = append(errs, refusals.Errorf("VRRP", v.Name, "spec.interface", "%s is a name of the virtual routers' devices, which hold no virtual router; give the link they are on", link))
			continue
		case slices.ContainsFunc(d.WireGuards, func(w Named[WireGuardSpec]) bool { return w.Name == link }):
			errs = append(errs, refusals.Errorf("VRRP", v.Name, "spec.interface", "%s is the link of WireGuard %s, which has no MAC address for a virtual router; give an Ethernet link", link, link))
			continue
		case slices.ContainsFunc(d.NAT64, func(n Named[NAT64Spec]) bool { return NAT64LinkPrefix+n.Name == link }):
			errs = append(errs, refusals.Errorf("VRRP", v.Name, "spec.interface", "%s is the link of NAT64 %s, which networkd leaves alone; give a link of a Network", link, strings.TrimPrefix(link, NAT64LinkPrefix)))
			continue
		}
		vrf, err := d.Membership.LinkVRF(link)
		if err != nil {
			return nil, err
		}
		r := VRRPRouter{Name: v.Name, Spec: v.Spec, VRF: vrf, Table: tables[vrf]}
		for i, a := range v.Spec.Addresses {
			field := fmt.Sprintf("spec.addresses[%d]", i)
			for _, n := range d.Addresses {
				if n.Prefix.Addr() == a.Addr() {
					errs = append(errs, refusals.Errorf("VRRP", v.Name, field, "Network %s gives a link the address %s, which the virtual router holds; drop it from the Network", n.Network, a.Addr()))
				}
			}
			for _, w := range d.WireGuards {
				if slices.ContainsFunc(w.Spec.Addresses, func(p netip.Prefix) bool { return p.Addr() == a.Addr() }) {
					errs = append(errs, refusals.Errorf("VRRP", v.Name, field, "WireGuard %s has the address %s, which the virtual router holds; drop it from the WireGuard", w.Name, a.Addr()))
				}
			}
			if other, ok := held[a.Addr()]; ok {
				errs = append(errs, refusals.Errorf("VRRP", v.Name, field, "VRRP %s holds %s already; give each virtual address to one virtual router", other, a.Addr()))
			}
			held[a.Addr()] = v.Name
		}
		for _, f := range []Family{IPv4, IPv6} {
			var addresses []netip.Prefix
			for _, a := range v.Spec.Addresses {
				if a.Addr().Is4() == (f == IPv4) {
					addresses = append(addresses, a)
				}
			}
			if len(addresses) == 0 {
				continue
			}
			name := VRRPDeviceName(f, v.Spec.VRID)
			if slices.Contains(devices, name) || slices.ContainsFunc(d.WireGuards, func(w Named[WireGuardSpec]) bool { return w.Name == name }) {
				errs = append(errs, refusals.Errorf("VRRP", v.Name, "spec.vrid", "the virtual router's device %s takes the name of a VRF or WireGuard %s; give the virtual router another ID or the other device another name", name, name))
			}
			r.Devices = append(r.Devices, VRRPDevice{Name: name, Family: f, MAC: vrrpMAC(f, v.Spec.VRID), Addresses: addresses})
		}
		out = append(out, r)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// vrrpDevice matches the names that VRRPDeviceName returns for the VRIDs 1 to 255.
var vrrpDevice = regexp.MustCompile(`^vrrp[46]-(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9][0-9]?)$`)

// IsVRRPDevice reports whether name is the name of a virtual router's device.
func IsVRRPDevice(name string) bool { return vrrpDevice.MatchString(name) }

// CheckVRRPNetwork refuses the Network that networkd uses for a virtual router's link in two cases:
//
//   - It has Unmanaged=yes. networkd would then not create the virtual router's devices.
//   - The virtual router has IPv4 addresses, but the Network gives the link no IPv4 address, neither
//     static nor by DHCP. vrrpd sends IPv4 advertisements from that address and does not start an
//     IPv4 virtual router without it. Every router would then keep the virtual addresses.
func (d Model) CheckVRRPNetwork(r VRRPRouter, network string) error {
	spec := d.Networks[network]
	if unitBool(spec, [2]string{"link", "unmanaged"}) {
		return refusals.Errorf("Network", network, "spec.link.unmanaged", "Network %s leaves %s, the link of VRRP %s, unmanaged, so networkd creates none of the virtual router's devices; give the link a Network that networkd manages", network, r.Spec.Interface, r.Name)
	}
	if len(r.Devices) == 0 || r.Devices[0].Family != IPv4 {
		return nil
	}
	if slices.ContainsFunc(d.Addresses, func(a NetworkAddress) bool { return a.Network == network && a.Prefix.Addr().Is4() }) {
		return nil
	}
	dhcp4 := false
	for _, s := range render.OneOrMany(spec["network"]) {
		sec, _ := s.(map[string]any)
		for _, v := range render.OneOrMany(sec["dhcp"]) {
			// DHCP= can be yes, no, ipv4 or ipv6. The last value counts.
			text, _ := v.(string)
			b, _ := systemdBool(v)
			dhcp4 = b || strings.EqualFold(strings.Trim(text, unitWhitespace), "ipv4")
		}
	}
	if dhcp4 {
		return nil
	}
	return refusals.Errorf("VRRP", r.Name, "spec.addresses", "Network %s gives %s, the link of VRRP %s, no IPv4 address, which vrrpd sends the virtual router's IPv4 advertisements from; give the link an IPv4 address of its own, or DHCP: ipv4", network, r.Spec.Interface, r.Name)
}
