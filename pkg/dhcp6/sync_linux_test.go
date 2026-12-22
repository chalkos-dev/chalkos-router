package dhcp6

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// syncDirs has the directories for a run of Sync: that of the output kea and that of the records.
type syncDirs struct {
	keaDir, recordDir string
	routed            []installed
}

// syncer prepares a run of Sync with empty directories. The kernel has the routes in routed, and
// the returned runner records the commands.
func syncer(t *testing.T, routed ...installed) (*syncDirs, *tooltest.Runner) {
	t.Helper()
	return &syncDirs{keaDir: t.TempDir(), recordDir: t.TempDir(), routed: routed}, &tooltest.Runner{}
}

// sync runs Sync at the time now with the runner r.
func (s *syncDirs) sync(r *tooltest.Runner, now time.Time) error {
	data, err := json.Marshal(append([]installed{}, s.routed...))
	if err != nil {
		return err
	}
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "ip -j -N -6 route show table all proto 65", Out: string(data)})
	links := func() ([]kernel.Link, error) { return []kernel.Link{{Kind: "vrf", Name: "access", Table: 500}}, nil }
	return Sync(context.Background(), r, links, s.keaDir, s.recordDir, func() time.Time { return now }, io.Discard)
}

func changes(r *tooltest.Runner) []string {
	var lines []string
	for _, cmd := range r.Cmds {
		if cmd.String() == "ip -6 -force -batch -" {
			lines = append(lines, strings.Split(strings.TrimSpace(string(cmd.Stdin)), "\n")...)
		}
	}
	return lines
}

// Sync routes the recorded prefixes and only removes outdated dhcp-pd routes.
func TestSync(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	routed := []installed{
		{Destination: "2001:db8:100::/56", Table: "500", Gateway: "fe80::1", Link: "cust0", Expires: 600},
		{Destination: "2001:db8:100::/56", Table: "501", Gateway: "fe80::1", Link: "cust0", Expires: 600},
		{Destination: "2001:db8:100:100::/56", Table: "500", Gateway: "fe80::9", Link: "cust0"},
	}
	s, r := syncer(t, routed...)
	touch(t, filepath.Join(s.keaDir, "kea-dhcp6-access.json"), `{"Dhcp6": {"subnet6": [{"interface": "cust0", "pd-pools": [{"prefix": "2001:db8:100::", "prefix-len": 40, "delegated-len": 56}]}]}}`)
	touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), `{"Dhcp6": {"subnet6": [{"interface": "lan1", "pd-pools": [{"prefix": "2001:db8:300::", "prefix-len": 48, "delegated-len": 64}]}]}}`)
	touch(t, filepath.Join(s.keaDir, "kea-dhcp6-Bad_Name.json"), `{"Dhcp6": {"subnet6": [{"interface": "bad0", "pd-pools": [{"prefix": "2001:db8:400::", "prefix-len": 48, "delegated-len": 64}]}]}}`)
	later := strconv.FormatInt(now.Unix()+600, 10)
	touch(t, filepath.Join(s.recordDir, "cust0_2001:db8:100::_56"), "fe80::1 "+later+"\n")
	touch(t, filepath.Join(s.recordDir, "lan1_2001:db8:300:1::_64"), "fe80::2 "+later+"\n")
	touch(t, filepath.Join(s.recordDir, "bad0_2001:db8:400:1::_64"), "fe80::3 "+later+"\n")
	touch(t, filepath.Join(s.recordDir, "cust0_2001:db8:100:200::_56"), "fe80::4 "+strconv.FormatInt(now.Unix()-1, 10)+"\n")
	if err := s.sync(r, now); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"route del 2001:db8:100::/56 table 501 proto 65",
		"route del 2001:db8:100:100::/56 table 500 proto 65",
		"route replace 2001:db8:300:1::/64 via fe80::2 dev lan1 proto 65 table 254 expires 600",
	}
	if !slices.Equal(changes(r), want) {
		t.Errorf("calls = %q, want %q", changes(r), want)
	}
	left, _ := filepath.Glob(filepath.Join(s.recordDir, "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if !slices.Equal(left, []string{"bad0_2001:db8:400:1::_64", "cust0_2001:db8:100:200::_56", "cust0_2001:db8:100::_56", "lan1_2001:db8:300:1::_64"}) {
		t.Errorf("records left = %v", left)
	}
}

