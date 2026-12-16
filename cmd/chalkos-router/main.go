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
// render renders an output from the documents on standard input into the directory $OUT; PORT is
// chalkd's TCP port, which the firewall accepts on the management interfaces. firewall load loads
// the rendered ruleset, or the fallback when there is none or nft refuses it. render networkd
// renders the networkd units with the VRFs', the WireGuards', the virtual routers' and the policy
// routes' own, with the networkd schemas of the directory SCHEMAS. vrf prune removes the VRFs,
// WireGuard devices and virtual routers' devices that no .netdev of the NETDEVDIRs, in networkd's
// order, declares. vrf record-device keeps the index of the VRF's device in the unit's
// $RUNTIME_DIRECTORY, as a per-VRF service's ExecStartPre=. services
// runs the instances of the per-VRF service NAME, one per VRF of the configs its output rendered
// into DIR, and stops them all with stop. vrrp watch reloads the reconcilers UNIT... at start and
// whenever vrrpd holds a virtual router's devices down or lets them up, while their output
// directory DIR holds a gate, so that the instances whose gate names them follow the virtual
// router's master. vrrp track reloads frr.service, whose fill lowers the priority of each virtual
// router of CONFIG while a link or route it tracks is down, whenever a link or a tracked route
// changes. links watch, on the container platform, which runs no udev, holds each virtual router's
// device the kernel adds down and applies each new device's keys of sysctl.d with SYSTEMDSYSCTL,
// as udev does elsewhere; it tells systemd it is ready once it watches. resolver vrfs-ready exits
// with 75 while a VRF of a resolver of RESOLVERDIR lacks the table its .netdev of NETWORKDDIR
// gives. frr sources-ready exits with 75 while a VRF does not hold, or holds tentatively, an
// address that FRRDIR's frr.conf sets as the source of its routes. nat64 apply brings Jool's or TAYGA's
// instances, their namespaces and links and the routes to them to the files of the output jool or
// tayga in DIR, and removes them all with stop.
// diag nat64-sessions prints a NAT64 instance's sessions.
//
// render kea renders Kea's configs, whose DHCPv6 servers run PDHOOK for each delegated prefix, and
// check kea checks them in $OUT with the programs KEA4 and KEA6. dhcp6 routes routes the prefixes
// the hook recorded that the configs in KEADIR delegate. diag dhcp-leases prints the DHCP servers'
// leases, of one subnet or MAC address when given. Run as chalkos-router-dhcp6-pd, chalkos-router
// is Kea's run_script hook, which records the delegated prefixes: chalkos-router-dhcp6-pd
// HOOKPOINT.
//
// check chrony-server checks the output chrony-server rendered into DIR with chronyd of path
// CHRONYD. diag ntp-clients prints the time server's clients and its counts of requests.
//
// shaper watch redirects what arrives on each link of FILE, the output router-shaper's, to its IFB
// device, at start and whenever one of them changes, and removes the redirects of links no longer
// shaped. diag shaper prints the queueing disciplines of the links and devices of FILE.
//
// probe watch sends echo requests to the probe addresses of each next hop that the output
// router-probe lists in DIR, and sends the new connections the firewall gives the table of a next
// hop none of whose addresses answers to the main table, until one does again.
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

// renderers are the outputs chalkos-router render writes, by name, with their arguments.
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

// pdHookName is the name chalkos-router runs as when Kea's run_script hook runs it.
const pdHookName = "chalkos-router-dhcp6-pd"

// nftables renders the ruleset, closed for the fallback, which forwards nothing.
func nftables(closed bool) func([]string, derive.Input, string) error {
	return func(args []string, in derive.Input, out string) error {
		if len(args) != 1 {
			return fmt.Errorf("%s", usage)
		}
		return render.RouterNftables(args[0], closed, in, out)
	}
}

// netDir holds the node's network devices, by name, each with its ifindex.
const netDir = "/sys/class/net"

// vrrpSettle is how long vrrp watch waits for more announcements after a virtual router's device
// changed: vrrpd changes both families' devices of a transition within milliseconds.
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

