package services

import (
	"context"
	"errors"
	"maps"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// fakeSystemd answers the systemctl calls of chalkos-router services and stores each unit's state
// and substate.
//
// A unit that is started or restarted gets the state in next, or active (running) if there is none.
// A VRF's instance also records the index of its VRF's device in its runtime directory, like
// ExecStartPre= does. A stopped unit that had not failed becomes inactive, and reset-failed removes
// a failed or inactive unit. A call listed in fail, with its arguments joined by spaces, fails.
//
// Tests run it in a testwait.Bubble, so waiting for devices and units takes no real time.
type fakeSystemd struct {
	mu sync.Mutex
	r  *Host
	// unbound is the service of the resolvers, kea that of the DHCP servers and relay that of the
	// DHCP relays. Their configs are in temporary directories.
	unbound PerVRF
	kea     PerVRF
	relay   PerVRF
	state   map[string][2]string
	next    map[string][2]string
	fail    map[string]bool
	calls   []string
	index   int
}

func newFakeSystemd(t *testing.T) (*fakeSystemd, *Host) {
	t.Helper()
	h := &Host{NetDir: t.TempDir(), RunDir: t.TempDir()}
	unbound := Registry["unbound"]
	unbound.Dir = t.TempDir()
	kea := Registry["kea"]
	kea.Dir = t.TempDir()
	relay := Registry["relay"]
	relay.Dir = t.TempDir()
	f := &fakeSystemd{r: h, unbound: unbound, kea: kea, relay: relay, state: map[string][2]string{}, next: map[string][2]string{}, fail: map[string]bool{}}
	h.Run = f
	return f, h
}

func (f *fakeSystemd) Exec(_ context.Context, c tool.Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.Name != "systemctl" {
		return nil, errors.New("no program " + c.Name)
	}
	call := strings.Join(c.Args, " ")
	f.calls = append(f.calls, call)
	if f.fail[call] {
		return nil, errors.New("exit status 1")
	}
	args := slices.DeleteFunc(slices.Clone(c.Args), func(a string) bool { return strings.HasPrefix(a, "--") && !strings.HasPrefix(a, "--property") })
	verb, unit := args[0], args[len(args)-1]
	st, ok := f.state[unit]
	if !ok {
		st = [2]string{"inactive", "dead"}
	}
	switch verb {
	case "is-active":
		if st[0] != "active" {
			return []byte(st[0] + "\n"), errors.New("exit status 3")
		}
		return []byte("active\n"), nil
	case "show":
		return []byte("SubState=" + st[1] + "\n"), nil
	case "start", "restart":
		next, ok := f.next[unit]
		if !ok {
			next = [2]string{"active", "running"}
		}
		f.state[unit] = next
		f.record(unit)
	case "reload":
		if st[0] != "active" {
			return nil, errors.New("exit status 1")
		}
	case "stop":
		if st[0] != "failed" {
			f.state[unit] = [2]string{"inactive", "dead"}
		}
	case "reset-failed":
		if st[0] == "failed" || st[0] == "inactive" {
			delete(f.state, unit)
		}
	case "list-units":
		var out strings.Builder
		for _, u := range slices.Sorted(maps.Keys(f.state)) {
			for _, p := range args[1:] {
				if ok, _ := path.Match(p, u); ok {
					out.WriteString(u + " loaded " + f.state[u][0] + " " + f.state[u][1] + " Unit\n")
					break
				}
			}
		}
		return []byte(out.String()), nil
	default:
		return nil, errors.New("no verb " + verb)
	}
	return nil, nil
}

// record writes the index record of a VRF's instance unit if the VRF has a device.
func (f *fakeSystemd) record(unit string) {
	entries, _ := os.ReadDir(f.r.NetDir)
	for _, svc := range []Service{Kea4, Kea6, Unbound, Relay} {
		for _, e := range entries {
			if svc.Unit(e.Name()) != unit || svc.IndexRecord(e.Name()) == "" {
				continue
			}
			index, _ := os.ReadFile(filepath.Join(f.r.NetDir, e.Name(), "ifindex"))
			record := filepath.Join(f.r.RunDir, svc.IndexRecord(e.Name()))
			_ = os.MkdirAll(filepath.Dir(record), 0o755)
			_ = os.WriteFile(record, index, 0o644)
		}
	}
}

// device creates the device name again with the next index, like networkd does. As in sysfs, the
// index appears together with the device.
func (f *fakeSystemd) device(t *testing.T, name string) {
	t.Helper()
	f.mu.Lock()
	f.index++
	index := strconv.Itoa(f.index)
	f.mu.Unlock()
	dir := filepath.Join(f.r.NetDir, name)
	tmp, err := os.MkdirTemp(f.r.NetDir, ".new")
	if err == nil {
		err = os.WriteFile(filepath.Join(tmp, "ifindex"), []byte(index+"\n"), 0o644)
	}
	if err == nil {
		err = os.RemoveAll(dir)
	}
	if err == nil {
		err = os.Rename(tmp, dir)
	}
	if err != nil {
		t.Error(err)
	}
}

// appear creates the device name while the next run waits for it. The wait uses the bubble's
// virtual time.
func (f *fakeSystemd) appear(t *testing.T, name string) {
	go func() {
		time.Sleep(100 * time.Millisecond)
		f.device(t, name)
	}()
}

// run runs chalkos-router services unbound, optionally with stop, after clearing the recorded
// calls.
func (f *fakeSystemd) run(stop bool) error {
	return f.runService(f.unbound, stop)
}

// runService runs chalkos-router services for s, optionally with stop, after clearing the recorded
// calls.
func (f *fakeSystemd) runService(s PerVRF, stop bool) error {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	return f.r.RunServices(context.Background(), s, stop)
}

func (f *fakeSystemd) called(t *testing.T, call string) {
	t.Helper()
	if !slices.Contains(f.calls, call) {
		t.Errorf("no call systemctl %s in %q", call, f.calls)
	}
}

func (f *fakeSystemd) notCalled(t *testing.T, call string) {
	t.Helper()
	if slices.Contains(f.calls, call) {
		t.Errorf("called systemctl %s", call)
	}
}

// before fails the test unless the systemctl call a came before b.
func (f *fakeSystemd) before(t *testing.T, a, b string) {
	t.Helper()
	i, j := slices.Index(f.calls, a), slices.Index(f.calls, b)
	if i < 0 || j < 0 || i > j {
		t.Errorf("systemctl %s did not come before %s in %q", a, b, f.calls)
	}
}

func (f *fakeSystemd) running(t *testing.T, unit string) {
	t.Helper()
	if s := f.state[unit][0]; s != "active" {
		t.Errorf("%s is %q", unit, s)
	}
}

// onDevice fails the test unless the VRF's instance of svc recorded the index of the VRF's current
// device.
func (f *fakeSystemd) onDevice(t *testing.T, svc Service, vrf string) {
	t.Helper()
	if stale := f.r.staleDevice(vrf, filepath.Join(f.r.RunDir, svc.IndexRecord(vrf))); stale != "" {
		t.Errorf("%s: %s", svc.Unit(vrf), stale)
	}
}

func touch(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// failedWith fails the test unless err contains exactly the failures in want.
func failedWith(t *testing.T, err error, want ...string) {
	t.Helper()
	var got []string
	if err != nil {
		got = strings.Split(err.Error(), "\n")
	}
	for i := range want {
		want[i] = "failed to " + want[i]
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("failures = %q, want %q", got, want)
	}
}

// TestServicesUnbound checks RunServices with the VRFs' resolvers. unbound.service runs the default
// VRF's.
func TestServicesUnbound(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		f, r := newFakeSystemd(t)
		for _, vrf := range []string{"guest", "tenant", "dmz-a"} {
			f.device(t, vrf)
			touch(t, filepath.Join(f.unbound.Dir, Unbound.File(vrf)), "")
		}
		touch(t, filepath.Join(f.unbound.Dir, "unbound.conf"), "")
		if err := f.run(false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"guest", "tenant", "dmz-a"} {
			u := Unbound.Unit(vrf)
			f.called(t, "reset-failed "+u)
			f.called(t, "start --no-block "+u)
			f.running(t, u)
			f.onDevice(t, Unbound, vrf)
		}
		f.called(t, `start --no-block unbound@dmz\x2da.service`)
		f.notCalled(t, "start --no-block unbound.service")
		f.called(t, "list-units --all --plain --no-legend --no-pager unbound@*.service")

		if err := f.run(false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"guest", "tenant", "dmz-a"} {
			f.called(t, "reload "+Unbound.Unit(vrf))
			f.notCalled(t, "restart --no-block "+Unbound.Unit(vrf))
		}

		// router-vrf removed tenant and dmz-a. networkd created tenant again before the run and
		// creates dmz-a during it.
		f.device(t, "tenant")
		if err := os.RemoveAll(filepath.Join(r.NetDir, "dmz-a")); err != nil {
			t.Fatal(err)
		}
		f.appear(t, "dmz-a")
		if err := f.run(false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"tenant", "dmz-a"} {
			f.called(t, "restart --no-block "+Unbound.Unit(vrf))
			f.notCalled(t, "reload "+Unbound.Unit(vrf))
			f.onDevice(t, Unbound, vrf)
		}
		f.called(t, "reload unbound@guest.service")

		if err := os.Remove(filepath.Join(r.RunDir, Unbound.IndexRecord("guest"))); err != nil {
			t.Fatal(err)
		}
		if err := f.run(false); err != nil {
			t.Fatal(err)
		}
		f.called(t, "restart --no-block unbound@guest.service")
		f.onDevice(t, Unbound, "guest")

		f.state["unbound@old.service"] = [2]string{"active", "running"}
		f.state["unbound@stale.service"] = [2]string{"failed", "failed"}
		if err := f.run(false); err != nil {
			t.Fatal(err)
		}
		for _, u := range []string{"unbound@old.service", "unbound@stale.service"} {
			f.called(t, "stop "+u)
			f.called(t, "reset-failed "+u)
			if _, ok := f.state[u]; ok {
				t.Errorf("%s is still listed", u)
			}
			f.before(t, "reload unbound@guest.service", "stop "+u)
		}
		f.notCalled(t, "stop unbound@guest.service")

		// gone has no device, and stuck's resolver keeps restarting.
		for _, vrf := range []string{"gone", "stuck"} {
			touch(t, filepath.Join(f.unbound.Dir, Unbound.File(vrf)), "")
		}
		f.device(t, "stuck")
		f.next["unbound@stuck.service"] = [2]string{"activating", "auto-restart"}
		failedWith(t, f.run(false),
			"run unbound@gone.service, whose devices gone do not exist",
			"start unbound@stuck.service, which is activating (auto-restart)")
		f.notCalled(t, "start --no-block unbound@gone.service")
		for _, vrf := range []string{"guest", "tenant", "dmz-a"} {
			f.running(t, Unbound.Unit(vrf))
		}

		if err := f.run(true); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"guest", "tenant", "dmz-a", "stuck"} {
			f.called(t, "stop "+Unbound.Unit(vrf))
		}
	})
}

