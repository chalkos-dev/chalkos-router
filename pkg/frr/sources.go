package frr

import (
	"net/netip"
	"slices"
	"strings"
)

// WithoutMissingSources is the config without each protocol line that applies a route-map whose
// source address held, by VRF, "" for the default one, lacks in the line's VRF, and those
// addresses, each once in the config's order. zebra installs no route whose source its VRF does
// not hold, and does not install it again once the VRF does; without the line, it installs the
// routes from the address the kernel picks. A route-map that does more than set the source, as a
// filter does, keeps its line, though its source counts as missing.
func WithoutMissingSources(text string, held map[string][]netip.Addr) (string, []netip.Addr) {
	var b strings.Builder
	sources := map[string]netip.Addr{}
	more := map[string]bool{}
	var missing []netip.Addr
	vrf, routeMap := "", ""
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		// Blank lines and comments leave the context as they find it, as Parse reads them.
		if len(f) == 0 || strings.HasPrefix(f[0], "!") {
			b.WriteString(line)
			continue
		}
		indented := strings.TrimLeft(line, " \t") != line
		switch {
		case indented && routeMap != "" && len(f) == 1 && f[0] == "exit":
			routeMap = ""
		case indented && routeMap != "":
			if len(f) == 3 && f[0] == "set" && f[1] == "src" {
				if a, err := netip.ParseAddr(f[2]); err == nil {
					sources[routeMap] = a
					break
				}
			}
			more[routeMap] = true
		case len(f) == 4 && f[0] == "route-map":
			routeMap = f[1]
			more[routeMap] = more[routeMap] || f[2] != "permit"
		case !indented:
			routeMap = ""
		}
		switch {
		case len(f) == 2 && f[0] == "vrf":
			vrf = f[1]
		case len(f) == 1 && f[0] == "exit-vrf":
			vrf = ""
		// The renderer writes each route-map before the lines that apply it.
		case len(f) == 5 && (f[0] == "ip" || f[0] == "ipv6") && f[1] == "protocol" && f[3] == "route-map":
			if a, ok := sources[f[4]]; ok && !slices.Contains(held[vrf], a) {
				if !slices.Contains(missing, a) {
					missing = append(missing, a)
				}
				if !more[f[4]] {
					continue
				}
			}
		}
		b.WriteString(line)
	}
	return b.String(), missing
}
