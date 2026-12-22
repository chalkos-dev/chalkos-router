package render

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// These are vrrpd's defaults for a virtual router. FRR's running config leaves them out.
const (
	vrrpPriority = 100
	vrrpInterval = 1000
)

// writeVRRP renders each virtual router on its link in the format of FRR's running config: VRRPv3,
// its addresses, and its priority, advertisement interval and preemption if they differ from
// vrrpd's defaults. vrrpd finds the addresses on the virtual router's devices, which
// router-networkd creates.
func writeVRRP(b *strings.Builder, routers []derive.VRRPRouter) {
	for _, r := range routers {
		s := r.Spec
		fmt.Fprintf(b, "interface %s\n", s.Interface)
		fmt.Fprintf(b, " vrrp %d version 3\n", s.VRID)
		if s.Priority != vrrpPriority {
			fmt.Fprintf(b, " vrrp %d priority %d\n", s.VRID, s.Priority)
		}
		if s.AdvertisementIntervalMs != vrrpInterval {
			fmt.Fprintf(b, " vrrp %d advertisement-interval %d\n", s.VRID, s.AdvertisementIntervalMs)
		}
		for _, d := range r.Devices {
			for _, a := range d.Addresses {
				if d.Family == derive.IPv6 {
					fmt.Fprintf(b, " vrrp %d ipv6 %s\n", s.VRID, a.Addr())
				} else {
					fmt.Fprintf(b, " vrrp %d ip %s\n", s.VRID, a.Addr())
				}
			}
		}
		if !s.Preempt {
			fmt.Fprintf(b, " no vrrp %d preempt\n", s.VRID)
		}
		b.WriteString("exit\n!\n")
	}
}

// vrrpUnitPrefix starts the names of the units for a virtual router's device, 00-<device>.
const vrrpUnitPrefix = "00-"