// If ip cannot add a route, for example on a link that is down, the others are still added and the
// run succeeds.
func TestSyncOfALinkDown(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s, r := syncer(t)
	touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), `{"Dhcp6": {"subnet6": [
		{"interface": "lan1", "pd-pools": [{"prefix": "2001:db8:300::", "prefix-len": 48, "delegated-len": 64}]},
		{"interface": "lan2", "pd-pools": [{"prefix": "2001:db8:400::", "prefix-len": 48, "delegated-len": 64}]}]}}`)
	later := strconv.FormatInt(now.Unix()+600, 10)
	for name, via := range map[string]string{"lan1_2001:db8:300:1::_64": "fe80::2", "lan2_2001:db8:400:1::_64": "fe80::3"} {
		touch(t, filepath.Join(s.recordDir, name), via+" "+later+"\n")
	}
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "ip -6 -force -batch -", Err: errors.New("Network is down")})
	if err := s.sync(r, now); err != nil {
		t.Fatalf("a route of a link that is down failed the run: %v", err)
	}
	if !slices.Contains(changes(r), "route replace 2001:db8:400:1::/64 via fe80::3 dev lan2 proto 65 table 254 expires 600") {
		t.Errorf("the other link's prefix was not routed: %q", changes(r))
	}
}

// Without the output kea, as in maintenance mode, a run removes no routes; the kernel removes them
// when their leases end. If the output exists but has no DHCPv6 config, for example after the IPv6
// subnets were removed, the run removes the routes.
func TestSyncWithoutConfigs(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	routed := installed{Destination: "2001:db8:100::/56", Table: "500", Gateway: "fe80::1", Link: "cust0"}
	for name, c := range map[string]struct {
		dir  func(t *testing.T) string
		want []string
	}{
		"no output":        {func(t *testing.T) string { return filepath.Join(t.TempDir(), "kea") }, nil},
		"no DHCPv6 config": {func(t *testing.T) string { return t.TempDir() }, []string{"route del 2001:db8:100::/56 table 500 proto 65"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := syncer(t, routed)
			s.keaDir = c.dir(t)
			if err := s.sync(r, now); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(changes(r), c.want) {
				t.Errorf("calls = %q, want %q", changes(r), c.want)
			}
		})
	}
}

// A multipath route has no single gateway and must be replaced.
func TestSyncReplacesMultipath(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s, r := syncer(t, installed{Destination: "2001:db8:100::/56"})
	touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), `{"Dhcp6": {"subnet6": [{"interface": "cust0", "pd-pools": [{"prefix": "2001:db8:100::", "prefix-len": 40, "delegated-len": 56}]}]}}`)
	touch(t, filepath.Join(s.recordDir, "cust0_2001:db8:100::_56"), "fe80::1 "+strconv.FormatInt(now.Unix()+600, 10)+"\n")
	if err := s.sync(r, now); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"route del 2001:db8:100::/56 table 254 proto 65",
		"route replace 2001:db8:100::/56 via fe80::1 dev cust0 proto 65 table 254 expires 600",
	}
	if !slices.Equal(changes(r), want) {
		t.Errorf("calls = %q, want %q", changes(r), want)
	}
}

