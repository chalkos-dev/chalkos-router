package render

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
)

// Tayga writes TAYGA's out/<name>.conf per NAT64 document, a stateless NAT64 of the document's
// prefix with the dynamic pool derive.TaygaPool, out/<name>.nft, the source NAT of the instance's
// namespace, which makes it stateful, and out/<name>.veth, as Jool's output writes it. The source
// NAT masquerades the pool to the inner address with the ports 61001-65535 for an empty pool4,
// and translates it to the pool's addresses for an explicit one. Without NAT64 documents it writes
// nothing. It guards a pool4 of more than one entry or with other ports or protocols than the
// defaults, which the kind's rules refuse with TAYGA.
func Tayga(in derive.Input, out string) error {
	d, err := derive.Build(in)
	if err != nil {
		return err
	}
	instances, err := d.NAT64Instances()
	if err != nil {
		return err
	}
	for _, n := range instances {
		nft, err := taygaNAT(n)
		if err != nil {
			return render.Within("NAT64 "+n.Name, err)
		}
		if err := os.WriteFile(filepath.Join(out, n.Name+".conf"), []byte(taygaConf(n)), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, n.Name+".nft"), []byte(nft), 0o644); err != nil {
			return err
		}
		if err := writeJSON(out, n.Name+".veth", linkOf(n)); err != nil {
			return err
		}
	}
	return nil
}

// taygaConf is TAYGA's config of the NAT64 n. The well-known prefix takes private IPv4
// addresses, as Jool's does, and TAYGA's IPv6 address is its IPv4 address in the prefix.
func taygaConf(n derive.NAT64Instance) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# TAYGA's config of NAT64 %s, rendered by chalkos-router render tayga.\n", n.Name)
	fmt.Fprintf(&b, "tun-device %s\n", derive.TaygaDevice)
	fmt.Fprintf(&b, "ipv4-addr %s\n", derive.TaygaPool.Addr().Next())
	fmt.Fprintf(&b, "prefix %s\n", n.Prefix)
	b.WriteString("wkpf-strict no\n")
	fmt.Fprintf(&b, "dynamic-pool %s\n", derive.TaygaPool)
	return b.String()
}

// taygaNAT is the ruleset of the NAT64 n's namespace, which replaces its own table alone: the
// source NAT of the dynamic pool out of the namespace's link.
func taygaNAT(n derive.NAT64Instance) (string, error) {
	match := fmt.Sprintf("oifname %q ip saddr %s", derive.NAT64Peer, derive.TaygaPool)
	var lines []string
	switch len(n.Pool4) {
	case 0:
		lines = []string{
			fmt.Sprintf("%s meta l4proto { tcp, udp } masquerade to :%s", match, ownPorts),
			match + " masquerade",
		}
	case 1:
		e := n.Pool4[0]
		if fmt.Sprintf("%d-%d", e.First, e.Last) != ownPorts || !slices.Equal(e.Protocols, derive.PoolProtocols) {
			return "", render.InternalErrorf("pool entry 1 sets ports or protocols, which TAYGA does not take")
		}
		first, last := rangeOf(e.Prefix)
		lines = []string{fmt.Sprintf("%s snat to %s-%s", match, first, last)}
	default:
		return "", render.InternalErrorf("the pool has %d entries, and TAYGA takes one", len(n.Pool4))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# The source NAT of NAT64 %s's namespace, rendered by chalkos-router render tayga.\n", n.Name)
	b.WriteString("table ip nat64\ndelete table ip nat64\ntable ip nat64 {\n\tchain srcnat {\n\t\ttype nat hook postrouting priority srcnat; policy accept;\n")
	for _, l := range lines {
		b.WriteString("\t\t" + l + "\n")
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
}

// rangeOf is the first and last address of the IPv4 prefix p, which is masked.
func rangeOf(p netip.Prefix) (first, last netip.Addr) {
	a := p.Addr().As4()
	n := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	n |= 1<<(32-p.Bits()) - 1
	return p.Addr(), netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
}
