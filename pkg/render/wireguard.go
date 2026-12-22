package render

import (
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// withWireGuardUnits returns docs with a NetDev and a Network 00-wg-<name> for each WireGuard. The
// NetDev creates the interface with its port, private key, a [WireGuardPeer] per peer and
// RouteTable=, which routes the peers' allowed IPs in its VRF's table. The Network sets the link's
// addresses, VRF and MTU.
//
// Keys are networkd credentials @secret_<secret>.<key>, which chalkd loads from the Secrets, so the
// units contain no keys. withWireGuardUnits refuses a NetDev with a unit's name or that creates a
// device with a WireGuard's name.
func withWireGuardUnits(d derive.Model, byKind, docs map[string]any) (map[string]any, error) {
	wgs, err := d.WireGuardInterfaces()
	if err != nil || len(wgs) == 0 {
		return docs, err
	}
	for _, w := range wgs {
		if unit := derive.WireGuardUnitPrefix + w.Name; documentNamed(byKind, "NetDev", unit) {
			return nil, refusals.Errorf("NetDev", unit, "metadata.name", "NetDev %s takes the name of WireGuard %s's unit; rename the document", unit, w.Name)
		}
		if name, _, at, ok := netDevCreating(byKind, func(device string) bool { return device == w.Name }); ok {
			return nil, refusals.Errorf("NetDev", name, at, "NetDev %s creates the device %s, the interface of WireGuard %s; give the device another name", name, w.Name, w.Name)
		}
	}
	netdevs, _ := docs["NetDev"].([]any)
	networks, _ := docs["Network"].([]any)
	netdevs, networks = slices.Clone(netdevs), slices.Clone(networks)
	for _, w := range wgs {
		what := "WireGuard " + w.Name
		key, err := credential(w.Spec.PrivateKey)
		if err != nil {
			return nil, render.Within(what, err)
		}
		var peers []any
		for _, p := range w.Peers {
			peer := map[string]any{
				"publicKey":  p.Spec.PublicKey,
				"allowedIPs": prefixStrings(p.Spec.AllowedIPs),
			}
			if p.Spec.Endpoint != nil {
				peer["endpoint"] = *p.Spec.Endpoint
			}
			if k := p.Spec.PersistentKeepalive; k != nil {
				peer["persistentKeepalive"] = number(*k)
			}
			if p.Spec.PresharedKey != nil {
				psk, err := credential(*p.Spec.PresharedKey)
				if err != nil {
					return nil, render.Within("WireGuardPeer "+p.Name, err)
				}
				peer["presharedKey"] = psk
			}
			peers = append(peers, peer)
		}
		meta := map[string]any{"name": derive.WireGuardUnitPrefix + w.Name}
		netdev := map[string]any{
			"netDev": map[string]any{"kind": "wireguard", "name": w.Name},
			"wireGuard": map[string]any{
				"listenPort": number(w.Spec.ListenPort),
				"privateKey": key,
				"routeTable": routeTable(w.Table),
			},
		}
		if len(peers) > 0 {
			netdev["wireGuardPeer"] = peers
		}
		netdevs = append(netdevs, map[string]any{"metadata": meta, "spec": netdev})
		network := map[string]any{"address": prefixStrings(w.Spec.Addresses)}
		if w.VRF != derive.DefaultVRF {
			network["vrf"] = w.VRF
		}
		spec := map[string]any{"match": map[string]any{"name": w.Name}, "network": network}
		if w.Spec.MTU != nil {
			spec["link"] = map[string]any{"mtuBytes": number(*w.Spec.MTU)}
		}
		networks = append(networks, map[string]any{"metadata": meta, "spec": spec})
	}
	out := maps.Clone(docs)
	out["NetDev"], out["Network"] = netdevs, networks
	return out, nil
}

// prefixStrings returns the ranges as networkd reads them. The addresses are not masked.
func prefixStrings(ps []netip.Prefix) []any {
	out := make([]any, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

// routeTable returns the value of RouteTable= that routes a WireGuard's allowed IPs in its VRF's
// table. For the main table, this is networkd's name main.
func routeTable(table uint32) any {
	if table == 254 {
		return "main"
	}
	return number(table)
}

// credentialPart matches a Secret's name or key that can be part of the name of a systemd-networkd
// credential. The WireGuard kinds' rules only allow letters, digits, dots, underscores and hyphens.
var credentialPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// credential returns the value @secret_<secret>.<key> for a .netdev's key, which networkd reads
// from its credential of that name. Other characters in the Secret's name or key are an internal
// error.
func credential(r derive.SecretRef) (string, error) {
	name, key := r.SecretRef.Name, r.SecretRef.Key
	if !credentialPart.MatchString(name) || !credentialPart.MatchString(key) {
		return "", render.InternalErrorf("the key's Secret %q and key %q are letters, digits, '.', '_' and '-' alone", name, key)
	}
	return fmt.Sprintf("@secret_%s.%s", name, key), nil
}
