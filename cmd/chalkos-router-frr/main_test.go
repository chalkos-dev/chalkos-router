package main

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// fill fills the rendered config in, and the fallback while there is no rendered one, as on a node
// in maintenance mode.
func TestFill(t *testing.T) {
	dir := t.TempDir()
	creds := filepath.Join(dir, "credentials")
	if err := os.Mkdir(creds, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(creds, "secret_bgp.fabric"), "example-password")
	rendered, fallback, out := filepath.Join(dir, "rendered.conf"), filepath.Join(dir, "fallback.conf"), filepath.Join(dir, "frr.conf")
	write(fallback, "frr defaults traditional\n")
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	if err := fill(rendered, fallback, out, creds, "", "", "", nil, nil, 0); err != nil || read() != "frr defaults traditional\n" {
		t.Errorf("fill without a rendered config: %v, %q", err, read())
	}
	write(rendered, "router bgp 65001\n neighbor peer-fabric password @secret_bgp.fabric@\nexit\n")
	if err := fill(rendered, fallback, out, creds, "", "", "", nil, nil, 0); err != nil || read() != "router bgp 65001\n neighbor peer-fabric password example-password\nexit\n" {
		t.Errorf("fill: %v, %q", err, read())
	}
	// While the marker exists, the instance announces a graceful shutdown.
	marker := filepath.Join(dir, "bgp-shutdown")
	if err := fill(rendered, fallback, out, creds, marker, "", "", nil, nil, 0); err != nil || read() != "router bgp 65001\n neighbor peer-fabric password example-password\nexit\n" {
		t.Errorf("fill without the marker: %v, %q", err, read())
	}
	write(marker, "")
	if err := fill(rendered, fallback, out, creds, marker, "", "", nil, nil, 0); err != nil || read() != "router bgp 65001\n bgp graceful-shutdown\n neighbor peer-fabric password example-password\nexit\n" {
		t.Errorf("fill with the marker: %v, %q", err, read())
	}
	// A route source its VRF does not hold leaves out the protocol line that applies it.
	const maps = "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n"
	write(rendered, maps+"ip protocol bgp route-map src-default-ipv4\n")
	if err := fill(rendered, fallback, out, creds, "", "", "", nil, func() (map[string][]netip.Addr, error) { return nil, nil }, 0); err != nil || read() != maps {
		t.Errorf("fill without the route source: %v, %q", err, read())
	}
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the filled config's mode: %v, %v", fi, err)
	}
}

// The marker's hold announces each OSPFv2 instance, of any VRF, at the highest metric and gives
// each OSPFv3 interface the highest cost in place of its own, and leaves the commands that merely
// start alike alone.
func TestGracefulShutdownOSPF(t *testing.T) {
	text := "interface eth1\n ip ospf area 0.0.0.0\n ip ospf cost 10\n ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 cost 10\nexit\n" +
		"interface lan0\n ipv6 ospf6 area 0.0.0.1\n ipv6 ospf6 passive\nexit\n" +
		"router ospf\n ospf router-id 192.0.2.1\nexit\nrouter ospf vrf tenant\nexit\nrouter ospf6\nexit\nrouter ospfx\nexit\n"
	want := "interface eth1\n ip ospf area 0.0.0.0\n ip ospf cost 10\n ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 cost 65535\nexit\n" +
		"interface lan0\n ipv6 ospf6 area 0.0.0.1\n ipv6 ospf6 cost 65535\n ipv6 ospf6 passive\nexit\n" +
		"router ospf\n max-metric router-lsa administrative\n ospf router-id 192.0.2.1\nexit\n" +
		"router ospf vrf tenant\n max-metric router-lsa administrative\nexit\nrouter ospf6\nexit\nrouter ospfx\nexit\n"
	if got := gracefulShutdown(text, true); got != want {
		t.Errorf("gracefulShutdown =\n%s\nwant\n%s", got, want)
	}
	// A fallback's commands indented otherwise, as FRR's parser takes them.
	if got, want := gracefulShutdown("interface eth1\n\tipv6  ospf6 area 0.0.0.0\n  ipv6 ospf6 cost 10\nexit\n", true), "interface eth1\n\tipv6  ospf6 area 0.0.0.0\n ipv6 ospf6 cost 65535\nexit\n"; got != want {
		t.Errorf("gracefulShutdown of other indentation = %q, want %q", got, want)
	}
	// A fallback whose last line lacks its newline.
	for text, want := range map[string]string{
		"router ospf": "router ospf\n max-metric router-lsa administrative\n",
		"interface eth1\n ipv6 ospf6 area 0.0.0.0": "interface eth1\n ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 cost 65535\n",
	} {
		if got := gracefulShutdown(text, true); got != want {
			t.Errorf("gracefulShutdown(%q) = %q, want %q", text, got, want)
		}
	}
}

// Each subcommand takes its arguments, and anything else is a usage error.
func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"fill"}, {"fill", "a"}, {"fill", "-x", "a", "b"}, {"reload"}, {"reload", "-x", "f"}, {"reload", "a", "b"}, {"restart"}} {
		if err := run(args, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want the usage", args, err)
		}
	}
}

func TestGracefulShutdownVRRP(t *testing.T) {
	text := "interface lan0\n vrrp 1 version 3\n vrrp 1 priority 200\n vrrp 1 ip 192.0.2.1\n vrrp 12 version 3\nexit\n"
	want := "interface lan0\n vrrp 1 version 3\n vrrp 1 shutdown\n vrrp 1 priority 200\n vrrp 1 ip 192.0.2.1\n vrrp 12 version 3\n vrrp 12 shutdown\nexit\n"
	if got := gracefulShutdown(text, true); got != want {
		t.Errorf("gracefulShutdown =\n%s\nwant\n%s", got, want)
	}
}

