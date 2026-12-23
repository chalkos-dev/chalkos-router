// The comments // --8<-- mark the section the docs include.

// chalkos-router runs the router flavor's commands on a node:
//
//	chalkos-router render router-sysctl
//	chalkos-router render router-nftables PORT
//	chalkos-router render router-nftables-fallback PORT
//	chalkos-router render frr
//	chalkos-router render networkd SCHEMAS
//	chalkos-router render unbound TRUSTANCHOR ZONEFILE
//	chalkos-router render kea PDHOOK
//	chalkos-router render dhcp-relay
//	chalkos-router check kea KEA4 KEA6
//	chalkos-router firewall load RULESET FALLBACK
//	chalkos-router vrf prune NETDEVDIR...
//	chalkos-router vrf record-device SERVICE VRF
//	chalkos-router services NAME DIR [stop]
//	chalkos-router vrrp watch DIR UNIT...
//	chalkos-router vrrp track CONFIG
//	chalkos-router links watch SYSTEMDSYSCTL
//	chalkos-router resolver vrfs-ready RESOLVERDIR NETWORKDDIR
//	chalkos-router frr sources-ready FRRDIR
//	chalkos-router render jool
//	chalkos-router render tayga
//	chalkos-router nat64 apply jool|tayga DIR [stop]
//	chalkos-router diag nat64-sessions JOOL INSTANCE
//	chalkos-router dhcp6 routes KEADIR
//	chalkos-router diag dhcp-leases [--subnet=SUBNET] [--mac=MAC]
//	chalkos-router render chrony-server
//	chalkos-router render conntrackd
//	chalkos-router check chrony-server CHRONYD DIR
//	chalkos-router diag ntp-clients CHRONYC
//	chalkos-router render router-shaper
//	chalkos-router shaper watch FILE
//	chalkos-router diag shaper FILE
//	chalkos-router render router-probe
//	chalkos-router probe watch DIR
//
// render reads the documents from standard input and writes an output to the directory $OUT. PORT
// is chalkd's TCP port, which the firewall accepts on the management interfaces. SCHEMAS is the
// directory of the networkd schemas. PDHOOK is the hook that Kea's DHCPv6 servers run for each
// delegated prefix.
//
// Checks:
//
//   - check kea checks the rendered Kea configs in $OUT with the programs KEA4 and KEA6.
//   - check chrony-server checks the rendered output in DIR with the chronyd at CHRONYD.
//
// Firewall, VRFs and services:
//
//   - firewall load loads the rendered ruleset. If there is none or nft refuses it, it loads the
//     fallback.
//   - vrf prune removes the VRFs, WireGuard devices and virtual routers' devices that no .netdev in
//     the NETDEVDIRs declares. The directories are given in networkd's order.
//   - vrf record-device writes the index of the VRF's device to the unit's $RUNTIME_DIRECTORY. The
//     per-VRF services run it as ExecStartPre=.
//   - services runs the per-VRF service NAME, with one instance per VRF that has a config in DIR.
//     With stop, it stops them all.
//   - resolver vrfs-ready exits with 75 while a VRF of a resolver in RESOLVERDIR lacks the table
//     set in its .netdev in NETWORKDDIR.
//   - frr sources-ready exits with 75 while a source address in FRRDIR's frr.conf is missing from
//     its VRF or still tentative.
//
// Watchers, which run until they are stopped:
//
//   - vrrp watch reloads the reconcilers UNIT... at start and when vrrpd changes a virtual router's
//     devices, while their output directory DIR has a gate. Instances with a gate then follow the
//     virtual router's master.
//   - vrrp track reloads frr.service when a link or a tracked route changes. The reload lowers the
//     priority of each virtual router in CONFIG that tracks a link or route that is down.
//   - links watch replaces udev on the container platform. It holds down each new device of a
//     virtual router and applies the sysctl.d keys of each new device with SYSTEMDSYSCTL. It tells
//     systemd that it is ready once it watches.
//   - shaper watch redirects the incoming traffic of each link in FILE, the output router-shaper, to
//     the link's IFB device. It does so at start and when a link or device changes, and it removes
//     the redirects of links that are no longer shaped.
//   - probe watch sends echo requests to the probe addresses in DIR, the output router-probe. While
//     none of a next hop's addresses answers, new connections for its table use the main table.
//
// NAT64 and DHCPv6:
//
//   - nat64 apply sets up the instances, namespaces, links and routes of Jool or TAYGA from the
//     files in DIR. With stop, it removes them all.
//   - dhcp6 routes routes the delegated prefixes that the hook recorded and the configs in KEADIR
//     allow.
//   - If the program is started as chalkos-router-dhcp6-pd HOOKPOINT, it is Kea's run_script hook,
//     which records the delegated prefixes.
//
// Diagnostics:
//
//   - diag nat64-sessions prints the sessions of a NAT64 instance.
//   - diag dhcp-leases prints the DHCP servers' leases, optionally of one subnet or MAC address.
//   - diag ntp-clients prints the time server's clients and request counts.
//   - diag shaper prints the queueing disciplines of the links and devices in FILE.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/dhcp"
	"github.com/chalkos-dev/chalkos-router/pkg/dhcp6"
	"github.com/chalkos-dev/chalkos-router/pkg/firewall"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos-router/pkg/links"
	"github.com/chalkos-dev/chalkos-router/pkg/nat64"
	"github.com/chalkos-dev/chalkos-router/pkg/ntp"
	"github.com/chalkos-dev/chalkos-router/pkg/probe"
	"github.com/chalkos-dev/chalkos-router/pkg/render"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos-router/pkg/shaper"
	"github.com/chalkos-dev/chalkos-router/pkg/vrf"
	"github.com/chalkos-dev/chalkos-router/pkg/vrrp"
	"github.com/chalkos-dev/chalkos-router/pkg/vrrp/track"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

