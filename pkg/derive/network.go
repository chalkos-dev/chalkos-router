package derive

import (
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
)

// This file reads the Network documents: their specs and the links in their [Match] sections.

// networkDocs returns the Network documents of in with their specs, in their order.
func networkDocs(in Input) ([]Named[map[string]any], error) {
	out := make([]Named[map[string]any], 0, len(in.Documents["Network"]))
	for _, d := range in.Documents["Network"] {
		doc, _ := d.(map[string]any)
		name, err := render.DocumentName("Network", doc)
		if err != nil {
			return nil, err
		}
		spec, _ := doc["spec"].(map[string]any)
		out = append(out, Named[map[string]any]{Name: name, Spec: spec})
	}
	return out, nil
}

// networkLinks returns the interface names in the [Match] sections of the Network documents, sorted
// and without duplicates. See matchLinks.
func networkLinks(networks []Named[map[string]any]) []string {
	seen := map[string]bool{}
	for _, n := range networks {
		for _, l := range matchLinks(n.Spec) {
			seen[l] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// unitWhitespace are the characters at which systemd splits a value and which it strips around it.
const unitWhitespace = " \t\n\r"

// PlainInterface matches an interface's name, but no globs.
var PlainInterface = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,15}$`)

// NetworkAddress is a static address that the Network document Network gives its links.
type NetworkAddress struct {
	Network string
	Prefix  netip.Prefix
}

// networkAddresses returns the static addresses in the Network documents: Address= in [Network] and
// [Address], and ServerAddress= in [DHCPServer]. Values that parseAddrOrPrefix cannot read, such as
// an empty one, are skipped.
func networkAddresses(networks []Named[map[string]any]) []NetworkAddress {
	var out []NetworkAddress
	for _, n := range networks {
		for _, key := range []struct{ section, key string }{{"network", "address"}, {"address", "address"}, {"dhcpServer", "serverAddress"}} {
			for _, s := range render.OneOrMany(n.Spec[key.section]) {
				section, _ := s.(map[string]any)
				for _, v := range render.OneOrMany(section[key.key]) {
					if p, ok := parseAddrOrPrefix(v); ok {
						out = append(out, NetworkAddress{Network: n.Name, Prefix: p})
					}
				}
			}
		}
	}
	return out
}

// parseAddrOrPrefix reads a unit's value that is an address with or without a prefix length,
// ignoring surrounding whitespace. Without a length, the prefix has the address's full length.
func parseAddrOrPrefix(v any) (netip.Prefix, bool) {
	text, _ := v.(string)
	text = strings.Trim(text, unitWhitespace)
	if p, err := netip.ParsePrefix(text); err == nil {
		return p, true
	}
	a, err := netip.ParseAddr(text)
	if err != nil {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, a.BitLen()), true
}

// vrfOfNetwork returns the VRF of the links of the Network document n.
func (m Model) vrfOfNetwork(n string) string {
	if vrf, ok := m.Membership.Networks[n]; ok {
		return vrf
	}
	return DefaultVRF
}
