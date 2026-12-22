package dhcp6

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos-router/pkg/services"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"golang.org/x/sys/unix"
)

// configVRFs returns the VRFs with a DHCPv6 config in keaDir, in the order of their devices.
func configVRFs(keaDir string) ([]string, error) {
	entries, err := os.ReadDir(keaDir)
	if err != nil {
		return nil, err
	}
	var vrfs []string
	for _, e := range entries {
		if vrf, ok := services.Kea6.VRFOfFile(e.Name()); ok && services.ShortName.MatchString(vrf) {
			vrfs = append(vrfs, vrf)
		}
	}
	slices.SortFunc(vrfs, derive.CompareVRFs)
	return vrfs, nil
}

// Sync updates the routes of delegated prefixes. It routes each prefix recorded in recordDir to the
// client that asked for it, in the link's VRF and until the lease ends. The configs of the output
// kea in keaDir must delegate the prefix on that link. Other dhcp-pd routes are removed. Records
// are only removed by the hook; ended ones are ignored.
//
// Sync removes no routes if its input is incomplete: there are too many records, a record cannot be
// read, or a config disappears during the run. Without the output kea, as in maintenance mode, it
// changes nothing, and the kernel drops the routes when their leases end.
//
// If ip cannot apply a batch, Sync reports it on stderr and leaves it to the next run. A link that
// is down at boot therefore does not fail the run.
func Sync(ctx context.Context, run tool.Runner, links func() ([]kernel.Link, error), keaDir, recordDir string, now func() time.Time, stderr io.Writer) error {
	vrfs, err := configVRFs(keaDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// partial is set if not all records or configs were read. The run then removes no routes.
	partial := false
	var pools []PDPool
	for _, vrf := range vrfs {
		f := filepath.Join(keaDir, services.Kea6.File(vrf))
		data, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "%s went during the run; removing no route\n", f)
			partial = true
			continue
		}
		if err != nil {
			return err
		}
		p, err := ParseKea6Pools(vrf, data)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		pools = append(pools, p...)
	}
	recorded, err := ReadPDRecords(ctx, recordDir, pools, now())
	switch {
	case errors.Is(err, ErrTooManyPDRecords):
		fmt.Fprintf(stderr, "%v; routing the first %d and removing no route\n", err, MaxPDRecords)
		partial = true
	case errors.Is(err, ErrUnreadPDRecords):
		fmt.Fprintf(stderr, "%v; routing the others and removing no route\n", err)
		partial = true
	case err != nil:
		return err
	}
	devices, err := links()
	if err != nil {
		return err
	}
	tables := map[string]uint32{derive.DefaultVRF: unix.RT_TABLE_MAIN}
	for _, d := range devices {
		if d.Kind == "vrf" && d.Table != 0 && d.Name != derive.DefaultVRF {
			tables[d.Name] = d.Table
		}
	}
	// Use ip, because its JSON has the remaining lifetimes, which netlink.Route does not.
	start := now()
	data, err := tool.Run(ctx, run, "ip", "-j", "-N", "-6", "route", "show", "table", "all", "proto", strconv.Itoa(PDProtocol))
	if err != nil {
		return err
	}
	end := now()
	var routed []installed
	if err := json.Unmarshal(data, &routed); err != nil {
		return fmt.Errorf("list delegated routes: %w", err)
	}
	if routed == nil {
		return errors.New("missing delegated route list")
	}
	return reconcile(ctx, run, recorded, snapshot{start, end, routed}, tables, partial, now, stderr)
}

// installed is a route in the output of ip -N, which prints table numbers as strings and leaves out
// the main table.
type installed struct {
	Destination string      `json:"dst"`
	Table       json.Number `json:"table,omitempty"`
	Gateway     string      `json:"gateway"`
	Link        string      `json:"dev"`
	Expires     int64       `json:"expires"`
}

type routeKey struct {
	prefix netip.Prefix
	table  uint32
}

type snapshot struct {
	start, end time.Time
	routes     []installed
}

func (k installed) key() (routeKey, error) {
	table := uint64(unix.RT_TABLE_MAIN)
	if k.Table != "" {
		id, err := strconv.ParseUint(k.Table.String(), 10, 32)
		if err != nil || id == 0 {
			return routeKey{}, fmt.Errorf("invalid route table %q", k.Table)
		}
		table = id
	}
	// ip prints host routes without /128, and ::/0 as default.
	var prefix netip.Prefix
	if k.Destination == "default" {
		prefix = netip.MustParsePrefix("::/0")
	} else if host, err := netip.ParseAddr(k.Destination); err == nil && host.Zone() == "" {
		prefix = netip.PrefixFrom(host, 128)
	} else {
		prefix, _ = netip.ParsePrefix(k.Destination)
	}
	if !prefix.IsValid() || !prefix.Addr().Is6() || prefix != prefix.Masked() {
		return routeKey{}, fmt.Errorf("invalid delegated route %q", k.Destination)
	}
	return routeKey{prefix, uint32(table)}, nil
}