const usage = `usage:
  chalkos-router render router-sysctl
  chalkos-router render router-nftables PORT
  chalkos-router render router-nftables-fallback PORT
  chalkos-router render frr
  chalkos-router render networkd SCHEMAS
  chalkos-router render unbound TRUSTANCHOR ZONEFILE
  chalkos-router render kea PDHOOK
  chalkos-router render dhcp-relay
  chalkos-router check kea KEA4 KEA6
  chalkos-router firewall load RULESET FALLBACK
  chalkos-router vrf prune NETDEVDIR...
  chalkos-router vrf record-device SERVICE VRF
  chalkos-router services NAME DIR [stop]
  chalkos-router vrrp watch DIR UNIT...
  chalkos-router vrrp track CONFIG
  chalkos-router links watch SYSTEMDSYSCTL
  chalkos-router resolver vrfs-ready RESOLVERDIR NETWORKDDIR
  chalkos-router frr sources-ready FRRDIR
  chalkos-router render jool
  chalkos-router render tayga
  chalkos-router nat64 apply jool|tayga DIR [stop]
  chalkos-router diag nat64-sessions JOOL INSTANCE

  chalkos-router dhcp6 routes KEADIR
  chalkos-router diag dhcp-leases [--subnet=SUBNET] [--mac=MAC]
  chalkos-router-dhcp6-pd HOOKPOINT
  chalkos-router render chrony-server
  chalkos-router render conntrackd
  chalkos-router check chrony-server CHRONYD DIR
  chalkos-router diag ntp-clients CHRONYC
  chalkos-router render router-shaper
  chalkos-router shaper watch FILE
  chalkos-router diag shaper FILE
  chalkos-router render router-probe
  chalkos-router probe watch DIR`