// If a systemctl call fails, the run continues with the other units and then fails with what went
// wrong.
func TestServicesCallsFail(t *testing.T) {
	for _, tc := range []struct {
		call, want string
		running    bool
	}{
		{"list-units --all --plain --no-legend --no-pager unbound@*.service", "failed to list the units: exit status 1", false},
		{"stop unbound@old.service", "failed to stop unbound@old.service", false},
		{"reload unbound@guest.service", "failed to reload unbound@guest.service", true},
		{"start --no-block unbound@guest.service", "failed to start unbound@guest.service", false},
	} {
		t.Run(tc.call, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				f, _ := newFakeSystemd(t)
				f.device(t, "guest")
				touch(t, filepath.Join(f.unbound.Dir, Unbound.File("guest")), "")
				f.state["unbound@old.service"] = [2]string{"active", "running"}
				if tc.running {
					f.state["unbound@guest.service"] = [2]string{"active", "running"}
					f.record("unbound@guest.service")
				}
				f.fail[tc.call] = true
				if err := f.run(false); err == nil || err.Error() != tc.want {
					t.Errorf("run = %v, want %s", err, tc.want)
				}
			})
		})
	}
}

// RecordDevice writes the index of the VRF's device to the unit's runtime directory. It fails
// without a device or a runtime directory.
func TestRecordDevice(t *testing.T) {
	netDir := t.TempDir()
	touch(t, filepath.Join(netDir, "access", "ifindex"), "7\n")
	dir := t.TempDir()
	if err := RecordDevice(netDir, "kea-dhcp4", "access", dir); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "kea-dhcp4-access.ifindex")); err != nil || string(got) != "7\n" {
		t.Errorf("record = %q, %v", got, err)
	}
	if err := RecordDevice(netDir, "kea-dhcp4", "gone", dir); err == nil {
		t.Error("recorded the device of a VRF without one")
	}
	if err := RecordDevice(netDir, "kea-dhcp4", "access", ""); err == nil {
		t.Error("recorded without a runtime directory")
	}
}

