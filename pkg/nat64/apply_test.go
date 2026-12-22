package nat64

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vishvananda/netlink"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// fakeKernel has the links, IPv4 addresses and protocol-64 routes of a fake kernel.
type fakeKernel struct {
	links  []kernel.Link
	addrs  []kernel.Addr
	routes map[int][]kernel.TableRoute
}

// nat64Node returns a Host with the kernel k and with temporary directories for the output jool and
// for the named namespaces.
func nat64Node(t *testing.T, k *fakeKernel) (*Host, *tooltest.Runner) {
	t.Helper()
	r := &tooltest.Runner{}
	p := &Host{Run: r, Dir: t.TempDir()}
	p.Links = func() ([]kernel.Link, error) { return k.links, nil }
	p.IPv4Addrs = func(link string) ([]kernel.Addr, error) {
		var out []kernel.Addr
		for _, a := range k.addrs {
			if link == "" || a.Link == link {
				out = append(out, a)
			}
		}
		return out, nil
	}
	p.ProtocolRoutes = func(family, proto int) ([]kernel.TableRoute, error) {
		if proto != nat64Protocol {
			t.Errorf("routes of protocol %d asked for", proto)
		}
		return k.routes[family], nil
	}
	p.NetnsDir = t.TempDir()
	// A namespace's peer is missing until a rule says otherwise, and has no addresses.
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "nsenter --net=" + p.NetnsDir + "/nat64-edge ip link show dev nat64", Err: errors.New("Device \"nat64\" does not exist.")})
	return p, r
}

// edge renders the NAT64 edge in the default VRF, with the prefix 64:ff9b::/96, and returns its
// Jool file. veth is the content of its link's file.
func edge(t *testing.T, p *Host, veth string) string {
	t.Helper()
	f := filepath.Join(p.Dir, "edge.json")
	touch(t, f, `{"instance": "edge", "framework": "netfilter", "global": {"pool6": "64:ff9b::/96"}}`)
	touch(t, filepath.Join(p.Dir, "edge.veth"), veth)
	return f
}

const edgeVeth = `{"table": 254, "vrf": null, "outer": "100.64.0.1/30", "inner": "100.64.0.2/30", "routes": ["192.0.2.252/30"]}`

// A first run creates the namespace, link, instance and routes of a NAT64. It removes the routes,
// links and namespaces of NAT64s that no longer exist.
func TestNAT64(t *testing.T) {
	k := &fakeKernel{
		links: []kernel.Link{{Name: "eth0"}, {Name: "n64-old", Kind: "veth"}, {Name: "n64-dummy", Kind: "dummy"}},
		addrs: []kernel.Addr{{Link: "eth0", Prefix: netip.MustParsePrefix("203.0.113.1/24")}},
		routes: map[int][]kernel.TableRoute{
			netlink.FAMILY_V4: {{Table: 254, Destination: netip.MustParsePrefix("192.0.2.252/30")}, {Table: 300, Destination: netip.MustParsePrefix("198.51.100.9/32")}},
			netlink.FAMILY_V6: {{Table: 254, Destination: netip.MustParsePrefix("64:ff9b::/96")}, {Table: 254, Destination: netip.MustParsePrefix("2001:db8:64::/96")}},
		},
	}
	p, r := nat64Node(t, k)
	file := edge(t, p, edgeVeth)
	touch(t, filepath.Join(p.NetnsDir, "nat64-old"), "")
	ns := "nsenter --net=" + p.NetnsDir + "/nat64-edge "
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: ns + "ip -4 -j addr show dev nat64", Out: `[{"ifname": "nat64", "addr_info": [{"local": "100.64.0.6", "prefixlen": 30}]}]`})
	var stderr bytes.Buffer
	if err := p.Apply(context.Background(), false, &stderr); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	want := []string{
		"jool file check " + file,
		"ip netns add nat64-edge",
		ns + "sysctl -q -w net.ipv4.conf.all.forwarding=0 net.ipv4.conf.default.forwarding=0 net.ipv6.conf.all.forwarding=0 net.ipv6.conf.default.forwarding=0",
		ns + "ip link show dev nat64",
		"ip link add n64-edge mtu 65535 type veth peer name nat64 mtu 65535 netns nat64-edge",
		"ip link set dev n64-edge nomaster",
		"ip addr replace 100.64.0.1/30 dev n64-edge",
		"ip -6 addr replace fe80::1/64 dev n64-edge nodad",
		"ip link set dev n64-edge up",
		ns + "ip link set dev lo up",
		ns + "ip -4 -j addr show dev nat64",
		ns + "ip addr del 100.64.0.6/30 dev nat64",
		ns + "ip addr replace 100.64.0.2/30 dev nat64",
		ns + "ip -6 addr replace fe80::2/64 dev nat64 nodad",
		ns + "ip link set dev nat64 up",
		ns + "ip route replace default via 100.64.0.1 dev nat64",
		ns + "ip -6 route replace default via fe80::1 dev nat64",
		ns + "jool -i edge global display --csv",
		ns + "jool file handle " + file,
		"ip -6 route replace 64:ff9b::/96 via fe80::2 dev n64-edge table 254 proto 64",
		"ip -4 route replace 192.0.2.252/30 via 100.64.0.2 dev n64-edge table 254 proto 64",
		"ip -4 route del 198.51.100.9/32 table 300 proto 64",
		"ip -6 route del 2001:db8:64::/96 table 254 proto 64",
		"ip link del n64-old",
		"ip netns delete nat64-old",
	}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(r.Calls, "\n"), strings.Join(want, "\n"))
	}
}

