package vrf

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// touch writes data to path and creates its directory if needed.
func touch(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Reads the kind, name and table of a .netdev with comments, spaces around keys and values,
// repeated keys, of which the last counts, and keys in other sections.
func TestReadNetdev(t *testing.T) {
	for _, c := range []struct {
		unit string
		want netdev
		ok   bool
	}{
		{"[NetDev]\nKind=vrf\nName=keep\n\n[VRF]\nTable=100\n", netdev{"vrf", "keep", "100"}, true},
		{"# A VRF.\n[NetDev]\nName = local\n\tKind\t= vrf\n[VRF]\nTable = 500", netdev{"vrf", "local", "500"}, true},
		{"[NetDev]\nKind=wireguard\nName=wg0\n[WireGuard]\nPrivateKeyFile=/run/k\n", netdev{"wireguard", "wg0", ""}, true},
		{"[NetDev]\nKind=vrf\nName=a\nName=b\n ;Table=1\n[Match]\nTable=2\n[VRF]\n#Table=3\n", netdev{"vrf", "b", ""}, true},
		{"[NetDev]\nKind=macvlan\nName=vrrp4-1\nMACAddress=00:00:5e:00:01:01\n", netdev{"macvlan", "vrrp4-1", ""}, true},
		{"[NetDev]\nKind=macvlan\nName=mv0\n", netdev{"macvlan", "mv0", ""}, false},
		{"[NetDev] \nKind=dummy\nName=d0\n", netdev{"dummy", "d0", ""}, false},
		{"", netdev{}, false},
		{"[NetDev]\nKind=vrf\n", netdev{"vrf", "", ""}, false},
	} {
		if got, ok := readNetdev([]byte(c.unit)); got != c.want || ok != c.ok {
			t.Errorf("%q: %+v, %v, want %+v, %v", c.unit, got, ok, c.want, c.ok)
		}
	}
}

// Prune removes the VRFs that no unit declares with their tables, after their unreachable defaults,
// and the WireGuard devices and virtual routers' devices that no unit declares. It also removes a
// device of another kind than the unit with its name declares, but no other macvlans. A unit in an
// earlier directory replaces or masks later ones. If a removal fails, the run continues with the
// others and then fails.
func TestPruneDevices(t *testing.T) {
	r := &tooltest.Runner{}
	etc, rendered := t.TempDir(), t.TempDir()
	dirs := []string{etc, rendered, filepath.Join(t.TempDir(), "missing")}
	touch(t, filepath.Join(rendered, "00-vrf-keep.netdev"), "[NetDev]\nKind=vrf\nName=keep\n[VRF]\nTable=100\n")
	touch(t, filepath.Join(rendered, "00-vrf-moved.netdev"), "[NetDev]\nKind=vrf\nName=moved\n[VRF]\nTable=300\n")
	touch(t, filepath.Join(rendered, "00-vrf-masked.netdev"), "[NetDev]\nKind=vrf\nName=masked\n[VRF]\nTable=600\n")
	touch(t, filepath.Join(rendered, "30-wg0.netdev"), "[NetDev]\nKind=wireguard\nName=wg0\n")
	touch(t, filepath.Join(rendered, "00-vrrp4-1.netdev"), "[NetDev]\nKind=macvlan\nName=vrrp4-1\nMACAddress=00:00:5e:00:01:01\n")
	touch(t, filepath.Join(rendered, "00-ifb-wan.netdev"), "[NetDev]\nKind=ifb\nName=ifb-wan\n")
	touch(t, filepath.Join(etc, "10-local.netdev"), "[NetDev]\nName = local\nKind = vrf\n[VRF]\nTable = 500\n")
	if err := os.Symlink(os.DevNull, filepath.Join(etc, "00-vrf-masked.netdev")); err != nil {
		t.Fatal(err)
	}
	links := func() ([]kernel.Link, error) {
		return []kernel.Link{
			{Name: "eth0"},
			{Name: "keep", Kind: "vrf", Table: 100},
			{Name: "moved", Kind: "vrf", Table: 200},
			{Name: "gone", Kind: "vrf", Table: 400},
			{Name: "local", Kind: "vrf", Table: 500},
			{Name: "masked", Kind: "vrf", Table: 600},
			{Name: "wg0", Kind: "wireguard"},
			{Name: "wg1", Kind: "wireguard"},
			{Name: "d0", Kind: "dummy"},
			{Name: "vrrp4-1", Kind: "macvlan"},
			{Name: "vrrp6-1", Kind: "macvlan"},
			{Name: "mv0", Kind: "macvlan"},
			{Name: "vrrp4-1", Kind: "wireguard"},
			{Name: "ifb-wan", Kind: "ifb"},
			{Name: "ifb-old", Kind: "ifb"},
			{Name: "ifb0", Kind: "ifb"},
			{Name: "ifb-stuck", Kind: "ifb"},
			{Name: "ifb-foreign", Kind: "ifb"},
		}, nil
	}
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "ip -6 route flush table 400 ", Err: errors.New("exit status 2")})
	var stderr bytes.Buffer
	var unshaped []string
	// ifb-foreign has no Shaper's CAKE, so it does not belong to a Shaper.
	unshape := func(device string) (bool, error) {
		unshaped = append(unshaped, device)
		if device == "ifb-stuck" {
			return true, errors.New("remove the redirect of wan1: device busy")
		}
		return device != "ifb-foreign", nil
	}
	if err := Prune(context.Background(), r, links, unshape, dirs, &stderr); !errors.Is(err, ErrPrune) {
		t.Errorf("error %v", err)
	}
	want := []string{
		"ip -4 route flush table 200 exact 0.0.0.0/0 type unreachable proto static",
		"ip -6 route flush table 200 exact ::/0 type unreachable proto static",
		"ip link delete moved",
		"ip -4 route flush table 400 exact 0.0.0.0/0 type unreachable proto static",
		"ip -6 route flush table 400 exact ::/0 type unreachable proto static",
		"ip -4 route flush table 600 exact 0.0.0.0/0 type unreachable proto static",
		"ip -6 route flush table 600 exact ::/0 type unreachable proto static",
		"ip link delete masked",
		"ip link delete wg1",
		"ip link delete vrrp6-1",
		"ip link delete vrrp4-1",
		"ip link delete ifb-old",
	}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls = %q, want %q", r.Calls, want)
	}
	if !slices.Equal(unshaped, []string{"ifb-old", "ifb-stuck", "ifb-foreign"}) {
		t.Errorf("unshaped %q", unshaped)
	}
	if got, want := stderr.String(), "chalkos-router vrf prune: remove the redirect of wan1: device busy\nchalkos-router vrf prune: failed to remove the device gone\nchalkos-router vrf prune: failed to remove the device ifb-stuck\n"; got != want {
		t.Errorf("said %q, want %q", got, want)
	}
}