// ResolverVRFsReady succeeds if there are no resolvers in VRFs or if each one's VRF has its
// rendered table. Otherwise it returns ErrNotReady. It fails if the VRF's unit or table is missing.
func TestResolverVRFsReady(t *testing.T) {
	links := []kernel.Link{{Name: "guest", Kind: "vrf", Table: 300}, {Name: "iot", Kind: "dummy"}}
	for name, c := range map[string]struct {
		vrf, netdev string
		want        error
	}{
		"no resolver of a VRF": {"", "", nil},
		"ready":                {"guest", "[NetDev]\nKind=vrf\nName=guest\n\n[VRF]\nTable=300\n", nil},
		"another table":        {"guest", "[NetDev]\nKind=vrf\nName=guest\n\n[VRF]\nTable=301\n", ErrNotReady},
		"no VRF":               {"iot", "[NetDev]\nKind=vrf\nName=iot\n\n[VRF]\nTable=400\n", ErrNotReady},
		"no table":             {"guest", "[NetDev]\nKind=vrf\nName=guest\n", errors.New("")},
		"no unit":              {"guest", "", errors.New("")},
	} {
		t.Run(name, func(t *testing.T) {
			resolvers, networkd := t.TempDir(), t.TempDir()
			touch(t, filepath.Join(resolvers, "unbound.conf"), "")
			if c.vrf != "" {
				touch(t, filepath.Join(resolvers, "unbound-"+c.vrf+".conf"), "")
			}
			if c.netdev != "" {
				touch(t, filepath.Join(networkd, "00-vrf-"+c.vrf+".netdev"), c.netdev)
			}
			err := ResolverVRFsReady(resolvers, networkd, func() ([]kernel.Link, error) { return links, nil })
			switch {
			case c.want == nil && err != nil, c.want != nil && err == nil:
				t.Errorf("error %v, want %v", err, c.want)
			case errors.Is(c.want, ErrNotReady) != errors.Is(err, ErrNotReady):
				t.Errorf("error %v, want %v", err, c.want)
			}
		})
	}
}

