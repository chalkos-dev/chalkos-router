// Package hooks holds the router flavor's hooks, which cmd/chalkos-router-hooks serves: the
// router's facts, its status in the display schema, its routes, whether its BGP sessions are up,
// whether it carries the routes while another router reboots, and the graceful shutdown of its BGP
// sessions around its own reboot. They read FRR through vtysh and the kernel through netlink, as
// the router's daemons hold the state, with no service of the flavor's own in between.
package hooks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos-router/pkg/nat64"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Options are where the hooks read the router's state.
type Options struct {
	// Run runs vtysh.
	Run tool.Runner
	// Vtysh is FRR's vtysh; empty on an image that runs no FRR, whose hooks ask FRR nothing.
	Vtysh string
	// KernelRoutes lists the kernel's routes the filter keeps, at most limit of them; nil reads
	// them through netlink.
	KernelRoutes func(f kernel.Filter, limit int) ([]*kernel.KernelRoute, error)
	// OSPF tells whether FRR runs ospfd and ospf6d, whose neighbours the hooks ask about.
	OSPF bool
	// VRRP tells whether FRR runs vrrpd, whose virtual routers the hooks ask about.
	VRRP bool
	// Links lists the node's network devices, whose VRF devices name the VRFs OSPF may run in and
	// whose VRFs are those of the virtual routers on them; nil reads them through netlink.
	Links func() ([]kernel.Link, error)
	// Systemctl is systemd's systemctl, which reloads frr.service and tells the DHCP relays' units'
	// states.
	Systemctl string
	// Marker is the file whose presence has chalkos-router-frr fill announce a graceful shutdown;
	// DefaultMarker when empty.
	Marker string
	// VRRPHold is the file, on storage that outlives a reboot, whose presence has chalkos-router-frr
	// fill keep each virtual router shut down; Shutdown writes it with the marker, and Restore
	// removes it once the router routes again after its reboot. Empty without vrrpd.
	VRRPHold string
	// BootID holds the ID of the running boot, which Shutdown records in the VRRP hold and the
	// status compares with; DefaultBootID when empty.
	BootID string
	// Jool is Jool's tool, run in each NAT64 instance's namespace through Nsenter, and NAT64Dir the
	// output jool's directory, which holds <name>.json per NAT64 document; empty on an image
	// without NAT64, whose status shows none.
	Jool, Nsenter, NAT64Dir string
	// KeaDir is the output kea's directory; empty on an image without DHCP, whose status shows no
	// DHCP servers. RunDir holds the servers' control sockets below kea/; DefaultRunDir when
	// empty.
	KeaDir, RunDir string
	// NetDir holds the node's network devices, whose state opens the DHCP servers' gates;
	// DefaultNetDir when empty.
	NetDir string
	// RelayDir is the output dhcp-relay's directory; empty on an image without DHCP relays, whose
	// status shows none.
	RelayDir string
	// Networkctl is networkd's networkctl, which lists the LLDP neighbours the status shows; empty
	// shows none.
	Networkctl string
}

// DefaultRunDir holds the runtime directories of the router's services.
const DefaultRunDir = "/run"

// DefaultNetDir holds the node's network devices.
const DefaultNetDir = "/sys/class/net"

// DefaultMarker is the marker of a graceful shutdown, in /run, which a reboot clears.
const DefaultMarker = "/run/router/bgp-shutdown"

// DefaultBootID is the kernel's ID of the running boot, which changes with every boot.
const DefaultBootID = "/proc/sys/kernel/random/boot_id"

// Hooks are the router's hooks.
type Hooks struct{ o Options }

// New is the router's hooks of o.
func New(o Options) *Hooks {
	if o.KernelRoutes == nil {
		o.KernelRoutes = kernel.KernelRoutes
	}
	if o.Links == nil {
		o.Links = kernel.Links
	}
	o.Marker = cmp.Or(o.Marker, DefaultMarker)
	o.BootID = cmp.Or(o.BootID, DefaultBootID)
	o.RunDir = cmp.Or(o.RunDir, DefaultRunDir)
	o.NetDir = cmp.Or(o.NetDir, DefaultNetDir)
	return &Hooks{o: o}
}

// Reasons a hook denies with.
const (
	// PeerDown: a BGP session is not established, an OSPF adjacency is not up, or a virtual router
	// is not running; release-hold denies it while the router does not route yet.
	PeerDown = "PEER_DOWN"
	// ShutDown: the router announces a graceful shutdown of its own, so it carries no routes for
	// another router.
	ShutDown = "SHUT_DOWN"
	// BadArgs: the arguments ask for what the router does not have.
	BadArgs = "BAD_ARGS"
)

// retryAfter is how long a caller waits before asking again when FRR did not answer.
const retryAfter = 2 * time.Second

// Handlers are the hooks, by name.
func (h *Hooks) Handlers() []hook.Handler {
	return []hook.Handler{
		hook.Read("facts", h.Facts),
		hook.Read("status", h.Status),
		hook.Read("routes", h.Routes, hook.Reasons(BadArgs)),
		hook.Read("routing", h.Routing),
		hook.Read("peer-carries", h.PeerCarries, hook.Reasons(PeerDown, ShutDown)),
		hook.Write("bgp-shutdown", h.Shutdown),
		hook.Write("bgp-restore", h.Restore),
		hook.Write("release-hold", h.ReleaseHold, hook.Reasons(PeerDown)),
	}
}

// peers are the router's BGP sessions; nil without FRR.
func (h *Hooks) peers(ctx context.Context) ([]*status.Peer, error) {
	if h.o.Vtysh == "" {
		return nil, nil
	}
	return status.ReadPeers(ctx, h.o.Run, h.o.Vtysh)
}

