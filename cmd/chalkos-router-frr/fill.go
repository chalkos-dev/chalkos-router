// The comments // --8<-- mark the section the docs include.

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

// filled is the config that frr.service writes. /etc/frr/frr.conf links to it, and the daemons load
// it.
const filled = "/run/frr/frr.conf"

// fill writes the FRR config out from the rendered config, with the peers' passwords filled in from
// the credentials directory dir. Without a rendered config, as in maintenance mode, it uses
// fallback.
//
// It changes the config in these cases. An empty path means that the case never applies.
//
//   - While the file marker exists, BGP and OSPF announce a graceful shutdown and the virtual
//     routers are shut down, as before a reboot.
//   - While the file vrrpHold exists, the virtual routers stay shut down. It outlives the reboot.
//   - The file vrrpTrack lists virtual routers that track links and routes. If k reports one of
//     those as down, the virtual router gets its lowered priority.
//   - If held is set, route-map lines whose source address is missing from their VRF are left out,
//     after waiting at most wait for the address. See withSources.
func fill(rendered, fallback, out, dir, marker, vrrpHold, vrrpTrack string, k track.Kernel, held func() (map[string][]netip.Addr, error), wait time.Duration) error {
	src := rendered
	if _, err := os.Stat(rendered); errors.Is(err, fs.ErrNotExist) {
		src = fallback
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	text := string(data)
	if held != nil {
		text = withSources(text, held, wait, 250*time.Millisecond)
	}
	shutdown, err := exists(marker)
	if err != nil {
		return err
	}
	hold, err := exists(vrrpHold)
	if err != nil {
		return err
	}
	if shutdown || hold {
		text = gracefulShutdown(text, shutdown)
	}
	if lowered := lowered(vrrpTrack, k); len(lowered) > 0 {
		text = lowerPriorities(text, lowered)
	}
	return credentials.FillText(text, out, dir)
}

// withSources returns text without the protocol lines of route-maps whose source address is missing
// from the line's VRF. held returns the addresses by VRF. It is asked every interval until all
// sources are there or wait has passed. Sources that are left out are logged.
//
// zebra does not install a route whose source its VRF lacks, and does not retry once the VRF has
// the address. Without the line, it installs the routes with the source the kernel picks, until a
// reload finds the address. This happens at boot, because frr.service starts when networkd runs,
// not when the links are configured.
//
// If held still fails when the wait ends, text is returned unchanged. The same goes for a config
// that the reload's parser refuses, because its sources cannot be checked.
func withSources(text string, held func() (map[string][]netip.Addr, error), wait, interval time.Duration) string {
	if _, missing, err := frr.WithoutMissingSources(text, nil); err != nil || len(missing) == 0 {
		return text
	}
	deadline := time.Now().Add(wait)
	for {
		addrs, err := held()
		kept, missing, _ := frr.WithoutMissingSources(text, addrs)
		switch {
		case err == nil && len(missing) == 0:
			return text
		case time.Now().Before(deadline):
		case err != nil:
			log.Printf("applying the route sources unchecked: %v", err)
			return text
		default:
			log.Printf("the VRFs do not hold the route sources %v yet: leaving out the lines of their source-only route-maps, which a reload applies once they do", missing)
			return kept
		}
		time.Sleep(interval)
	}
}

// exists reports whether the file at path exists. It returns false for an empty path.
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

// ospf6MaxCost sets the highest cost an OSPFv3 interface can have.
const ospf6MaxCost = " ipv6 ospf6 cost 65535\n"

// gracefulShutdown returns the config with traffic steered away from this router:
//
//   - Each BGP instance gets bgp graceful-shutdown. Its peers then prefer other paths while the
//     sessions stay up (RFC 8326).
//   - Each OSPFv2 instance gets max-metric router-lsa administrative (RFC 6987), and each OSPFv3
//     interface gets the highest cost. Neighbours then use this router only if no other path is
//     left. ospf6d's stub-router administrative would end IPv6 transit at once, even without
//     another path.
//   - Each virtual router is shut down, so that another router takes over its addresses at once.
//
// If routing is false, only the virtual routers are changed.
func gracefulShutdown(text string, routing bool) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		// A fallback config may use any indentation and spacing that FRR's parser accepts.
		cmd := strings.Join(strings.Fields(line), " ")
		if routing && strings.HasPrefix(cmd, "ipv6 ospf6 cost ") {
			continue
		}
		b.WriteString(line)
		// --8<-- [start:hold]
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
		// --8<-- [end:hold]
		// The last line of a fallback config may lack its newline.
		if hold != "" && !strings.HasSuffix(line, "\n") {
			b.WriteString("\n")
		}
		b.WriteString(hold)
	}
	return b.String()
}

// lowered returns the lowered priorities, by VRID, of the virtual routers that track a link or
// route k reports as down. The file at path lists them; the frr output renders it beside frr.conf.
// The reasons are logged. If the file or the kernel cannot be read, it logs the error and lowers
// nothing, because tracking must not keep FRR from starting.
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

// lowerPriorities returns the config with the priorities of lowered, by VRID. A virtual router
// without a priority line has vrrpd's default, so the new priority goes after its version line.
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
