// Package render has the router flavor's renderers. Each writes an output's files from the
// documents in its input.
package render

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

// SysctlFile is the name of the file that RouterSysctl writes. systemd-sysctl reads /run/sysctl.d
// and /etc/sysctl.d together, sorted by file name. This file comes after the image's 60-nixos.conf,
// so its settings take precedence.
const SysctlFile = "90-router.conf"

// RouterSysctl writes the Router's kernel settings to out/90-router.conf:
//
//   - Forwarding for each family, both multipath hashes and the size of the connection table.
//   - Sockets in the default VRF do not accept connections from a VRF's links.
//   - The kernel's IPv4 reverse-path filter is off on every interface, including those that appear
//     after systemd-sysctl ran. The firewall's filter covers both families.
//   - A virtual router's link and devices only answer ARP for their own addresses. Hosts then learn
//     the virtual MAC address for a virtual address, which only the master's device answers for, and
//     the link's own MAC address for the link's address.
//   - The routes of a device that vrrpd holds down on a backup are not used, so the backup reaches the
//     link through the link itself.
//
// networkd creates the virtual routers' devices after systemd-sysctl ran, which skips the keys of
// missing devices. udev applies them to a new device, or router-links on the container platform,
// which has no udev.
func RouterSysctl(in derive.Input, out string) error {
	m, err := derive.Build(in)
	if err != nil {
		return err
	}
	r := m.Router()
	hash := map[derive.ECMPHash]int{"l3": 0, "l4": 1}[r.ECMPHash]
	var b strings.Builder
	b.WriteString("# The kernel settings of the node's Router, rendered by chalkos-router render router-sysctl.\n")
	fmt.Fprintf(&b, "net.ipv4.ip_forward = %d\n", boolInt(r.Forwarding.IPv4))
	fmt.Fprintf(&b, "net.ipv6.conf.all.forwarding = %d\n", boolInt(r.Forwarding.IPv6))
	fmt.Fprintf(&b, "net.ipv4.fib_multipath_hash_policy = %d\n", hash)
	fmt.Fprintf(&b, "net.ipv6.fib_multipath_hash_policy = %d\n", hash)
	for _, conf := range []string{"all", "default", "*"} {
		fmt.Fprintf(&b, "net.ipv4.conf.%s.rp_filter = 0\n", conf)
	}
	// A socket in the default VRF, such as chalkd's, must never answer on a VRF's link. By the
	// kernel's default, raw sockets would. These settings also apply to IPv6.
	for _, proto := range []string{"tcp", "udp", "raw"} {
		fmt.Fprintf(&b, "net.ipv4.%s_l3mdev_accept = 0\n", proto)
	}
	if r.ConntrackMax != nil {
		fmt.Fprintf(&b, "net.netfilter.nf_conntrack_max = %d\n", *r.ConntrackMax)
	}
	vrrp, err := m.VRRPRouters()
	if err != nil {
		return err
	}
	links := map[string]bool{}
	for _, v := range vrrp {
		if !links[v.Spec.Interface] {
			links[v.Spec.Interface] = true
			fmt.Fprintf(&b, "-net.ipv4.conf.%s.arp_ignore = 1\n", sysctlName(v.Spec.Interface))
		}
		for _, d := range v.Devices {
			fmt.Fprintf(&b, "-net.ipv4.conf.%s.arp_ignore = 1\n", d.Name)
			fmt.Fprintf(&b, "-net.%s.conf.%s.ignore_routes_with_linkdown = 1\n", d.Family, d.Name)
		}
	}
	return os.WriteFile(filepath.Join(out, SysctlFile), []byte(b.String()), 0o644)
}

// sysctlName returns an interface's name for a key in sysctl.d, where each dot is written as a
// slash.
func sysctlName(link string) string { return strings.ReplaceAll(link, ".", "/") }

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
