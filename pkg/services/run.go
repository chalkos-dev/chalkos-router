package services

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/keaconf"
	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/tool/systemctl"
	"golang.org/x/sys/unix"
)

// Host is where chalkos-router services runs the instances of a per-VRF service. Run runs
// systemctl. NetDir has the devices and is /sys/class/net on a node. RunDir has the services'
// runtime directories, including the index records, and is /run on a node.
type Host struct {
	Run    tool.Runner
	NetDir string
	RunDir string
}

// ShortName matches a VRF's name as the kind VRF accepts it. It has at most 15 characters and is
// safe on the command lines that contain the services' names.
var ShortName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,13}[a-z0-9])?$`)

// These are the times that chalkos-router services waits for the devices of all the instances it
// runs, and then for all the instances it started, and the interval between checks.
const (
	deviceWait   = 30 * time.Second
	startWait    = 30 * time.Second
	pollInterval = 200 * time.Millisecond
)

// PerVRF is a service whose instances chalkos-router services runs, one per VRF with a config in
// Dir, the directory of its output. The other fields are the differences between the services. A
// feature with a per-VRF service adds it to Registry under the name that its reconciler unit
// passes.
type PerVRF struct {
	Dir   string
	Units []Service
	// VRFsOnly excludes the default VRF, for a service that has a separate unit for it, such as
	// unbound.service.
	VRFsOnly bool
	// StopFirst stops the instances without a config before the others start. A link that moved to
	// another VRF is then free before that VRF's instance starts on it. Without StopFirst, they are
	// stopped last.
	StopFirst bool
	// Restart restarts a running instance and does not reload it, for a service that only reads its
	// config at start. Without Restart, a running instance is reloaded, and only restarted if its
	// VRF's device was created again.
	Restart bool
	// Links reads the links from an instance's config. They must exist before the instance starts
	// or reloads. It is nil for a service that only needs its VRF's device.
	Links func(config []byte) ([]string, error)
	// Then is a unit that is started once the instances run, without waiting for it. It is "" if
	// there is none.
	Then string
}

// Registry has the per-VRF services that chalkos-router services runs, by their names on the
// command line. The command sets the directory Dir of each. A feature with a per-VRF service adds
// it here.
var Registry = map[string]PerVRF{
	// unbound.service runs the default VRF's resolver.
	"unbound": {Units: []Service{Unbound}, VRFsOnly: true},
	// Kea refuses a config with a link that does not exist, and stops if this happens on a reload.
	// An instance is therefore only started or reloaded once its config's links exist. Old servers
	// are stopped first, so that a link that moved to another VRF is free before that VRF's server
	// starts on it. Once the servers run, the delegated prefixes are routed again.
	"kea": {
		Units:     []Service{Kea4, Kea6},
		StopFirst: true,
		Links:     keaconf.Interfaces,
		Then:      "router-dhcp6-routes.service",
	},
	// dnsmasq only reads its relays at start.
	"relay": {Units: []Service{Relay}, StopFirst: true, Restart: true},
}

// instance is a service's instance for a VRF with a rendered config.
type instance struct {
	svc  Service
	vrf  string
	unit string
}

// RunServices makes the instances of the service s match the rendered configs. It starts instances
// that do not run, once their devices exist, and reloads or restarts those that run. If a VRF's
// device was created again, its instance is restarted to use the new one. Instances without a
// config or with a closed gate are stopped. With stop, all are stopped.
//
// A unit waits for a missing device until the device's job times out. RunServices therefore waits
// at most deviceWait for the devices and startWait for the instances it started, and returns an
// error for each that does not run by then. A queued start continues when the device appears.
func (h *Host) RunServices(ctx context.Context, s PerVRF, stop bool) error {
	var want []instance
	if !stop {
		want = h.wanted(s)
	}
	var errs []error
	if s.StopFirst {
		errs = append(errs, h.stopUnwanted(ctx, s, want)...)
	}
	deadline := time.Now().Add(deviceWait)
	var started []string
	for _, in := range want {
		ok, err := h.runInstance(ctx, s, in, deadline)
		if err != nil {
			errs = append(errs, err)
		}
		if ok {
			started = append(started, in.unit)
		}
	}
	errs = append(errs, h.awaitStarted(ctx, started)...)
	if !s.StopFirst {
		errs = append(errs, h.stopUnwanted(ctx, s, want)...)
	}
	if !stop && s.Then != "" {
		if _, err := tool.Run(ctx, h.Run, "systemctl", "start", "--no-block", s.Then); err != nil {
			errs = append(errs, fmt.Errorf("failed to start %s", s.Then))
		}
	}
	return errors.Join(errs...)
}

// wanted returns the instances of s that have a rendered config and no closed gate, sorted by
// service and then by VRF, with the default one first.
func (h *Host) wanted(s PerVRF) []instance {
	var want []instance
	for _, svc := range s.Units {
		for _, vrf := range renderedVRFs(s.Dir, svc) {
			if s.VRFsOnly && vrf == derive.DefaultVRF {
				continue
			}
			if !GateOpen(h.NetDir, filepath.Join(s.Dir, svc.Gate(vrf))) {
				continue
			}
			want = append(want, instance{svc: svc, vrf: vrf, unit: svc.Unit(vrf)})
		}
	}
	return want
}

// GateOpen reports whether the gate is open, using the devices in netDir. It is open if there is no
// gate file, or if one of the virtual router's devices in the file is up and has proto_down 0,
// which is how vrrpd keeps a master's devices.
//
// A device that networkd just created does not open the gate. networkd only brings it up after udev
// has initialised it, and udev's rule first holds it down. A missing device counts as held down,
// and a gate file that cannot be read as closed.
func GateOpen(netDir, gate string) bool {
	data, err := os.ReadFile(gate)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	for _, dev := range strings.Fields(string(data)) {
		if !derive.IsVRRPDevice(dev) {
			continue
		}
		if attribute(netDir, dev, "proto_down") == "0" && isUp(attribute(netDir, dev, "flags")) {
			return true
		}
	}
	return false
}

// attribute returns the sysfs attribute name of the device in netDir, or "" if it cannot be read.
func attribute(netDir, dev, name string) string {
	data, err := os.ReadFile(filepath.Join(netDir, dev, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// isUp reports whether a device's flags have IFF_UP. sysfs shows the flags in hex.
func isUp(flags string) bool {
	v, err := strconv.ParseUint(strings.TrimPrefix(flags, "0x"), 16, 32)
	return err == nil && v&unix.IFF_UP != 0
}

// stopUnwanted stops and resets the units of s that systemd has loaded and that are not in want.
func (h *Host) stopUnwanted(ctx context.Context, s PerVRF, want []instance) []error {
	var patterns []string
	for _, svc := range s.Units {
		if !s.VRFsOnly {
			patterns = append(patterns, svc.Unit(derive.DefaultVRF))
		}
		patterns = append(patterns, svc.Name+"@*.service")
	}
	units, err := systemctl.Units(ctx, h.Run, patterns...)
	if err != nil {
		return []error{fmt.Errorf("failed to list the units: %w", err)}
	}
	var errs []error
	for _, u := range units {
		if slices.ContainsFunc(want, func(in instance) bool { return in.unit == u }) {
			continue
		}
		if _, err := tool.Run(ctx, h.Run, "systemctl", "stop", u); err != nil {
			errs = append(errs, fmt.Errorf("failed to stop %s", u))
			continue
		}
		h.resetFailed(ctx, u)
	}
	return errs
}

// runInstance waits until deadline for the devices of the instance in. It then starts the instance
// if it does not run. It restarts it if s has Restart or the instance is bound to an old device of
// its VRF, and otherwise reloads it. started is set if systemd queued a start or restart, which
// awaitStarted waits for.
func (h *Host) runInstance(ctx context.Context, s PerVRF, in instance, deadline time.Time) (started bool, err error) {
	if problem := h.awaitDevices(ctx, s, in, deadline); problem != "" {
		return false, fmt.Errorf("failed to run %s, %s", in.unit, problem)
	}
	// The gate may have closed during the wait for the devices. If it closes later, the next run
	// stops the instance.
	if !GateOpen(h.NetDir, filepath.Join(s.Dir, in.svc.Gate(in.vrf))) {
		return false, nil
	}
	verb := "reload"
	if _, err := systemctl.IsActive(ctx, h.Run, in.unit); err != nil {
		verb = "start"
	} else if s.Restart {
		verb = "restart"
	} else if record := in.svc.IndexRecord(in.vrf); record != "" && h.staleDevice(in.vrf, filepath.Join(h.RunDir, record)) != "" {
		verb = "restart"
	}
	if verb == "reload" {
		if _, err := tool.Run(ctx, h.Run, "systemctl", "reload", in.unit); err != nil {
			return false, fmt.Errorf("failed to reload %s", in.unit)
		}
		return false, nil
	}
	h.resetFailed(ctx, in.unit)
	if _, err := tool.Run(ctx, h.Run, "systemctl", verb, "--no-block", in.unit); err != nil {
		return false, fmt.Errorf("failed to %s %s", verb, in.unit)
	}
	return true, nil
}

// awaitStarted waits at most startWait until the started units are active or failed. It checks each
// unit at least once, even if the time has already run out. It returns an error with the substate
// for each unit that is not active.
func (h *Host) awaitStarted(ctx context.Context, started []string) []error {
	deadline := time.Now().Add(startWait)
	var errs []error
	for _, u := range started {
		var state string
		_ = poll.Until(ctx, "", time.Until(deadline), pollInterval, func(ctx context.Context) error {
			state, _ = systemctl.IsActive(ctx, h.Run, u)
			if state == "active" || state == "failed" {
				return nil
			}
			return errors.New(state)
		})
		if state == "active" {
			continue
		}
		sub := "unknown"
		if props, err := systemctl.Show(ctx, h.Run, []string{u}, "SubState"); err == nil && len(props) == 1 {
			sub = props[0]["SubState"]
		}
		errs = append(errs, fmt.Errorf("failed to start %s, which is %s (%s)", u, cmp.Or(state, "unknown"), sub))
	}
	return errs
}

// resetFailed resets the failed state of a unit. A unit can then start again, and a stopped one
// disappears from systemd's list. A unit that has not failed does not change.
func (h *Host) resetFailed(ctx context.Context, unit string) {
	_, _ = h.Run.Exec(ctx, tool.Cmd{Name: "systemctl", Args: []string{"reset-failed", unit}, Quiet: true})
}

// awaitDevices waits until deadline for the devices that the instance in needs: its VRF's device
// and the links in its config. It returns "" once they exist, or otherwise why the instance cannot
// run.
func (h *Host) awaitDevices(ctx context.Context, s PerVRF, in instance, deadline time.Time) string {
	var devices []string
	if s.Links != nil {
		file := filepath.Join(s.Dir, in.svc.File(in.vrf))
		data, err := os.ReadFile(file)
		if err == nil {
			devices, err = s.Links(data)
		}
		if err != nil {
			return fmt.Sprintf("whose config %s cannot be read: %v", file, err)
		}
	}
	if in.vrf != derive.DefaultVRF {
		devices = append(devices, in.vrf)
	}
	var missing []string
	_ = poll.Until(ctx, "", time.Until(deadline), pollInterval, func(context.Context) error {
		missing = missing[:0]
		for _, d := range devices {
			if _, err := os.Stat(filepath.Join(h.NetDir, d)); err != nil {
				missing = append(missing, d)
			}
		}
		if len(missing) > 0 {
			return errors.New("missing devices")
		}
		return nil
	})
	if len(missing) > 0 {
		return "whose devices " + strings.Join(missing, ", ") + " do not exist"
	}
	return ""
}

// renderedVRFs returns the VRFs that have a config of the service svc in dir, sorted by name with
// the default one first. Files with a name that does not match ShortName are ignored, so that only
// VRF names are used on a command line. All VRF names match, because the kind VRF refuses names
// over 15 characters.
func renderedVRFs(dir string, svc Service) []string {
	entries, _ := os.ReadDir(dir)
	var vrfs []string
	for _, e := range entries {
		if vrf, ok := svc.VRFOfFile(e.Name()); ok && ShortName.MatchString(vrf) {
			vrfs = append(vrfs, vrf)
		}
	}
	slices.SortFunc(vrfs, derive.CompareVRFs)
	return vrfs
}

// staleDevice returns why the VRF's service no longer uses the VRF's current device, or "" if it
// does. record is the service's device index record. systemd binds the sockets to the ifindex at
// start. A VRF that was created again has a new one, so the service must be restarted.
func (h *Host) staleDevice(vrf, record string) string {
	index := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(data))
	}
	bound := index(record)
	device := index(filepath.Join(h.NetDir, vrf, "ifindex"))
	switch {
	case bound == "":
		return "it recorded no device"
	case device == "":
		return "the VRF has no device"
	case bound != device:
		return "it is bound to a removed device of the VRF"
	}
	return ""
}