// writeKea4 writes the DHCPv4 config for the VRF's server with the given links.
func writeKea4(t *testing.T, f *fakeSystemd, vrf string, links ...string) {
	t.Helper()
	touch(t, filepath.Join(f.kea.Dir, Kea4.File(vrf)), `{"Dhcp4": {"interfaces-config": {"interfaces": ["`+strings.Join(links, `", "`)+`"]}}}`)
}

// TestServicesKea checks how RunServices starts, reloads, restarts and stops the DHCP servers, and
// that it starts router-dhcp6-routes after them.
func TestServicesKea(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		f, r := newFakeSystemd(t)
		for _, d := range []string{"lan0", "vlan20", "vlan30", "guest", "dmz-a"} {
			f.device(t, d)
		}
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "start --no-block kea") }) {
			t.Errorf("a run without configs started a server: %q", f.calls)
		}
		f.called(t, "start --no-block router-dhcp6-routes.service")
		f.called(t, "list-units --all --plain --no-legend --no-pager kea-dhcp4.service kea-dhcp4@*.service kea-dhcp6.service kea-dhcp6@*.service")

		writeKea4(t, f, "default", "lan0")
		writeKea4(t, f, "guest", "vlan20")
		writeKea4(t, f, "dmz-a", "vlan30")
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"default", "guest", "dmz-a"} {
			f.called(t, "reset-failed "+Kea4.Unit(vrf))
			f.called(t, "start --no-block "+Kea4.Unit(vrf))
			f.running(t, Kea4.Unit(vrf))
		}
		f.onDevice(t, Kea4, "guest")
		f.onDevice(t, Kea4, "dmz-a")

		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"default", "guest", "dmz-a"} {
			f.called(t, "reload "+Kea4.Unit(vrf))
			f.notCalled(t, "restart --no-block "+Kea4.Unit(vrf))
		}

		// router-vrf removed guest, and networkd created it again. vlan30 comes back during the
		// run.
		f.device(t, "guest")
		if err := os.RemoveAll(filepath.Join(r.NetDir, "vlan30")); err != nil {
			t.Fatal(err)
		}
		f.appear(t, "vlan30")
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.called(t, "restart --no-block kea-dhcp4@guest.service")
		f.notCalled(t, "reload kea-dhcp4@guest.service")
		f.onDevice(t, Kea4, "guest")
		f.called(t, `reload kea-dhcp4@dmz\x2da.service`)
		f.called(t, "reload kea-dhcp4.service")

		if err := os.Remove(filepath.Join(r.RunDir, Kea4.IndexRecord("dmz-a"))); err != nil {
			t.Fatal(err)
		}
		f.device(t, "vlan31")
		touch(t, filepath.Join(f.kea.Dir, Kea6.File("dmz-a")), `{"Dhcp6": {"interfaces-config": {"interfaces": ["vlan31"]}}}`)
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.called(t, `restart --no-block kea-dhcp4@dmz\x2da.service`)
		f.onDevice(t, Kea4, "dmz-a")
		f.onDevice(t, Kea6, "dmz-a")
		f.before(t, `start --no-block kea-dhcp6@dmz\x2da.service`, "start --no-block router-dhcp6-routes.service")

		// Servers without a config stop before a new server starts, for example when a subnet moves
		// from the VRF old to new.
		f.state["kea-dhcp4@old.service"] = [2]string{"active", "running"}
		f.state["kea-dhcp4@stale.service"] = [2]string{"failed", "failed"}
		f.device(t, "new")
		f.device(t, "vlan70")
		writeKea4(t, f, "new", "vlan70")
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		for _, u := range []string{"kea-dhcp4@old.service", "kea-dhcp4@stale.service"} {
			f.called(t, "stop "+u)
			f.called(t, "reset-failed "+u)
			f.before(t, "stop "+u, "start --no-block kea-dhcp4@new.service")
		}
		f.running(t, "kea-dhcp4@new.service")

		// The default VRF's link is missing, gone's VRF has no device, broken's config is not JSON,
		// and stuck's server keeps restarting.
		if err := os.RemoveAll(filepath.Join(r.NetDir, "lan0")); err != nil {
			t.Fatal(err)
		}
		f.device(t, "vlan40")
		writeKea4(t, f, "gone", "vlan40")
		f.device(t, "broken")
		touch(t, filepath.Join(f.kea.Dir, Kea4.File("broken")), "{")
		f.device(t, "stuck")
		f.device(t, "vlan50")
		writeKea4(t, f, "stuck", "vlan50")
		f.next["kea-dhcp4@stuck.service"] = [2]string{"activating", "auto-restart"}
		failedWith(t, f.runService(f.kea, false),
			"run kea-dhcp4.service, whose devices lan0 do not exist",
			"run kea-dhcp4@gone.service, whose devices gone do not exist",
			"run kea-dhcp4@broken.service, whose config "+filepath.Join(f.kea.Dir, "kea-dhcp4-broken.json")+" cannot be read: read Kea's config: unexpected end of JSON input",
			"start kea-dhcp4@stuck.service, which is activating (auto-restart)")
		f.notCalled(t, "reload kea-dhcp4.service")
		f.notCalled(t, "start --no-block kea-dhcp4@gone.service")
		f.notCalled(t, "start --no-block kea-dhcp4@broken.service")
		f.running(t, "kea-dhcp4.service")

		if err := f.runService(f.kea, true); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"default", "guest", "dmz-a", "stuck"} {
			f.called(t, "stop "+Kea4.Unit(vrf))
		}
		f.called(t, `stop kea-dhcp6@dmz\x2da.service`)
		f.notCalled(t, "start --no-block router-dhcp6-routes.service")
	})
}