// renderers maps the name of each output that chalkos-router render writes to its renderer.
var renderers = map[string]func(args []string, in derive.Input, out string) error{
	"router-sysctl": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.RouterSysctl(in, out)
	},
	"router-nftables": nftables(false),
	"frr": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.FRR(in, out)
	},
	"router-nftables-fallback": nftables(true),
	"unbound": func(args []string, in derive.Input, out string) error {
		if len(args) != 2 {
			return fmt.Errorf("%s", usage)
		}
		return render.Unbound(args[0], args[1], in, out)
	},
	"jool": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.Jool(in, out)
	},
	"tayga": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.Tayga(in, out)
	},
	"conntrackd": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.Conntrackd(in, out)
	},
	"router-shaper": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.RouterShaper(in, out)
	},
	"router-probe": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.RouterProbe(in, out)
	},
	"chrony-server": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.ChronyServer(in, out)
	},
	"networkd": func(args []string, in derive.Input, out string) error {
		if len(args) != 1 {
			return fmt.Errorf("%s", usage)
		}
		return render.RouterNetworkd(args[0], in, out)
	},
	"dhcp-relay": func(args []string, in derive.Input, out string) error {
		if len(args) != 0 {
			return fmt.Errorf("%s", usage)
		}
		return render.DHCPRelay(in, out)
	},
	"kea": func(args []string, in derive.Input, out string) error {
		if len(args) != 1 {
			return fmt.Errorf("%s", usage)
		}
		return render.Kea(args[0], in, out)
	},
}

// pdHookName is the program name under which Kea starts chalkos-router as its run_script hook.
const pdHookName = "chalkos-router-dhcp6-pd"

// nftables renders the ruleset. closed selects the fallback, which forwards nothing.
func nftables(closed bool) func([]string, derive.Input, string) error {
	return func(args []string, in derive.Input, out string) error {
		if len(args) != 1 {
			return fmt.Errorf("%s", usage)
		}
		return render.RouterNftables(args[0], closed, in, out)
	}
}

// netDir lists the node's network devices by name, each with its ifindex.
const netDir = "/sys/class/net"

// vrrpSettle is how long vrrp watch waits for more announcements after a virtual router's device
// changed. vrrpd changes the devices of both address families within milliseconds of each other.
const vrrpSettle = 500 * time.Millisecond

// watchVRRP reloads the reconcilers units, whose output directory is dir, whenever the kernel
// announces a virtual router's devices.
func watchVRRP(ctx context.Context, dir string, units []string) error {
	changes, err := kernel.LinkChanges(ctx, func(err error) {
		fmt.Fprintf(os.Stderr, "chalkos-router: the kernel's announcements of network devices: %v\n", err)
	})
	if err != nil {
		return err
	}
	return vrrp.Watch(ctx, changes, derive.IsVRRPDevice, vrrpSettle, vrrp.Reloader(tool.ExecRunner{}, dir, units))
}

// watchLinks prepares each network device with links.Prepare, using the systemd-sysctl at the path
// sysctl. It does so for each device the kernel adds, and once for each device that already
// existed, when the kernel next announces it. It tells systemd that it is ready before it starts.
func watchLinks(ctx context.Context, sysctl string) error {
	events, listed, err := kernel.LinkEvents(ctx, func(err error) {
		fmt.Fprintf(os.Stderr, "chalkos-router: the kernel's announcements of network devices: %v\n", err)
	})
	if err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	return links.Watch(ctx, events, listed, func(ctx context.Context, name string, new bool) {
		if err := links.Prepare(ctx, tool.ExecRunner{}, sysctl, name, new); err != nil {
			fmt.Fprintf(os.Stderr, "chalkos-router: %v\n", err)
		}
	})
}

// main prints a refused config's refusals to standard output as a report, which chalkd reads. All
// errors go to standard error, which only ends up in the journal, because they can echo the
// documents. If started as chalkos-router-dhcp6-pd, main runs Kea's hook instead.
func main() {
	if filepath.Base(os.Args[0]) == pdHookName {
		// Kea passes the hook point's name as the only argument. The leases come in environment
		// variables.
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
		if err := dhcp6.PD(dhcp6.PDRecordDir, os.Args[1], os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, pdHookName+":", err)
			os.Exit(1)
		}
		return
	}
	err := run(os.Args[1:])
	if errors.Is(err, services.ErrNotReady) {
		os.Exit(services.NotReady)
	}
	if err != nil {
		printRefusals(os.Stdout, err)
		fmt.Fprintln(os.Stderr, "chalkos-router:", err)
		os.Exit(1)
	}
}

// --8<-- [start:report]

