package render

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/networkd"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// RouterNetworkd renders the networkd documents of in to out with chalkos's renderer and the
// networkd schemas in the directory schemas, like chalkos's own networkd output. Before that, it
// adds the units of the VRFs, the NAT64s' links, the WireGuards, the virtual routers' devices and
// policy routing to the documents.
func RouterNetworkd(schemas string, in derive.Input, out string) error {
	d, err := derive.Build(in)
	if err != nil {
		return err
	}
	byKind := make(map[string]any, len(in.Documents))
	for kind, docs := range in.Documents {
		byKind[kind] = docs
	}
	docs, err := withVRFUnits(d.VRFs, d.Membership.Networks, byKind)
	if err != nil {
		return err
	}
	if docs, err = withNAT64Units(d, byKind, docs); err != nil {
		return err
	}
	if docs, err = withWireGuardUnits(d, byKind, docs); err != nil {
		return err
	}
	if docs, err = withVRRPUnits(d, byKind, docs); err != nil {
		return err
	}
	if docs, err = withShaperUnits(d, byKind, docs); err != nil {
		return err
	}
	if docs, err = withPolicyRoutes(d, docs); err != nil {
		return err
	}
	units, err := networkd.Render(schemas, docs)
	if err != nil {
		return err
	}
	return units.Write(out)
}

// number returns n as a JSON number, the type for numbers in the renderer's input.
func number[N uint16 | uint32 | int](n N) json.Number {
	return json.Number(strconv.FormatUint(uint64(n), 10))
}

// withVRFUnits returns byKind with the units of the VRFs:
//
//   - 00-vrf-<name>.netdev with Kind=vrf and the VRF's table.
//   - 00-vrf-<name>.network, which brings the device up, leaves it out of the online state and ends
//     the table with unreachable default routes.
//   - VRF= in each Network that is in a VRF according to networks and does not set it itself.
//
// It refuses a networkd document with the name of a VRF's unit, and a NetDev that creates a device
// with a VRF's name in any [NetDev] section or Name= value.
func withVRFUnits(vrfs []derive.Named[derive.VRFSpec], networks map[string]string, byKind map[string]any) (map[string]any, error) {
	isVRF := func(name string) bool {
		return slices.ContainsFunc(vrfs, func(v derive.Named[derive.VRFSpec]) bool { return v.Name == name })
	}
	for _, kind := range []string{"NetDev", "Network"} {
		docs, _ := byKind[kind].([]any)
		for _, d := range docs {
			doc, _ := d.(map[string]any)
			name, err := render.DocumentName(kind, doc)
			if err != nil {
				return nil, err
			}
			if v, ok := strings.CutPrefix(name, derive.VRFUnitPrefix); ok && isVRF(v) {
				return nil, refusals.Errorf(kind, name, "metadata.name", "%s %s takes the name of VRF %s's units; rename the document", kind, name, v)
			}
		}
	}
	if name, device, at, ok := netDevCreating(byKind, isVRF); ok {
		return nil, refusals.Errorf("NetDev", name, at, "NetDev %s creates the device %s, which VRF %s creates; rename the VRF or the NetDev", name, device, device)
	}
	netdevs, _ := byKind["NetDev"].([]any)
	docs, _ := byKind["Network"].([]any)
	netdevs, docs = slices.Clone(netdevs), slices.Clone(docs)
	for i, d := range docs {
		doc, _ := d.(map[string]any)
		name, _ := render.DocumentName("Network", doc)
		spec, _ := doc["spec"].(map[string]any)
		own, _, _ := derive.NetworkVRF(name, spec)
		if vrf, ok := networks[name]; ok && own != vrf {
			docs[i] = withNetworkValues(doc, "vrf", vrf)
		}
	}
	for _, v := range vrfs {
		unit := map[string]any{"name": derive.VRFUnitPrefix + v.Name}
		netdevs = append(netdevs, map[string]any{"metadata": unit, "spec": map[string]any{
			"netDev": map[string]any{"kind": "vrf", "name": v.Name},
			"vrf":    map[string]any{"table": number(v.Spec.Table)},
		}})
		docs = append(docs, map[string]any{"metadata": unit, "spec": map[string]any{
			"match": map[string]any{"name": v.Name},
			"link":  map[string]any{"requiredForOnline": "no"},
			"route": unreachableDefaults(v.Spec.Table),
		}})
	}
	out := maps.Clone(byKind)
	if out == nil {
		out = map[string]any{}
	}
	out["NetDev"], out["Network"] = netdevs, docs
	return out, nil
}

