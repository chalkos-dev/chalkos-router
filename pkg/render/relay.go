package render

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
)

// The output dhcp-relay has the config of dnsmasq's DHCP relay for each VRF with links of DHCPRelay
// documents. The relay forwards the clients' DHCPv4 and DHCPv6 requests to the servers through the
// VRF's table.

// relayVRF is the part of a relay's config for one VRF: the links it relays on and its dhcp-relay
// lines, each with the router's address on a link and a server.
type relayVRF struct {
	links []string
	lines []string
}

// DHCPRelay writes the config of dnsmasq's relay for each VRF with links of DHCPRelay documents:
// out/dnsmasq-relay.conf for the default VRF and out/dnsmasq-relay-<vrf>.conf for others. A node
// without a DHCPRelay gets no file and runs no relay.
func DHCPRelay(in derive.Input, out string) error {
	d, err := derive.Build(in)
	if err != nil {
		return err
	}
	relays, err := d.Relays()
	if err != nil {
		return err
	}
	byVRF := map[string]*relayVRF{}
	for _, r := range relays {
		v := byVRF[r.VRF]
		if v == nil {
			v = &relayVRF{}
			byVRF[r.VRF] = v
		}
		for _, l := range r.Links {
			v.links = append(v.links, l.Link)
			for _, v6 := range []bool{false, true} {
				for _, s := range r.Servers[v6] {
					v.lines = append(v.lines, "dhcp-relay="+l.Local[v6].String()+","+s.String())
				}
			}
		}
	}
	vrfs := slices.Collect(maps.Keys(byVRF))
	slices.SortFunc(vrfs, derive.CompareVRFs)
	for _, vrf := range vrfs {
		v := byVRF[vrf]
		var b strings.Builder
		// bind-dynamic sets SO_REUSEADDR on the sockets of ports 67 and 547. Without it, the
		// default VRF's relay, whose sockets are not bound to a device, and another VRF's relay of
		// the same family could not both bind. Unlike bind-interfaces, it also waits for links that
		// do not exist yet.
		fmt.Fprintf(&b, "# dnsmasq's DHCP relay of the VRF %s, rendered by chalkos-router render dhcp-relay. It relays\n"+
			"# the requests of the clients on its links to the servers, and serves neither DHCP nor DNS.\n"+
			"port=0\nbind-dynamic\nno-resolv\nno-hosts\nquiet-dhcp\nquiet-dhcp6\n", vrf)
		slices.Sort(v.links)
		for _, l := range v.links {
			b.WriteString("interface=" + l + "\n")
		}
		for _, l := range v.lines {
			b.WriteString(l + "\n")
		}
		if err := os.WriteFile(filepath.Join(out, services.Relay.File(vrf)), []byte(b.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}