// TestServicesRelay checks that each run restarts the relays, because dnsmasq only reads them at
// start.
func TestServicesRelay(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		f, _ := newFakeSystemd(t)
		if err := f.runService(f.relay, false); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "start") }) {
			t.Errorf("a run without configs started a relay: %q", f.calls)
		}

		for _, vrf := range []string{"default", "guest", "dmz-a"} {
			if vrf != "default" {
				f.device(t, vrf)
			}
			touch(t, filepath.Join(f.relay.Dir, Relay.File(vrf)), "")
		}
		if err := f.runService(f.relay, false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"default", "guest", "dmz-a"} {
			f.called(t, "start --no-block "+Relay.Unit(vrf))
			f.running(t, Relay.Unit(vrf))
		}
		f.called(t, "list-units --all --plain --no-legend --no-pager dnsmasq-relay.service dnsmasq-relay@*.service")

		if err := f.runService(f.relay, false); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"default", "guest", "dmz-a"} {
			f.called(t, "restart --no-block "+Relay.Unit(vrf))
			f.notCalled(t, "reload "+Relay.Unit(vrf))
		}

		if err := os.Remove(filepath.Join(f.relay.Dir, Relay.File("dmz-a"))); err != nil {
			t.Fatal(err)
		}
		f.state["dnsmasq-relay@stale.service"] = [2]string{"failed", "failed"}
		touch(t, filepath.Join(f.relay.Dir, Relay.File("gone")), "")
		f.device(t, "stuck")
		touch(t, filepath.Join(f.relay.Dir, Relay.File("stuck")), "")
		f.next["dnsmasq-relay@stuck.service"] = [2]string{"activating", "auto-restart"}
		failedWith(t, f.runService(f.relay, false),
			"run dnsmasq-relay@gone.service, whose devices gone do not exist",
			"start dnsmasq-relay@stuck.service, which is activating (auto-restart)")
		for _, u := range []string{`dnsmasq-relay@dmz\x2da.service`, "dnsmasq-relay@stale.service"} {
			f.called(t, "stop "+u)
			f.called(t, "reset-failed "+u)
			f.before(t, "stop "+u, "restart --no-block dnsmasq-relay@guest.service")
		}
		f.notCalled(t, "start --no-block dnsmasq-relay@gone.service")
		f.running(t, "dnsmasq-relay@guest.service")

		if err := f.runService(f.relay, true); err != nil {
			t.Fatal(err)
		}
		for _, vrf := range []string{"default", "guest", "stuck"} {
			f.called(t, "stop "+Relay.Unit(vrf))
		}
	})
}