// A second run with an existing namespace and link keeps both, turns the namespace's forwarding off
// again and replaces the instance in place. With a new pool6, it removes the instance first.
func TestNAT64Again(t *testing.T) {
	for name, c := range map[string]struct {
		current string
		remove  bool
	}{
		"same pool6":  {"pool6,64:ff9b::/96\n", false},
		"new pool6":   {"pool6,2001:db8:64::/96\n", true},
		"no instance": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			k := &fakeKernel{links: []kernel.Link{{Name: "n64-edge", Kind: "veth"}}, addrs: []kernel.Addr{{Link: "n64-edge", Prefix: netip.MustParsePrefix("100.64.0.1/30")}}}
			p, r := nat64Node(t, k)
			file := edge(t, p, edgeVeth)
			touch(t, filepath.Join(p.NetnsDir, "nat64-edge"), "")
			ns := "nsenter --net=" + p.NetnsDir + "/nat64-edge "
			r.Rules = append([]tooltest.Rule{
				{Prefix: ns + "ip link show dev nat64"},
				{Prefix: ns + "ip -4 -j addr show dev nat64", Out: `[{"addr_info": [{"local": "100.64.0.2", "prefixlen": 30}]}]`},
				{Prefix: ns + "jool -i edge global display --csv", Out: c.current},
			}, r.Rules...)
			var stderr bytes.Buffer
			if err := p.Apply(context.Background(), false, &stderr); err != nil {
				t.Fatalf("%v: %s", err, stderr.String())
			}
			for _, call := range r.Calls {
				if strings.HasPrefix(call, "ip netns add") || strings.HasPrefix(call, "ip link add") || strings.Contains(call, "addr del") || strings.Contains(call, " del ") {
					t.Errorf("a run over a namespace and link that exist ran %q", call)
				}
			}
			removed := slices.Index(r.Calls, ns+"jool -i edge instance remove")
			handled := slices.Index(r.Calls, ns+"jool file handle "+file)
			if (removed >= 0) != c.remove || handled < 0 || removed > handled {
				t.Errorf("instance removed at %d and handled at %d of %q", removed, handled, r.Calls)
			}
		})
	}
}

// If jool or readLink refuses a file, or a pool contains an address of a router link, nothing is
// changed.
func TestNAT64Refused(t *testing.T) {
	for name, c := range map[string]struct {
		veth, jool, says string
	}{
		"jool refuses":        {edgeVeth, "jool file check", "jool refuses"},
		"a table of a string": {`{"table": "254", "vrf": null, "outer": "100.64.0.1/30", "inner": "100.64.0.2/30", "routes": []}`, "", "is no link's file"},
		"a VRF of a slash":    {`{"table": 254, "vrf": "a/b", "outer": "100.64.0.1/30", "inner": "100.64.0.2/30", "routes": []}`, "", "is no link's file"},
		"a route of IPv6":     {`{"table": 254, "outer": "100.64.0.1/30", "inner": "100.64.0.2/30", "routes": ["2001:db8::/64"]}`, "", "is no link's file"},
		"no inner address":    {`{"table": 254, "outer": "100.64.0.1/30", "routes": []}`, "", "is no link's file"},
		"no object":           {`[]`, "", "is no link's file"},
		"a link's address":    {edgeVeth, "", "NAT64 edge: the pool entry 192.0.2.252/30 holds 192.0.2.253, an address of the link eth4, which the router answers itself"},
	} {
		t.Run(name, func(t *testing.T) {
			k := &fakeKernel{addrs: []kernel.Addr{{Link: "eth0", Prefix: netip.MustParsePrefix("203.0.113.1/24")}, {Link: "eth4", Prefix: netip.MustParsePrefix("192.0.2.253/24")}}}
			p, r := nat64Node(t, k)
			file := edge(t, p, c.veth)
			if c.jool != "" {
				r.Rules = append([]tooltest.Rule{{Prefix: c.jool, Err: errors.New("exit status 1")}}, r.Rules...)
			}
			var stderr bytes.Buffer
			err := p.Apply(context.Background(), false, &stderr)
			if !errors.Is(err, ErrNotApplied) || !strings.Contains(stderr.String(), c.says) || !strings.Contains(stderr.String(), "no instance changed") {
				t.Errorf("error %v, said %q", err, stderr.String())
			}
			if want := []string{"jool file check " + file}; !slices.Equal(r.Calls, want) {
				t.Errorf("calls = %q, want %q", r.Calls, want)
			}
		})
	}
}