// watchLinks prepares each network device the kernel adds, as links.Prepare does with the
// systemd-sysctl of path sysctl, and once each device it listed at start when the kernel announces
// it, once it told systemd it is ready.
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

// main prints the refusals of a refused config as a report on standard output, which chalkd reads,
// and every error on standard error, which only the journal sees, since it can echo the documents.
// Either fails the command, and so the output. Run as chalkos-router-dhcp6-pd, it is Kea's hook.
func main() {
	if filepath.Base(os.Args[0]) == pdHookName {
		// Kea runs the hook with the hook point's name and the leases' variables alone.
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

// printRefusals prints the refusals of err to w as a report, with the runes
// refusals.Unprintable reports, line breaks among them, as spaces; nothing when err holds none.
// A refusal outside the report's format is printed nowhere: main prints it on standard error.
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

// leases prints the DHCP servers' leases, of the subnet and MAC address the flags give, or all.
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

// passRetry is how long vrrp track and shaper watch wait before they try a failed pass again.
const passRetry = 5 * time.Second

// retryAnnouncement is what retrying announces to have a pass tried again.
const retryAnnouncement = "retry"

// retrying is pass, which after a failure has the returned announcements, those of links and of
// routes merged, announce retryAnnouncement once passRetry went by, so that Watch tries again without
// another announcement of the kernel; a pass that succeeds cancels the retry. routes may be nil.
// The announcements end with those of links or routes.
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

// trackVRRP reloads frr.service, whose fill asks the kernel which virtual routers of the file config
// have a tracked link or route down and lowers their priorities: at start, once the kernel
// announced a link or a tracked route, and again after a failed reload. It judges nothing itself,
// so FRR always runs the fill's latest view. Without a tracked virtual router it ends, as FRR's
// reload with the config left nothing to lower.
func trackVRRP(ctx context.Context, config string) error {
	routers, err := track.Read(config)
	if err != nil || len(routers) == 0 {
		return err
	}
	// The fill lowers nothing where it cannot ask the kernel, so a query that fails here counts as a
	// failed reload, which the tracker tries again.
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
	// A failed reload of FRR leaves vrrpd at the priority it had, so the tracker tries again on its own.
	retried, changes := retrying(ctx, reload, links, routes)
	// Any link's carrier may decide a tracked route, whose next hop the kernel marks linkdown without
	// announcing the route; the virtual routers' own devices, which vrrpd holds down and lets up on
	// each transition, decide none, but a tracked link may take a name of theirs.
	tracked := func(name string) bool {
		return slices.ContainsFunc(routers, func(r track.Router) bool { return slices.Contains(r.Links, name) })
	}
	return vrrp.Watch(ctx, changes, func(name string) bool { return tracked(name) || !derive.IsVRRPDevice(name) }, vrrpSettle, retried)
}

// watchShaper keeps the redirects of the links of the file, the output router-shaper's, to their
// IFB devices: at start, and whenever the kernel announces one of the links or devices. It tells
// systemd it started once the first pass removed the redirects of links no longer shaped, so
// router-vrf, which removes their devices after it, never leaves a redirect to a deleted one.
// Without a shaped link it ends after that pass.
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
	// The announcements start before the first pass, which misses none of a device created meanwhile.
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
	// A pass that fails, as on an error of netlink, tries again on its own.
	retried, changes := retrying(ctx, keep, changes, nil)
	shaped := func(name string) bool {
		return name == retryAnnouncement || slices.ContainsFunc(links, func(l shaper.Link) bool { return l.Interface == name || l.Device == name })
	}
	return vrrp.Watch(ctx, changes, shaped, vrrpSettle, retried)
}

// watchProbe removes the table of the set, then probes the next hops that the output router-probe
// lists in dir until the process ends and keeps the set of those that do not answer; without a
// next hop it ends.
func watchProbe(ctx context.Context, dir string) error {
	fw := probe.Firewall{Ctx: ctx, Run: tool.ExecRunner{}, Ruleset: filepath.Join(dir, probe.Ruleset)}
	// Removed first, so a file or socket that fails leaves no next hop diverted.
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

// ready tells systemd that the unit started, which a unit of Type=notify waits for, and does
// nothing outside such a unit.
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
