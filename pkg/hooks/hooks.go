// The comments // --8<-- mark the section the docs include.

// Package hooks has the router flavor's hooks, which cmd/chalkos-router-hooks serves. They return
// the router's facts, its status in the display schema and its routes, and check whether its BGP
// sessions are up and whether it carries the routes while another router reboots. They also
// announce and end the graceful shutdown of its BGP sessions around its own reboot. The hooks read
// FRR through vtysh and the kernel through netlink, without a service of the flavor in between.
package hooks

import (
	"cmp"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Options tell the hooks where to read the router's state.
type Options struct {
	// Run runs vtysh.
	Run tool.Runner
	// Vtysh is the path of FRR's vtysh. It is empty on an image without FRR, where the hooks do not
	// ask FRR anything.
	Vtysh string
	// KernelRoutes lists at most limit of the kernel's routes that match the filter. If nil, they
	// are read through netlink.
	KernelRoutes func(f kernel.Filter, limit int) ([]*kernel.KernelRoute, error)
	// OSPF is set if FRR runs ospfd and ospf6d. The hooks then ask for their neighbours.
	OSPF bool
	// VRRP is set if FRR runs vrrpd. The hooks then ask for its virtual routers.
	VRRP bool
	// Links lists the node's network devices. The hooks use them to find the VRFs that OSPF may run
	// in and the VRFs of the virtual routers. If nil, they are read through netlink.
	Links func() ([]kernel.Link, error)
	// Systemctl is the path of systemd's systemctl. It reloads frr.service and shows the states of
	// the DHCP relays' units.
	Systemctl string
	// Marker is a file. While it exists, chalkos-router-frr fill announces a graceful shutdown. If
	// empty, DefaultMarker is used.
	Marker string
	// VRRPHold is a file on storage that survives a reboot. While it exists, chalkos-router-frr
	// fill keeps each virtual router shut down. Shutdown writes it with the marker, and Restore
	// removes it once the router routes again after its reboot. It is empty without vrrpd.
	VRRPHold string
	// BootID is a file with the ID of the running boot. Shutdown records the ID in the VRRP hold,
	// and the status compares the two. If empty, DefaultBootID is used.
	BootID string
	// Jool is the path of Jool's tool, which runs in each NAT64 instance's namespace through
	// Nsenter. NAT64Dir is the directory of the output jool, with a file <name>.json per NAT64
	// document. They are empty on an image without NAT64, whose status then has no NAT64 block.
	Jool, Nsenter, NAT64Dir string
	// KeaDir is the directory of the output kea. It is empty on an image without DHCP, whose status
	// then has no DHCP servers. RunDir has the servers' control sockets in kea/. If empty,
	// DefaultRunDir is used.
	KeaDir, RunDir string
	// NetDir has the node's network devices, whose state opens the DHCP servers' gates. If empty,
	// DefaultNetDir is used.
	NetDir string
	// RelayDir is the directory of the output dhcp-relay. It is empty on an image without DHCP
	// relays, whose status then shows none.
	RelayDir string
	// Networkctl is the path of networkctl, which lists the LLDP neighbours for the status. If
	// empty, the status shows none.
	Networkctl string
}

// DefaultRunDir has the runtime directories of the router's services.
const DefaultRunDir = "/run"

// DefaultNetDir has the node's network devices.
const DefaultNetDir = "/sys/class/net"

// DefaultMarker is the marker of a graceful shutdown. It is in /run, so a reboot removes it.
const DefaultMarker = "/run/router/bgp-shutdown"

// DefaultBootID is the kernel's file with the ID of the running boot, which changes with every
// boot.
const DefaultBootID = "/proc/sys/kernel/random/boot_id"

// Hooks are the router's hooks.
type Hooks struct{ o Options }

// New returns the router's hooks with the options o.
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

// These are the reasons with which a hook denies.
const (
	// PeerDown means that a BGP session is not established, an OSPF adjacency is not up, or a
	// virtual router is not running. release-hold also uses it while the router does not route yet.
	PeerDown = "PEER_DOWN"
	// ShutDown means that the router announces its own graceful shutdown and therefore does not
	// carry routes for another router.
	ShutDown = "SHUT_DOWN"
	// BadArgs means that the arguments ask for something the router does not have.
	BadArgs = "BAD_ARGS"
)

// retryAfter is how long a caller waits before asking again if FRR did not answer.
const retryAfter = 2 * time.Second

// --8<-- [start:handlers]

// Handlers returns the hooks with their names.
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

// --8<-- [end:handlers]