// printRefusals prints the refusals in err to w as a report. It prints nothing if there are none.
// Line breaks and other runes that refusals.Unprintable reports become spaces. A refusal that does
// not fit the report's format is left out; main still prints it on standard error.
func printRefusals(w io.Writer, err error) {
	var report []refusals.Refusal
	rs, _ := refusals.Split(err)
	for _, r := range rs {
		r.Message = refusals.Printable(r.Message)
		if r.Check() == nil {
			report = append(report, r)
		}
	}
	if len(report) == 0 {
		return
	}
	if data, err := refusals.Encode(report); err == nil {
		_, _ = w.Write(data)
	}
}

// --8<-- [end:report]

func run(args []string) error {
	switch {
	case len(args) >= 2 && args[0] == "render":
		return renderOutput(args[1], args[2:])
	case len(args) == 4 && args[0] == "firewall" && args[1] == "load":
		return firewall.Load(context.Background(), tool.ExecRunner{}, args[2], args[3], os.Stderr)
	case len(args) >= 3 && args[0] == "vrf" && args[1] == "prune":
		return vrf.Prune(context.Background(), tool.ExecRunner{}, kernel.Links, kernel.Shaper{}.UnshapeTo, args[2:], os.Stderr)
	case len(args) == 4 && args[0] == "vrf" && args[1] == "record-device":
		return services.RecordDevice(netDir, args[2], args[3], os.Getenv("RUNTIME_DIRECTORY"))
	case len(args) == 4 && args[0] == "resolver" && args[1] == "vrfs-ready":
		return services.ResolverVRFsReady(args[2], args[3], kernel.Links)
	case len(args) == 3 && args[0] == "frr" && args[1] == "sources-ready":
		return services.FRRSourcesReady(args[2], kernel.HeldAddrs)
	case (len(args) == 4 || len(args) == 5 && args[4] == "stop") && args[0] == "nat64" && args[1] == "apply" && (args[2] == "jool" || args[2] == "tayga"):
		h := &nat64.Host{Run: tool.ExecRunner{}, Dir: args[3], NetnsDir: "/run/netns", Links: kernel.Links, IPv4Addrs: kernel.IPv4Addrs, ProtocolRoutes: kernel.ProtocolRoutes,
			Tayga: args[2] == "tayga", RunDir: os.Getenv("RUNTIME_DIRECTORY")}
		if h.Tayga && h.RunDir == "" {
			return errors.New("nat64 apply tayga keeps TAYGA's configs in $RUNTIME_DIRECTORY, which is unset")
		}
		return h.Apply(context.Background(), len(args) == 5, os.Stderr)
	case len(args) == 4 && args[0] == "diag" && args[1] == "nat64-sessions":
		return nat64.Sessions(context.Background(), tool.ExecRunner{}, args[2], args[3], os.Stdout)
	case len(args) == 4 && args[0] == "check" && args[1] == "chrony-server":
		return render.CheckChronyServer(context.Background(), tool.ExecRunner{}, args[2], args[3])
	case len(args) == 3 && args[0] == "diag" && args[1] == "ntp-clients":
		return ntp.Clients(context.Background(), tool.ExecRunner{}, args[2], os.Stdout)
	case (len(args) == 3 || len(args) == 4 && args[3] == "stop") && args[0] == "services":
		s, ok := services.Registry[args[1]]
		if !ok {
			return fmt.Errorf("no per-VRF service %s\n%s", args[1], usage)
		}
		s.Dir = args[2]
		h := &services.Host{Run: tool.ExecRunner{}, NetDir: netDir, RunDir: "/run"}
		return h.RunServices(context.Background(), s, len(args) == 4)
	case len(args) >= 4 && args[0] == "vrrp" && args[1] == "watch":
		return watchVRRP(context.Background(), args[2], args[3:])
	case len(args) == 3 && args[0] == "shaper" && args[1] == "watch":
		return watchShaper(context.Background(), args[2])
	case len(args) == 3 && args[0] == "probe" && args[1] == "watch":
		return watchProbe(context.Background(), args[2])
	case len(args) == 3 && args[0] == "diag" && args[1] == "shaper":
		links, err := shaper.Read(args[2])
		if err != nil {
			return err
		}
		var names []string
		for _, l := range links {
			names = append(names, l.Interface, l.Device)
		}
		return kernel.WriteQdiscs(os.Stdout, names)
	case len(args) == 3 && args[0] == "links" && args[1] == "watch":
		return watchLinks(context.Background(), args[2])
	case len(args) == 3 && args[0] == "vrrp" && args[1] == "track":
		return trackVRRP(context.Background(), args[2])
	case len(args) == 4 && args[0] == "check" && args[1] == "kea":
		out := os.Getenv("OUT")
		if out == "" {
			return fmt.Errorf("OUT names no directory to check")
		}
		return render.KeaCheck(args[2], args[3], out)
	case len(args) == 3 && args[0] == "dhcp6" && args[1] == "routes":
		ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
		defer cancel()
		return dhcp6.Sync(ctx, tool.ExecRunner{}, kernel.Links, args[2], dhcp6.PDRecordDir, time.Now, os.Stderr)
	case len(args) >= 2 && args[0] == "diag" && args[1] == "dhcp-leases":
		return leases(args[2:])
	}
	return fmt.Errorf("%s", usage)
}

