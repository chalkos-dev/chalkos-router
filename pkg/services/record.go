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

// RecordDevice writes the index of the VRF's device to <runtimeDir>/<service>-<vrf>.ifindex, where
// chalkos-router services reads it. netDir is /sys/class/net on a node. A per-VRF service's unit
// runs this as ExecStartPre=. RecordDevice fails if the VRF has no device, so that the instance
// does not start with sockets that are not bound to one.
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

// ErrNotReady is returned by a readiness probe that should run again. chalkos-router then exits
// with NotReady.
var ErrNotReady = errors.New("not ready")

// NotReady is the exit status of a readiness probe that should run again. An effect's waitFor
// expects it.
const NotReady = 75

// ResolverVRFsReady succeeds if the VRF of each resolver config in resolverDir exists with the
// table from its .netdev in networkdDir. Otherwise it returns ErrNotReady. The default VRF is not
// checked. links lists the kernel's devices.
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

// FRRSourcesReady succeeds if each source address that the frr.conf in frrDir sets for the routes
// of a VRF is present in that VRF. held returns the addresses by VRF. If one is missing, it returns
// ErrNotReady: zebra does not install a route whose source address is missing in the VRF, and does
// not retry when the address appears. If the reload's parser refuses the config, its sources cannot
// be checked, and FRRSourcesReady returns the parser's error.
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

// netdevTable returns the values of the Table= lines in a VRF's .netdev, one per line.
// chalkos-router render networkd writes that file.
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