// protoDown sets proto_down for a virtual router's device in the host's sysfs. networkd has already
// brought the device up.
func protoDown(t *testing.T, f *fakeSystemd, dev string, down bool) {
	t.Helper()
	value := "0\n"
	if down {
		value = "1\n"
	}
	touch(t, filepath.Join(f.r.NetDir, dev, "proto_down"), value)
	touch(t, filepath.Join(f.r.NetDir, dev, "flags"), "0x1003\n")
}

// TestServicesGate checks that an instance with a gate only runs while one of the gate's devices is
// up, as on the master, and stops while vrrpd holds them down. An instance without a gate runs in
// both cases.
func TestServicesGate(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		f, _ := newFakeSystemd(t)
		for _, d := range []string{"lan0", "guest", "vlan20"} {
			f.device(t, d)
		}
		writeKea4(t, f, "default", "lan0")
		writeKea4(t, f, "guest", "vlan20")
		touch(t, filepath.Join(f.kea.Dir, Kea4.Gate("default")), "vrrp4-1\nvrrp6-1\n")
		protoDown(t, f, "vrrp4-1", true)
		protoDown(t, f, "vrrp6-1", true)
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.notCalled(t, "start --no-block "+Kea4.Unit("default"))
		f.called(t, "start --no-block "+Kea4.Unit("guest"))

		// A device that networkd has created but not brought up does not open the gate, whatever
		// its proto_down.
		protoDown(t, f, "vrrp6-1", false)
		touch(t, filepath.Join(f.r.NetDir, "vrrp6-1", "flags"), "0x1002\n")
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.notCalled(t, "start --no-block "+Kea4.Unit("default"))

		protoDown(t, f, "vrrp6-1", false)
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.called(t, "start --no-block "+Kea4.Unit("default"))
		f.running(t, Kea4.Unit("default"))

		protoDown(t, f, "vrrp6-1", true)
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.called(t, "stop "+Kea4.Unit("default"))
		f.running(t, Kea4.Unit("guest"))
	})
}

