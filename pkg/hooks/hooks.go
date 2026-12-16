// Package hooks holds the router flavor's hooks, which cmd/chalkos-router-hooks serves: the
// router's facts, its status in the display schema, its routes, whether its BGP sessions are up,
// whether it carries the routes while another router reboots, and the graceful shutdown of its BGP
// sessions around its own reboot. They read FRR through vtysh and the kernel through netlink, as
// the router's daemons hold the state, with no service of the flavor's own in between.
package hooks

import (
	"cmp"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/hook"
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
