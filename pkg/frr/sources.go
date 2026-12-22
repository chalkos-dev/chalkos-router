package frr

import (
	"net/netip"
	"slices"
	"strings"
)

// WithoutMissingSources returns the config without the protocol lines whose route-map sets a source
// address that is missing in the line's VRF. held has the addresses of each VRF, with "" for the
// default one. It also returns the missing addresses, each once, in the config's order.
//
// zebra does not install a route if its source address is missing in the VRF, and does not retry
// when the address appears. Without the line, it installs the routes and the kernel picks the
// source address. If a route-map does more than set the source, for example filter routes, its line
// stays, but its source still counts as missing.
//
// The config is read with Parse. If Parse refuses it, the sources cannot be checked, and the whole
// config is returned with Parse's error. The reload could not apply such a config either.
func WithoutMissingSources(text string, held map[string][]netip.Addr) (string, []netip.Addr, error) {
	c, err := Parse(text)
	if err != nil {
		return text, nil, err
	}
	sources := map[string][]netip.Addr{}
	more := map[string]bool{}
	// Parse keeps an entry's first header, but a later one with the same sequence number changes
	// its action.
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
		// In an entry, the last set src replaces the ones before it.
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

// setSource returns the address of a route-map's set src command.
func setSource(cmd string) (netip.Addr, bool) {
	f := strings.Fields(cmd)
	if len(f) != 3 || f[0] != "set" || f[1] != "src" {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(f[2])
	return a, err == nil
}
