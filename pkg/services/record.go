package services

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/chalkos-dev/chalkos-router/pkg/frr"
	frrrender "github.com/chalkos-dev/chalkos-router/pkg/frr/render"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
)

// RecordDevice keeps the index of the device of the VRF vrf, as netDir, /sys/class/net on a node,
// shows it, in <runtimeDir>/<service>-<vrf>.ifindex, where chalkos-router services reads it, and
// fails while the VRF has no device, so that the VRF's instance of a per-VRF service does not start
// with its sockets bound to none. A per-VRF service's unit runs it as its ExecStartPre=.
func RecordDevice(netDir, service, vrf, runtimeDir string) error {
	if runtimeDir == "" {
		return errors.New("RUNTIME_DIRECTORY is not set; run it as a unit's ExecStartPre= with a RuntimeDirectory=")
	}
	data, err := os.ReadFile(filepath.Join(netDir, vrf, "ifindex"))
	if err != nil {
		return err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return os.WriteFile(filepath.Join(runtimeDir, service+"-"+vrf+".ifindex"), []byte(strings.TrimSpace(line)+"\n"), 0o666)
}

// ErrNotReady is the error of a readiness probe that asks to be run again, which chalkos-router
// exits with NotReady for.
var ErrNotReady = errors.New("not ready")

// NotReady is the exit status of a readiness probe that asks to be run again, as an effect's
// waitFor reads it.
const NotReady = 75

// ResolverVRFsReady succeeds when the VRF of each resolver of a VRF that resolverDir holds a
// config of exists with the table its .netdev in networkdDir gives, and fails with ErrNotReady
// while one does not. links lists the kernel's devices.
func ResolverVRFsReady(resolverDir, networkdDir string, links func() ([]kernel.Link, error)) error {
	configs, _ := filepath.Glob(filepath.Join(resolverDir, "unbound-*.conf"))
	if len(configs) == 0 {
		return nil
	}
	devices, err := links()
	if err != nil {
		return err
	}
	for _, c := range configs {
		vrf := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(c), "unbound-"), ".conf")
		f := filepath.Join(networkdDir, "00-vrf-"+vrf+".netdev")
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		table := netdevTable(data)
		if table == "" {
			return fmt.Errorf("%s gives the VRF %s no table", f, vrf)
		}
		ready := false
		for _, l := range devices {
			ready = ready || (l.Name == vrf && l.Kind == "vrf" && strconv.FormatUint(uint64(l.Table), 10) == table)
		}
		if !ready {
			return ErrNotReady
		}
	}
	return nil
}

// FRRSourcesReady succeeds when held, by VRF, lists each source address that the frr.conf in
// frrDir sets for the routes of a VRF, in that VRF, and fails with ErrNotReady while one is
// missing: zebra installs no route whose source its VRF does not hold, and does not install it
// again once the VRF does. A config the reload's parser refuses fails it with the parser's error,
// as its sources cannot be checked.
func FRRSourcesReady(frrDir string, held func() (map[string][]netip.Addr, error)) error {
	data, err := os.ReadFile(filepath.Join(frrDir, frrrender.File))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, missing, err := frr.WithoutMissingSources(string(data), nil)
	if err != nil || len(missing) == 0 {
		return err
	}
	addrs, err := held()
	if err != nil {
		return err
	}
	if _, missing, _ := frr.WithoutMissingSources(string(data), addrs); len(missing) > 0 {
		return ErrNotReady
	}
	return nil
}

// netdevTable is the value of each line Table=<value> of a VRF's .netdev as chalkos-router render
// networkd writes it, a line each.
func netdevTable(data []byte) string {
	var tables []string
	for line := range strings.Lines(string(data)) {
		if v, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "Table="); ok {
			v, _, _ = strings.Cut(v, "=")
			tables = append(tables, v)
		}
	}
	return strings.Join(tables, "\n")
}