// ospfNeighbors are the neighbours of the router's OSPF instances, of every VRF: the default one
// and those of the node's VRF devices; nil without FRR or its OSPF daemons.
func (h *Hooks) ospfNeighbors(ctx context.Context) ([]*status.OSPFNeighbor, error) {
	if h.o.Vtysh == "" || !h.o.OSPF {
		return nil, nil
	}
	out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.OSPFNeighborsCommand("ipv4", ""))
	if err != nil {
		return nil, err
	}
	neighbours, err := status.ParseOSPFNeighbors(out)
	if err != nil {
		return nil, err
	}
	links, err := h.o.Links()
	if err != nil {
		return nil, err
	}
	vrfs := []string{derive.DefaultVRF}
	for _, l := range links {
		// vtysh takes the name within its command, which a name of other characters could end. FRR
		// reads the VRF all as every VRF, which the OSPF kind refuses.
		if l.Kind == "vrf" && l.Name != "all" && derive.PlainInterface.MatchString(l.Name) {
			vrfs = append(vrfs, l.Name)
		}
	}
	for _, vrf := range vrfs {
		out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.OSPFNeighborsCommand("ipv6", vrf))
		if err != nil {
			return nil, err
		}
		ns, err := status.ParseOSPF6Neighbors(vrf, out)
		if err != nil {
			return nil, err
		}
		neighbours = append(neighbours, ns...)
	}
	status.SortOSPFNeighbors(neighbours)
	return neighbours, nil
}

// virtualRouters are the router's virtual routers of each family; nil without FRR or vrrpd.
func (h *Hooks) virtualRouters(ctx context.Context) ([]*status.VRRPRouter, error) {
	if h.o.Vtysh == "" || !h.o.VRRP {
		return nil, nil
	}
	out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.VRRPCommand)
	if err != nil {
		return nil, err
	}
	return status.ParseVRRP(out)
}

// notRunning are the virtual routers vrrpd runs neither as master nor as backup, though they are
// not shut down, as "vrid on interface (family) state".
func notRunning(routers []*status.VRRPRouter) []string {
	var out []string
	for _, r := range routers {
		if !r.Shutdown && !r.Running() {
			out = append(out, fmt.Sprintf("%d on %s (%s) %s", r.VRID, r.Interface, r.Family, r.State))
		}
	}
	return out
}

// shutDown are the virtual routers that are shut down, as "vrid on interface (family)".
func shutDown(routers []*status.VRRPRouter) []string {
	var out []string
	for _, r := range routers {
		if r.Shutdown {
			out = append(out, fmt.Sprintf("%d on %s (%s)", r.VRID, r.Interface, r.Family))
		}
	}
	return out
}

// notUp are the OSPF neighbours whose adjacency is not up, as "router ID on interface (vrf,
// family) state".
func notUp(neighbours []*status.OSPFNeighbor) []string {
	var out []string
	for _, n := range neighbours {
		if !n.Up() {
			out = append(out, fmt.Sprintf("%s on %s (%s, %s) %s", n.RouterID, n.Interface, n.VRF, n.Family, n.State))
		}
	}
	return out
}

// Facts are what the orchestration reads of a router.
type Facts struct {
	// BGP tells whether the image runs FRR.
	BGP bool `json:"bgp"`
	// Shutdown tells whether the router announces a graceful shutdown, as before its reboot, or
	// ends one whose reload has not succeeded yet.
	Shutdown bool `json:"shutdown"`
	// Peers are the BGP sessions.
	Peers []PeerFact `json:"peers"`
	// VRRP are the virtual routers of each family.
	VRRP []VRRPFact `json:"vrrp"`
}

// VRRPFact is a virtual router of one family as the facts give it.
type VRRPFact struct {
	Interface string `json:"interface"`
	VRID      int    `json:"vrid"`
	Family    string `json:"family"`
	// State is Master, Backup or Initialize, as while it is shut down.
	State string `json:"state"`
}

// PeerFact is a BGP session as the facts give it, with the router it is a session of.
type PeerFact struct {
	Node        string `json:"node"`
	VRF         string `json:"vrf"`
	Name        string `json:"name"`
	Neighbor    string `json:"neighbor"`
	State       string `json:"state"`
	Established bool   `json:"established"`
	// Shutdown tells whether the config shuts the session down, so it is down on purpose.
	Shutdown bool `json:"shutdown"`
	// EverEstablished tells whether the session was established since bgpd created it: a session
	// a config just added, whose peer has no config for it yet, was not.
	EverEstablished bool `json:"everEstablished"`
}

// Facts reads the router's BGP sessions and virtual routers. While FRR does not answer, it
// answers RETRY.
func (h *Hooks) Facts(ctx context.Context, c hook.Call, _ hook.None) hook.Result[Facts] {
	peers, err := h.peers(ctx)
	if err != nil {
		return hook.Retry[Facts](retryAfter, "FRR did not answer: %v", err)
	}
	routers, err := h.virtualRouters(ctx)
	if err != nil {
		return hook.Retry[Facts](retryAfter, "FRR did not answer: %v", err)
	}
	shutdown, err := h.holding()
	if err != nil {
		return hook.Retry[Facts](retryAfter, "%v", err)
	}
	f := Facts{BGP: h.o.Vtysh != "", Shutdown: shutdown, Peers: []PeerFact{}, VRRP: []VRRPFact{}}
	for _, p := range peers {
		f.Peers = append(f.Peers, PeerFact{Node: c.Self, VRF: p.VRF, Name: p.Name, Neighbor: p.Neighbor, State: p.State, Established: p.State == "Established", Shutdown: p.Shutdown, EverEstablished: p.Connections > 0})
	}
	for _, r := range routers {
		f.VRRP = append(f.VRRP, VRRPFact{Interface: r.Interface, VRID: r.VRID, Family: r.Family, State: r.State})
	}
	return hook.OK(f, "%d BGP sessions, %d established%s", len(f.Peers), established(peers), running(routers))
}

