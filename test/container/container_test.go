// The comments // --8<-- mark the section the docs include.

// Package container runs the topology of the containerlab example, examples/containerlab, with
// plain Docker. Two routers share the LAN's gateway over VRRP and run a NAT64 with TAYGA, and there
// is an IPv6-only client. Each is an unprivileged container of the router image for the container
// platform. One Docker network is the management network, eth0, and another the LAN bridge, eth1.
//
// The flake's app container-test runs it with these variables; without them the test is skipped:
//
//   - CHALKOS_ROUTER_CONTAINER_IMAGE, the output of the image router-container
//   - CHALKOS_ROUTER_EXAMPLE, the example's directory
//   - CHALKLAB_CHALKCTL and CHALKLAB_SECRETS
package container

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// clusterFiles has the example's nodes in the cluster test, whose secrets are in CHALKLAB_SECRETS.
// The test passes the nodes' addresses separately.
const clusterFiles = `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: routers}
spec:
  flavor: router
  images:
    router-container: {source: {directory: images/router-container}}
  files: [cluster/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: routers}
  imageName: router-container
  machines:
    r1: {files: [nodes/router.yaml, nodes/r1.yaml]}
    r2: {files: [nodes/router.yaml, nodes/r2.yaml]}
    client: {files: [nodes/client.yaml]}
`

// lanAddresses are the nodes' addresses on the LAN, as in the example's Network documents.
var lanAddresses = map[string]string{"r1": "2001:db8:1::2", "r2": "2001:db8:1::3", "client": "2001:db8:1::10"}

// startOrder starts the routers before the client.
var startOrder = []string{"r1", "r2", "client"}

func TestContainerLab(t *testing.T) {
	image, example := os.Getenv("CHALKOS_ROUTER_CONTAINER_IMAGE"), os.Getenv("CHALKOS_ROUTER_EXAMPLE")
	if image == "" || example == "" {
		t.Skip("CHALKOS_ROUTER_CONTAINER_IMAGE or CHALKOS_ROUTER_EXAMPLE is unset; nix run .#container-test runs this test")
	}
	// Keep chalkctl's runs and contexts separate from the user's.
	t.Setenv("CHALKOSRUNSDIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CHALKOSCONTEXT", "")

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(example)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "chalkos.yaml"), clusterFiles)
	if err := os.MkdirAll(filepath.Join(dir, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(image, "image"), filepath.Join(dir, "images", "router-container")); err != nil {
		t.Fatal(err)
	}
	l := &lab{t: t, dir: dir, prefix: "rct-" + randomHex(t), addrs: map[string]string{}}
	tag := load(t, filepath.Join(image, "stream"))
	l.networks()
	for _, n := range startOrder {
		l.create(n, tag)
	}
	for _, n := range startOrder {
		docker(t, "start", l.container(n))
		l.addrs[n] = strings.TrimSpace(docker(t, "port", l.container(n), "50000/tcp"))
	}
	for _, n := range startOrder {
		l.waitHealthy(n)
	}

	// --8<-- [start:proves]
	// r1 has the gateway because of its higher priority. r2 is the backup, so its device stays held
	// down.
	l.waitVRRP("r1", "Master", 200)
	l.waitVRRP("r2", "Backup", 100)
	// vrrpd reports Backup before zebra has set protodown, and r2 may have been Master for a
	// moment.
	testwait.Eventually(t, "r2, the backup, holds vrrp6-1 down", func() bool { return l.protoDown("r2", "vrrp6-1") })
	// The host is the gateway of the management network. The client reaches its IPv4 address in
	// 64:ff9b::/96, through the virtual router and r1's NAT64.
	host := strings.TrimSpace(docker(t, "network", "inspect", l.prefix+"-mgmt", "--format", "{{(index .IPAM.Config 0).Gateway}}"))
	l.ping(host)

	// When r1 is stopped, r2 takes over the gateway. Its NAT64 is used once the client has learned
	// the virtual MAC address again.
	docker(t, "stop", l.container("r1"))
	l.waitVRRP("r2", "Master", 100)
	testwait.Eventually(t, "the client pings through r2", func() bool { return l.pings(host) })
	// --8<-- [end:proves]
}

