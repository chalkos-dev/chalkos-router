package hooks

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// keaServer answers each connection to the control socket at path with answer. If answer is empty,
// it sends nothing.
func keaServer(t *testing.T, path, answer string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 256)
				_, _ = conn.Read(buf)
				_, _ = io.WriteString(conn, answer)
			}()
		}
	}()
}

// writeFile writes content to dir/name.
func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The status shows each subnet of the configs in the output kea with its leased addresses and
// delegated prefixes. The default VRF's server comes first, and DHCPv4 before DHCPv6. A server that
// does not answer is a problem, and the counts of its subnets are unknown.
func TestStatusDHCP(t *testing.T) {
	kea, run := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(run, "kea"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, kea, "kea-dhcp4.json", `{"Dhcp4": {"subnet4": [{"id": 3221225984, "subnet": "192.0.2.0/24", "user-context": {"name": "office"}}]}}`)
	writeFile(t, kea, "kea-dhcp6-access.json", `{"Dhcp6": {"subnet6": [{"id": 5, "subnet": "2001:db8:2::/64", "user-context": {"name": "customers"}}]}}`)
	writeFile(t, kea, "kea-dhcp4-guest.json", `{"Dhcp4": {"subnet4": [{"id": 7, "subnet": "198.51.100.0/24", "user-context": {"name": "guests"}}]}}`)
	keaServer(t, filepath.Join(run, "kea", "dhcp4.sock"), `{"result": 0, "arguments": {"subnet[3221225984].assigned-addresses": [[2, "2026-12-06 10:00:00.000000"]], "subnet[3221225984].total-addresses": [[100, "2026-12-06 10:00:00.000000"]]}}`)
	keaServer(t, filepath.Join(run, "kea", "dhcp6-access.sock"), `{"result": 0, "arguments": {"subnet[5].assigned-nas": [[0, "x"]], "subnet[5].total-nas": [[0, "x"]], "subnet[5].assigned-pds": [[1, "x"]], "subnet[5].total-pds": [[256, "x"]]}}`)
	keaServer(t, filepath.Join(run, "kea", "dhcp4-guest.sock"), "")

	h := New(Options{KeaDir: kea, RunDir: run})
	s, err := display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	if err != nil || len(s.Blocks) != 1 {
		t.Fatalf("status = %+v, %v", s, err)
	}
	b := s.Blocks[0]
	want := [][]string{
		{"default", "ipv4", "office", "192.0.2.0/24", "2/100", "-"},
		{"guest", "ipv4", "guests", "198.51.100.0/24", "unknown", "unknown"},
		{"access", "ipv6", "customers", "2001:db8:2::/64", "0/0", "1/256"},
	}
	if b.Line != "dhcp:" || !b.Problem || b.Table == nil || !reflect.DeepEqual(b.Table.Columns, []string{"VRF", "FAMILY", "SUBNET", "RANGE", "LEASED", "DELEGATED"}) || !reflect.DeepEqual(b.Table.Rows, want) {
		t.Errorf("dhcp block = %+v %+v, want rows %q", b, b.Table, want)
	}

	if s, _ := display.Decode(call(t, New(Options{}), "status", nil).GetFacts().AsMap()); len(s.Blocks) != 0 {
		t.Errorf("an image without DHCP shows %+v", s)
	}
}

// A server whose gate is closed, for example on the backup of a virtual router, has no socket. It
// is shown as standby, which is not a problem.
func TestStatusDHCPStandby(t *testing.T) {
	kea, run, netDir := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, kea, "kea-dhcp4.json", `{"Dhcp4": {"subnet4": [{"id": 1, "subnet": "192.0.2.0/24", "user-context": {"name": "office"}}]}}`)
	writeFile(t, kea, "kea-dhcp4.vrrp", "vrrp4-1\n")
	if err := os.Mkdir(filepath.Join(netDir, "vrrp4-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(netDir, "vrrp4-1"), "proto_down", "1\n")
	writeFile(t, filepath.Join(netDir, "vrrp4-1"), "flags", "0x1003\n")
	s, err := display.Decode(call(t, New(Options{KeaDir: kea, RunDir: run, NetDir: netDir}), "status", nil).GetFacts().AsMap())
	if err != nil || len(s.Blocks) != 1 || s.Blocks[0].Problem ||
		!reflect.DeepEqual(s.Blocks[0].Table.Rows, [][]string{{"default", "ipv4", "office", "192.0.2.0/24", "standby", "-"}}) {
		t.Errorf("status = %+v, %v", s, err)
	}
}

// The status shows the relay of each VRF with a config in the output dhcp-relay, the default VRF's
// first, with the state of its unit. A relay whose unit is not active is a problem.
func TestStatusDHCPRelays(t *testing.T) {
	relays := t.TempDir()
	for _, f := range []string{"dnsmasq-relay.conf", "dnsmasq-relay-guest.conf", "other.conf"} {
		writeFile(t, relays, f, "")
	}
	run := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "/bin/systemctl show --property=ActiveState --value dnsmasq-relay.service", Out: "active\n"},
		{Prefix: "/bin/systemctl show --property=ActiveState --value dnsmasq-relay@guest.service", Out: "failed\n"},
	}}
	h := New(Options{Run: run, Systemctl: "/bin/systemctl", RelayDir: relays})
	s, err := display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	if err != nil || len(s.Blocks) != 1 {
		t.Fatalf("status = %+v, %v", s, err)
	}
	b := s.Blocks[0]
	if b.Line != "dhcp-relay:" || !b.Problem || b.Table == nil || !reflect.DeepEqual(b.Table.Rows, [][]string{{"default", "active"}, {"guest", "failed"}}) {
		t.Errorf("dhcp-relay block = %+v %+v", b, b.Table)
	}
}