// A run with incomplete input removes no routes. If keaDir is not a directory, the run fails. If a
// config disappears during the run or a record cannot be read, every route stays. An empty
// directory of records and a file that is not a record do not make the input incomplete, so the
// route is removed.
func TestSyncOfIncompleteInput(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	later := strconv.FormatInt(now.Unix()+600, 10)
	config := `{"Dhcp6": {"subnet6": [{"interface": "cust0", "pd-pools": [{"prefix": "2001:db8:100::", "prefix-len": 40, "delegated-len": 56}]}]}}`
	del := "route del 2001:db8:100::/56 table 500 proto 65"
	for name, c := range map[string]struct {
		root    bool // whether root reads past the setup, so the case does not apply
		setup   func(t *testing.T, s *syncDirs)
		wantErr bool
		want    []string
	}{
		"keaDir is a file": {setup: func(t *testing.T, s *syncDirs) {
			s.keaDir = filepath.Join(t.TempDir(), "kea")
			touch(t, s.keaDir, config)
		}, wantErr: true},
		"config gone": {setup: func(t *testing.T, s *syncDirs) {
			if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(s.keaDir, "kea-dhcp6-access.json")); err != nil {
				t.Fatal(err)
			}
		}},
		"unreadable record": {root: true, setup: func(t *testing.T, s *syncDirs) {
			touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), config)
			f := filepath.Join(s.recordDir, "cust0_2001:db8:100::_56")
			touch(t, f, "fe80::1 "+later+"\n")
			if err := os.Chmod(f, 0); err != nil {
				t.Fatal(err)
			}
		}},
		"no records": {setup: func(t *testing.T, s *syncDirs) {
			touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), config)
		}, want: []string{del}},
		"corrupt record": {setup: func(t *testing.T, s *syncDirs) {
			touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), config)
			touch(t, filepath.Join(s.recordDir, "cust0_2001:db8:100::_56"), "fe80::1\n")
		}, want: []string{del}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.root && os.Geteuid() == 0 {
				t.Skip("root reads every file")
			}
			s, r := syncer(t, installed{Destination: "2001:db8:100::/56", Table: "500", Gateway: "fe80::1", Link: "cust0"})
			c.setup(t, s)
			if err := s.sync(r, now); (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want an error: %t", err, c.wantErr)
			}
			if !slices.Equal(changes(r), c.want) {
				t.Errorf("calls = %q, want %q", changes(r), c.want)
			}
		})
	}
}