func established(peers []*status.Peer) int {
	n := 0
	for _, p := range peers {
		if p.State == "Established" {
			n++
		}
	}
	return n
}

// sessions counts the established sessions and those the config shuts down for a message.
func sessions(peers []*status.Peer) string {
	s := fmt.Sprintf("%d BGP sessions established", established(peers))
	if n := len(peers) - established(peers) - len(down(peers, false)); n > 0 {
		s += fmt.Sprintf(", %d shut down", n)
	}
	return s
}

// Status is the router's section of a node's status: its BGP sessions, a problem while one the
// config does not shut down is not established, its OSPF neighbours, a problem while one is
// neither Full nor 2-Way, its virtual routers, a problem while one that is not shut down runs
// neither as master nor as backup or one is shut down while no hold is under way, the VRRP hold
// while there is one, its NAT64 instances' sessions, bindings and pools, its DHCP servers' leases,
// its DHCP relays' units and its LLDP neighbours. An image without FRR, NAT64, DHCP or relays, or
// a router without sessions, neighbours, virtual routers, instances, subnets or relays, shows none
// of them.
func (h *Hooks) Status(ctx context.Context, c hook.Call, _ hook.None) hook.Result[display.Status] {
	s := display.Status{Blocks: []display.Block{}}
	peers, peersErr := h.peers(ctx)
	switch {
	case peersErr != nil:
		s.Blocks = append(s.Blocks, display.Block{Line: "bgp: unknown: " + peersErr.Error(), Problem: true})
	case len(peers) > 0:
		t := &display.Table{Columns: []string{"VRF", "PEER", "NEIGHBOR", "STATE", "UP", "RECEIVED", "SENT", "BFD"}}
		for _, p := range peers {
			state, up := p.State, "-"
			switch {
			case p.Shutdown:
				state = "shutdown"
			case p.State == "Established":
				up = (time.Duration(p.UptimeSeconds) * time.Second).String()
			}
			t.Rows = append(t.Rows, []string{p.VRF, p.Name, p.Neighbor, state, up,
				strconv.FormatUint(uint64(p.PrefixesReceived), 10), strconv.FormatUint(uint64(p.PrefixesSent), 10), cmp.Or(p.BFD, "-")})
		}
		s.Blocks = append(s.Blocks, display.Block{Line: "bgp:", Table: t, Problem: len(down(peers, false)) > 0})
	}
	neighbours, neighboursErr := h.ospfNeighbors(ctx)
	switch {
	case neighboursErr != nil:
		s.Blocks = append(s.Blocks, display.Block{Line: "ospf: unknown: " + neighboursErr.Error(), Problem: true})
	case len(neighbours) > 0:
		t := &display.Table{Columns: []string{"VRF", "FAMILY", "NEIGHBOR", "INTERFACE", "STATE"}}
		for _, n := range neighbours {
			t.Rows = append(t.Rows, []string{n.VRF, n.Family, n.RouterID, n.Interface, n.State})
		}
		s.Blocks = append(s.Blocks, display.Block{Line: "ospf:", Table: t, Problem: len(notUp(neighbours)) > 0})
	}
	routers, routersErr := h.virtualRouters(ctx)
	gateways, gatewaysErr := h.gateways(peers, routers)
	routes := peersErr == nil && neighboursErr == nil && routersErr == nil && gatewaysErr == nil && notRouting(peers, neighbours, routers, gateways, false) == ""
	var off []string
	for _, p := range peers {
		if p.Shutdown {
			off = append(off, fmt.Sprintf("%s (%s)", p.Name, p.Neighbor))
		}
	}
	hold := h.holdBlock(c.Self, routes, off)
	switch {
	case routersErr != nil:
		s.Blocks = append(s.Blocks, display.Block{Line: "vrrp: unknown: " + routersErr.Error(), Problem: true})
	case len(routers) > 0:
		t := &display.Table{Columns: []string{"INTERFACE", "VRID", "FAMILY", "STATE", "PRIORITY"}}
		for _, r := range routers {
			state := r.State
			if r.Shutdown {
				state += " (shut down)"
			}
			t.Rows = append(t.Rows, []string{r.Interface, strconv.Itoa(r.VRID), r.Family, state, strconv.Itoa(r.Priority)})
		}
		// A virtual router stays shut down while a hold is under way, and after a restore whose
		// reload failed, which is a problem.
		held, err := h.held()
		b := display.Block{Line: "vrrp:", Table: t, Problem: len(notRunning(routers)) > 0 || err != nil || (!held && len(shutDown(routers)) > 0)}
		// The hold's line heads the virtual routers it holds.
		if hold != nil {
			b.Line, b.Problem, hold = hold.Line, b.Problem || hold.Problem, nil
		}
		s.Blocks = append(s.Blocks, b)
	}
	if hold != nil {
		s.Blocks = append(s.Blocks, *hold)
	}
	if b, ok := h.restoringBlock(c.Self); ok {
		s.Blocks = append(s.Blocks, b)
	}
	switch instances, err := h.nat64(ctx); {
	case err != nil:
		s.Blocks = append(s.Blocks, display.Block{Line: "nat64: unknown: " + err.Error(), Problem: true})
	case len(instances) > 0:
		t := &display.Table{Columns: []string{"NAME", "SESSIONS", "BINDINGS", "TCP", "UDP", "ICMP"}}
		for _, n := range instances {
			row := []string{n.name, strconv.FormatUint(n.sessions, 10), strconv.FormatUint(n.bindings, 10)}
			for _, size := range n.pools {
				row = append(row, strconv.FormatUint(size, 10))
			}
			t.Rows = append(t.Rows, row)
		}
		s.Blocks = append(s.Blocks, display.Block{Line: "nat64:", Table: t})
	}
	if b, ok := h.dhcpBlock(ctx); ok {
		s.Blocks = append(s.Blocks, b)
	}
	if b, ok := h.relayBlock(ctx); ok {
		s.Blocks = append(s.Blocks, b)
	}
	if b, ok := h.lldpBlock(ctx); ok {
		s.Blocks = append(s.Blocks, b)
	}
	return hook.OK(s, "")
}