// matches compares lifetimes with the time when the dump started, allowing one second for rounding.
// A slow dump can end after a lifetime sampled at its beginning has already run out, so its
// duration must not count.
func (s snapshot) matches(k installed, rt PDRoute) bool {
	remaining := int64(rt.Ends.Sub(s.start) / time.Second)
	return k.Link == rt.Link && k.Gateway == rt.Via.String() &&
		k.Expires > int64(s.end.Sub(s.start)/time.Second) &&
		k.Expires >= remaining-1 && k.Expires <= remaining+1
}

func reconcile(ctx context.Context, run tool.Runner, recorded []PDRoute, current snapshot, tables map[string]uint32, partial bool, now func() time.Time, stderr io.Writer) error {
	desired := make(map[routeKey]*PDRoute, len(recorded))
	missing := map[string]bool{}
	unresolved := map[netip.Prefix]bool{}
	for i := range recorded {
		rt := &recorded[i]
		table, ok := tables[rt.VRF]
		if !ok {
			unresolved[rt.Prefix] = true
			if missing[rt.VRF] {
				continue
			}
			missing[rt.VRF] = true
			fmt.Fprintf(stderr, "cannot resolve routing table for %s; preserving its prefixes\n", rt.VRF)
			continue
		}
		// ip's batch commands are separated by lines, so never insert unchecked text from a record.
		if !services.ShortName.MatchString(rt.VRF) {
			return fmt.Errorf("invalid delegation VRF %q", rt.VRF)
		}
		if !derive.InterfaceName.MatchString(rt.Link) || strings.Contains(rt.Link, "*") {
			return fmt.Errorf("invalid delegation link %q", rt.Link)
		}
		desired[routeKey{rt.Prefix, table}] = rt
	}
	var changes []routeChange
	superseded := map[routeKey]bool{}
	for _, k := range current.routes {
		key, err := k.key()
		if err != nil {
			return err
		}
		rt, ok := desired[key]
		if !ok {
			if !partial && !unresolved[key.prefix] {
				changes = append(changes, routeChange{key: key})
			}
			continue
		}
		if rt == nil {
			continue
		}
		if !partial && !unresolved[key.prefix] && (k.Link != rt.Link || k.Gateway != rt.Via.String()) {
			// Remove the previous delegation even if the new link is down.
			superseded[key] = true
		}
		if current.matches(k, *rt) {
			desired[key] = nil
		}
	}
	for i := range recorded {
		rt := &recorded[i]
		key := routeKey{rt.Prefix, tables[rt.VRF]}
		if desired[key] == rt {
			changes = append(changes, routeChange{key: key, replace: rt, withdraw: superseded[key]})
		}
	}
	return applyChanges(ctx, run, changes, now, stderr)
}

type routeChange struct {
	key      routeKey
	replace  *PDRoute // nil deletes a stale route
	withdraw bool     // remove a superseded next hop before replacing it
}

// applyChanges applies the changes in batches of limited size. Each batch computes the lease times
// again, so that a slow run does not use old ones. -force continues after a link that is down or a
// route that is already gone.
func applyChanges(ctx context.Context, run tool.Runner, changes []routeChange, now func() time.Time, stderr io.Writer) error {
	for chunk := range slices.Chunk(changes, 1024) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var batch bytes.Buffer
		for _, change := range chunk {
			rt := change.replace
			if rt == nil || change.withdraw {
				fmt.Fprintf(&batch, "route del %s table %d proto %d\n", change.key.prefix, change.key.table, PDProtocol)
			}
			if rt == nil {
				continue
			}
			if left := rt.Ends.Sub(now()); left > 0 {
				fmt.Fprintf(&batch, "route replace %s via %s dev %s proto %d", rt.Prefix, rt.Via, rt.Link, PDProtocol)
				// Look up a named VRF now, because it may have been created again since the dump.
				if rt.VRF != derive.DefaultVRF {
					fmt.Fprintf(&batch, " vrf %s", rt.VRF)
				} else {
					fmt.Fprintf(&batch, " table %d", unix.RT_TABLE_MAIN)
				}
				fmt.Fprintf(&batch, " expires %d\n", max(left/time.Second, 1))
			}
		}
		if batch.Len() == 0 {
			continue
		}
		_, err := run.Exec(ctx, tool.Cmd{Name: "ip", Args: []string{"-6", "-force", "-batch", "-"}, Stdin: batch.Bytes(), Quiet: true})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			fmt.Fprintf(stderr, "update delegated routes %s through %s: %v\n", chunk[0].key.prefix, chunk[len(chunk)-1].key.prefix, err)
		}
	}
	return ctx.Err()
}