// withNAT64Units returns docs with a Network 00-n64-<name> for each NAT64, which leaves the link
// n64-<name> unmanaged. router-nat64 configures the link, and networkd would remove its addresses
// and routes. It refuses a Network with such a unit's name or that networkd may use for the link
// first, and a NetDev that creates a device with the link's name.
func withNAT64Units(d derive.Model, byKind, docs map[string]any) (map[string]any, error) {
	if len(d.NAT64) == 0 {
		return docs, nil
	}
	units, err := d.Units()
	if err != nil {
		return nil, err
	}
	networks, _ := docs["Network"].([]any)
	networks = slices.Clone(networks)
	for _, n := range d.NAT64 {
		link, unit := derive.NAT64LinkPrefix+n.Name, nat64UnitPrefix+n.Name
		// The NAT64's rules limit its name to 11 characters, so the link's name is a valid
		// interface name.
		if !derive.PlainInterface.MatchString(link) {
			return nil, render.InternalErrorf("NAT64 %s: its link %s is no interface name of 15 characters", n.Name, link)
		}
		if documentNamed(byKind, "Network", unit) {
			return nil, refusals.Errorf("Network", unit, "metadata.name", "Network %s takes the name of NAT64 %s's unit; rename the document", unit, n.Name)
		}
		if name, _, at, ok := netDevCreating(byKind, func(device string) bool { return device == link }); ok {
			return nil, refusals.Errorf("NetDev", name, at, "NetDev %s creates the device %s, the link of NAT64 %s; give the device another name", name, link, n.Name)
		}
		units = append(units, derive.Unit{Name: unit, Match: derive.NameMatch{Words: []derive.NameWord{{Glob: link, Text: link}}}, Device: true})
		networks = append(networks, map[string]any{"metadata": map[string]any{"name": unit}, "spec": map[string]any{
			"match": map[string]any{"name": link},
			"link":  map[string]any{"unmanaged": "yes"},
		}})
	}
	derive.SortUnits(units)
	for _, n := range d.NAT64 {
		link, own := derive.NAT64LinkPrefix+n.Name, nat64UnitPrefix+n.Name
		if u := derive.Candidates(units, link)[0]; u.Name != own {
			if u.Narrowed {
				return nil, refusals.Errorf("Network", u.Name, "metadata.name", "Network %s may match the link %s of NAT64 %s before %s, should its other [Match] keys match it; rename it to sort after %s", u.Name, link, n.Name, own, own)
			}
			return nil, refusals.Errorf("Network", u.Name, "metadata.name", "Network %s matches the link %s of NAT64 %s before %s; rename it to sort after %s", u.Name, link, n.Name, own, own)
		}
	}
	out := maps.Clone(docs)
	out["Network"] = networks
	return out, nil
}

// vrfDefaultMetric is the metric of the unreachable default routes at the end of a VRF's table. FRR
// reads the highest byte of a kernel route's metric as its distance, which is 255 here. A default
// route from BGP or from a member's Network therefore takes precedence.
const vrfDefaultMetric = "4278198272"

// unreachableDefaults returns the [Route] sections in a VRF device's .network that end the VRF's
// table with unreachable default routes for both families. Without them, a lookup without a match
// in the VRF's table would continue in the main table. The VRF's traffic would then follow the
// default VRF's routes, and the loose reverse-path filter would accept sources that only the
// default VRF reaches.
func unreachableDefaults(table uint32) []any {
	t := number(table)
	var routes []any
	for _, destination := range []string{"0.0.0.0/0", "::/0"} {
		routes = append(routes, map[string]any{
			"type":        "unreachable",
			"destination": destination,
			"table":       t,
			"metric":      json.Number(vrfDefaultMetric),
		})
	}
	return routes
}

// withNetworkValues returns a copy of the Network document doc with values added to key in its
// [Network] sections, such as VRF= or MACVLAN=. They are added after the values in the last
// [Network] section that sets the key, or otherwise in the first [Network] section, which is
// created if there is none. For VRF=, the last value counts.
func withNetworkValues(doc map[string]any, key string, values ...string) map[string]any {
	spec, _ := doc["spec"].(map[string]any)
	spec = maps.Clone(spec)
	if spec == nil {
		spec = map[string]any{}
	}
	list, isList := spec["network"].([]any)
	sections := slices.Clone(list)
	if !isList || len(sections) == 0 {
		sections = []any{spec["network"]}
		if isList {
			sections = []any{nil}
		}
	}
	at := 0
	for i, s := range sections {
		if section, _ := s.(map[string]any); section[key] != nil {
			at = i
		}
	}
	section, _ := sections[at].(map[string]any)
	section = maps.Clone(section)
	if section == nil {
		section = map[string]any{}
	}
	var all []any
	if old := section[key]; old != nil {
		all = slices.Clone(render.OneOrMany(old))
	}
	for _, v := range values {
		all = append(all, v)
	}
	if len(all) == 1 {
		section[key] = all[0]
	} else {
		section[key] = all
	}
	sections[at] = section
	if isList {
		spec["network"] = sections
	} else {
		spec["network"] = sections[0]
	}
	out := maps.Clone(doc)
	out["spec"] = spec
	return out
}

// documentNamed reports whether byKind has a document with the given kind and name.
func documentNamed(byKind map[string]any, kind, name string) bool {
	docs, _ := byKind[kind].([]any)
	return slices.ContainsFunc(docs, func(d any) bool {
		doc, _ := d.(map[string]any)
		n, _ := render.DocumentName(kind, doc)
		return n == name
	})
}

// netDevCreating finds a NetDev in byKind that creates a device for which is returns true, in any
// [NetDev] section or Name= value. It returns the document, the device and the path of its name.
func netDevCreating(byKind map[string]any, is func(device string) bool) (doc, device, path string, ok bool) {
	netdevs, _ := byKind["NetDev"].([]any)
	for _, d := range netdevs {
		m, _ := d.(map[string]any)
		name, _ := render.DocumentName("NetDev", m)
		spec, _ := m["spec"].(map[string]any)
		for si, s := range render.OneOrMany(spec["netDev"]) {
			section, _ := s.(map[string]any)
			for ni, n := range render.OneOrMany(section["name"]) {
				if device, _ := n.(string); is(device) {
					return name, device, render.ItemPath(render.ItemPath("spec.netDev", spec["netDev"], si)+".name", section["name"], ni), true
				}
			}
		}
	}
	return "", "", "", false
}