// If a gate closes while the run waits for the instance's devices, the instance is not started.
func TestServicesGateClosesWhileWaiting(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		f, _ := newFakeSystemd(t)
		f.device(t, "late")
		writeKea4(t, f, "late", "vlan30")
		touch(t, filepath.Join(f.kea.Dir, Kea4.Gate("late")), "vrrp4-3\n")
		protoDown(t, f, "vrrp4-3", false)
		go func() {
			time.Sleep(50 * time.Millisecond)
			protoDown(t, f, "vrrp4-3", true)
		}()
		f.appear(t, "vlan30")
		if err := f.runService(f.kea, false); err != nil {
			t.Fatal(err)
		}
		f.notCalled(t, "start --no-block "+Kea4.Unit("late"))
	})
}

// FRRSourcesReady succeeds without a rendered config or route sources, and does not ask the kernel
// then. It also succeeds if the route-map's VRF has each source. Otherwise it returns ErrNotReady,
// even if another VRF has the address. If the kernel cannot be asked, it only fails if there are
// sources.
func TestFRRSourcesReady(t *testing.T) {
	const conf = "route-map src-tenant-ipv6 permit 10\n set src 2001:db8::10\nexit\nvrf tenant\n ipv6 protocol bgp route-map src-tenant-ipv6\nexit-vrf\n"
	src := netip.MustParseAddr("2001:db8::10")
	unreadable := errors.New("netlink: operation not permitted")
	for name, c := range map[string]struct {
		conf    string
		held    map[string][]netip.Addr
		heldErr error
		want    error
	}{
		"no rendered config":     {"", nil, unreadable, nil},
		"no route source":        {"router bgp 64512\nexit\n", nil, unreadable, nil},
		"missing":                {conf, map[string][]netip.Addr{"tenant": {netip.MustParseAddr("2001:db8::11")}}, nil, ErrNotReady},
		"held by another VRF":    {conf, map[string][]netip.Addr{"": {src}}, nil, ErrNotReady},
		"held by the VRF":        {conf, map[string][]netip.Addr{"tenant": {src}}, nil, nil},
		"a kernel it cannot ask": {conf, nil, unreadable, unreadable},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if c.conf != "" {
				touch(t, filepath.Join(dir, "frr.conf"), c.conf)
			}
			if err := FRRSourcesReady(dir, func() (map[string][]netip.Addr, error) { return c.held, c.heldErr }); !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
		})
	}
}

// A config that the reload's parser cannot read fails the probe, because its sources cannot be
// checked. The probe neither succeeds nor returns ErrNotReady.
func TestFRRSourcesReadyUnparsed(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "frr.conf"), "route-map m permit 10\n set src 192.0.2.10\nexit\nip protocol bgp route-map m\nrouter rip\nexit\n")
	if err := FRRSourcesReady(dir, func() (map[string][]netip.Addr, error) { return nil, nil }); err == nil || errors.Is(err, ErrNotReady) {
		t.Errorf("error %v, want one that fails the probe", err)
	}
}
