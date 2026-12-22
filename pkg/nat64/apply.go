package nat64

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vishvananda/netlink"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Host is where Apply runs the NAT64s. Run runs jool or tayga, ip, nft, nsenter, sysctl and
// systemctl. Dir is the directory of the output jool or tayga. NetnsDir has the named network
// namespaces and is /run/netns on a node. The kernel's links, addresses and routes are read through
// netlink.
//
// With Tayga set, TAYGA translates instead of Jool. The config that each instance runs is then kept
// in RunDir, which is router-nat64's $RUNTIME_DIRECTORY on a node.
type Host struct {
	Run            tool.Runner
	Dir            string
	NetnsDir       string
	Links          func() ([]kernel.Link, error)
	IPv4Addrs      func(link string) ([]kernel.Addr, error)
	ProtocolRoutes func(family, proto int) ([]kernel.TableRoute, error)
	Tayga          bool
	RunDir         string
}

// ext returns the extension of the translator's file for a NAT64 in the output.
func (h *Host) ext() string {
	if h.Tayga {
		return ".conf"
	}
	return ".json"
}

// ErrNotApplied is returned by Apply if it changed no instance or if one failed. The reason is
// printed on stderr.
var ErrNotApplied = errors.New("the NAT64 instances are not as rendered")

const (
	// nat64Protocol is the protocol of the routes to the NAT64s' links. BGP announces these routes
	// if a network lists them.
	nat64Protocol = 64
	// nat64Peer is the end of each NAT64's veth pair that is in the instance's namespace.
	nat64Peer = derive.NAT64Peer
	// nat64LinkPrefix starts the name of the end of each NAT64's veth pair that is in the router's
	// namespace.
	nat64LinkPrefix = "n64-"
	// nat64NamespacePrefix starts the name of each NAT64's network namespace.
	nat64NamespacePrefix = "nat64-"
	// vrfTableWait is how long a NAT64 waits until its VRF has the rendered table. networkd creates
	// VRFs in the background, at boot and when a delivery changes the table.
	vrfTableWait = 30 * time.Second
)

var (
	// vethVRF matches a VRF's name in a link's file. It is an interface name as chalkos-render
	// writes it.
	vethVRF = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,13}[a-z0-9])?$`)
	// vethRoute matches an IPv4 route in a link's file.
	vethRoute = regexp.MustCompile(`^[0-9]{1,3}([.][0-9]{1,3}){3}/[0-9]{1,2}$`)
)

// nat64Instance is a NAT64 in the output jool. Its files are Jool's <name>.json and the link's
// <name>.veth.
type nat64Instance struct {
	name, file string
	// pool6 is the instance's IPv6 prefix.
	pool6 string
	// vrf is the VRF of the instance's link, or empty for the default one. table is that VRF's
	// routing table.
	vrf, table string
	// outer and inner are the addresses of the link's ends, in the router's and in the instance's
	// namespace.
	outer, inner string
	// routes are the IPv4 routes to the instance's pool.
	routes []netip.Prefix
}

// link returns the name of the veth pair's end in the router's namespace.
func (n nat64Instance) link() string { return nat64LinkPrefix + n.name }

// readNAT64 reads a NAT64 from the translator's file and the link's file next to it. Jool's file
// must first pass jool file check, which reads it like jool file handle does.
func (h *Host) readNAT64(ctx context.Context, file string) (nat64Instance, error) {
	n := nat64Instance{name: strings.TrimSuffix(filepath.Base(file), h.ext()), file: file}
	veth := filepath.Join(filepath.Dir(file), n.name+".veth")
	if h.Tayga {
		if err := n.readLink(veth); err != nil {
			return n, fmt.Errorf("%s is no link's file; no instance changed", veth)
		}
		return n, n.readTayga()
	}
	refused := fmt.Errorf("jool refuses %s, or %s is no link's file; no instance changed", file, veth)
	if _, err := tool.Run(ctx, h.Run, "jool", "file", "check", file); err != nil {
		return n, refused
	}
	if err := n.readLink(veth); err != nil {
		return n, refused
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return n, err
	}
	var j struct {
		Global struct {
			Pool6 string `json:"pool6"`
		} `json:"global"`
	}
	if err := json.Unmarshal(data, &j); err != nil || j.Global.Pool6 == "" {
		return n, fmt.Errorf("%s names no pool6; no instance changed", file)
	}
	n.pool6 = j.Global.Pool6
	return n, nil
}

// readLink reads the link's file veth, which must have the form that chalkos-render writes.
func (n *nat64Instance) readLink(veth string) error {
	data, err := os.ReadFile(veth)
	if err != nil {
		return err
	}
	var v struct {
		Table  json.RawMessage `json:"table"`
		VRF    *string         `json:"vrf"`
		Outer  *string         `json:"outer"`
		Inner  *string         `json:"inner"`
		Routes *[]string       `json:"routes"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	if v.Table == nil || v.Outer == nil || v.Inner == nil || v.Routes == nil {
		return errors.New("a field is missing")
	}
	table, err := strconv.ParseUint(string(v.Table), 10, 32)
	if err != nil {
		return err
	}
	if v.VRF != nil && !vethVRF.MatchString(*v.VRF) {
		return fmt.Errorf("VRF %q", *v.VRF)
	}
	for _, r := range *v.Routes {
		p, err := netip.ParsePrefix(r)
		if !vethRoute.MatchString(r) || err != nil {
			return fmt.Errorf("route %q", r)
		}
		n.routes = append(n.routes, p)
	}
	n.table = strconv.FormatUint(table, 10)
	if v.VRF != nil {
		n.vrf = *v.VRF
	}
	n.outer, n.inner = *v.Outer, *v.Inner
	return nil
}