func renderOutput(name string, args []string) error {
	renderer, ok := renderers[name]
	if !ok {
		return fmt.Errorf("no output %s\n%s", name, usage)
	}
	out := os.Getenv("OUT")
	if out == "" {
		return fmt.Errorf("OUT names no directory to render into")
	}
	in, err := derive.Read(os.Stdin)
	if err != nil {
		return err
	}
	return renderer(args, in, out)
}

// leases prints the DHCP servers' leases, filtered by the subnet and MAC address flags.
func leases(args []string) error {
	flags := flag.NewFlagSet("diag dhcp-leases", flag.ContinueOnError)
	subnet := flags.String("subnet", "", "name of the DHCPSubnet document whose leases to print")
	mac := flags.String("mac", "", "MAC address whose leases to print")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("%s", usage)
	}
	return dhcp.Leases("/run/kea", *subnet, *mac, dhcp.AskTimeout, time.Now().Add(dhcp.Budget), os.Stdout, os.Stderr)
}

// passRetry is how long vrrp track and shaper watch wait before they retry a failed pass.
const passRetry = 5 * time.Second

// retryAnnouncement is the name that retrying announces to trigger a retry.
const retryAnnouncement = "retry"

// retrying makes Watch retry a failed pass even if the kernel announces nothing. It returns pass
// wrapped with a timer, and the announcements of links and routes merged into one channel. After a
// failure, retryAnnouncement is sent on that channel once passRetry has passed. A successful pass
// cancels the retry.
//
// routes may be nil. The returned channel is closed when links or routes is closed.
func retrying(ctx context.Context, pass func(context.Context) error, links, routes <-chan string) (func(context.Context) error, <-chan string) {
	retries := make(chan string)
	retry := time.AfterFunc(passRetry, func() {
		select {
		case retries <- retryAnnouncement:
		case <-ctx.Done():
		}
	})
	retry.Stop()
	retried := func(ctx context.Context) error {
		err := pass(ctx)
		if err != nil {
			retry.Reset(passRetry)
		} else {
			retry.Stop()
		}
		return err
	}
	changes := make(chan string)
	go func() {
		defer close(changes)
		for {
			var name string
			var ok bool
			select {
			case name, ok = <-links:
			case name, ok = <-routes:
			case name, ok = <-retries:
			}
			if !ok {
				return
			}
			select {
			case changes <- name:
			case <-ctx.Done():
				return
			}
		}
	}()
	return retried, changes
}

