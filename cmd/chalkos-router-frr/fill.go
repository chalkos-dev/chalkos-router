package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/frr"
	"github.com/chalkos-dev/chalkos-router/pkg/frr/credentials"
	"github.com/chalkos-dev/chalkos-router/pkg/vrrp/track"
)

// sourceWait is how long fill waits at most for the route sources of the rendered config.
const sourceWait = 15 * time.Second

// filled is the config frr.service fills in, which /etc/frr/frr.conf links to and the daemons
// load.
const filled = "/run/frr/frr.conf"

// fill writes out from the rendered config, or from fallback while there is none, as on a node in
// maintenance mode, with the peers' passwords filled in from the credentials directory dir, as
// credentials.Fill does. While the file marker exists, each BGP instance announces a graceful
// shutdown, as a router does before it reboots. While the file vrrpHold exists, which outlives the
// reboot, each virtual router stays shut down. Each virtual router of the file vrrpTrack one of
// whose links or routes k reports down runs at its lowered priority. An empty path names no file.
func fill(rendered, fallback, out, dir, marker, vrrpHold, vrrpTrack string, k track.Kernel) error {
	src := rendered
	if _, err := os.Stat(rendered); errors.Is(err, fs.ErrNotExist) {
		src = fallback
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	text := string(data)
	shutdown, err := exists(marker)
	if err != nil {
		return err
	}
	held, err := exists(vrrpHold)
	if err != nil {
		return err
	}
	if shutdown || held {
		text = gracefulShutdown(text, shutdown)
	}
	if lowered := lowered(vrrpTrack, k); len(lowered) > 0 {
		text = lowerPriorities(text, lowered)
	}
	return credentials.FillText(text, out, dir)
}

// waitSources waits at most wait, asking held every interval, until it lists each source address
// the rendered config sets for a VRF's routes in that VRF. zebra installs no route whose source
// its VRF does not hold, and does not install it again once the VRF does; at boot, frr.service
// starts once networkd runs, not once it has configured the links. Past the wait, or when held
// fails, it logs the missing addresses and FRR starts without them.
func waitSources(rendered string, held func() (map[string][]netip.Addr, error), wait, interval time.Duration) {
	data, err := os.ReadFile(rendered)
	if err != nil || len(frr.MissingSources(string(data), nil)) == 0 {
		return
	}
	deadline := time.Now().Add(wait)
	for {
		addrs, err := held()
		missing := frr.MissingSources(string(data), addrs)
		switch {
		case err != nil:
			log.Printf("filling in FRR's config without checking its route sources: %v", err)
			return
		case len(missing) == 0:
			return
		case time.Now().After(deadline):
			log.Printf("filling in FRR's config while their VRFs do not hold the route sources %v; zebra installs the routes once they change", missing)
			return
		}
		time.Sleep(interval)
	}
}

// exists reports whether the file at path exists; an empty path names none.
func exists(path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// ospf6MaxCost is an OSPFv3 interface's highest cost.
const ospf6MaxCost = " ipv6 ospf6 cost 65535\n"

// gracefulShutdown is the config with bgp graceful-shutdown in each BGP instance, which has its
// peers prefer other paths to the router's routes (RFC 8326) while the sessions stay up, and with
// the router's OSPF links at their highest cost, which its neighbours route through only while no
// other path is left: each OSPFv2 instance announces max-metric router-lsa administrative (RFC
// 6987), and each OSPFv3 interface takes the highest cost in place of its own. ospf6d's
// stub-router administrative would end the router's IPv6 transit at once, last resort or not.
// Each virtual router shuts down, so that another router of its link takes its addresses over at
// once. Without routing, only the virtual routers shut down.
func gracefulShutdown(text string, routing bool) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		// A fallback config may indent its commands as FRR's parser takes them.
		cmd := strings.Join(strings.Fields(line), " ")
		if routing && strings.HasPrefix(cmd, "ipv6 ospf6 cost ") {
			continue
		}
		b.WriteString(line)
		var hold string
		switch {
		case routing && strings.HasPrefix(cmd, "router bgp "):
			hold = " bgp graceful-shutdown\n"
		case routing && (cmd == "router ospf" || strings.HasPrefix(cmd, "router ospf vrf ")):
			hold = " max-metric router-lsa administrative\n"
		case routing && strings.HasPrefix(cmd, "ipv6 ospf6 area "):
			hold = ospf6MaxCost
		case strings.HasPrefix(cmd, "vrrp ") && strings.HasSuffix(cmd, " version 3"):
			hold = " vrrp " + strings.Fields(cmd)[1] + " shutdown\n"
		}
		// A fallback's last line may lack its newline, which has to end its command first.
		if hold != "" && !strings.HasSuffix(line, "\n") {
			b.WriteString("\n")
		}
		b.WriteString(hold)
	}
	return b.String()
}

// lowered are the priorities of the virtual routers of the file at path, which the frr output renders
// beside frr.conf, one of whose links or routes k reports down, by VRID; it logs why. A file or a
// kernel it cannot read lowers nothing, as tracking must not keep FRR from starting; it logs that.
func lowered(path string, k track.Kernel) map[int]int {
	if path == "" {
		return nil
	}
	routers, err := track.Read(path)
	if err == nil && len(routers) > 0 {
		var lowered map[int]int
		var why []string
		if lowered, why, err = track.Lowered(k, routers); err == nil {
			for _, w := range why {
				log.Print(w)
			}
			return lowered
		}
	}
	if err != nil {
		log.Printf("lowering no priority of a virtual router: %v", err)
	}
	return nil
}

// lowerPriorities is the config with each virtual router of lowered at its lowered priority in
// place of its own, which the renderer leaves out at vrrpd's default.
func lowerPriorities(text string, lowered map[int]int) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != "vrrp" {
			b.WriteString(line)
			continue
		}
		vrid, err := strconv.Atoi(f[1])
		prio, ok := lowered[vrid]
		switch {
		case err != nil || !ok:
			b.WriteString(line)
		case f[2] == "priority":
		case len(f) == 4 && f[2] == "version":
			b.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, " vrrp %d priority %d\n", vrid, prio)
		default:
			b.WriteString(line)
		}
	}
	return b.String()
}