func TestReconcileAtRecordLimit(t *testing.T) {
	now := time.Unix(1800000000, 0)
	clock := func() time.Time { return now }
	tables := map[string]uint32{"default": 254}
	records := make([]PDRoute, MaxPDRecords)
	routes := make([]installed, MaxPDRecords)
	for i := range records {
		dst := fmt.Sprintf("2001:db8:1:%x::/64", i)
		records[i] = PDRoute{VRF: "default", Link: "lan0", Prefix: netip.MustParsePrefix(dst), Via: netip.MustParseAddr("fe80::1"), Ends: now.Add(600 * time.Second)}
		routes[i] = installed{Destination: dst, Link: "lan0", Gateway: "fe80::1", Expires: 600}
	}
	r := new(tooltest.Runner)
	sync := func() {
		t.Helper()
		if err := reconcile(t.Context(), r, records, snapshot{now, now, routes}, tables, false, clock, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	if len(r.Cmds) != 0 {
		t.Fatalf("rewrote unchanged routes in %d commands", len(r.Cmds))
	}
	for i := range records {
		records[i].Via = netip.MustParseAddr("fe80::2")
	}
	sync()
	if len(r.Cmds) != 64 || len(changes(r)) != 2*MaxPDRecords {
		t.Fatalf("got %d commands for %d records", len(r.Cmds), MaxPDRecords)
	}
	for _, cmd := range r.Cmds {
		if strings.Count(string(cmd.Stdin), "via fe80::2 ") != 1024 {
			t.Fatal("incomplete batch")
		}
	}
}

func TestRouteLifetime(t *testing.T) {
	start := time.Unix(1800000000, 0)
	s := snapshot{start: start, end: start.Add(3 * time.Second)}
	rt := PDRoute{Link: "lan0", Via: netip.MustParseAddr("fe80::1"), Ends: start.Add(600 * time.Second)}
	for expires, want := range map[int64]bool{0: false, 300: false, 596: false, 599: true, 600: true, 601: true, 900: false} {
		if got := s.matches(installed{Link: "lan0", Gateway: "fe80::1", Expires: expires}, rt); got != want {
			t.Errorf("expires %d: match = %v", expires, got)
		}
	}
}

func TestReconcileGuardrails(t *testing.T) {
	now := time.Now()
	rt := PDRoute{VRF: "missing", Link: "lan0", Prefix: netip.MustParsePrefix("2001:db8::/64"), Ends: now.Add(time.Hour)}
	s := snapshot{now, now, []installed{{Destination: "2001:db8::/64"}}}
	r := new(tooltest.Runner)
	sync := func(ctx context.Context) error {
		return reconcile(ctx, r, []PDRoute{rt}, s, map[string]uint32{"default": 254}, false, time.Now, io.Discard)
	}
	if err := sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	rt.VRF = "default"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := sync(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	rt.Link = "lan0\nroute flush"
	if err := sync(t.Context()); err == nil {
		t.Fatal("accepted newline")
	}
	rt.Link = "lan0"
	s.routes[0].Table = "bad"
	if err := sync(t.Context()); err == nil {
		t.Fatal("accepted invalid table")
	}
	if len(r.Cmds) != 0 {
		t.Fatalf("unexpected commands: %v", r.Cmds)
	}
}

func TestRenewalDuringSlowDump(t *testing.T) {
	start := time.Unix(1800000000, 0)
	end := start.Add(10 * time.Second)
	rt := PDRoute{VRF: "default", Link: "lan0", Prefix: netip.MustParsePrefix("2001:db8::/64"), Via: netip.MustParseAddr("fe80::1"), Ends: start.Add(16 * time.Second)}
	s := snapshot{start, end, []installed{{Destination: rt.Prefix.String(), Gateway: "fe80::1", Link: "lan0", Expires: 8}}}
	r := new(tooltest.Runner)
	if err := reconcile(t.Context(), r, []PDRoute{rt}, s, map[string]uint32{"default": 254}, false, func() time.Time { return end }, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := []string{"route replace 2001:db8::/64 via fe80::1 dev lan0 proto 65 table 254 expires 6"}
	if got := changes(r); !slices.Equal(got, want) {
		t.Fatalf("renewal = %q, want %q", got, want)
	}
}

func TestWithdrawSupersededRoute(t *testing.T) {
	now := time.Unix(1800000000, 0)
	rt := PDRoute{VRF: "access", Link: "lan0", Prefix: netip.MustParsePrefix("2001:db8::/64"), Via: netip.MustParseAddr("fe80::2"), Ends: now.Add(time.Hour)}
	s := snapshot{now, now, []installed{{Destination: rt.Prefix.String(), Table: "500", Link: "lan0", Gateway: "fe80::1", Expires: 3600}}}
	for _, partial := range []bool{false, true} {
		r := &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "ip -6 -force -batch -", Err: errors.New("link down")}}}
		if err := reconcile(t.Context(), r, []PDRoute{rt}, s, map[string]uint32{"access": 500}, partial, func() time.Time { return now }, io.Discard); err != nil {
			t.Fatal(err)
		}
		want := []string{"route del 2001:db8::/64 table 500 proto 65", "route replace 2001:db8::/64 via fe80::2 dev lan0 proto 65 vrf access expires 3600"}
		if partial {
			want = want[1:]
		}
		if got := changes(r); !slices.Equal(got, want) {
			t.Errorf("partial %t: commands = %q, want %q", partial, got, want)
		}
	}
}

func TestMissingVRFProtectsOnlyUnresolvedPrefixes(t *testing.T) {
	now := time.Unix(1800000000, 0)
	records := []PDRoute{
		{VRF: "missing", Prefix: netip.MustParsePrefix("2001:db8:1::/64")},
		{VRF: "missing", Prefix: netip.MustParsePrefix("2001:db8:2::/64")},
	}
	s := snapshot{now, now, []installed{
		{Destination: "2001:db8:1::/64", Table: "500"},
		{Destination: "2001:db8:2::/64", Table: "500"},
		{Destination: "2001:db8:3::/64", Table: "501"},
	}}
	r := new(tooltest.Runner)
	var log strings.Builder
	if err := reconcile(t.Context(), r, records, s, map[string]uint32{"healthy": 501}, false, func() time.Time { return now }, &log); err != nil {
		t.Fatal(err)
	}
	if got := changes(r); !slices.Equal(got, []string{"route del 2001:db8:3::/64 table 501 proto 65"}) || strings.Count(log.String(), "missing") != 1 {
		t.Errorf("changes = %q, log = %q", got, log.String())
	}
}
