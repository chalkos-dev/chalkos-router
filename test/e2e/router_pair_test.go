package e2e

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
)

// pairLab is the metadata.name of pair-lab.yaml. chalklab uses it for the lab's state directory.
const pairLab = "router-pair"

// r1Fabric is r1's address on the fabric, enp0s3, from nodes/r1.yaml.
const r1Fabric = "192.168.200.1"

// hostAddress is the address on QEMU's user-mode network from which chalklab forwards to the test's
// listener on the host. It must differ from the host's own address there, 10.0.2.2, from which
// chalkctl connects. r2 routes hostAddress through r1, but its answers to chalkctl must leave
// through its own uplink.
const hostAddress = "10.0.2.100"

// hostPort is the forwarded port of hostAddress.
const hostPort = 8080

// routerPair is the lab of TestRouterPair.
type routerPair struct {
	*labtest.Lab
	// file is the lab's cluster file with r1 and r2 at their forwarded ports.
	file string
}

// TestRouterPair boots two routers, r1 and r2, with 768 MiB each through chalklab and runs the
// phases below in order. If a phase fails, the rest is skipped. The lab's switch is their fabric,
// enp0s3. chalkctl reaches both routers on their own uplinks, enp0s2.
//
// r2 routes hostAddress, which chalklab forwards to a listener of the test, through r1. r1's
// firewall forwards this traffic masqueraded through r1's uplink.
func TestRouterPair(t *testing.T) {
	labtest.RequireEnv(t, "CHALKLAB_CHALKLAB", "CHALKLAB_CHALKCTL", "CHALKLAB_SECRETS", "CHALKLAB_FIXTURES", "CHALKOS_ROUTER_ROUTER_IMAGE_DIR")
	dir := labtest.VMDir(t)
	forward := fmt.Sprintf("%s:%d=%s", hostAddress, hostPort, listen(t))
	labtest.StartNTP(t)
	l := labtest.StartLab(t, dir, pairLab, filepath.Join(fixtures, "pair-lab.yaml"), "--guest-forward", forward)
	p := &routerPair{Lab: l, file: filepath.Join(l.State, "chalkos.yaml")}

	for _, phase := range []struct {
		name string
		run  func(*testing.T)
	}{{"ready", p.ready}, {"status", p.status}, {"forward", p.forward}, {"trial", p.trial}, {"vrrp", p.vrrp}, {"bgp", p.bgp}} {
		if !t.Run(phase.name, phase.run) {
			return
		}
	}
}

// listen accepts connections on a port of the host's loopback interface until the test ends, and
// closes each at once. It returns the listener's address.
func listen(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return ln.Addr().String()
}

// ctl runs chalkctl with the lab's cluster file and the test secrets.
func (p *routerPair) ctl(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return labtest.ChalkctlAt(t, nil, p.file, args...)
}

// apply delivers r1's config from the fixtures' cluster file name, such as closed.yaml, to r1 at
// its forwarded port. args are further arguments for chalkctl.
func (p *routerPair) apply(t *testing.T, name string, args ...string) (string, error) {
	t.Helper()
	args = append([]string{"config", "apply", "r1"}, args...)
	return labtest.ChalkctlAt(t, p.Nodes["r1"], filepath.Join(fixtures, name+".yaml"), args...)
}

// failedUnit matches a failed unit in the problems that chalkctl status shows.
var failedUnit = regexp.MustCompile(`unit \S+ failed`)

// ready waits until chalkctl status shows no failed unit on both routers and their clocks are
// synchronised with the test's NTP server.
func (p *routerPair) ready(t *testing.T) {
	for _, name := range []string{"r1", "r2"} {
		labtest.WaitFor(t, 3*time.Minute, name+" without a failed unit", func() error {
			out, err := p.ctl(t, "status", name)
			if err != nil {
				return err
			}
			if failedUnit.MatchString(out) || strings.Contains(out, "clock not synchronised") {
				return errors.New(out)
			}
			return nil
		})
	}
}