// Apply makes Jool's instances, their namespaces and links and the routes to them match the files
// of the output jool. With stop, or if the output directory is missing (maintenance mode), it
// removes them all.
//
// Apply checks every file first. If jool or readLink refuses a file, or a pool contains an address
// of a router link, no instance is changed.
//
// Each instance runs in its own namespace nat64-<name>. The veth pair n64-<name> joins it to its
// VRF; the end inside is called nat64. Jool's hook takes the packets of every link in its
// namespace, so in the router's namespace it would also translate packets of other VRFs. The
// namespace does not forward. Jool sends the packets it translates itself, and any other packet
// would loop until its hop limit is reached.
//
// An instance is created, or replaced in place, which keeps its sessions. Jool cannot change pool6,
// so an instance with a new one is removed first and loses its sessions. The VRF's table routes the
// prefix and an explicit pool to the link, with protocol 64.
//
// Afterwards, Apply removes the protocol-64 routes, links and namespaces that no longer belong to a
// file, in this order, so that routes are removed explicitly before their link. If a step fails,
// the others still run, and Apply reports each failure at the end. An instance that failed keeps
// its routes.
//
// With Tayga, the files of the output tayga are used. The namespace then forwards between its link
// and TAYGA's device, and applyTayga runs TAYGA. Instances that are no longer needed are stopped
// before their namespaces are removed.
func (h *Host) Apply(ctx context.Context, stop bool, stderr io.Writer) error {
	refuse := func(err error) error {
		fmt.Fprintf(stderr, "chalkd router nat64: %v\n", err)
		return ErrNotApplied
	}
	var files []string
	if fi, err := os.Stat(h.Dir); !stop && err == nil && fi.IsDir() {
		files, _ = filepath.Glob(filepath.Join(h.Dir, "*"+h.ext()))
	}
	var instances []nat64Instance
	// keep has "<table> <destination>" for each route in the files.
	keep := map[string]bool{}
	for _, f := range files {
		n, err := h.readNAT64(ctx, f)
		if err != nil {
			return refuse(err)
		}
		instances = append(instances, n)
		keep[n.table+" "+n.pool6] = true
		for _, r := range n.routes {
			keep[n.table+" "+r.String()] = true
		}
	}
	if err := h.checkPools(instances); err != nil {
		return refuse(err)
	}
	var failed []string
	// tabled records by "<vrf> <table>" whether the VRF had its table when a NAT64 waited for it.
	tabled := map[string]bool{}
	for _, n := range instances {
		if err := h.plumbNAT64(ctx, n, tabled, stderr); err != nil {
			failed = append(failed, "bring up the namespace and link of "+n.name)
			continue
		}
		failed = append(failed, h.applyNAT64(ctx, n)...)
	}
	failed = append(failed, h.removeStaleNAT64(ctx, instances, keep)...)
	for _, f := range failed {
		fmt.Fprintf(stderr, "chalkd router nat64: failed to %s\n", f)
	}
	if len(failed) > 0 {
		return ErrNotApplied
	}
	return nil
}