// The VRRP hold alone shuts the virtual routers down and leaves BGP and OSPF as they are.
func TestVRRPHold(t *testing.T) {
	text := "router bgp 65001\nexit\ninterface lan0\n ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 cost 10\n vrrp 1 version 3\nexit\n"
	want := "router bgp 65001\nexit\ninterface lan0\n ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 cost 10\n vrrp 1 version 3\n vrrp 1 shutdown\nexit\n"
	if got := gracefulShutdown(text, false); got != want {
		t.Errorf("gracefulShutdown =\n%s\nwant\n%s", got, want)
	}
	dir := t.TempDir()
	rendered, hold, out := filepath.Join(dir, "frr.conf"), filepath.Join(dir, "vrrp-hold"), filepath.Join(dir, "out")
	for path, data := range map[string]string{rendered: text, hold: ""} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := fill(rendered, rendered, out, dir, filepath.Join(dir, "missing"), hold, "", nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != want {
		t.Errorf("fill with the VRRP hold: %v, %q", err, got)
	}
}

// upLinks is a kernel whose named links are up and whose tables hold no route.
type upLinks map[string]bool

func (u upLinks) LinkUp(name string) (bool, error) { return u[name], nil }

func (upLinks) HasRoute(uint32, netip.Prefix) (bool, error) { return false, nil }

// fill runs each virtual router of the VRRP track file one of whose links is down at its track
// priority, in place of its own or of vrrpd's default, and leaves the others alone. A track file it
// cannot read lowers nothing.
func TestFillLowersPriorities(t *testing.T) {
	dir := t.TempDir()
	rendered, out, tracked := filepath.Join(dir, "frr.conf"), filepath.Join(dir, "out"), filepath.Join(dir, "vrrp-track.json")
	conf := "interface lan0\n vrrp 1 version 3\n vrrp 1 priority 200\n vrrp 1 ip 192.0.2.1\nexit\n!\ninterface lan1\n vrrp 2 version 3\n vrrp 2 ip 198.51.100.1\nexit\n!\ninterface lan2\n vrrp 3 version 3\n vrrp 3 priority 150\nexit\n!\n"
	if err := os.WriteFile(rendered, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	routers := `[{"vrid": 1, "table": 254, "links": ["wan0"], "routes": [], "priority": 50}, {"vrid": 2, "table": 254, "links": ["wan1"], "routes": [], "priority": 20}, {"vrid": 3, "table": 254, "links": ["wan2"], "routes": [], "priority": 30}]`
	if err := os.WriteFile(tracked, []byte(routers), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fill(rendered, rendered, out, dir, "", "", tracked, upLinks{"wan2": true}, nil, 0); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	want := "interface lan0\n vrrp 1 version 3\n vrrp 1 priority 50\n vrrp 1 ip 192.0.2.1\nexit\n!\ninterface lan1\n vrrp 2 version 3\n vrrp 2 priority 20\n vrrp 2 ip 198.51.100.1\nexit\n!\ninterface lan2\n vrrp 3 version 3\n vrrp 3 priority 150\nexit\n!\n"
	if string(got) != want {
		t.Errorf("filled config:\n%s\nwant:\n%s", got, want)
	}
	if err := os.WriteFile(tracked, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fill(rendered, rendered, out, dir, "", "", tracked, upLinks{}, nil, 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); string(got) != conf {
		t.Errorf("filled config with a broken track file:\n%s", got)
	}
}

// withSources keeps the config whole once the VRFs hold its sources, also when they come during
// the wait, and leaves out the protocol line of a source still missing when the wait ends; a
// kernel it cannot ask until then leaves the config whole, as it would without the check.
// Without sources it asks nothing.
func TestWithSources(t *testing.T) {
	const (
		maps   = "route-map src-default-ipv4 permit 10\n set src 192.0.2.10\nexit\n"
		conf   = maps + "ip protocol bgp route-map src-default-ipv4\n"
		unread = conf + "router rip\nexit\n"
		wait   = 15 * time.Second
		step   = 250 * time.Millisecond
	)
	src := netip.MustParseAddr("192.0.2.10")
	unreadable := errors.New("netlink: operation not permitted")
	for name, c := range map[string]struct {
		text      string
		heldAfter int
		err       error
		wait      time.Duration
		want      string
		calls     int
		elapsed   time.Duration
	}{
		"no sources":              {"router bgp 65001\nexit\n", 1, nil, wait, "router bgp 65001\nexit\n", 0, 0},
		"held at once":            {conf, 1, nil, wait, conf, 1, 0},
		"held during the wait":    {conf, 3, nil, wait, conf, 3, 2 * step},
		"missing past the wait":   {conf, 0, nil, wait, maps, 61, wait},
		"missing without a wait":  {conf, 0, nil, 0, maps, 1, 0},
		"a kernel it cannot ask":  {conf, 0, unreadable, wait, conf, 61, wait},
		"unasked without a wait":  {conf, 0, unreadable, 0, conf, 1, 0},
		"a config it cannot read": {unread, 1, nil, wait, unread, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				calls := 0
				held := func() (map[string][]netip.Addr, error) {
					calls++
					if c.heldAfter > 0 && calls >= c.heldAfter {
						return map[string][]netip.Addr{"": {src}}, nil
					}
					return nil, c.err
				}
				start := time.Now()
				got := withSources(c.text, held, c.wait, step)
				if got != c.want || calls != c.calls || time.Since(start) != c.elapsed {
					t.Errorf("withSources = %q after %d answers and %v, want %q after %d and %v", got, calls, time.Since(start), c.want, c.calls, c.elapsed)
				}
			})
		})
	}
}
