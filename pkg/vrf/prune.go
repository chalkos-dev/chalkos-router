// Package vrf removes the VRFs, WireGuard devices and virtual routers' devices that no networkd
// unit declares, because networkd does not remove them itself. router-vrf.service runs it as
// chalkos-router vrf prune before networkd reloads.
package vrf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// ErrPrune is returned by Prune if a device could not be removed. Each such device is printed on
// stderr.
var ErrPrune = errors.New("a device could not be removed")

// netdev is a VRF, a WireGuard or a virtual router's device that a .netdev unit declares, with its
// kind, its name and, for a VRF, its table.
type netdev struct {
	kind, name, table string
}

// readNetdev reads Kind and Name from the [NetDev] section and Table from the [VRF] section of a
// .netdev unit. For each, the last value counts. It also reports whether the unit declares a VRF, a
// WireGuard or, by its name, a virtual router's macvlan device. Lines that start with # or ;, after
// spaces or tabs, are comments.
func readNetdev(data []byte) (netdev, bool) {
	trim := func(s string) string { return strings.Trim(s, " \t") }
	var d netdev
	section := ""
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSuffix(line, "\n")
		switch l := strings.TrimLeft(line, " \t"); {
		case strings.HasPrefix(l, "#"), strings.HasPrefix(l, ";"):
			continue
		case strings.HasPrefix(l, "["):
			section = trim(line)
			continue
		}
		// A line without = becomes its own key and value.
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			value = line
		}
		key, value = trim(key), trim(value)
		switch {
		case section == "[NetDev]" && key == "Kind":
			d.kind = value
		case section == "[NetDev]" && key == "Name":
			d.name = value
		case section == "[VRF]" && key == "Table":
			d.table = value
		}
	}
	return d, pruned(d.kind, d.name)
}

// Prune removes the devices that no .netdev declares and that networkd would keep on a reload:
//
//   - A VRF that no unit declares with its current table. networkd creates a VRF on reload, but does
//     not change an existing VRF's table or remove a VRF without a unit. The unreachable default
//     routes that networkd added to the table are removed first.
//   - A WireGuard device. It would keep its keys and peers, and thus the tunnel.
//   - A virtual router's device. It would keep its addresses.
//   - A Shaper's IFB device. unshape reports whether a device is one, by its CAKE, and unshapes the
//     links that redirect to it. This must happen first, because a redirect to a deleted device drops
//     every packet. If it fails, the device stays. Other IFB devices stay too.
//
// Like networkd, Prune uses the first unit with a given name in the order of netdevDirs. An empty
// unit or a link to /dev/null therefore masks later ones. links lists the kernel's devices, and run
// runs ip.
func Prune(ctx context.Context, run tool.Runner, links func() ([]kernel.Link, error), unshape func(device string) (bool, error), netdevDirs []string, stderr io.Writer) error {
	vrfs, others, seen := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, dir := range netdevDirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.netdev"))
		for _, f := range files {
			if seen[filepath.Base(f)] {
				continue
			}
			seen[filepath.Base(f)] = true
			// A unit that cannot be read declares nothing, as in networkd.
			data, _ := os.ReadFile(f)
			d, ok := readNetdev(data)
			switch {
			case !ok:
			case d.kind == "vrf":
				vrfs[d.name] = d.table
			default:
				others[d.kind+" "+d.name] = true
			}
		}
	}
	devices, err := links()
	if err != nil {
		return err
	}
	var failed []string
	for _, l := range devices {
		if l.Kind != "vrf" {
			continue
		}
		table := strconv.FormatUint(uint64(l.Table), 10)
		if want, ok := vrfs[l.Name]; ok && want == table {
			continue
		}
		// networkd added the unreachable defaults with the protocol static. They would stay in the
		// old table, which another VRF may use later. Flush them first and only then remove the
		// VRF, so that a retry still finds the VRF and flushes them again.
		for _, args := range [][]string{
			{"-4", "route", "flush", "table", table, "exact", "0.0.0.0/0", "type", "unreachable", "proto", "static"},
			{"-6", "route", "flush", "table", table, "exact", "::/0", "type", "unreachable", "proto", "static"},
			{"link", "delete", l.Name},
		} {
			if _, err := tool.Run(ctx, run, "ip", args...); err != nil {
				failed = append(failed, l.Name)
				break
			}
		}
	}
	for _, l := range devices {
		if l.Kind == "vrf" || !pruned(l.Kind, l.Name) || others[l.Kind+" "+l.Name] {
			continue
		}
		if l.Kind == "ifb" {
			owned, err := unshape(l.Name)
			if err != nil {
				fmt.Fprintf(stderr, "chalkos-router vrf prune: %v\n", err)
				failed = append(failed, l.Name)
				continue
			}
			if !owned {
				continue
			}
		}
		if _, err := tool.Run(ctx, run, "ip", "link", "delete", l.Name); err != nil {
			failed = append(failed, l.Name)
		}
	}
	for _, name := range failed {
		fmt.Fprintf(stderr, "chalkos-router vrf prune: failed to remove the device %s\n", name)
	}
	if len(failed) > 0 {
		return ErrPrune
	}
	return nil
}

// pruned reports whether Prune removes a device of this kind and name if no unit declares it. That
// is the case for a VRF, a WireGuard device, a virtual router's macvlan and a Shaper's IFB device.
// The last one is recognised by the name that router-networkd uses.
func pruned(kind, name string) bool {
	switch kind {
	case "vrf", "wireguard":
		return name != ""
	case "macvlan":
		return derive.IsVRRPDevice(name)
	case "ifb":
		return strings.HasPrefix(name, derive.ShaperDevicePrefix)
	}
	return false
}
