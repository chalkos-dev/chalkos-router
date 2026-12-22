package nat64

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

const taygaConf = "tun-device tayga\nipv4-addr 198.18.0.1\nprefix 64:ff9b::/96\nwkpf-strict no\ndynamic-pool 198.18.0.0/16\n"

// taygaNode returns a nat64Node with TAYGA and the config of the instance edge in its output.
func taygaNode(t *testing.T, k *fakeKernel) (*Host, *tooltest.Runner, string) {
	t.Helper()
	p, r := nat64Node(t, k)
	p.Tayga, p.RunDir = true, t.TempDir()
	file := filepath.Join(p.Dir, "edge.conf")
	touch(t, file, taygaConf)
	touch(t, filepath.Join(p.Dir, "edge.nft"), "table ip nat64\n")
	touch(t, filepath.Join(p.Dir, "edge.veth"), `{"table": 254, "vrf": null, "outer": "100.64.0.1/30", "inner": "100.64.0.2/30", "routes": []}`)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "nsenter --net=" + p.NetnsDir + "/nat64-edge ip -4 -j addr show dev nat64", Out: "[]"})
	return p, r, file
}

// A first run with TAYGA creates the namespace and link like Jool's, but with forwarding. It then
// creates TAYGA's device with its routes and the namespace's source NAT, keeps the config that the
// unit runs, and starts the unit.
func TestTayga(t *testing.T) {
	p, r, _ := taygaNode(t, &fakeKernel{})
	ns := "nsenter --net=" + p.NetnsDir + "/nat64-edge "
	running := filepath.Join(p.RunDir, "edge.conf")
	r.Rules = append([]tooltest.Rule{{Prefix: ns + "ip link show dev tayga", Err: errors.New("Device \"tayga\" does not exist.")}}, r.Rules...)
	var stderr bytes.Buffer
	if err := p.Apply(context.Background(), false, &stderr); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	if got, err := os.ReadFile(running); err != nil || string(got) != taygaConf {
		t.Errorf("the unit's config = %q, %v", got, err)
	}
	want := []string{
		ns + "sysctl -q -w net.ipv4.conf.all.forwarding=1 net.ipv4.conf.default.forwarding=1 net.ipv6.conf.all.forwarding=1 net.ipv6.conf.default.forwarding=1",
		ns + "ip link show dev tayga",
		"systemctl stop router-tayga@edge.service",
		ns + "tayga --mktun --config " + running,
		ns + "ip link set dev tayga up",
		ns + "ip -4 route replace 198.18.0.0/16 dev tayga",
		ns + "ip -6 route replace 64:ff9b::/96 dev tayga",
		ns + "nft -f " + filepath.Join(p.Dir, "edge.nft"),
		"systemctl start router-tayga@edge.service",
		"ip -6 route replace 64:ff9b::/96 via fe80::2 dev n64-edge table 254 proto 64",
	}
	if got := slices.DeleteFunc(slices.Clone(r.Calls), func(c string) bool { return !slices.Contains(want, c) }); !slices.Equal(got, want) {
		t.Errorf("calls:\n%s\nwant in order:\n%s", strings.Join(r.Calls, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range r.Calls {
		if strings.Contains(c, "jool") {
			t.Errorf("a run with TAYGA ran %q", c)
		}
	}
}

// A run with an unchanged config keeps the unit and the device. With a changed config, it stops the
// unit, creates the device again and starts the unit with the new config.
func TestTaygaAgain(t *testing.T) {
	for name, c := range map[string]struct {
		running string
		anew    bool
	}{
		"same config":    {taygaConf, false},
		"changed config": {strings.Replace(taygaConf, "64:ff9b::/96", "2001:db8:64::/96", 1), true},
	} {
		t.Run(name, func(t *testing.T) {
			p, r, _ := taygaNode(t, &fakeKernel{links: []kernel.Link{{Name: "n64-edge", Kind: "veth"}}})
			touch(t, filepath.Join(p.NetnsDir, "nat64-edge"), "")
			touch(t, filepath.Join(p.RunDir, "edge.conf"), c.running)
			ns := "nsenter --net=" + p.NetnsDir + "/nat64-edge "
			r.Rules = append([]tooltest.Rule{{Prefix: ns + "ip link show dev nat64"}, {Prefix: ns + "ip link show dev tayga"}}, r.Rules...)
			var stderr bytes.Buffer
			if err := p.Apply(context.Background(), false, &stderr); err != nil {
				t.Fatalf("%v: %s", err, stderr.String())
			}
			stopped := slices.Contains(r.Calls, "systemctl stop router-tayga@edge.service")
			removed := slices.Contains(r.Calls, ns+"ip link del tayga")
			if stopped != c.anew || removed != c.anew {
				t.Errorf("stopped %v and removed the device %v, want %v: %q", stopped, removed, c.anew, r.Calls)
			}
			if !slices.Contains(r.Calls, "systemctl start router-tayga@edge.service") {
				t.Errorf("the unit did not start: %q", r.Calls)
			}
		})
	}
}

// stop stops the unit of every TAYGA instance and removes its config before the namespaces are
// removed.
func TestTaygaStop(t *testing.T) {
	p, r, _ := taygaNode(t, &fakeKernel{})
	touch(t, filepath.Join(p.NetnsDir, "nat64-edge"), "")
	touch(t, filepath.Join(p.RunDir, "edge.conf"), taygaConf)
	var stderr bytes.Buffer
	if err := p.Apply(context.Background(), true, &stderr); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	stop, del := slices.Index(r.Calls, "systemctl stop router-tayga@edge.service"), slices.Index(r.Calls, "ip netns delete nat64-edge")
	if stop < 0 || del < stop {
		t.Errorf("unit stopped at %d and namespace deleted at %d: %q", stop, del, r.Calls)
	}
	if _, err := os.Stat(filepath.Join(p.RunDir, "edge.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the config stayed: %v", err)
	}
}
