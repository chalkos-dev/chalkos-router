package frr

import (
	"net/netip"
	"slices"
	"strings"
)

// MissingSources are the addresses of the config's set src commands that held lacks, each once in
// the config's order. zebra installs no route whose source no link holds, and does not install it
// again once a link does.
func MissingSources(text string, held []netip.Addr) []netip.Addr {
	var missing []netip.Addr
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != "set" || f[1] != "src" {
			continue
		}
		if a, err := netip.ParseAddr(f[2]); err == nil && !slices.Contains(held, a) && !slices.Contains(missing, a) {
			missing = append(missing, a)
		}
	}
	return missing
}