// checkPools refuses a pool that contains an address of one of the router's links. The rules cannot
// see such addresses if they come from DHCP. The router answers its own addresses before it uses a
// route to a NAT64's link, so the pool would translate nothing.
func (h *Host) checkPools(instances []nat64Instance) error {
	if !slices.ContainsFunc(instances, func(n nat64Instance) bool { return len(n.routes) > 0 }) {
		return nil
	}
	hosts, err := h.IPv4Addrs("")
	if err != nil {
		return errors.New("cannot list the router's addresses; no instance changed")
	}
	for _, n := range instances {
		for _, r := range n.routes {
			for _, h := range hosts {
				if r.Contains(h.Prefix.Addr()) {
					return fmt.Errorf("NAT64 %s: the pool entry %s holds %s, an address of the link %s, which the router answers itself; leave pool4 empty to take the address of the link the connections leave through; no instance changed", n.name, r, h.Prefix.Addr(), h.Link)
				}
			}
		}
	}
	return nil
}

// netns returns the path of the NAT64's network namespace.
func (h *Host) netns(name string) string {
	return filepath.Join(h.NetnsDir, nat64NamespacePrefix+name)
}

// inside runs a command in the NAT64's network namespace.
func (h *Host) inside(ctx context.Context, name string, args ...string) ([]byte, error) {
	return tool.Run(ctx, h.Run, "nsenter", append([]string{"--net=" + h.netns(name)}, args...)...)
}

// insideQuiet runs a command in the NAT64's network namespace and discards its standard error.
func (h *Host) insideQuiet(ctx context.Context, name string, args ...string) ([]byte, error) {
	return h.Run.Exec(ctx, tool.Cmd{Name: "nsenter", Args: append([]string{"--net=" + h.netns(name)}, args...), Quiet: true})
}

