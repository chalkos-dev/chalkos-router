package frr

import (
	"net/netip"
	"slices"
	"strings"
)

// MissingSources are the addresses that the config's protocol route-maps set as the source of
// routes and that held, by VRF, "" for the default one, lacks in the VRF of the route-map's
// protocol line, each once in the config's order. zebra installs no route whose source its VRF
// does not hold, and does not install it again once the VRF does.
func MissingSources(text string, held map[string][]netip.Addr) []netip.Addr {
	sources := map[string]netip.Addr{}
	var missing []netip.Addr
	vrf, routeMap := "", ""
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		switch {
		case len(f) == 2 && f[0] == "vrf":
			vrf = f[1]
		case len(f) == 1 && f[0] == "exit-vrf":
			vrf = ""
		case len(f) == 4 && f[0] == "route-map":
			routeMap = f[1]
		case len(f) == 3 && f[0] == "set" && f[1] == "src":
			if a, err := netip.ParseAddr(f[2]); err == nil {
				sources[routeMap] = a
			}
		// The renderer writes each route-map before the lines that apply it.
		case len(f) == 5 && (f[0] == "ip" || f[0] == "ipv6") && f[1] == "protocol" && f[3] == "route-map":
			if a, ok := sources[f[4]]; ok && !slices.Contains(held[vrf], a) && !slices.Contains(missing, a) {
				missing = append(missing, a)
			}
		}
	}
	return missing
}
