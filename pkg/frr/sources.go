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
// filter does, keeps its line, though its source counts as missing. It reads the config as Parse
// does; a config Parse refuses, which the reload could not apply either, stays whole with Parse's
// error, as its sources cannot be checked.
func WithoutMissingSources(text string, held map[string][]netip.Addr) (string, []netip.Addr, error) {
	c, err := Parse(text)
	if err != nil {
		return text, nil, err
	}
	sources := map[string][]netip.Addr{}
	more := map[string]bool{}
	// Parse keeps an entry's first header, but a later one of the same sequence number changes its
	// action.
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) == 4 && f[0] == "route-map" && f[2] != "permit" {
			more[f[1]] = true
		}
	}
	for _, ctx := range c.Contexts {
		if ctx.kind != routeMap {
			continue
		}
		name := strings.Fields(ctx.Keys[0])[1]
		more[name] = more[name] || len(ctx.Lines) == 0
		// An entry's last set src replaces the ones before it.
		var last netip.Addr
		for _, l := range ctx.Lines {
			a, ok := setSource(l.Text)
			if ok {
				last = a
			}
			more[name] = more[name] || !ok
		}
		if last.IsValid() {
			sources[name] = append(sources[name], last)
		}
	}
	var missing []netip.Addr
	left := map[string]bool{}
	for _, ctx := range c.Contexts {
		in := ""
		switch ctx.kind {
		case root:
		case vrf:
			in = strings.Fields(ctx.Keys[0])[1]
		default:
			continue
		}
		for _, l := range ctx.Lines {
			f := strings.Fields(l.Text)
			if len(f) != 5 || f[1] != "protocol" {
				continue
			}
			absent := false
			for _, a := range sources[f[4]] {
				if slices.Contains(held[in], a) {
					continue
				}
				absent = true
				if !slices.Contains(missing, a) {
					missing = append(missing, a)
				}
			}
			if absent && !more[f[4]] {
				left[in+"\n"+l.Text] = true
			}
		}
	}
	if len(left) == 0 {
		return text, missing, nil
	}
	var b strings.Builder
	in := ""
	for line := range strings.Lines(text) {
		cmd := strings.Join(strings.Fields(line), " ")
		switch f := strings.Fields(cmd); {
		case len(f) == 2 && f[0] == "vrf":
			in = f[1]
		case cmd == vrf.exit || cmd == "end":
			in = ""
		}
		if !left[in+"\n"+cmd] {
			b.WriteString(line)
		}
	}
	return b.String(), missing, nil
}

// setSource is the address of a route-map's set src command.
func setSource(cmd string) (netip.Addr, bool) {
	f := strings.Fields(cmd)
	if len(f) != 3 || f[0] != "set" || f[1] != "src" {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(f[2])
	return a, err == nil
}