// plumbNAT64 creates the namespace of the NAT64 n and its veth pair and brings them up. If the
// link's peer is no longer in the namespace, for example because the namespace was removed while a
// process still used it, the link is created again. plumbNAT64 fails if another kind of device has
// the link's name. It also fails if the VRF does not have the table from the file after 30 seconds.
// The VRF's other instances then fail too, without waiting again.
func (h *Host) plumbNAT64(ctx context.Context, n nat64Instance, tabled map[string]bool, stderr io.Writer) error {
	ip := func(args ...string) error {
		_, err := tool.Run(ctx, h.Run, "ip", args...)
		return err
	}
	in := func(args ...string) error {
		_, err := h.inside(ctx, n.name, args...)
		return err
	}
	link := n.link()
	ns := nat64NamespacePrefix + n.name
	if _, err := os.Stat(h.netns(n.name)); err != nil {
		if err := ip("netns", "add", ns); err != nil {
			return err
		}
	}
	// A new namespace inherits the router's IPv4 forwarding, so set it here. Jool's namespace does
	// not forward. TAYGA's forwards between its link and TAYGA's device.
	fwd := "0"
	if h.Tayga {
		fwd = "1"
	}
	if err := in("sysctl", "-q", "-w", "net.ipv4.conf.all.forwarding="+fwd, "net.ipv4.conf.default.forwarding="+fwd,
		"net.ipv6.conf.all.forwarding="+fwd, "net.ipv6.conf.default.forwarding="+fwd); err != nil {
		return err
	}
	links, err := h.Links()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(links, func(l kernel.Link) bool { return l.Name == link })
	_, peerErr := h.insideQuiet(ctx, n.name, "ip", "link", "show", "dev", nat64Peer)
	// If only one end exists, the link does not belong to this namespace.
	if i < 0 || peerErr != nil {
		if i >= 0 {
			// A device of another kind is not one of the unit's links.
			if kind := cmp.Or(links[i].Kind, "none"); kind != "veth" {
				fmt.Fprintf(stderr, "chalkd router nat64: %s is a device of kind %s, not a NAT64's link; remove or rename it\n", link, kind)
				return errors.New("a device of another kind")
			}
			if err := ip("link", "del", link); err != nil {
				return err
			}
		}
		if peerErr == nil {
			if err := in("ip", "link", "del", nat64Peer); err != nil {
				return err
			}
		}
		if err := ip("link", "add", link, "mtu", "65535", "type", "veth", "peer", "name", nat64Peer, "mtu", "65535", "netns", ns); err != nil {
			return err
		}
	}
	if n.vrf != "" {
		key := n.vrf + " " + n.table
		if _, tried := tabled[key]; !tried {
			tabled[key] = poll.Until(ctx, "", vrfTableWait, 200*time.Millisecond, func(context.Context) error {
				links, err := h.Links()
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(links, func(l kernel.Link) bool {
					return l.Name == n.vrf && l.Kind == "vrf" && strconv.FormatUint(uint64(l.Table), 10) == n.table
				}) {
					return errors.New("no table")
				}
				return nil
			}) == nil
		}
		if !tabled[key] {
			fmt.Fprintf(stderr, "chalkd router nat64: VRF %s has no table %s after %d s\n", n.vrf, n.table, int(vrfTableWait/time.Second))
			return errors.New("no table")
		}
		if err := ip("link", "set", "dev", link, "master", n.vrf); err != nil {
			return err
		}
	} else if err := ip("link", "set", "dev", link, "nomaster"); err != nil {
		return err
	}
	addrs, err := h.IPv4Addrs(link)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if a.Prefix.String() != n.outer {
			if err := ip("addr", "del", a.Prefix.String(), "dev", link); err != nil {
				return err
			}
		}
	}
	for _, args := range [][]string{
		{"addr", "replace", n.outer, "dev", link},
		{"-6", "addr", "replace", "fe80::1/64", "dev", link, "nodad"},
		{"link", "set", "dev", link, "up"},
	} {
		if err := ip(args...); err != nil {
			return err
		}
	}
	if err := in("ip", "link", "set", "dev", "lo", "up"); err != nil {
		return err
	}
	out, err := h.inside(ctx, n.name, "ip", "-4", "-j", "addr", "show", "dev", nat64Peer)
	if err != nil {
		return err
	}
	inner, err := ipAddrs(out)
	if err != nil {
		return err
	}
	for _, a := range inner {
		if a != n.inner {
			if err := in("ip", "addr", "del", a, "dev", nat64Peer); err != nil {
				return err
			}
		}
	}
	outer, _, _ := strings.Cut(n.outer, "/")
	for _, args := range [][]string{
		{"ip", "addr", "replace", n.inner, "dev", nat64Peer},
		{"ip", "-6", "addr", "replace", "fe80::2/64", "dev", nat64Peer, "nodad"},
		{"ip", "link", "set", "dev", nat64Peer, "up"},
		{"ip", "route", "replace", "default", "via", outer, "dev", nat64Peer},
		{"ip", "-6", "route", "replace", "default", "via", "fe80::1", "dev", nat64Peer},
	} {
		if err := in(args...); err != nil {
			return err
		}
	}
	return nil
}