// lab has the test's Docker resources, whose names all start with prefix, and the addresses of the
// nodes' chalkd on the host.
type lab struct {
	t      *testing.T
	dir    string
	prefix string
	addrs  map[string]string
}

func (l *lab) container(node string) string { return l.prefix + "-" + node }

// networks creates the management network, on which the nodes' ports are published, and the LAN.
// The LAN is an internal IPv6 network whose bridge gets an address that no node uses.
func (l *lab) networks() {
	mgmt, lan := l.prefix+"-mgmt", l.prefix+"-lan"
	docker(l.t, "network", "create", mgmt)
	l.t.Cleanup(func() { quiet("network", "rm", mgmt) })
	docker(l.t, "network", "create", "--ipv6", "--internal", "--subnet", "2001:db8:1::/64", "--gateway", "2001:db8:1::ffff", lan)
	l.t.Cleanup(func() { quiet("network", "rm", lan) })
}

// create writes the node's state into a volume and creates its unprivileged container. eth0 is on
// the management network and eth1 on the LAN, with the node's address there.
func (l *lab) create(node, tag string) {
	t := l.t
	state := filepath.Join(t.TempDir(), node)
	if out, err := l.chalkctl("node", "state", node, "--out", state); err != nil || !strings.Contains(out, node+": wrote an installed state") {
		t.Fatalf("node state %s: %v", node, err)
	}
	name := l.container(node)
	stateVolume, varVolume := name+"-state", name+"-var"
	for _, v := range []string{stateVolume, varVolume} {
		docker(t, "volume", "create", v)
		t.Cleanup(func() { quiet("volume", "rm", "-f", v) })
	}
	// The node's own container has a read-only root, so docker cp writes the state into the volume
	// through a separate container. The files belong to root, which owns STATE in the container.
	copier := name + "-copy"
	docker(t, "create", "--name", copier, "-v", stateVolume+":/state", tag)
	t.Cleanup(func() { quiet("rm", "-f", copier) })
	docker(t, "cp", state+"/.", copier+":/state")
	docker(t, "rm", copier)
	// --8<-- [start:create]
	docker(t, "create", "--name", name, "--hostname", node, "--cgroupns=private", "--tty", "--read-only",
		"--cap-add", "SYS_ADMIN", "--cap-add", "NET_ADMIN", "--device", "/dev/net/tun",
		// On hosts with AppArmor, such as CI's Ubuntu runners, Docker's profile denies the mounts
		// of container-init and systemd. On other hosts, the option has no effect.
		"--security-opt", "apparmor=unconfined",
		"--tmpfs", "/run:nosuid,nodev,noexec", "--tmpfs", "/tmp:nosuid,nodev,noexec",
		"-v", stateVolume+":/state", "-v", varVolume+":/var",
		"--network", "name="+l.prefix+"-mgmt",
		"--network", "name="+l.prefix+"-lan,ip6="+lanAddresses[node]+",driver-opt=com.docker.network.endpoint.ifname=eth1",
		"-p", "127.0.0.1::50000", tag)
	// --8<-- [end:create]
	t.Cleanup(func() { quiet("rm", "-f", name) })
}

// chalkctl runs chalkctl with the cluster files, the test's secrets and the nodes' addresses.
func (l *lab) chalkctl(args ...string) (string, error) {
	l.t.Helper()
	return labtest.Chalkctl(l.t, l.args(args)...)
}

func (l *lab) args(args []string) []string {
	args = append(args, "--file", filepath.Join(l.dir, "chalkos.yaml"), "--secrets", os.Getenv("CHALKLAB_SECRETS"))
	for n, a := range l.addrs {
		args = append(args, "--address", n+"="+a)
	}
	return args
}

