package dhcp6

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// syncDirs are the directories of a run of Sync: the output kea's and the records'.
type syncDirs struct {
	keaDir, recordDir string
	routed            []*kernel.KernelRoute
}

// syncer is a run of Sync over empty directories, with the kernel's routes routed, and the runner
// that records its commands.
func syncer(t *testing.T, routed ...*kernel.KernelRoute) (*syncDirs, *tooltest.Runner) {
	t.Helper()
	return &syncDirs{keaDir: t.TempDir(), recordDir: t.TempDir(), routed: routed}, &tooltest.Runner{}
}

// sync runs Sync at now with the runner r.
func (s *syncDirs) sync(r *tooltest.Runner, now time.Time) error {
	routes := func(f kernel.Filter, _ int) ([]*kernel.KernelRoute, error) { return f.Kernel(s.routed), nil }
	return Sync(context.Background(), r, routes, s.keaDir, s.recordDir, now, io.Discard)
}

// Sync routes the recorded delegated prefixes and removes stale dhcp-pd routes alone.
func TestSync(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	routed := []*kernel.KernelRoute{
		{Destination: "2001:db8:100::/56", Protocol: "dhcp-pd", Table: 500, NextHops: []*kernel.NextHop{{Gateway: "fe80::1", Interface: "cust0"}}},
		{Destination: "2001:db8:100:100::/56", Protocol: "dhcp-pd", Table: 500, NextHops: []*kernel.NextHop{{Gateway: "fe80::9", Interface: "cust0"}}},
		{Destination: "2001:db8:200::/48", Protocol: "static", Table: 254, NextHops: []*kernel.NextHop{{Gateway: "fe80::1", Interface: "lan0"}}},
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
		"ip -6 route del 2001:db8:100:100::/56 table 500 proto 65",
		"ip -6 route replace 2001:db8:100::/56 via fe80::1 dev cust0 proto 65 vrf access expires 600",
		"ip -6 route replace 2001:db8:300:1::/64 via fe80::2 dev lan1 proto 65 expires 600",
	}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls = %q, want %q", r.Calls, want)
	}
	left, _ := filepath.Glob(filepath.Join(s.recordDir, "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if !slices.Equal(left, []string{"bad0_2001:db8:400:1::_64", "cust0_2001:db8:100:200::_56", "cust0_2001:db8:100::_56", "lan1_2001:db8:300:1::_64"}) {
		t.Errorf("records left = %v", left)
	}
}

// A route ip does not add, as on a link that is down, leaves the others routed and fails no run.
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
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "ip -6 route replace 2001:db8:300:1::/64", Err: errors.New("Network is down")})
	if err := s.sync(r, now); err != nil {
		t.Fatalf("a route of a link that is down failed the run: %v", err)
	}
	if !slices.Contains(r.Calls, "ip -6 route replace 2001:db8:400:1::/64 via fe80::3 dev lan2 proto 65 expires 600") {
		t.Errorf("the other link's prefix was not routed: %q", r.Calls)
	}
}

// Without the output kea, as in maintenance mode, a run removes no route: the kernel removes the
// routes when their leases end. With the output but no DHCPv6 config, as once a config drops
// the IPv6 subnets, it removes them.
func TestSyncWithoutConfigs(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	routed := &kernel.KernelRoute{Destination: "2001:db8:100::/56", Protocol: "dhcp-pd", Table: 500, NextHops: []*kernel.NextHop{{Gateway: "fe80::1", Interface: "cust0"}}}
	for name, c := range map[string]struct {
		dir  func(t *testing.T) string
		want []string
	}{
		"no output":        {func(t *testing.T) string { return filepath.Join(t.TempDir(), "kea") }, nil},
		"no DHCPv6 config": {func(t *testing.T) string { return t.TempDir() }, []string{"ip -6 route del 2001:db8:100::/56 table 500 proto 65"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := syncer(t, routed)
			s.keaDir = c.dir(t)
			if err := s.sync(r, now); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Calls, c.want) {
				t.Errorf("calls = %q, want %q", r.Calls, c.want)
			}
		})
	}
}

// A run removes the IPv6 routes of protocol dhcp-pd of no record, those of several next hops
// included, and leaves IPv4 routes of the protocol alone, which no delegated prefix makes.
func TestSyncRemoved(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s, r := syncer(t,
		&kernel.KernelRoute{Destination: "2001:db8:100::/56", Protocol: "dhcp-pd", Table: 500, NextHops: []*kernel.NextHop{{Gateway: "fe80::1", Interface: "cust0", Weight: 1}, {Gateway: "fe80::2", Interface: "cust0", Weight: 1}}},
		&kernel.KernelRoute{Destination: "198.51.100.0/24", Protocol: "dhcp-pd", Table: 254, NextHops: []*kernel.NextHop{{Gateway: "192.0.2.2", Interface: "lan0"}}},
	)
	touch(t, filepath.Join(s.keaDir, "kea-dhcp6.json"), `{"Dhcp6": {"subnet6": [{"interface": "cust0", "pd-pools": [{"prefix": "2001:db8:100::", "prefix-len": 40, "delegated-len": 56}]}]}}`)
	touch(t, filepath.Join(s.recordDir, "cust0_2001:db8:100::_56"), "fe80::1 "+strconv.FormatInt(now.Unix()+600, 10)+"\n")
	if err := s.sync(r, now); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ip -6 route del 2001:db8:100::/56 table 500 proto 65",
		"ip -6 route replace 2001:db8:100::/56 via fe80::1 dev cust0 proto 65 expires 600",
	}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls = %q, want %q", r.Calls, want)
	}
}

// Input a run cannot read whole removes no route: a keaDir that is no directory fails the run, and
// a config that goes during the run or a record it cannot read leaves every route in place. An
// empty directory of records and a record that is no record are read whole and remove the route.
func TestSyncOfIncompleteInput(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	later := strconv.FormatInt(now.Unix()+600, 10)
	config := `{"Dhcp6": {"subnet6": [{"interface": "cust0", "pd-pools": [{"prefix": "2001:db8:100::", "prefix-len": 40, "delegated-len": 56}]}]}}`
	del := "ip -6 route del 2001:db8:100::/56 table 500 proto 65"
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
			s, r := syncer(t, &kernel.KernelRoute{Destination: "2001:db8:100::/56", Protocol: "dhcp-pd", Table: 500, NextHops: []*kernel.NextHop{{Gateway: "fe80::1", Interface: "cust0"}}})
			c.setup(t, s)
			if err := s.sync(r, now); (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want an error: %t", err, c.wantErr)
			}
			if !slices.Equal(r.Calls, c.want) {
				t.Errorf("calls = %q, want %q", r.Calls, c.want)
			}
		})
	}
}