// ipAddrs returns the addresses, as <local>/<prefixlen>, from out, the output of ip -j addr show.
func ipAddrs(out []byte) ([]string, error) {
	var links []struct {
		AddrInfo []struct {
			Local     string `json:"local"`
			PrefixLen int    `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if err := json.Unmarshal(out, &links); err != nil {
		return nil, fmt.Errorf("read ip's addresses: %w", err)
	}
	var addrs []string
	for _, l := range links {
		for _, a := range l.AddrInfo {
			addrs = append(addrs, a.Local+"/"+strconv.Itoa(a.PrefixLen))
		}
	}
	return addrs, nil
}

// applyNAT64 creates or replaces the instance of the NAT64 n and routes its prefix and pool to its
// link. The namespace and link must be up. It returns the steps that failed.
func (h *Host) applyNAT64(ctx context.Context, n nat64Instance) []string {
	var failed []string
	if h.Tayga {
		failed = h.applyTayga(ctx, n)
	} else {
		failed = h.applyJool(ctx, n)
	}
	table := n.table
	if _, err := tool.Run(ctx, h.Run, "ip", "-6", "route", "replace", n.pool6, "via", "fe80::2", "dev", n.link(), "table", table, "proto", strconv.Itoa(nat64Protocol)); err != nil {
		failed = append(failed, "route "+n.pool6)
	}
	inner, _, _ := strings.Cut(n.inner, "/")
	for _, r := range n.routes {
		if _, err := tool.Run(ctx, h.Run, "ip", "-4", "route", "replace", r.String(), "via", inner, "dev", n.link(), "table", table, "proto", strconv.Itoa(nat64Protocol)); err != nil {
			failed = append(failed, "route "+r.String())
		}
	}
	return failed
}

// applyJool creates or replaces Jool's instance of the NAT64 n in its namespace. It returns the
// steps that failed.
func (h *Host) applyJool(ctx context.Context, n nat64Instance) []string {
	var failed []string
	// Jool cannot change an instance's pool6.
	out, _ := h.insideQuiet(ctx, n.name, "jool", "-i", n.name, "global", "display", "--csv")
	var current []string
	for line := range strings.Lines(string(out)) {
		if v, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "pool6,"); ok {
			current = append(current, v)
		}
	}
	if cur := strings.Join(current, "\n"); cur != "" && cur != n.pool6 {
		if _, err := h.inside(ctx, n.name, "jool", "-i", n.name, "instance", "remove"); err != nil {
			failed = append(failed, fmt.Sprintf("remove instance %s of %s", n.name, cur))
		}
	}
	if _, err := h.inside(ctx, n.name, "jool", "file", "handle", n.file); err != nil {
		failed = append(failed, "apply instance "+n.name)
	}
	return failed
}

// removeStaleNAT64 removes the protocol-64 routes that are not in keep, and then the links and
// namespaces of NAT64s that are not in instances. It returns the steps that failed.
func (h *Host) removeStaleNAT64(ctx context.Context, instances []nat64Instance, keep map[string]bool) []string {
	var failed []string
	want := map[string]bool{}
	for _, n := range instances {
		want[n.name] = true
	}
	for _, family := range []struct {
		flag string
		nl   int
	}{{"-4", netlink.FAMILY_V4}, {"-6", netlink.FAMILY_V6}} {
		routes, err := h.ProtocolRoutes(family.nl, nat64Protocol)
		if err != nil {
			failed = append(failed, "list routes")
		}
		for _, r := range routes {
			table, dst := strconv.FormatUint(uint64(r.Table), 10), r.Destination.String()
			if keep[table+" "+dst] {
				continue
			}
			if _, err := tool.Run(ctx, h.Run, "ip", family.flag, "route", "del", dst, "table", table, "proto", strconv.Itoa(nat64Protocol)); err != nil {
				failed = append(failed, fmt.Sprintf("remove route %s of table %s", dst, table))
			}
		}
	}
	links, err := h.Links()
	if err != nil {
		failed = append(failed, "list links")
	}
	for _, l := range links {
		name, ok := strings.CutPrefix(l.Name, nat64LinkPrefix)
		if !ok || l.Kind != "veth" || want[name] {
			continue
		}
		if _, err := tool.Run(ctx, h.Run, "ip", "link", "del", l.Name); err != nil {
			failed = append(failed, "remove the link "+l.Name)
		}
	}
	if h.Tayga {
		failed = append(failed, h.stopStaleTayga(ctx, want)...)
	}
	namespaces, _ := filepath.Glob(filepath.Join(h.NetnsDir, nat64NamespacePrefix+"*"))
	for _, ns := range namespaces {
		name := strings.TrimPrefix(filepath.Base(ns), nat64NamespacePrefix)
		if want[name] {
			continue
		}
		if _, err := tool.Run(ctx, h.Run, "ip", "netns", "delete", nat64NamespacePrefix+name); err != nil {
			failed = append(failed, "remove the namespace of "+name)
		}
	}
	return failed
}
