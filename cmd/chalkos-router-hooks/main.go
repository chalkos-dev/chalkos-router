// Command chalkos-router-hooks is the router flavor's hook program. chalkd runs it in a transient
// unit for each call:
//
//	chalkos-router-hooks [-vtysh PATH [-ospf] [-vrrp [-vrrp-hold PATH]]] [-systemctl PATH]
//		[-marker PATH] [-jool PATH -nsenter PATH -nat64-dir DIR] [-kea-dir DIR] [-relay-dir DIR]
//		[-networkctl PATH]
//
// The flags tell the hooks what the image has:
//
//   - -vtysh is the path of FRR's vtysh. Without it, the hooks do not ask FRR anything.
//   - -ospf means that FRR runs ospfd and ospf6d, so the hooks ask for their neighbours.
//   - -vrrp means that FRR runs vrrpd, so the hooks ask for its virtual routers.
//   - -vrrp-hold is the file that keeps the virtual routers shut down through a reboot, until
//     bgp-restore.
//   - -systemctl is the path of systemctl, which reloads frr.service.
//   - -marker is the file that requests a graceful shutdown from chalkos-router-frr fill.
//   - -jool, -nsenter and -nat64-dir are the paths of the jool tool, nsenter and the directory of
//     the output jool. The status then shows the NAT64 instances.
//   - -kea-dir and -relay-dir are the directories of the outputs kea and dhcp-relay, on an image with
//     DHCP and DHCP relays.
//   - -networkctl is the path of networkctl. The status then shows the LLDP neighbours.
package main

import (
	"flag"

	"github.com/chalkos-dev/chalkos-router/pkg/hooks"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

func main() {
	vtysh := flag.String("vtysh", "", "FRR's vtysh; empty on an image without FRR")
	systemctl := flag.String("systemctl", "systemctl", "systemctl, which reloads frr.service and tells the relays' states")
	marker := flag.String("marker", hooks.DefaultMarker, "the file of a graceful shutdown")
	jool := flag.String("jool", "", "Jool's tool; empty on an image without NAT64")
	nsenter := flag.String("nsenter", "nsenter", "nsenter, which runs jool in a NAT64's namespace")
	nat64Dir := flag.String("nat64-dir", "", "the output jool's directory; empty on an image without NAT64")
	keaDir := flag.String("kea-dir", "", "the output kea's directory; empty on an image without DHCP")
	relayDir := flag.String("relay-dir", "", "the output dhcp-relay's directory; empty on an image without DHCP relays")
	networkctl := flag.String("networkctl", "", "networkctl, which lists the LLDP neighbours; empty shows none")
	ospf := flag.Bool("ospf", false, "FRR runs ospfd and ospf6d")
	vrrp := flag.Bool("vrrp", false, "FRR runs vrrpd")
	vrrpHold := flag.String("vrrp-hold", "", "the file that keeps the virtual routers shut down through a reboot; empty without vrrpd")
	flag.Parse()
	hook.Serve(hooks.New(hooks.Options{Run: tool.ExecRunner{}, Vtysh: *vtysh, Systemctl: *systemctl, Marker: *marker,
		Jool: *jool, Nsenter: *nsenter, NAT64Dir: *nat64Dir, KeaDir: *keaDir, RelayDir: *relayDir, Networkctl: *networkctl, OSPF: *ospf, VRRP: *vrrp, VRRPHold: *vrrpHold}).Handlers()...)
}