// status checks the router's hooks on r1. chalkctl status runs the status hook, whose section must
// have no error, and chalkctl router routes must list the kernel's route for the fabric's prefix.
func (p *routerPair) status(t *testing.T) {
	out, err := p.ctl(t, "status", "r1")
	if err != nil || strings.Contains(out, "router unknown") {
		t.Errorf("status of r1: %v\n%s", err, out)
	}
	out, err = p.ctl(t, "router", "routes", "--node", "r1", "--prefix", "192.168.200.0/24")
	if err != nil || !strings.Contains(out, "DESTINATION") || !strings.Contains(out, "192.168.200.0/24") {
		t.Errorf("router routes on r1: %v\n%s", err, out)
	}
}

// vrrp checks how the virtual addresses move between the routers:
//
//   - vrrp.yaml is delivered to r1, whose virtual router becomes master in both families. It is then
//     delivered to r2, which has a higher priority and takes over. r1 becomes backup.
//   - With vrrp-track.yaml, r2 tracks the link track0, which does not exist. Its priority drops below
//     r1's, and r1 takes over.
//   - vrrp-tracked.yaml creates the link, and r2 takes over again.
//
// The router's section in chalkctl status must show each state and priority, which the status hook
// reads from vrrpd.
func (p *routerPair) vrrp(t *testing.T) {
	// On failure, log each router's status and the journals of the tracker and FRR.
	defer func() {
		if !t.Failed() {
			return
		}
		for _, name := range []string{"r1", "r2"} {
			_, _ = p.ctl(t, "status", name)
			for _, unit := range []string{"router-vrrp-track.service", "frr.service"} {
				_, _ = p.ctl(t, "logs", name, "--unit", unit, "--lines", "40")
			}
		}
	}()
	for _, step := range []struct {
		node, file string
		// want has each router's state and priority.
		want map[string]string
	}{
		{"r1", "vrrp.yaml", map[string]string{"r1": "Master 100"}},
		{"r2", "vrrp.yaml", map[string]string{"r1": "Backup 100", "r2": "Master 200"}},
		{"r2", "vrrp-track.yaml", map[string]string{"r1": "Master 100", "r2": "Backup 50"}},
		{"r2", "vrrp-tracked.yaml", map[string]string{"r1": "Backup 100", "r2": "Master 200"}},
	} {
		out, err := labtest.Chalkctl(t, "config", "apply", step.node, "--file", filepath.Join(fixtures, step.file),
			"--secrets", os.Getenv("CHALKLAB_SECRETS"), "--address", step.node+"="+p.Nodes[step.node].Addr)
		if err != nil {
			t.Fatalf("config apply of %s to %s: %v\n%s", step.file, step.node, err, out)
		}
		for name, want := range step.want {
			state, priority, _ := strings.Cut(want, " ")
			rows := []*regexp.Regexp{
				regexp.MustCompile(`(?m)^\s*enp0s3\s+1\s+ipv4\s+` + state + `\s+` + priority + `\b`),
				regexp.MustCompile(`(?m)^\s*enp0s3\s+1\s+ipv6\s+` + state + `\s+` + priority + `\b`),
			}
			labtest.WaitFor(t, 3*time.Minute, name+"'s virtual router "+want+" after "+step.file, func() error {
				out, err := p.ctl(t, "status", name)
				if err != nil {
					return err
				}
				for _, row := range rows {
					if !row.MatchString(out) {
						return errors.New(out)
					}
				}
				return nil
			})
		}
	}
}

// bgp delivers bgp.yaml to both routers, which then have an unnumbered BGP session on the fabric.
// It waits until the router's section in chalkctl status, which the status hook reads from FRR,
// shows the session as established on both. bgp must run last. After it, the cluster is only
// healthy while both sessions are up, so a delivery that interrupts one would find it degraded.
func (p *routerPair) bgp(t *testing.T) {
	out, err := labtest.Chalkctl(t, "config", "apply", "r1", "r2", "--file", filepath.Join(fixtures, "bgp.yaml"),
		"--secrets", os.Getenv("CHALKLAB_SECRETS"), "--address", "r1="+p.Nodes["r1"].Addr, "--address", "r2="+p.Nodes["r2"].Addr)
	if err != nil {
		t.Fatalf("config apply of bgp.yaml: %v\n%s", err, out)
	}
	for _, name := range []string{"r1", "r2"} {
		labtest.WaitFor(t, 3*time.Minute, name+"'s BGP session established", func() error {
			out, err := p.ctl(t, "status", name)
			if err != nil {
				return err
			}
			if !establishedFabric.MatchString(out) {
				return errors.New(out)
			}
			return nil
		})
	}
}

