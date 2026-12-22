package derive

import (
	"net/netip"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
)

// nat64Lengths are the prefix lengths that RFC 6052 allows for a NAT64 prefix.
var nat64Lengths = []int{32, 40, 48, 56, 64, 96}

// NAT64Prefix returns the NAT64 or DNS64 prefix p, masked. It returns an internal error for what
// Jool's module or Unbound would refuse: a range that is not IPv6, a length that RFC 6052 does not
// allow, or bits 64 to 71 that are not zero. The rules already refuse these.
func NAT64Prefix(p netip.Prefix) (netip.Prefix, error) {
	if !p.Addr().Is6() || !slices.Contains(nat64Lengths, p.Bits()) || p.Masked().Addr().As16()[8] != 0 {
		return netip.Prefix{}, render.InternalErrorf("the prefix %s is no IPv6 range of 32, 40, 48, 56, 64 or 96 bits whose bits 64 to 71 are zero", p)
	}
	return p.Masked(), nil
}
