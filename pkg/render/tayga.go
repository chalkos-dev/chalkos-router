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

// Tayga writes three files for each NAT64 document. Without NAT64 documents it writes nothing.
//
//   - out/<name>.conf is TAYGA's config, a stateless NAT64 with the document's prefix and the dynamic
//     pool derive.TaygaPool.
//   - out/<name>.nft is the source NAT of the instance's namespace, which makes the NAT64 stateful. It
//     masquerades the pool as the inner address with the ports 61001-65535 if pool4 is empty, and
//     otherwise translates it to the addresses in pool4.
//   - out/<name>.veth is the link's file, as in the output jool.
//
// With TAYGA, the kind's rules refuse a pool4 with several entries or with other ports or protocols
// than the defaults. Here these are internal errors.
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

// taygaConf returns TAYGA's config for the NAT64 n. Like Jool's, it allows private IPv4 addresses
// with the well-known prefix. TAYGA's IPv6 address is its IPv4 address in the prefix.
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

// taygaNAT returns the ruleset for the namespace of the NAT64 n, which only replaces its own table.
// It is the source NAT of the dynamic pool on the namespace's link.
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

// rangeOf returns the first and last address of the IPv4 prefix p, which must be masked.
func rangeOf(p netip.Prefix) (first, last netip.Addr) {
	a := p.Addr().As4()
	n := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	n |= 1<<(32-p.Bits()) - 1
	return p.Addr(), netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
}