// withVRRPUnits returns docs with a .netdev and a .network 00-<device> for each device of a virtual
// router. The Network that networkd uses for the virtual router's link gets the devices as
// MACVLAN=.
//
// A device is a macvlan in bridge mode with the family's virtual MAC address. A backup, whose
// device vrrpd holds down, therefore still receives the master's advertisements on the link. The
// device gets its addresses without a carrier, because a backup's device starts without one, and
// keeps them while it is down. It does not affect the link's online state.
//
// The IPv4 device has no IPv6 link-local address, because it would be the same on every router of
// the link. The IPv6 device has a random one, from which vrrpd sends advertisements and which must
// differ from the other routers' addresses. It ignores router advertisements, because the other
// routers' devices send them.
//
// withVRRPUnits refuses:
//
//   - a link that no Network matches, or whose Network's other [Match] keys may not match it,
//   - a Network that derive.Model.CheckVRRPNetwork refuses,
//   - a Network or NetDev that conflicts with a device's units or name, or that networkd may use for
//     the device first.
func withVRRPUnits(d derive.Model, byKind, docs map[string]any) (map[string]any, error) {
	if len(d.VRRP) == 0 {
		return docs, nil
	}
	routers, err := d.VRRPRouters()
	if err != nil {
		return nil, err
	}
	units, err := d.Units()
	if err != nil {
		return nil, err
	}
	netdevs, _ := docs["NetDev"].([]any)
	networks, _ := docs["Network"].([]any)
	netdevs, networks = slices.Clone(netdevs), slices.Clone(networks)
	// devices has the devices for each Network that networkd uses for a link, by the Network's
	// name.
	devices := map[string][]string{}
	var own []derive.Unit
	for _, r := range routers {
		link := r.Spec.Interface
		cs := derive.Candidates(units, link)
		switch {
		case len(cs) == 0:
			return nil, refusals.Errorf("VRRP", r.Name, "spec.interface", "no Network matches %s, whose Network takes the virtual router's devices; give the link a Network", link)
		case cs[0].Narrowed:
			return nil, refusals.Errorf("Network", cs[0].Name, "spec.match", "networkd picks Network %s for %s, the link of VRRP %s, only if its other [Match] keys match it; give the link a Network that matches it by Name= alone", cs[0].Name, link, r.Name)
		case !namesOnly(cs[0], link):
			return nil, refusals.Errorf("Network", cs[0].Name, "spec.match", "Network %s may match other links than %s, the link of VRRP %s, and networkd would put the virtual router's devices on each; give %s a Network of its own", cs[0].Name, link, r.Name, link)
		}
		if err := d.CheckVRRPNetwork(r, cs[0].Name); err != nil {
			return nil, err
		}
		for _, dev := range r.Devices {
			unit := vrrpUnitPrefix + dev.Name
			for _, kind := range []string{"Network", "NetDev"} {
				if documentNamed(byKind, kind, unit) {
					return nil, refusals.Errorf(kind, unit, "metadata.name", "%s %s takes the name of the unit of VRRP %s's device %s; rename the document", kind, unit, r.Name, dev.Name)
				}
			}
			if name, _, at, ok := netDevCreating(byKind, func(device string) bool { return device == dev.Name }); ok {
				return nil, refusals.Errorf("NetDev", name, at, "NetDev %s creates the device %s, which VRRP %s creates; give the device another name", name, dev.Name, r.Name)
			}
			devices[cs[0].Name] = append(devices[cs[0].Name], dev.Name)
			meta := map[string]any{"name": unit}
			netdevs = append(netdevs, map[string]any{"metadata": meta, "spec": map[string]any{
				"netDev":  map[string]any{"kind": "macvlan", "name": dev.Name, "macAddress": dev.MAC},
				"macvlan": map[string]any{"mode": "bridge"},
			}})
			network := map[string]any{
				"address":                 prefixStrings(dev.Addresses),
				"configureWithoutCarrier": "yes",
				"ignoreCarrierLoss":       "yes",
				"linkLocalAddressing":     "no",
			}
			if dev.Family == derive.IPv6 {
				network["linkLocalAddressing"] = "ipv6"
				network["ipv6LinkLocalAddressGenerationMode"] = "random"
				network["ipv6AcceptRA"] = "no"
			}
			if r.VRF != derive.DefaultVRF {
				network["vrf"] = r.VRF
			}
			networks = append(networks, map[string]any{"metadata": meta, "spec": map[string]any{
				"match":   map[string]any{"name": dev.Name},
				"network": network,
				"link":    map[string]any{"requiredForOnline": "no"},
			}})
			own = append(own, derive.Unit{Name: unit, Match: derive.NameMatch{Words: []derive.NameWord{{Glob: dev.Name, Text: dev.Name}}}, Device: true})
		}
	}
	units = append(units, own...)
	derive.SortUnits(units)
	for _, u := range own {
		dev := u.Match.Words[0].Glob
		if c := derive.Candidates(units, dev)[0]; c.Name != u.Name {
			if c.Narrowed {
				return nil, refusals.Errorf("Network", c.Name, "metadata.name", "Network %s may match the device %s of a virtual router before %s, should its other [Match] keys match it; rename it to sort after %s", c.Name, dev, u.Name, u.Name)
			}
			return nil, refusals.Errorf("Network", c.Name, "metadata.name", "Network %s matches the device %s of a virtual router before %s; rename it to sort after %s", c.Name, dev, u.Name, u.Name)
		}
	}
	for i, n := range networks {
		doc, _ := n.(map[string]any)
		name, _ := render.DocumentName("Network", doc)
		if l, ok := devices[name]; ok {
			networks[i] = withNetworkValues(doc, "macvlan", l...)
		}
	}
	out := maps.Clone(docs)
	out["NetDev"], out["Network"] = netdevs, networks
	return out, nil
}

// namesOnly reports whether the unit's Name= only matches the link, by its name.
func namesOnly(u derive.Unit, link string) bool {
	p := u.Match.Positives()
	return len(p) == 1 && p[0].Glob == link
}