// establishedFabric matches the row of an established session of the BGPPeer fabric on enp0s3 in
// the BGP block of chalkctl status.
var establishedFabric = regexp.MustCompile(`(?m)^\s*default\s+fabric\s+enp0s3\s+Established\s`)

// connects reports whether r2 can open a TCP connection to the address and port. It uses the
// diagnostic tcp-connect, which gives up after 5 seconds.
func (p *routerPair) connects(t *testing.T, address string, port int) bool {
	t.Helper()
	out, err := p.ctl(t, "node", "diag", "r2", "tcp-connect", "address="+address, "port="+strconv.Itoa(port))
	return err == nil && strings.Contains(out, "connected to "+address+" port "+strconv.Itoa(port))
}

// reaches waits until r2 can connect to the host through r1 and to r1's chalkd on the fabric, or,
// if want is false, until it cannot.
func (p *routerPair) reaches(t *testing.T, want bool) {
	t.Helper()
	for _, c := range []struct {
		what    string
		address string
		port    int
	}{
		{"the host through r1", hostAddress, hostPort},
		{"r1's chalkd on the fabric", r1Fabric, 50000},
	} {
		what := "r2 connects to " + c.what
		if !want {
			what = "r2 does not connect to " + c.what
		}
		labtest.WaitFor(t, time.Minute, what, func() error {
			if p.connects(t, c.address, c.port) != want {
				return errors.New("not yet")
			}
			return nil
		})
	}
}

// forward checks that r1 forwards r2's connections to the host, masqueraded, and accepts chalkd's
// port from the fabric, as its policies allow. With closed.yaml, whose firewall does not allow
// either, it must do neither.
func (p *routerPair) forward(t *testing.T) {
	p.reaches(t, true)
	if out, err := p.apply(t, "closed"); err != nil {
		t.Fatalf("config apply of closed.yaml: %v\n%s", err, out)
	}
	p.reaches(t, false)
}

// configVersion matches the version of the config that a node runs, in the output of chalkctl
// status.
var configVersion = regexp.MustCompile(`(?m)^config ([0-9a-f]+)`)

// trial checks two trials. The first restores pair.yaml's firewall and is confirmed. The second
// cuts off chalkctl, and r1 rolls it back at the deadline.
func (p *routerPair) trial(t *testing.T) {
	out, err := p.apply(t, "pair", "--try", "1m")
	if err != nil || !regexp.MustCompile(`(?m)^r1 keeps config \S+: the trial is confirmed$`).MatchString(out) {
		t.Fatalf("config apply --try of pair.yaml: %v\n%s", err, out)
	}
	p.reaches(t, true)
	status, err := p.ctl(t, "status", "r1")
	m := configVersion.FindStringSubmatch(status)
	if err != nil || m == nil {
		t.Fatalf("status of r1: %v\n%s", err, status)
	}
	confirmed := m[1]

	// lockout.yaml only accepts chalkd's port on the fabric. chalkctl's new connection through the
	// uplink fails, so the trial is not confirmed, and r1 rolls the config back at the deadline.
	// The run ends as rolled back and cannot be resumed.
	start := time.Now()
	out, err = p.apply(t, "lockout", "--try", "30s")
	switch {
	case err == nil:
		t.Fatalf("a trial that cuts chalkctl off was confirmed:\n%s", out)
	case !strings.Contains(out, "r1 rolled back to config "+confirmed) || strings.Contains(out, "--resume") || strings.Contains(out, "rolling config"):
		t.Errorf("a trial r1 rolled back ends otherwise:\n%s", out)
	}
	labtest.WaitFor(t, 3*time.Minute, "r1 back on config "+confirmed, func() error {
		out, err := p.ctl(t, "status", "r1")
		if err != nil {
			return err
		}
		if m := configVersion.FindStringSubmatch(out); m == nil || m[1] != confirmed || strings.Contains(out, " on trial ") {
			return errors.New(out)
		}
		return nil
	})
	if elapsed := time.Since(start); elapsed < 30*time.Second {
		t.Errorf("r1 rolled back after %v, before the trial's deadline", elapsed.Round(time.Second))
	}
	p.reaches(t, true)
}