// status returns the output of chalkctl status for the node. It is not logged, because the waits
// call it often.
func (l *lab) status(node string) string {
	out, _ := exec.Command(os.Getenv("CHALKLAB_CHALKCTL"), l.args([]string{"status", node})...).CombinedOutput()
	return string(out)
}

// waitHealthy waits until the node's status is healthy, that is, every unit has started and the
// node runs its config.
func (l *lab) waitHealthy(node string) {
	l.t.Helper()
	l.wait(node+" is healthy", node, func(s string) bool { return strings.HasPrefix(s, node+": healthy") })
}

// waitVRRP waits until the node runs the LAN's virtual router with the given state and priority.
func (l *lab) waitVRRP(node, state string, priority int) {
	l.t.Helper()
	line := regexp.MustCompile(fmt.Sprintf(`(?m)^\s+eth1\s+1\s+ipv6\s+%s\s+%d$`, state, priority))
	l.wait(fmt.Sprintf("%s runs the virtual router as %s", node, state), node, line.MatchString)
}

// wait waits until holds returns true for the node's status. If it never does, the last status is
// logged.
func (l *lab) wait(what, node string, holds func(string) bool) {
	l.t.Helper()
	var last string
	held := false
	defer func() {
		if !held {
			l.t.Logf("the status of %s reads\n%s", node, last)
		}
	}()
	testwait.Eventually(l.t, what, func() bool {
		last = l.status(node)
		return holds(last)
	})
	held = true
}

// protoDown reports whether the node's device is held down, according to chalkctl node diag links.
func (l *lab) protoDown(node, device string) bool {
	l.t.Helper()
	out, err := l.chalkctl("node", "diag", node, "links")
	if err != nil {
		l.t.Fatalf("links of %s: %v", node, err)
	}
	var links []struct {
		Name      string `json:"ifname"`
		ProtoDown bool   `json:"proto_down"`
	}
	if err := json.Unmarshal([]byte(out), &links); err != nil {
		l.t.Fatalf("links of %s: %v", node, err)
	}
	for _, link := range links {
		if link.Name == device {
			return link.ProtoDown
		}
	}
	l.t.Fatalf("%s has no device %s", node, device)
	return false
}

// ping makes the client ping the IPv4 address v4 through its address in 64:ff9b::/96 and expects
// every reply.
func (l *lab) ping(v4 string) {
	l.t.Helper()
	if !l.pings(v4) {
		l.t.Errorf("the client's ping of 64:ff9b::%s lost replies", v4)
	}
}

// pings reports whether the client got replies to all three pings of the IPv4 address v4 through
// its address in 64:ff9b::/96.
func (l *lab) pings(v4 string) bool {
	l.t.Helper()
	out, err := l.chalkctl("node", "diag", "client", "ping", "address=64:ff9b::"+v4, "count=3")
	return err == nil && strings.Contains(out, " 0% packet loss")
}

// load pipes the output of the program stream into docker load and returns the image's name and
// tag.
func load(t *testing.T, stream string) string {
	t.Helper()
	cmd := exec.Command(stream)
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	load := exec.Command("docker", "load")
	load.Stdin = pipe
	out, err := load.CombinedOutput()
	// If docker load read nothing, the program is still blocked on the pipe.
	pipe.Close()
	if werr := cmd.Wait(); err != nil || werr != nil {
		t.Fatalf("docker load: %v, %v: %s", err, werr, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	tag, ok := strings.CutPrefix(lines[len(lines)-1], "Loaded image: ")
	if !ok {
		t.Fatalf("docker load printed %q", out)
	}
	t.Cleanup(func() { quiet("rmi", tag) })
	return tag
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// quiet runs docker for a cleanup. A failure leaves something behind but does not fail the test.
func quiet(args ...string) { _ = exec.Command("docker", args...).Run() }

func randomHex(t *testing.T) string {
	t.Helper()
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}
