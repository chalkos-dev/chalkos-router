// Package render holds the router flavor's renderers: each writes an output's files from the
// documents of its input.
package render

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
)

// SysctlFile is the file RouterSysctl writes. systemd-sysctl reads /run/sysctl.d with
// /etc/sysctl.d by file name, so it sorts after the image's 60-nixos.conf and its settings win.
const SysctlFile = "90-router.conf"

// RouterSysctl writes the Router's kernel settings to out/90-router.conf: forwarding of
// each family, both multipath hashes, the connection table's size, and that the default VRF's
// sockets take no connections of a VRF's links. The firewall's reverse-path filter covers both
// families, so the kernel's IPv4 filter is off on every interface, also those that appear after
// systemd-sysctl ran. A virtual router's link and devices answer ARP for their own addresses alone,
// so the hosts learn the virtual MAC address of a virtual address, which only the master's device
// answers for, and the link's MAC address of the link's, and the routes of a device that vrrpd
// holds down on a backup go unused, so the backup reaches the link through the link's own. The
// keys of the devices, which networkd creates after systemd-sysctl ran, take hold once udev
// applies them to a new device, or router-links on the container platform, which runs no udev;
// systemd-sysctl itself skips them while the devices are missing.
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
	// A socket of the default VRF, such as chalkd's, never answers on a VRF's link; raw sockets
	// would by the kernel's default. The settings cover IPv6 as well.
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

// sysctlName is an interface's name as a key of sysctl.d names it, with a slash for each dot.
func sysctlName(link string) string { return strings.ReplaceAll(link, ".", "/") }

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