// trackVRRP reloads frr.service at start, when a link or a tracked route changes, and again after a
// failed reload. The fill in that reload decides which virtual routers of the file config get a
// lower priority. If the config has no tracked virtual router, trackVRRP returns at once, because
// the reload that came with the config has already restored all priorities.
func trackVRRP(ctx context.Context, config string) error {
	routers, err := track.Read(config)
	if err != nil || len(routers) == 0 {
		return err
	}
	// If the fill cannot ask the kernel, it lowers nothing and still succeeds. Asking here first
	// turns that into a failed reload, which is retried.
	reload := func(ctx context.Context) error {
		if _, _, err := track.Lowered(kernel.View{}, routers); err != nil {
			return err
		}
		_, err := tool.Run(ctx, tool.ExecRunner{}, "systemctl", "try-reload-or-restart", "frr.service")
		return err
	}
	onError := func(err error) {
		fmt.Fprintf(os.Stderr, "chalkos-router: the kernel's announcements: %v\n", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	links, err := kernel.LinkChanges(ctx, onError)
	if err != nil {
		return err
	}
	routes, err := kernel.RouteChanges(ctx, func(table uint32, dst netip.Prefix) bool {
		return slices.ContainsFunc(routers, func(r track.Router) bool {
			return r.Table == table && slices.Contains(r.Routes, dst)
		})
	}, onError)
	if err != nil {
		return err
	}
	// After a failed reload, vrrpd keeps its old priority, so the reload has to be retried.
	retried, changes := retrying(ctx, reload, links, routes)
	// Any link can affect a tracked route: when its carrier goes, the kernel marks the next hop
	// linkdown without announcing the route. The virtual routers' own devices never do, although
	// they change on each transition. A tracked link may still have a name like theirs.
	tracked := func(name string) bool {
		return slices.ContainsFunc(routers, func(r track.Router) bool { return slices.Contains(r.Links, name) })
	}
	return vrrp.Watch(ctx, changes, func(name string) bool { return tracked(name) || !derive.IsVRRPDevice(name) }, vrrpSettle, retried)
}

// watchShaper keeps the redirects from the links in file, the output router-shaper, to their IFB
// devices. It runs a pass at start and whenever the kernel announces one of the links or devices.
//
// It tells systemd that it is ready after the first pass, which removes the redirects of links that
// are no longer shaped. router-vrf then deletes their devices, so no redirect points to a deleted
// device. If no link is shaped, watchShaper returns after that pass.
func watchShaper(ctx context.Context, file string) error {
	links, err := shaper.Read(file)
	if err != nil {
		return err
	}
	keep := func(context.Context) error { return shaper.Keep(kernel.Shaper{}, links) }
	if len(links) == 0 {
		err := keep(ctx)
		return errors.Join(err, ready())
	}
	// Subscribe before the first pass, so that a device created during it is not missed.
	changes, err := kernel.LinkChanges(ctx, func(err error) {
		fmt.Fprintf(os.Stderr, "chalkos-router: the kernel's announcements of network devices: %v\n", err)
	})
	if err != nil {
		return err
	}
	if err := keep(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "chalkos-router: %v\n", err)
	}
	if err := ready(); err != nil {
		return err
	}
	// A failed pass, such as one with a netlink error, is retried.
	retried, changes := retrying(ctx, keep, changes, nil)
	shaped := func(name string) bool {
		return name == retryAnnouncement || slices.ContainsFunc(links, func(l shaper.Link) bool { return l.Interface == name || l.Device == name })
	}
	return vrrp.Watch(ctx, changes, shaped, vrrpSettle, retried)
}

// watchProbe probes the next hops listed in dir, the output router-probe, and keeps the nftables
// set of those that do not answer. It first removes the table with that set. Without next hops it
// returns.
func watchProbe(ctx context.Context, dir string) error {
	fw := probe.Firewall{Ctx: ctx, Run: tool.ExecRunner{}, Ruleset: filepath.Join(dir, probe.Ruleset)}
	// Remove the table first, so that no next hop stays diverted if a later step fails.
	if err := fw.Remove(); err != nil {
		return err
	}
	hops, err := probe.Read(filepath.Join(dir, probe.File))
	if err != nil || len(hops) == 0 {
		return err
	}
	var addrs []netip.Addr
	for _, h := range hops {
		addrs = append(addrs, h.Addresses...)
	}
	p, err := probe.NewICMP(addrs)
	if err != nil {
		return err
	}
	defer p.Close()
	return probe.Watch(ctx, hops, p, fw, log.New(os.Stderr, "chalkos-router: ", 0))
}

// ready tells systemd that the unit has started, as units of Type=notify must. It does nothing
// outside such a unit.
func ready() error {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return nil
	}
	if addr[0] == '@' {
		addr = "\x00" + addr[1:]
	}
	conn, err := net.Dial("unixgram", addr)
	if err != nil {
		return fmt.Errorf("tell systemd the unit started: %w", err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte("READY=1"))
	return err
}