// nat64Instance is the state of one of Jool's instances: its counters of sessions and bindings
// and the size of each protocol's pool, in derive.PoolProtocols' order.
type nat64Instance struct {
	name               string
	sessions, bindings uint64
	pools              []uint64
}

// errInstanceGone is a Jool instance removed while the hook asks about it.
var errInstanceGone = errors.New("the instance is gone")

// nat64 is the state of the Jool instances of the node's NAT64 documents; an instance removed
// meanwhile is left out. Jool answers about the instances of the network namespace it runs in, so
// each is asked in its own, through nsenter.
func (h *Hooks) nat64(ctx context.Context) ([]nat64Instance, error) {
	if h.o.NAT64Dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(h.o.NAT64Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []nat64Instance
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !e.Type().IsRegular() || !services.ShortName.MatchString(name) {
			continue
		}
		n, err := h.nat64Instance(ctx, name)
		if errors.Is(err, errInstanceGone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// nat64Instance asks Jool for the state of the instance of the NAT64 document name.
func (h *Hooks) nat64Instance(ctx context.Context, name string) (nat64Instance, error) {
	jool := func(args []string) ([]byte, error) {
		out, err := tool.Run(ctx, h.o.Run, h.o.Nsenter, nat64.InNamespace(h.o.Jool, name, args)...)
		if te, ok := errors.AsType[*tool.Error](err); ok && (strings.Contains(te.Stderr, nat64.JoolMissingInstance) || strings.Contains(te.Stderr, nat64.NamespaceMissing)) {
			return nil, errInstanceGone
		}
		return out, err
	}
	n := nat64Instance{name: name}
	out, err := jool(nat64.JoolStatsArgs(name))
	if err != nil {
		return n, err
	}
	if n.sessions, n.bindings, err = nat64.ParseJoolStats(out); err != nil {
		return n, fmt.Errorf("instance %s: %w", name, err)
	}
	for _, protocol := range derive.PoolProtocols {
		out, err := jool(nat64.JoolPool4Args(name, protocol))
		if err != nil {
			return n, err
		}
		size, err := nat64.ParseJoolPool4(out)
		if err != nil {
			return n, fmt.Errorf("instance %s: %w", name, err)
		}
		n.pools = append(n.pools, size)
	}
	return n, nil
}

// RoutesArgs are what routes lists: the kernel's routes, BGP's selected paths or OSPF's routes,
// within a prefix, and for the kernel's of a protocol and a table.
type RoutesArgs struct {
	// Source is kernel, for the kernel's routing tables, bgp, for the paths BGP selected, or ospf,
	// for the routes OSPF gave zebra.
	Source string `json:"source"`
	// Prefix keeps the routes within it; empty keeps all.
	Prefix string `json:"prefix"`
	// Protocol keeps the kernel's routes of the protocol, such as kernel, static, ra, dhcp or bgp;
	// empty keeps all.
	Protocol string `json:"protocol"`
	// Table is main, local, default, all or a table's number; empty for main.
	Table string `json:"table"`
}

// RoutesFacts are the routes, a row each, as an operation's table prints them.
type RoutesFacts struct {
	Routes []map[string]string `json:"routes"`
}

// routesLimit bounds the routes one call lists.
const routesLimit = 10000

// Routes lists the kernel's routes, BGP's selected paths or OSPF's routes that args keep, at most
// routesLimit of them; the message says when it cut the list.
func (h *Hooks) Routes(ctx context.Context, _ hook.Call, a RoutesArgs) hook.Result[RoutesFacts] {
	f, err := kernel.NewFilter(a.Prefix, a.Protocol, a.Table)
	if err != nil {
		return hook.Denied[RoutesFacts](BadArgs, "%v", err)
	}
	out := RoutesFacts{Routes: []map[string]string{}}
	switch a.Source {
	case "kernel":
		routes, err := h.o.KernelRoutes(f, routesLimit)
		if err != nil {
			return hook.Retry[RoutesFacts](retryAfter, "%v", err)
		}
		for _, r := range routes {
			var hops []string
			for _, n := range r.NextHops {
				hops = append(hops, nextHop(n))
			}
			out.Routes = append(out.Routes, map[string]string{
				"destination": r.Destination, "type": r.Type, "protocol": r.Protocol,
				"table": strconv.FormatUint(uint64(r.Table), 10), "metric": strconv.FormatUint(uint64(r.Metric), 10),
				"nextHops": cmp.Or(strings.Join(hops, ", "), "-"),
			})
		}
	case "bgp":
		if h.o.Vtysh == "" {
			return hook.OK(out, "the image runs no BGP")
		}
		paths, err := h.bgpRoutes(ctx, f)
		if err != nil {
			return hook.Retry[RoutesFacts](retryAfter, "FRR did not answer: %v", err)
		}
		for _, p := range paths {
			if len(out.Routes) == routesLimit {
				break
			}
			best, pref := "", "-"
			if p.Best {
				best = "*"
			}
			if p.LocalPref != nil {
				pref = strconv.FormatUint(uint64(*p.LocalPref), 10)
			}
			out.Routes = append(out.Routes, map[string]string{
				"prefix": p.Prefix, "best": best, "asPath": cmp.Or(p.ASPath, "-"), "peer": cmp.Or(p.Peer, "local"),
				"nextHops": cmp.Or(strings.Join(p.NextHops, ", "), "-"), "localPref": pref,
				"med": strconv.FormatUint(uint64(p.MED), 10), "communities": cmp.Or(strings.Join(p.Communities, " "), "-"),
			})
		}
	case "ospf":
		if h.o.Vtysh == "" {
			return hook.OK(out, "the image runs no OSPF")
		}
		routes, err := h.ospfRoutes(ctx, f)
		if err != nil {
			return hook.Retry[RoutesFacts](retryAfter, "FRR did not answer: %v", err)
		}
		for _, r := range routes {
			if len(out.Routes) == routesLimit {
				break
			}
			installed := ""
			if r.Installed {
				installed = "*"
			}
			out.Routes = append(out.Routes, map[string]string{
				"prefix": r.Prefix, "installed": installed, "metric": strconv.FormatUint(uint64(r.Metric), 10),
				"nextHops": cmp.Or(strings.Join(r.NextHops, ", "), "-"),
			})
		}
	default:
		return hook.Denied[RoutesFacts](BadArgs, "source %q is none of kernel, bgp and ospf", a.Source)
	}
	if len(out.Routes) == routesLimit {
		return hook.OK(out, "the first %d routes alone; give a narrower prefix to see the rest", routesLimit)
	}
	return hook.OK(out, "%d routes", len(out.Routes))
}

// bgpRoutes are BGP's selected paths of the default VRF within the filter's prefix, of each
// family the filter keeps.
func (h *Hooks) bgpRoutes(ctx context.Context, f kernel.Filter) ([]*status.BGPRoute, error) {
	var all []*status.BGPRoute
	for _, family := range f.Families() {
		out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.RoutesCommand("", family, f.Prefix()))
		if err != nil {
			return nil, err
		}
		routes, err := status.ParseRoutes(out)
		if err != nil {
			return nil, err
		}
		for _, r := range routes {
			if f.Within(r.Prefix) {
				all = append(all, r)
			}
		}
	}
	return all, nil
}

// ospfRoutes are the routes OSPF gave zebra in the default VRF within the filter's prefix, of each
// family the filter keeps.
func (h *Hooks) ospfRoutes(ctx context.Context, f kernel.Filter) ([]*status.OSPFRoute, error) {
	var all []*status.OSPFRoute
	for _, family := range f.Families() {
		out, err := status.Query(ctx, h.o.Run, h.o.Vtysh, status.OSPFRoutesCommand(family, f.Prefix()))
		if err != nil {
			return nil, err
		}
		routes, err := status.ParseOSPFRoutes(out)
		if err != nil {
			return nil, err
		}
		all = append(all, routes...)
	}
	return all, nil
}

// nextHop is a kernel route's next hop as routes prints it: the gateway on the interface, with
// its weight among several.
func nextHop(h *kernel.NextHop) string {
	s := h.Interface
	if h.Gateway != "" {
		s = h.Gateway + " on " + h.Interface
	}
	if h.Weight > 0 {
		s += fmt.Sprintf(" (weight %d)", h.Weight)
	}
	return s
}

// sessionsWait is how long a caller waits before asking again while a session comes up.
const sessionsWait = 5 * time.Second

// down are the sessions of peers that are not established, as "name (neighbor) state", sorted.
// A session the config shuts down is down on purpose and left out unless shutDown, with the state
// shutdown.
func down(peers []*status.Peer, shutDown bool) []string {
	var out []string
	for _, p := range peers {
		switch {
		case p.Shutdown && shutDown:
			out = append(out, fmt.Sprintf("%s (%s) shutdown", p.Name, p.Neighbor))
		case p.State != "Established" && !p.Shutdown:
			out = append(out, fmt.Sprintf("%s (%s) %s", p.Name, p.Neighbor, p.State))
		}
	}
	slices.Sort(out)
	return out
}

// Routing answers OK once every BGP session the config does not shut down is established, one at
// least while the router has sessions and one of each VRF with sessions that a virtual router of
// the router's is in, every OSPF neighbour the router has is Full or 2-Way and
// every virtual router that is not shut down runs as master or backup, and RETRY while one does
// not, as after a boot until the sessions and adjacencies come up: a boot's health check and a
// run's ready gate wait for it. A neighbour OSPF has not met yet holds nothing.
// A router without FRR, sessions, neighbours or virtual routers routes as its kernel does, and
// passes.
func (h *Hooks) Routing(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[hook.None] {
	peers, err := h.peers(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	neighbours, err := h.ospfNeighbors(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	routers, err := h.virtualRouters(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	gateways, err := h.gateways(peers, routers)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if why := notRouting(peers, neighbours, routers, gateways, false); why != "" {
		return hook.Retry[hook.None](sessionsWait, "%s", why)
	}
	return hook.OK(hook.None{}, "%s%s%s", sessions(peers), adjacencies(neighbours), running(routers))
}

// notRouting is why the router does not route yet, as Routing answers: what bgpDown says of the
// sessions and the gateways' VRFs, an OSPF adjacency that is not up or a virtual router that runs
// neither as master nor as backup; empty while it routes.
func notRouting(peers []*status.Peer, neighbours []*status.OSPFNeighbor, routers []*status.VRRPRouter, gateways map[string][]string, shutDown bool) string {
	if why := bgpDown(peers, gateways, shutDown); why != "" {
		return why
	}
	if d := notUp(neighbours); len(d) > 0 {
		return "OSPF adjacencies not up: " + strings.Join(d, ", ")
	}
	if d := notRunning(routers); len(d) > 0 {
		return "virtual routers not running: " + strings.Join(d, ", ")
	}
	return ""
}

// bgpDown is why the router's BGP does not route: a session that is not established, also one the
// config shuts down with shutDown, no established session at all of a router that has sessions,
// as when they are all shut down and leave it without an upstream, or none of a VRF of gateways
// that has sessions, which leaves the gateways of that VRF without one, though another VRF's
// session is established; empty otherwise. A VRF of gateways without sessions, as one with static
// routes alone, needs none.
func bgpDown(peers []*status.Peer, gateways map[string][]string, shutDown bool) string {
	if d := down(peers, shutDown); len(d) > 0 {
		return "BGP sessions not established: " + strings.Join(d, ", ")
	}
	if len(peers) > 0 && established(peers) == 0 {
		return "no BGP session established: " + strings.Join(down(peers, true), ", ")
	}
	for _, vrf := range slices.Sorted(maps.Keys(gateways)) {
		var in []*status.Peer
		for _, p := range peers {
			if p.VRF == vrf {
				in = append(in, p)
			}
		}
		if len(in) > 0 && established(in) == 0 {
			return fmt.Sprintf("no BGP session established in VRF %s, the VRF of the virtual routers %s: %s",
				vrf, strings.Join(gateways[vrf], ", "), strings.Join(down(in, true), ", "))
		}
	}
	return ""
}

// gateways are routers by the VRF of their links, as "vrid on interface (family)", for bgpDown. A
// link the node lacks, as one removed after FRR answered, leaves the router's VRF unknown, which
// is an error. Nil while the router has no sessions, which no VRF's gateways need then.
func (h *Hooks) gateways(peers []*status.Peer, routers []*status.VRRPRouter) (map[string][]string, error) {
	if len(peers) == 0 || len(routers) == 0 {
		return nil, nil
	}
	links, err := h.o.Links()
	if err != nil {
		return nil, err
	}
	vrfs := map[string]string{}
	for _, l := range links {
		vrfs[l.Name] = l.VRF
	}
	out := map[string][]string{}
	for _, r := range routers {
		vrf, ok := vrfs[r.Interface]
		if !ok {
			return nil, fmt.Errorf("the VRF of the virtual router %d on %s (%s): the node has no device %s", r.VRID, r.Interface, r.Family, r.Interface)
		}
		vrf = cmp.Or(vrf, derive.DefaultVRF)
		out[vrf] = append(out[vrf], fmt.Sprintf("%d on %s (%s)", r.VRID, r.Interface, r.Family))
	}
	return out, nil
}

// running counts the virtual routers that run for a message, which leaves them out without any.
func running(routers []*status.VRRPRouter) string {
	n := 0
	for _, r := range routers {
		if r.Running() {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", %d virtual routers running", n)
}

// adjacencies counts the OSPF adjacencies for a message, which leaves them out without any.
func adjacencies(neighbours []*status.OSPFNeighbor) string {
	if len(neighbours) == 0 {
		return ""
	}
	return fmt.Sprintf(", %d OSPF adjacencies up", len(neighbours))
}

// PeerCarriesArgs name the router that is to reboot, the virtual routers it is master of, and
// those each other router runs as backup, by the cluster's facts, as "vrid (family)".
type PeerCarriesArgs struct {
	Away    string     `json:"away"`
	Masters []string   `json:"masters"`
	Backups [][]string `json:"backups"`
}

// uncovered are the virtual routers away is master of that no other router runs as backup.
func (a PeerCarriesArgs) uncovered() []string {
	var out []string
	for _, m := range a.Masters {
		if !slices.ContainsFunc(a.Backups, func(b []string) bool { return slices.Contains(b, m) }) {
			out = append(out, m)
		}
	}
	return out
}

// PeerCarries answers, on another router than away, whether it carries the routes while away
// reboots: OK while every session of its own that the config does not shut down is established,
// one at least while it has sessions and one of the VRF of each of its virtual routers that away
// is master of, while that VRF has sessions, every OSPF neighbour it has is Full or 2-Way, every
// virtual router of its own runs as master or backup, ready to take away's addresses, another router runs each virtual router away is master
// of as backup, and neither it nor a virtual router of its own is shut down; DENIED PEER_DOWN or
// SHUT_DOWN otherwise, which a gate asks again until its timeout. A graceful shutdown whose end
// did not reload yet counts as one.
func (h *Hooks) PeerCarries(ctx context.Context, c hook.Call, a PeerCarriesArgs) hook.Result[hook.None] {
	if h.o.Vtysh == "" {
		return hook.OK(hook.None{}, "%s runs no BGP", c.Self)
	}
	shutdown, err := h.holding()
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if shutdown {
		return hook.Denied[hook.None](ShutDown, "%s announces a graceful shutdown of its own, so it carries no routes while %s reboots", c.Self, a.Away)
	}
	if u := a.uncovered(); len(u) > 0 {
		return hook.Denied[hook.None](PeerDown, "no other router runs as backup the virtual routers %s is master of: %s", a.Away, strings.Join(u, ", "))
	}
	peers, err := h.peers(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	routers, err := h.virtualRouters(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	// The virtual routers the router takes from away, whose gateways need an upstream.
	var taken []*status.VRRPRouter
	for _, r := range routers {
		if slices.Contains(a.Masters, fmt.Sprintf("%d (%s)", r.VRID, r.Family)) {
			taken = append(taken, r)
		}
	}
	gateways, err := h.gateways(peers, taken)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if why := bgpDown(peers, gateways, false); why != "" {
		return hook.Denied[hook.None](PeerDown, "%s cannot carry the routes while %s reboots: %s", c.Self, a.Away, why)
	}
	neighbours, err := h.ospfNeighbors(ctx)
	if err != nil {
		return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
	}
	if d := notUp(neighbours); len(d) > 0 {
		return hook.Denied[hook.None](PeerDown, "%s cannot carry the routes while %s reboots: OSPF adjacencies not up: %s", c.Self, a.Away, strings.Join(d, ", "))
	}
	// FRR keeps a hold's shutdown when bgp-restore removed the marker but its reload failed.
	if d := shutDown(routers); len(d) > 0 {
		return hook.Denied[hook.None](ShutDown, "%s cannot take the virtual addresses while %s reboots: virtual routers shut down: %s", c.Self, a.Away, strings.Join(d, ", "))
	}
	if d := notRunning(routers); len(d) > 0 {
		return hook.Denied[hook.None](PeerDown, "%s cannot take the virtual addresses while %s reboots: virtual routers not running: %s", c.Self, a.Away, strings.Join(d, ", "))
	}
	received := uint32(0)
	for _, p := range peers {
		received += p.PrefixesReceived
	}
	return hook.OK(hook.None{}, "%s carries the routes: %s, %d prefixes received%s%s", c.Self, sessions(peers), received, adjacencies(neighbours), running(routers))
}

// holdBlock is the status's line of the VRRP hold, nil without one: when it began, and a problem
// once it looks left behind, as after a run that was abandoned: the router has rebooted since the
// hold began, and it routes, which the run's bgp-restore waits for. A run may still be about to
// end it, which the router cannot see, so the line names the release as a choice. release-hold
// counts the shut-down sessions, as "name (neighbor)", as down, so with one the line says so.
func (h *Hooks) holdBlock(self string, routes bool, shutDown []string) *display.Block {
	o, err := h.readHold()
	switch {
	case err != nil:
		return &display.Block{Line: "vrrp: hold: unknown: " + err.Error(), Problem: true}
	case o == nil:
		return nil
	case o.Since.IsZero():
		return &display.Block{Line: "vrrp: held for an upgrade"}
	}
	since := o.Since.Format(time.RFC3339)
	if boot, err := h.bootID(); err == nil && o.BootID != "" && boot != o.BootID && routes {
		if len(shutDown) > 0 {
			return &display.Block{Line: fmt.Sprintf("vrrp: held since %s though %s rebooted and routes; if no upgrade run is under way, release-hold counts the shut-down BGP sessions %s as down: "+
				"bring them up with shutdown: false, or check the upstream of the gateway the hold keeps and release it with chalkctl router release-hold --node %s --force",
				since, self, strings.Join(shutDown, ", "), self), Problem: true}
		}
		return &display.Block{Line: fmt.Sprintf("vrrp: held since %s though %s rebooted and routes; if no upgrade run is under way release it with chalkctl router release-hold --node %s", since, self, self), Problem: true}
	}
	return &display.Block{Line: "vrrp: held for an upgrade since " + since}
}

// restoringBlock is the status's line of an end of a graceful shutdown or the VRRP hold whose
// reload of frr.service failed, a problem: FRR may still hold the sessions and the virtual
// routers until a reload succeeds; false without one.
func (h *Hooks) restoringBlock(self string) (display.Block, bool) {
	restoring, err := exists(h.restoring())
	switch {
	case err != nil:
		return display.Block{Line: "hold: unknown: " + err.Error(), Problem: true}, true
	case !restoring:
		return display.Block{}, false
	}
	return display.Block{Line: fmt.Sprintf("hold: the reload of frr.service that ends it failed; release it with chalkctl router release-hold --node %s", self), Problem: true}, true
}

// shutdown reports whether the marker of a graceful shutdown exists.
func (h *Hooks) shutdown() (bool, error) {
	return exists(h.o.Marker)
}

// holding reports whether the marker of a graceful shutdown exists, or the file of a Restore whose
// reload has not succeeded yet, after which FRR may still hold the sessions.
func (h *Hooks) holding() (bool, error) {
	if shutdown, err := h.shutdown(); shutdown || err != nil {
		return shutdown, err
	}
	return exists(h.restoring())
}

// held reports whether a hold of the virtual routers is under way: the marker of a graceful
// shutdown or the VRRP hold exists.
func (h *Hooks) held() (bool, error) {
	if shutdown, err := h.shutdown(); shutdown || err != nil {
		return shutdown, err
	}
	if h.o.VRRPHold == "" {
		return false, nil
	}
	return exists(h.o.VRRPHold)
}

// restoring is the file Restore renames the marker to until the reload that ends the shutdown
// succeeds, so that a Restore after a failed reload reloads again.
func (h *Hooks) restoring() string {
	return h.o.Marker + ".restoring"
}

// exists reports whether the file at path exists.
func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, err
}

// reload reloads frr.service, whose fill reads the marker.
func (h *Hooks) reload(ctx context.Context) error {
	_, err := h.o.Run.Exec(ctx, tool.Cmd{Name: h.o.Systemctl, Args: []string{"reload", "frr.service"}})
	return err
}

// Shutdown announces a graceful shutdown of the router's BGP sessions (RFC 8326) before it
// reboots: it writes the marker and reloads frr.service, whose fill adds bgp graceful-shutdown to
// each BGP instance and the highest cost to each OSPF link, so its peers and neighbours prefer
// other paths while the sessions and adjacencies stay up, and shuts each virtual router down, so
// another router of its link takes its addresses. The marker lives in /run, which the reboot
// clears. The VRRP hold, which it writes first, outlives the reboot and keeps the virtual routers
// shut down until Restore, after the router routes again, so that a router of a higher priority
// takes its addresses back only then. A router without FRR has nothing to shut down.
func (h *Hooks) Shutdown(ctx context.Context, c hook.Call, _ hook.None) hook.Result[hook.None] {
	if h.o.Vtysh == "" {
		return hook.OK(hook.None{}, "%s runs no BGP", c.Self)
	}
	if h.o.VRRPHold != "" {
		if err := h.writeHold(); err != nil {
			return hook.Retry[hook.None](retryAfter, "%v", err)
		}
	}
	if err := writeWithDir(h.o.Marker, nil); err != nil {
		return hook.Retry[hook.None](retryAfter, "%v", err)
	}
	if err := h.reload(ctx); err != nil {
		return hook.Retry[hook.None](retryAfter, "reload frr.service: %v", err)
	}
	if h.o.VRRP {
		return hook.OK(hook.None{}, "%s announces a graceful shutdown of its BGP sessions and shuts its virtual routers down", c.Self)
	}
	return hook.OK(hook.None{}, "%s announces a graceful shutdown of its BGP sessions", c.Self)
}

// Restore ends a graceful shutdown that Shutdown announced and no reboot cleared, as after a run
// stopped before the reboot, and the VRRP hold, which the reboot keeps. Without either it changes
// nothing.
func (h *Hooks) Restore(ctx context.Context, c hook.Call, _ hook.None) hook.Result[hook.None] {
	ended, err := h.end(ctx)
	switch {
	case err != nil:
		return hook.Retry[hook.None](retryAfter, "%v", err)
	case !ended:
		return hook.OK(hook.None{}, "%s announces no graceful shutdown", c.Self)
	}
	return hook.OK(hook.None{}, "%s ends its graceful shutdown", c.Self)
}

// ReleaseHoldArgs are release-hold's arguments.
type ReleaseHoldArgs struct {
	// Force releases the hold while the router does not route yet.
	Force bool `json:"force"`
}

// ReleaseHold ends what Restore ends, at an operator's request: the hold of a run that was
// abandoned and never ends it, which keeps the virtual routers shut down through every later
// reboot. As a run's ready gate does before its Restore, it waits until the router routes, so a
// router of a higher priority with preempt takes its addresses back only then: it denies
// PEER_DOWN while a session, one the config shuts down too, an adjacency or a virtual router is
// down, unless Force. Without a
// hold it changes nothing.
func (h *Hooks) ReleaseHold(ctx context.Context, c hook.Call, a ReleaseHoldArgs) hook.Result[hook.None] {
	pending, err := h.pending()
	switch {
	case err != nil:
		return hook.Retry[hook.None](retryAfter, "%v", err)
	case !pending:
		return hook.OK(hook.None{}, "%s holds nothing", c.Self)
	}
	if !a.Force {
		why, err := h.notRouting(ctx)
		if err != nil {
			return hook.Retry[hook.None](retryAfter, "FRR did not answer: %v", err)
		}
		if why != "" {
			return hook.Denied[hook.None](PeerDown, "%s does not route yet, so its virtual routers stay held: %s; release it anyway with force", c.Self, why)
		}
	}
	ended, err := h.end(ctx)
	switch {
	case err != nil:
		return hook.Retry[hook.None](retryAfter, "%v", err)
	case !ended:
		return hook.OK(hook.None{}, "%s holds nothing", c.Self)
	}
	return hook.OK(hook.None{}, "%s released its hold: it announces no graceful shutdown, and its virtual routers run again", c.Self)
}

// notRouting reads the router's sessions, adjacencies and virtual routers and says why it does
// not route yet, as Routing answers, but counting a session the config shuts down as down: an
// established session of another VRF does not stand in for it. Empty while it routes.
func (h *Hooks) notRouting(ctx context.Context) (string, error) {
	peers, err := h.peers(ctx)
	if err != nil {
		return "", err
	}
	neighbours, err := h.ospfNeighbors(ctx)
	if err != nil {
		return "", err
	}
	routers, err := h.virtualRouters(ctx)
	if err != nil {
		return "", err
	}
	gateways, err := h.gateways(peers, routers)
	if err != nil {
		return "", err
	}
	return notRouting(peers, neighbours, routers, gateways, true), nil
}

// pending reports whether there is a graceful shutdown, a VRRP hold or a failed end of either to
// end.
func (h *Hooks) pending() (bool, error) {
	if held, err := h.held(); held || err != nil {
		return held, err
	}
	return exists(h.restoring())
}

// end ends a graceful shutdown and the VRRP hold, and reports whether there was any to end: it
// renames the marker to restoring, which fill does not read, or writes restoring in place of the
// VRRP hold, reloads frr.service and removes restoring once the reload succeeded, so that an end
// after a failed reload reloads again.
func (h *Hooks) end(ctx context.Context) (bool, error) {
	shutdown, err := h.shutdown()
	if err != nil {
		return false, err
	}
	held := false
	if h.o.VRRPHold != "" {
		if held, err = exists(h.o.VRRPHold); err != nil {
			return false, err
		}
	}
	restoring, err := exists(h.restoring())
	if err != nil {
		return false, err
	}
	if !shutdown && !held && !restoring {
		return false, nil
	}
	if shutdown {
		if err := os.Rename(h.o.Marker, h.restoring()); err != nil {
			return false, err
		}
	}
	if held {
		if err := writeWithDir(h.restoring(), nil); err != nil {
			return false, err
		}
		if err := os.Remove(h.o.VRRPHold); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if err := h.reload(ctx); err != nil {
		return false, fmt.Errorf("reload frr.service: %w", err)
	}
	if err := os.Remove(h.restoring()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return true, nil
}

// writeWithDir writes data to the file at path, and its directory first.
func writeWithDir(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// hold is what the VRRP hold records: the boot that Shutdown wrote it in, and when.
type hold struct {
	BootID string    `json:"bootID"`
	Since  time.Time `json:"since"`
}

// bootID is the ID of the running boot.
func (h *Hooks) bootID() (string, error) {
	data, err := os.ReadFile(h.o.BootID)
	return strings.TrimSpace(string(data)), err
}

// writeHold writes the VRRP hold, with the running boot and the time.
func (h *Hooks) writeHold() error {
	id, err := h.bootID()
	if err != nil {
		return err
	}
	data, err := json.Marshal(hold{BootID: id, Since: time.Now().UTC().Truncate(time.Second)})
	if err != nil {
		return err
	}
	return writeWithDir(h.o.VRRPHold, data)
}

// readHold reads the VRRP hold; nil without one. A hold it cannot parse, as one an older image
// wrote empty, has no boot and no time.
func (h *Hooks) readHold() (*hold, error) {
	if h.o.VRRPHold == "" {
		return nil, nil
	}
	data, err := os.ReadFile(h.o.VRRPHold)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var o hold
	if json.Unmarshal(data, &o) != nil {
		return &hold{}, nil
	}
	return &o, nil
}