// If a VRF does not have the table from the files, its NAT64s wait 30 seconds once, fail and keep
// their routes. The other NAT64s still run.
func TestNAT64VRFWithoutTable(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		k := &fakeKernel{
			links:  []kernel.Link{{Name: "guest", Kind: "vrf", Table: 301}},
			routes: map[int][]kernel.TableRoute{netlink.FAMILY_V6: {{Table: 300, Destination: netip.MustParsePrefix("64:ff9b::/96")}}},
		}
		p, r := nat64Node(t, k)
		guest := `{"table": 300, "vrf": "guest", "outer": "100.64.0.1/30", "inner": "100.64.0.2/30", "routes": []}`
		for _, name := range []string{"a", "b"} {
			touch(t, filepath.Join(p.Dir, name+".json"), `{"global": {"pool6": "64:ff9b::/96"}}`)
			touch(t, filepath.Join(p.Dir, name+".veth"), guest)
		}
		start := time.Now()
		var stderr bytes.Buffer
		if err := p.Apply(context.Background(), false, &stderr); !errors.Is(err, ErrNotApplied) {
			t.Errorf("error %v", err)
		}
		if took := time.Since(start); took < vrfTableWait || took > vrfTableWait+time.Second {
			t.Errorf("waited %v", took)
		}
		for _, says := range []string{
			"VRF guest has no table 300 after 30 s",
			"failed to bring up the namespace and link of a",
			"failed to bring up the namespace and link of b",
		} {
			if !strings.Contains(stderr.String(), says) {
				t.Errorf("did not say %q: %s", says, stderr.String())
			}
		}
		for _, call := range r.Calls {
			if strings.Contains(call, "route") || strings.Contains(call, "master") || strings.Contains(call, "jool file handle") {
				t.Errorf("ran %q", call)
			}
		}
	})
}

// If another kind of device has the name of a NAT64's link, the NAT64 fails and the device stays.
func TestNAT64DeviceOfAnotherKind(t *testing.T) {
	p, r := nat64Node(t, &fakeKernel{links: []kernel.Link{{Name: "n64-edge", Kind: "dummy"}}})
	edge(t, p, edgeVeth)
	var stderr bytes.Buffer
	if err := p.Apply(context.Background(), false, &stderr); !errors.Is(err, ErrNotApplied) {
		t.Errorf("error %v", err)
	}
	if !strings.Contains(stderr.String(), "n64-edge is a device of kind dummy, not a NAT64's link") || !strings.Contains(stderr.String(), "failed to bring up the namespace and link of edge") {
		t.Errorf("said %q", stderr.String())
	}
	for _, call := range r.Calls {
		if strings.HasPrefix(call, "ip link del") || strings.HasPrefix(call, "ip link add") {
			t.Errorf("ran %q", call)
		}
	}
}

// With stop or a missing output directory, the routes, links and namespaces of every NAT64 are
// removed. If a step fails, the others still run.
func TestNAT64Stop(t *testing.T) {
	for name, stop := range map[string]bool{"stop": true, "no output": false} {
		t.Run(name, func(t *testing.T) {
			k := &fakeKernel{
				links:  []kernel.Link{{Name: "n64-edge", Kind: "veth"}, {Name: "n64-guest", Kind: "veth"}, {Name: "eth0"}},
				routes: map[int][]kernel.TableRoute{netlink.FAMILY_V6: {{Table: 254, Destination: netip.MustParsePrefix("64:ff9b::/96")}}},
			}
			p, r := nat64Node(t, k)
			if stop {
				edge(t, p, edgeVeth)
			} else {
				p.Dir = filepath.Join(t.TempDir(), "jool")
			}
			touch(t, filepath.Join(p.NetnsDir, "nat64-edge"), "")
			r.Rules = append(r.Rules, tooltest.Rule{Prefix: "ip link del n64-edge", Err: errors.New("busy")})
			var stderr bytes.Buffer
			if err := p.Apply(context.Background(), stop, &stderr); !errors.Is(err, ErrNotApplied) {
				t.Errorf("error %v", err)
			}
			want := []string{
				"ip -6 route del 64:ff9b::/96 table 254 proto 64",
				"ip link del n64-edge",
				"ip link del n64-guest",
				"ip netns delete nat64-edge",
			}
			if !slices.Equal(r.Calls, want) {
				t.Errorf("calls = %q, want %q", r.Calls, want)
			}
			if got := stderr.String(); got != "chalkd router nat64: failed to remove the link n64-edge\n" {
				t.Errorf("said %q", got)
			}
		})
	}
}

// touch writes content to file and creates its directory if needed.
func touch(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
