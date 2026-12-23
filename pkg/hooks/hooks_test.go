package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// recording returns a vtysh answer of FRR 10.7 from the recordings in pkg/frr/status.
func recording(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "frr", "status", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// call runs a hook of h with args through the hook protocol, like chalkd does, and returns its
// answer.
func call(t *testing.T, h *Hooks, name string, args map[string]any) *hookv1.RunResponse {
	t.Helper()
	a, err := structpb.NewStruct(args)
	if err != nil {
		t.Fatal(err)
	}
	req, err := protojson.Marshal(&hookv1.ProgramRequest{ApiVersion: hook.APIVersion, Method: hookv1.ProgramRequest_METHOD_RUN, Self: "r1",
		Run: &hookv1.RunRequest{Hook: name, Args: a, Attempt: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if status := hook.ServeIO(context.Background(), bytes.NewReader(req), &out, &errOut, h.Handlers()...); status != 0 {
		t.Fatalf("%s exited %d: %s", name, status, errOut.String())
	}
	var resp hookv1.ProgramResponse
	if err := protojson.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.GetRun()
}

// fabric returns a router whose vtysh answers with the sessions of an edge: an established one on
// eth1, an idle one on eth2 and an active transit peer.
func fabric(t *testing.T) *Hooks {
	run := &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: recording(t, "neighbors.json")}}}
	return New(Options{Run: run, Vtysh: "/frr/vtysh"})
}

// The status shows the sessions in a table and is a problem while one is down. A router without FRR
// shows no block. If FRR does not answer, the status says so.
func TestStatus(t *testing.T) {
	r := call(t, fabric(t), "status", nil)
	s, err := display.Decode(r.GetFacts().AsMap())
	if err != nil || r.GetResult() != hookv1.RunResponse_RESULT_OK || len(s.Blocks) != 1 {
		t.Fatalf("status = %v, %v", r, err)
	}
	b := s.Blocks[0]
	if b.Line != "bgp:" || !b.Problem || len(b.Table.Rows) != 4 ||
		!reflect.DeepEqual(b.Table.Rows[0], []string{"default", "fabric", "eth1", "Established", "1h2m3s", "1", "2", "up"}) ||
		!reflect.DeepEqual(b.Table.Rows[1], []string{"default", "fabric", "eth2", "Idle", "-", "0", "0", "down"}) {
		t.Errorf("bgp block = %+v", b)
	}

	plain := call(t, New(Options{}), "status", nil)
	if s, _ := display.Decode(plain.GetFacts().AsMap()); len(s.Blocks) != 0 {
		t.Errorf("status without FRR = %+v", s)
	}

	down := New(Options{Run: &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/frr/vtysh", Err: errors.New("bgpd is not running")}}}, Vtysh: "/frr/vtysh", OSPF: true})
	s, _ = display.Decode(call(t, down, "status", nil).GetFacts().AsMap())
	if len(s.Blocks) != 2 || !s.Blocks[0].Problem || s.Blocks[0].Line != "bgp: unknown: bgpd is not running" ||
		!s.Blocks[1].Problem || s.Blocks[1].Line != "ospf: unknown: bgpd is not running" {
		t.Errorf("status without bgpd = %+v", s)
	}
}

// ospfRouter returns a router whose vtysh answers with the OSPF neighbours recorded in the frr VM
// check, in the default VRF and in tenant. The router has a VRF device for tenant. down sets the
// state of the default VRF's OSPFv3 neighbour.
func ospfRouter(t *testing.T, down string) *Hooks {
	v6 := recording(t, "ospf6-neighbors-default.json")
	if down != "" {
		v6 = strings.Replace(v6, `"state":"Full"`, `"state":"`+down+`"`, 1)
	}
	run := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: "{}"},
		{Prefix: "/frr/vtysh -c show ip ospf vrf all neighbor json", Out: recording(t, "ospf-neighbors.json")},
		{Prefix: "/frr/vtysh -c show ipv6 ospf6 vrf default neighbor json", Out: v6},
		{Prefix: "/frr/vtysh -c show ipv6 ospf6 vrf tenant neighbor json", Out: recording(t, "ospf6-neighbors-tenant.json")},
	}}
	links := func() ([]kernel.Link, error) {
		return []kernel.Link{{Name: "lo"}, {Name: "tenant", Kind: "vrf", Table: 100}, {Name: "veth2", Kind: "veth"}}, nil
	}
	return New(Options{Run: run, Vtysh: "/frr/vtysh", OSPF: true, Links: links, Systemctl: "/bin/systemctl", Marker: filepath.Join(t.TempDir(), "bgp-shutdown")})
}

// The status shows the OSPF neighbours of each VRF and family and is a problem while one is neither
// Full nor 2-Way. While there is such a neighbour, routing waits and peer-carries denies.
func TestOSPFNeighbours(t *testing.T) {
	s, err := display.Decode(call(t, ospfRouter(t, ""), "status", nil).GetFacts().AsMap())
	want := [][]string{
		{"default", "ipv4", "192.0.2.2", "veth0", "Full"},
		{"default", "ipv6", "192.0.2.2", "veth0", "Full"},
		{"tenant", "ipv4", "192.0.2.2", "veth2", "Full"},
		{"tenant", "ipv6", "192.0.2.2", "veth2", "Full"},
	}
	if err != nil || len(s.Blocks) != 1 || s.Blocks[0].Line != "ospf:" || s.Blocks[0].Problem || !reflect.DeepEqual(s.Blocks[0].Table.Rows, want) {
		t.Errorf("status = %+v, %v", s, err)
	}
	// If the image's FRR runs neither ospfd nor ospf6d, there are no OSPF neighbours, and vtysh is
	// not asked for them, which would fail.
	noOSPF := New(Options{Vtysh: "/frr/vtysh", Run: &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: "{}"},
		{Prefix: "/frr/vtysh -c show ip", Err: errors.New("ospfd is not running")},
	}}})
	if s, _ := display.Decode(call(t, noOSPF, "status", nil).GetFacts().AsMap()); len(s.Blocks) != 0 {
		t.Errorf("status without OSPF daemons = %+v", s)
	}
	if r := call(t, noOSPF, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("routing without OSPF daemons = %v", r)
	}
	if r := call(t, ospfRouter(t, "Twoway"), "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "0 BGP sessions established, 4 OSPF adjacencies up" {
		t.Errorf("routing with a 2-Way neighbour = %v", r)
	}

	h := ospfRouter(t, "ExChange")
	s, _ = display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	if len(s.Blocks) != 1 || !s.Blocks[0].Problem {
		t.Errorf("status with a neighbour in ExChange = %+v", s)
	}
	const notUp = "192.0.2.2 on veth0 (default, ipv6) ExChange"
	if r := call(t, h, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY || r.GetMessage() != "OSPF adjacencies not up: "+notUp {
		t.Errorf("routing with a neighbour in ExChange = %v", r)
	}
	if r := call(t, h, "peer-carries", map[string]any{"away": "r2"}); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != PeerDown ||
		!strings.HasSuffix(r.GetMessage(), "OSPF adjacencies not up: "+notUp) {
		t.Errorf("peer-carries with a neighbour in ExChange = %v", r)
	}
}

// The facts list each session of the router, whether established or not, and whether it ever was.
// The one on eth2 was established before BFD ended it, and transit's never was. routing returns
// RETRY while a session is down or FRR does not answer.
func TestFactsAndRouting(t *testing.T) {
	r := call(t, fabric(t), "facts", nil)
	facts := r.GetFacts().AsMap()
	peers, _ := facts["peers"].([]any)
	if r.GetResult() != hookv1.RunResponse_RESULT_OK || facts["bgp"] != true || len(peers) != 4 {
		t.Fatalf("facts = %v", r)
	}
	if first := peers[0].(map[string]any); first["node"] != "r1" || first["name"] != "fabric" || first["established"] != true {
		t.Errorf("first peer = %v", first)
	}
	if eth2, transit := peers[1].(map[string]any), peers[2].(map[string]any); eth2["everEstablished"] != true || transit["everEstablished"] != false {
		t.Errorf("eth2 = %v, transit = %v; want eth2 established before and transit never", eth2, transit)
	}
	routing := call(t, fabric(t), "routing", nil)
	if routing.GetResult() != hookv1.RunResponse_RESULT_RETRY ||
		!strings.Contains(routing.GetMessage(), "fabric (eth2) Idle") || !strings.Contains(routing.GetMessage(), "transit (203.0.113.254) Active") {
		t.Errorf("routing = %v", routing)
	}
	if r := call(t, New(Options{}), "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("routing without FRR = %v", r)
	}
	down := New(Options{Run: &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/frr/vtysh", Err: errors.New("bgpd is not running")}}}, Vtysh: "/frr/vtysh"})
	for _, name := range []string{"facts", "routing"} {
		if r := call(t, down, name, nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY {
			t.Errorf("%s without bgpd = %v", name, r)
		}
	}
}

// soleShutDown has the neighbours of a router whose only session is shut down by the config.
const soleShutDown = `{"default": {"vrfId": 0, "vrfName": "default", "203.0.113.254": {"peerGroup": "peer-transit", "adminShutDown": true,
	"bgpState": "Idle", "connectionsEstablished": 1}}}`

// A session that the config shuts down is down on purpose. The router still routes and carries the
// routes for another one. The status shows the session as shutdown without a problem. The facts
// mark it, so that the cluster's health does not wait for it although it was established before.
func TestShutDownPeer(t *testing.T) {
	run := &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: recording(t, "neighbors-shutdown.json")}}}
	h := New(Options{Run: run, Vtysh: "/frr/vtysh"})

	if r := call(t, h, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "1 BGP sessions established, 1 shut down" {
		t.Errorf("routing = %v", r)
	}
	// A router whose sessions are all shut down has no upstream, so its ready gate waits.
	alone := New(Options{Run: &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: soleShutDown}}}, Vtysh: "/frr/vtysh"})
	if r := call(t, alone, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY ||
		r.GetMessage() != "no BGP session established: transit (203.0.113.254) shutdown" {
		t.Errorf("routing with its only session shut down = %v", r)
	}
	if r := call(t, alone, "peer-carries", map[string]any{"away": "r2"}); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != PeerDown ||
		r.GetMessage() != "r1 cannot carry the routes while r2 reboots: no BGP session established: transit (203.0.113.254) shutdown" {
		t.Errorf("peer-carries with its only session shut down = %v", r)
	}
	if r := call(t, h, "peer-carries", map[string]any{"away": "r2"}); r.GetResult() != hookv1.RunResponse_RESULT_OK ||
		r.GetMessage() != "r1 carries the routes: 1 BGP sessions established, 1 shut down, 3 prefixes received" {
		t.Errorf("peer-carries = %v", r)
	}

	s, err := display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	if err != nil || len(s.Blocks) != 1 {
		t.Fatalf("status = %+v, %v", s, err)
	}
	if b := s.Blocks[0]; b.Problem || len(b.Table.Rows) != 2 ||
		!reflect.DeepEqual(b.Table.Rows[1], []string{"default", "transit", "203.0.113.254", "shutdown", "-", "0", "0", "-"}) {
		t.Errorf("bgp block = %+v", b)
	}

	peers, _ := call(t, h, "facts", nil).GetFacts().AsMap()["peers"].([]any)
	if len(peers) != 2 {
		t.Fatalf("peers = %v", peers)
	}
	if fabric, transit := peers[0].(map[string]any), peers[1].(map[string]any); fabric["shutdown"] != false ||
		transit["shutdown"] != true || transit["established"] != false || transit["everEstablished"] != true || transit["state"] != "Idle" {
		t.Errorf("fabric = %v, transit = %v; want transit shut down after it was established", fabric, transit)
	}
}

// routes lists the matching routes of the kernel, BGP's selected paths or OSPF's routes, with a row
// for each. It denies an unknown source or filter.
func TestRoutes(t *testing.T) {
	var filter kernel.Filter
	h := New(Options{
		Run: &tooltest.Runner{Rules: []tooltest.Rule{
			{Prefix: "/frr/vtysh -c show bgp ipv6 unicast detail json", Out: recording(t, "ipv6-detail.json")},
			{Prefix: "/frr/vtysh -c show bgp ipv4 unicast detail json", Out: recording(t, "ipv4-detail.json")},
		}},
		Vtysh: "/frr/vtysh",
		KernelRoutes: func(f kernel.Filter, limit int) ([]*kernel.KernelRoute, error) {
			filter = f
			return []*kernel.KernelRoute{{Destination: "::/0", Type: "unicast", Protocol: "bgp", Table: 254, Metric: 20,
				NextHops: []*kernel.NextHop{{Gateway: "fe80::1", Interface: "eth1", Weight: 1}, {Gateway: "fe80::2", Interface: "eth2", Weight: 1}}}}, nil
		},
	})
	r := call(t, h, "routes", map[string]any{"source": "kernel", "prefix": "::/0", "protocol": "bgp", "table": ""})
	rows, _ := r.GetFacts().AsMap()["routes"].([]any)
	want := map[string]any{"destination": "::/0", "type": "unicast", "protocol": "bgp", "table": "254", "metric": "20", "nextHops": "fe80::1 on eth1 (weight 1), fe80::2 on eth2 (weight 1)"}
	if r.GetResult() != hookv1.RunResponse_RESULT_OK || len(rows) != 1 || !reflect.DeepEqual(rows[0], want) || filter.Prefix().String() != "::/0" {
		t.Errorf("kernel routes = %v", r)
	}

	r = call(t, h, "routes", map[string]any{"source": "bgp", "prefix": "", "protocol": "", "table": ""})
	rows, _ = r.GetFacts().AsMap()["routes"].([]any)
	if r.GetResult() != hookv1.RunResponse_RESULT_OK || len(rows) == 0 {
		t.Fatalf("bgp routes = %v", r)
	}
	if first := rows[0].(map[string]any); first["best"] != "*" || first["prefix"] == "" {
		t.Errorf("first BGP path = %v", first)
	}

	ospf := New(Options{
		Run: &tooltest.Runner{Rules: []tooltest.Rule{
			{Prefix: "/frr/vtysh -c show ip route ospf json", Out: recording(t, "ospf-routes.json")},
			{Prefix: "/frr/vtysh -c show ipv6 route ospf6 json", Out: recording(t, "ospf6-routes.json")},
		}},
		Vtysh: "/frr/vtysh",
	})
	r = call(t, ospf, "routes", map[string]any{"source": "ospf", "prefix": "", "protocol": "", "table": ""})
	rows, _ = r.GetFacts().AsMap()["routes"].([]any)
	wantOSPF := []any{
		map[string]any{"prefix": "198.18.0.0/24", "installed": "*", "metric": "20", "nextHops": "192.0.2.2 on veth0"},
		map[string]any{"prefix": "2001:db8:18::/64", "installed": "*", "metric": "20", "nextHops": "fe80::9c5f:a0ff:fef2:99cc on veth0"},
	}
	if r.GetResult() != hookv1.RunResponse_RESULT_OK || !reflect.DeepEqual(rows, wantOSPF) {
		t.Errorf("ospf routes = %v", r)
	}
	if r := call(t, New(Options{}), "routes", map[string]any{"source": "ospf", "prefix": "", "protocol": "", "table": ""}); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "the image runs no OSPF" {
		t.Errorf("ospf routes without FRR = %v", r)
	}

	for _, args := range []map[string]any{
		{"source": "rip", "prefix": "", "protocol": "", "table": ""},
		{"source": "kernel", "prefix": "2001:db8::", "protocol": "", "table": ""},
		{"source": "kernel", "prefix": "", "protocol": "", "table": "mine"},
	} {
		if r := call(t, h, "routes", args); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != BadArgs {
			t.Errorf("routes %v = %v", args, r)
		}
	}
	if r := call(t, New(Options{}), "routes", map[string]any{"source": "bgp", "prefix": "", "protocol": "", "table": ""}); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "the image runs no BGP" {
		t.Errorf("bgp routes without FRR = %v", r)
	}
}

// upRouter returns a router whose vtysh answers with one established session. Its marker of a
// graceful shutdown is in a directory of the test.
func upRouter(t *testing.T) (*Hooks, *tooltest.Runner, string) {
	neighbors := `{"default": {"vrfId": 0, "vrfName": "default", "eth1": {"peerGroup": "peer-fabric", "bgpState": "Established", "bgpTimerUpMsec": 1000,
		"addressFamilyInfo": {"ipv6Unicast": {"acceptedPrefixCounter": 3, "sentPrefixCounter": 1}}}}}`
	run := &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: neighbors}}}
	marker := filepath.Join(t.TempDir(), "router", "bgp-shutdown")
	return New(Options{Run: run, Vtysh: "/frr/vtysh", Systemctl: "/bin/systemctl", Marker: marker}), run, marker
}

// peer-carries returns OK on a router whose sessions are up and which does not announce its own
// shutdown. It denies while a session is down or the router shuts down.
func TestPeerCarries(t *testing.T) {
	h, _, marker := upRouter(t)
	args := map[string]any{"away": "r2"}
	if r := call(t, h, "peer-carries", args); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "r1 carries the routes: 1 BGP sessions established, 3 prefixes received" {
		t.Errorf("peer-carries = %v", r)
	}
	if r := call(t, fabric(t), "peer-carries", args); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != PeerDown {
		t.Errorf("peer-carries with a session down = %v", r)
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := call(t, h, "peer-carries", args); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != ShutDown {
		t.Errorf("peer-carries while shut down = %v", r)
	}
	// After a restore whose reload failed, FRR still has the hold.
	if err := os.Rename(marker, marker+".restoring"); err != nil {
		t.Fatal(err)
	}
	if r := call(t, h, "peer-carries", args); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != ShutDown {
		t.Errorf("peer-carries while a restore is unfinished = %v", r)
	}
	if facts := call(t, h, "facts", nil).GetFacts().AsMap(); facts["shutdown"] != true {
		t.Errorf("facts while a restore is unfinished = %v", facts)
	}
	if r := call(t, New(Options{}), "peer-carries", args); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("peer-carries without FRR = %v", r)
	}
}

// bgp-shutdown writes the marker and reloads frr.service, whose fill announces the shutdown. The
// facts show it. bgp-restore removes the marker and reloads again. Without the marker it changes
// nothing.
func TestShutdownAndRestore(t *testing.T) {
	h, run, marker := upRouter(t)
	if r := call(t, h, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("bgp-shutdown = %v", r)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the marker after bgp-shutdown: %v", err)
	}
	if facts := call(t, h, "facts", nil).GetFacts().AsMap(); facts["shutdown"] != true {
		t.Errorf("facts after bgp-shutdown = %v", facts)
	}
	if r := call(t, h, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "r1 ends its graceful shutdown" {
		t.Errorf("bgp-restore = %v", r)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the marker after bgp-restore: %v", err)
	}
	if r := call(t, h, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "r1 announces no graceful shutdown" {
		t.Errorf("bgp-restore without the marker = %v", r)
	}
	var reloads int
	for _, l := range run.Calls {
		if l == "/bin/systemctl reload frr.service" {
			reloads++
		}
	}
	if reloads != 2 {
		t.Errorf("frr.service reloaded %d times, want 2: %q", reloads, run.Calls)
	}
	failing := New(Options{Run: &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/bin/systemctl", Err: errors.New("frr.service is not loaded")}}},
		Vtysh: "/frr/vtysh", Systemctl: "/bin/systemctl", Marker: filepath.Join(t.TempDir(), "bgp-shutdown")})
	if r := call(t, failing, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY {
		t.Errorf("bgp-shutdown with a failing reload = %v", r)
	}
	// After a bgp-restore whose reload failed, the next one reloads again, whether or not the
	// marker still exists.
	if r := call(t, failing, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY {
		t.Errorf("bgp-restore with a failing reload = %v", r)
	}
	if r := call(t, failing, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY {
		t.Errorf("bgp-restore after a failed reload = %v", r)
	}
	recovered := New(Options{Run: &tooltest.Runner{}, Vtysh: "/frr/vtysh", Systemctl: "/bin/systemctl", Marker: failing.o.Marker})
	if r := call(t, recovered, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "r1 ends its graceful shutdown" {
		t.Errorf("bgp-restore after a failed reload, reloading = %v", r)
	}
	if r := call(t, recovered, "bgp-restore", nil); r.GetMessage() != "r1 announces no graceful shutdown" {
		t.Errorf("bgp-restore after the restore = %v", r)
	}
}

// joolRecording returns an answer of Jool 4.1.15 from the recordings in pkg/nat64.
func joolRecording(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "nat64", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The status shows each NAT64 instance with a file in the output jool, with its sessions, bindings
// and pools. It asks jool in the instance's namespace. An instance that was removed in the meantime
// is left out. If jool fails, the status is a problem.
func TestStatusNAT64(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"edge", "gone"} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in := func(instance, args string) string {
		return "/bin/nsenter --net=/run/netns/nat64-" + instance + " /bin/jool -i " + instance + " " + args
	}
	run := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: in("edge", "stats display"), Out: joolRecording(t, "jool-stats.csv")},
		{Prefix: in("edge", "pool4 display --csv --no-headers --tcp"), Out: joolRecording(t, "jool-pool4-tcp.csv")},
		{Prefix: in("edge", "pool4 display"), Out: ""},
		{Prefix: in("gone", ""), Err: &tool.Error{Stderr: "nsenter: cannot open /run/netns/nat64-gone: No such file or directory"}},
	}}
	h := New(Options{Run: run, Jool: "/bin/jool", Nsenter: "/bin/nsenter", NAT64Dir: dir})
	s, err := display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	if err != nil || len(s.Blocks) != 1 {
		t.Fatalf("status = %+v, %v", s, err)
	}
	b := s.Blocks[0]
	if b.Line != "nat64:" || b.Problem || len(b.Table.Rows) != 1 || !reflect.DeepEqual(b.Table.Rows[0], []string{"edge", "3", "2", "41837", "0", "0"}) {
		t.Errorf("nat64 block = %+v", b.Table)
	}

	failing := New(Options{Run: &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/bin/nsenter", Err: errors.New("exit status 1")}}}, Jool: "/bin/jool", Nsenter: "/bin/nsenter", NAT64Dir: dir})
	s, _ = display.Decode(call(t, failing, "status", nil).GetFacts().AsMap())
	if len(s.Blocks) != 1 || !s.Blocks[0].Problem || !strings.HasPrefix(s.Blocks[0].Line, "nat64: unknown: ") {
		t.Errorf("status of a failing jool = %+v", s)
	}
}

// vrrpRouter returns a router whose vtysh answers with the virtual routers recorded in the frr VM
// check. The one on guest0, a link that the VM does not have, is in Initialize. The one on lan0 is
// master of both families. edit changes vrrpd's answer.
func vrrpRouter(t *testing.T, edit func(string) string) *Hooks {
	run := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: "{}"},
		{Prefix: "/frr/vtysh -c show vrrp json", Out: edit(recording(t, "vrrp.json"))},
	}}
	dir := t.TempDir()
	bootID := filepath.Join(dir, "boot_id")
	if err := os.WriteFile(bootID, []byte("boot-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Both links are in the default VRF.
	links := func() ([]kernel.Link, error) {
		return []kernel.Link{{Name: "lo"}, {Name: "guest0"}, {Name: "lan0"}}, nil
	}
	return New(Options{Run: run, Vtysh: "/frr/vtysh", VRRP: true, Links: links, Systemctl: "/bin/systemctl", Marker: filepath.Join(dir, "bgp-shutdown"),
		VRRPHold: filepath.Join(dir, "vrrp-hold"), BootID: bootID})
}

// reboot simulates a reboot of h's router: it sets a new boot ID and removes the marker of its
// graceful shutdown.
func reboot(t *testing.T, h *Hooks) {
	t.Helper()
	if err := os.WriteFile(h.o.BootID, []byte("boot-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h.o.Marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// statusOf returns h's status.
func statusOf(t *testing.T, h *Hooks) display.Status {
	t.Helper()
	s, err := display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// touch creates the empty file path.
func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// The status shows the virtual routers of each family. It is a problem while one that is not shut
// down runs neither as master nor as backup. routing then waits and peer-carries denies. A virtual
// router that is shut down for a hold is not a problem, but peer-carries still denies. The status
// reports it once there is no hold. The facts list the virtual routers.
func TestVirtualRouters(t *testing.T) {
	same := func(s string) string { return s }
	h := vrrpRouter(t, same)
	s, err := display.Decode(call(t, h, "status", nil).GetFacts().AsMap())
	want := [][]string{
		{"guest0", "2", "ipv4", "Initialize", "100"},
		{"lan0", "1", "ipv4", "Master", "200"},
		{"lan0", "1", "ipv6", "Master", "200"},
	}
	if err != nil || len(s.Blocks) != 1 || s.Blocks[0].Line != "vrrp:" || !s.Blocks[0].Problem || !reflect.DeepEqual(s.Blocks[0].Table.Rows, want) {
		t.Errorf("status = %+v, %v", s, err)
	}
	const notRunning = "2 on guest0 (ipv4) Initialize"
	if r := call(t, h, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY || r.GetMessage() != "virtual routers not running: "+notRunning {
		t.Errorf("routing with a virtual router in Initialize = %v", r)
	}
	if r := call(t, h, "peer-carries", map[string]any{"away": "r2"}); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != PeerDown ||
		!strings.HasSuffix(r.GetMessage(), "virtual routers not running: "+notRunning) {
		t.Errorf("peer-carries with a virtual router in Initialize = %v", r)
	}

	backup := vrrpRouter(t, func(s string) string { return strings.Replace(s, `"status":"Initialize"`, `"status":"Backup"`, 1) })
	if s, _ := display.Decode(call(t, backup, "status", nil).GetFacts().AsMap()); len(s.Blocks) != 1 || s.Blocks[0].Problem {
		t.Errorf("status with every virtual router running = %+v", s)
	}
	if r := call(t, backup, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "0 BGP sessions established, 3 virtual routers running" {
		t.Errorf("routing with every virtual router running = %v", r)
	}

	// vrrpd lists guest0's virtual router first.
	shut := vrrpRouter(t, func(s string) string { return strings.Replace(s, `"shutdown":false`, `"shutdown":true`, 1) })
	s, _ = display.Decode(call(t, shut, "status", nil).GetFacts().AsMap())
	if len(s.Blocks) != 1 || !s.Blocks[0].Problem || s.Blocks[0].Table.Rows[0][3] != "Initialize (shut down)" {
		t.Errorf("status with a virtual router shut down and no hold = %+v", s)
	}
	touch(t, shut.o.VRRPHold)
	if s, _ := display.Decode(call(t, shut, "status", nil).GetFacts().AsMap()); len(s.Blocks) != 1 || s.Blocks[0].Problem || s.Blocks[0].Line != "vrrp: held for an upgrade" {
		t.Errorf("status with a virtual router shut down for a hold = %+v", s)
	}
	if r := call(t, shut, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "0 BGP sessions established, 2 virtual routers running" {
		t.Errorf("routing with a virtual router shut down = %v", r)
	}
	if r := call(t, shut, "peer-carries", map[string]any{"away": "r2"}); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != ShutDown ||
		!strings.HasSuffix(r.GetMessage(), "virtual routers shut down: 2 on guest0 (ipv4)") {
		t.Errorf("peer-carries with a virtual router shut down = %v", r)
	}

	facts := call(t, h, "facts", nil).GetFacts().AsMap()
	if vrrp, _ := facts["vrrp"].([]any); len(vrrp) != 3 || !reflect.DeepEqual(vrrp[1], map[string]any{"interface": "lan0", "vrid": float64(1), "family": "ipv4", "state": "Master"}) {
		t.Errorf("facts = %v", facts)
	}
	if !reflect.DeepEqual(facts["masterOf"], []any{"1 (ipv4) 192.0.2.1", "1 (ipv6) 2001:db8:1::1"}) || !reflect.DeepEqual(facts["backupOf"], []any{}) {
		t.Errorf("facts of the master = %v", facts)
	}
	if facts := call(t, backup, "facts", nil).GetFacts().AsMap(); !reflect.DeepEqual(facts["backupOf"], []any{"2 (ipv4) 198.51.100.1"}) {
		t.Errorf("facts of the backup = %v", facts)
	}

	// The router away is master of a virtual router that no other router backs up according to the
	// facts.
	if r := call(t, backup, "peer-carries", map[string]any{"away": "r2", "masters": []any{"1 (ipv4)", "1 (ipv6)"},
		"backups": []any{[]any{}, []any{"1 (ipv6)"}}}); r.GetResult() != hookv1.RunResponse_RESULT_DENIED ||
		r.GetReason().GetReason() != PeerDown || r.GetMessage() != "no other router runs as backup the virtual routers r2 is master of: 1 (ipv4)" {
		t.Errorf("peer-carries with a virtual router no other router backs = %v", r)
	}

	if r := call(t, backup, "peer-carries", map[string]any{"away": "r2", "masters": []any{"1 (ipv4)"}, "backups": []any{[]any{"1 (ipv4)"}}}); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("peer-carries with each of away's virtual routers backed = %v", r)
	}

	// The backup of another link's gateway with the same ID does not count. One address in common is
	// enough while the routers get a change of the addresses one at a time.
	for _, tc := range []struct {
		backups []any
		denied  string
	}{
		{[]any{"1 (ipv4) 203.0.113.1"}, "1 (ipv4) 192.0.2.1, 1 (ipv4) 192.0.2.9"},
		{[]any{"1 (ipv4) 192.0.2.1"}, ""},
	} {
		r := call(t, backup, "peer-carries", map[string]any{"away": "r2", "masters": []any{"1 (ipv4) 192.0.2.1", "1 (ipv4) 192.0.2.9"}, "backups": []any{tc.backups}})
		if ok := r.GetResult() == hookv1.RunResponse_RESULT_OK; ok != (tc.denied == "") || !ok && !strings.HasSuffix(r.GetMessage(), "is master of: "+tc.denied) {
			t.Errorf("peer-carries with the backups %v = %v", tc.backups, r)
		}
	}

	// If the image's FRR does not run vrrpd, vtysh is not asked for virtual routers.
	noVRRP := New(Options{Vtysh: "/frr/vtysh", Run: &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "/frr/vtysh -c show bgp vrf all neighbors json", Out: "{}"},
		{Prefix: "/frr/vtysh -c show vrrp", Err: errors.New("vrrpd is not running")},
	}}})
	if s, _ := display.Decode(call(t, noVRRP, "status", nil).GetFacts().AsMap()); len(s.Blocks) != 0 {
		t.Errorf("status without vrrpd = %+v", s)
	}
}

// tenantSessions returns the sessions of a router with one upstream in the default VRF and one in
// the VRF tenant. The argument tenant is the state of the second; shutdown means that the config
// shuts it down.
func tenantSessions(tenant string) string {
	state := `"bgpState": "` + tenant + `"`
	if tenant == "shutdown" {
		state = `"bgpState": "Idle", "adminShutDown": true`
	}
	return `{"default": {"vrfId": 0, "vrfName": "default", "eth1": {"peerGroup": "peer-fabric", "bgpState": "Established", "connectionsEstablished": 1}},
	"tenant": {"vrfId": 5, "vrfName": "tenant", "203.0.113.254": {"peerGroup": "peer-transit", ` + state + `, "connectionsEstablished": 1}}}`
}

// A virtual router needs an upstream in its own VRF. If all sessions in that VRF are shut down, the
// router does not route, even if a session in another VRF is established. The ready gate then
// waits, so bgp-restore does not end the hold, and peer-carries denies taking over the virtual
// router. A VRF without sessions, for example with static routes, needs no upstream.
func TestUpstreamPerVRF(t *testing.T) {
	// Virtual router 1 on lan0 is in the VRF tenant, and virtual router 2 on guest0 in the default
	// VRF.
	inTenant := func(neighbors string) *Hooks {
		h := vrrpRouter(t, func(s string) string { return strings.Replace(s, `"status":"Initialize"`, `"status":"Backup"`, 1) })
		h.o.Run.(*tooltest.Runner).Rules[0].Out = neighbors
		h.o.Links = func() ([]kernel.Link, error) {
			return []kernel.Link{{Name: "lo"}, {Name: "tenant", Kind: "vrf", Table: 100}, {Name: "guest0"}, {Name: "lan0", VRF: "tenant"}}, nil
		}
		return h
	}
	const why = "no BGP session established in VRF tenant, the VRF of the virtual routers 1 on lan0 (ipv4), 1 on lan0 (ipv6): transit (203.0.113.254) shutdown"
	h := inTenant(tenantSessions("shutdown"))
	if r := call(t, h, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY || r.GetMessage() != why {
		t.Errorf("routing with the virtual router's VRF's only session shut down = %v", r)
	}
	if r := call(t, h, "peer-carries", map[string]any{"away": "r2", "masters": []any{"1 (ipv4)"}, "backups": []any{[]any{"1 (ipv4)"}}}); r.GetResult() != hookv1.RunResponse_RESULT_DENIED ||
		r.GetReason().GetReason() != PeerDown ||
		r.GetMessage() != "r1 cannot carry the routes while r2 reboots: no BGP session established in VRF tenant, the VRF of the virtual routers 1 on lan0 (ipv4): transit (203.0.113.254) shutdown" {
		t.Errorf("peer-carries of a virtual router whose VRF's only session is shut down = %v", r)
	}
	// Taking over guest0's virtual router only needs the upstream of the default VRF.
	if r := call(t, h, "peer-carries", map[string]any{"away": "r2", "masters": []any{"2 (ipv4)"}, "backups": []any{[]any{"2 (ipv4)"}}}); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("peer-carries of a virtual router of the default VRF = %v", r)
	}
	// The hold still counts as under way while the router does not route.
	if err := os.WriteFile(h.o.VRRPHold, []byte(`{"bootID":"boot-0","since":"2026-12-12T09:30:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := statusOf(t, h); len(s.Blocks) != 2 || s.Blocks[1].Problem || s.Blocks[1].Line != "vrrp: held for an upgrade since 2026-12-12T09:30:00Z" {
		t.Errorf("status with a hold of a router without an upstream in a virtual router's VRF = %+v", s)
	}

	// The VRF of a virtual router is unknown if the links cannot be listed or its link is missing.
	// It must not be treated as the default VRF, so both hooks return RETRY.
	for name, links := range map[string]func() ([]kernel.Link, error){
		"failed": func() ([]kernel.Link, error) { return nil, errors.New("list the node's network devices: interrupted") },
		"without lan0": func() ([]kernel.Link, error) {
			return []kernel.Link{{Name: "lo"}, {Name: "tenant", Kind: "vrf", Table: 100}, {Name: "guest0"}}, nil
		},
	} {
		h := inTenant(tenantSessions("shutdown"))
		h.o.Links = links
		if r := call(t, h, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY || strings.HasPrefix(r.GetMessage(), "no BGP session") {
			t.Errorf("routing with the links %s = %v", name, r)
		}
		if r := call(t, h, "peer-carries", map[string]any{"away": "r2", "masters": []any{"1 (ipv4)"}, "backups": []any{[]any{"1 (ipv4)"}}}); r.GetResult() != hookv1.RunResponse_RESULT_RETRY {
			t.Errorf("peer-carries with the links %s = %v", name, r)
		}
	}

	for _, neighbors := range []string{tenantSessions("Established"), recording(t, "neighbors-shutdown.json")} {
		h := inTenant(neighbors)
		if r := call(t, h, "routing", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
			t.Errorf("routing with %s = %v", neighbors, r)
		}
		if r := call(t, h, "peer-carries", map[string]any{"away": "r2", "masters": []any{"1 (ipv4)"}, "backups": []any{[]any{"1 (ipv4)"}}}); r.GetResult() != hookv1.RunResponse_RESULT_OK {
			t.Errorf("peer-carries with %s = %v", neighbors, r)
		}
	}
}

// bgp-shutdown also writes the VRRP hold. The reboot removes the marker but not the hold, which
// bgp-restore removes when it reloads frr.service. If the reload fails, restoring stays, so the
// next bgp-restore reloads again.
func TestVRRPHold(t *testing.T) {
	h := vrrpRouter(t, func(s string) string { return s })
	if r := call(t, h, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK ||
		r.GetMessage() != "r1 announces a graceful shutdown of its BGP sessions and shuts its virtual routers down" {
		t.Fatalf("bgp-shutdown = %v", r)
	}
	for _, f := range []string{h.o.Marker, h.o.VRRPHold} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s after bgp-shutdown: %v", f, err)
		}
	}
	// The hold records the boot in which it began.
	data, err := os.ReadFile(h.o.VRRPHold)
	if err != nil {
		t.Fatal(err)
	}
	var o hold
	if err := json.Unmarshal(data, &o); err != nil || o.BootID != "boot-1" || o.Since.IsZero() {
		t.Errorf("the hold = %s, %v", data, err)
	}
	reboot(t, h)
	failing := New(Options{Run: &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/bin/systemctl", Err: errors.New("frr.service failed")}}},
		Vtysh: "/frr/vtysh", VRRP: true, Systemctl: "/bin/systemctl", Marker: h.o.Marker, VRRPHold: h.o.VRRPHold})
	if r := call(t, failing, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_RETRY {
		t.Errorf("bgp-restore with a failing reload = %v", r)
	}
	if _, err := os.Stat(h.o.Marker + ".restoring"); err != nil {
		t.Errorf("restoring after a failed reload: %v", err)
	}
	if r := call(t, h, "bgp-restore", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "r1 ends its graceful shutdown" {
		t.Errorf("bgp-restore = %v", r)
	}
	for _, f := range []string{h.o.VRRPHold, h.o.Marker + ".restoring"} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after bgp-restore: %v", f, err)
		}
	}
}

// The status shows the VRRP hold while there is one. A hold is under way if it began in the running
// boot or if the router does not route yet. If the router has rebooted since the hold began and
// routes, the hold is a problem: bgp-restore only waits for that, so the run was probably
// abandoned. A failed reload at the end of a hold is a problem too.
func TestHoldStatus(t *testing.T) {
	const since = "2026-12-12T09:30:00Z"
	writeHold := func(h *Hooks, boot string) {
		t.Helper()
		if err := os.WriteFile(h.o.VRRPHold, []byte(`{"bootID":"`+boot+`","since":"`+since+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	running := func(s string) string { return strings.Replace(s, `"status":"Initialize"`, `"status":"Backup"`, 1) }

	h := vrrpRouter(t, running)
	if s := statusOf(t, h); len(s.Blocks) != 1 || s.Blocks[0].Line != "vrrp:" || s.Blocks[0].Problem {
		t.Errorf("status without a hold = %+v", s)
	}
	writeHold(h, "boot-1")
	if s := statusOf(t, h); len(s.Blocks) != 1 || s.Blocks[0].Line != "vrrp: held for an upgrade since "+since || s.Blocks[0].Problem {
		t.Errorf("status with a hold of the running boot = %+v", s)
	}
	writeHold(h, "boot-0")
	const left = "vrrp: held since " + since + " though r1 rebooted and routes; if no upgrade run is under way release it with chalkctl router release-hold --node r1"
	if s := statusOf(t, h); len(s.Blocks) != 1 || s.Blocks[0].Line != left || !s.Blocks[0].Problem || len(s.Blocks[0].Table.Rows) != 3 {
		t.Errorf("status with a hold left behind = %+v", s)
	}

	// With guest0's virtual router in Initialize, the router does not route yet, as at the ready
	// gate.
	waiting := vrrpRouter(t, func(s string) string { return s })
	writeHold(waiting, "boot-0")
	if s := statusOf(t, waiting); len(s.Blocks) != 1 || s.Blocks[0].Line != "vrrp: held for an upgrade since "+since {
		t.Errorf("status with a hold of a router that does not route = %+v", s)
	}

	// The router routes although one session is shut down, because another is established. The
	// ready gate decides the same way, so a hold that was left behind is still a problem.
	// release-hold counts the shut-down session as down, so the line says how to release the hold.
	mixed := vrrpRouter(t, running)
	mixed.o.Run.(*tooltest.Runner).Rules[0].Out = recording(t, "neighbors-shutdown.json")
	writeHold(mixed, "boot-0")
	const leftShutDown = "vrrp: held since " + since + " though r1 rebooted and routes; if no upgrade run is under way, release-hold counts the shut-down BGP sessions transit (203.0.113.254) as down: " +
		"bring them up with shutdown: false, or check the upstream of the gateway the hold keeps and release it with chalkctl router release-hold --node r1 --force"
	if s := statusOf(t, mixed); len(s.Blocks) != 2 || s.Blocks[1].Line != leftShutDown || !s.Blocks[1].Problem {
		t.Errorf("status with a hold left behind and a shut-down session = %+v", s)
	}

	// Without virtual routers, the hold has its own block.
	none := vrrpRouter(t, func(string) string { return "[]" })
	writeHold(none, "boot-0")
	if s := statusOf(t, none); len(s.Blocks) != 1 || s.Blocks[0].Line != left || !s.Blocks[0].Problem || s.Blocks[0].Table != nil {
		t.Errorf("status with a hold and no virtual routers = %+v", s)
	}

	touch(t, h.o.Marker+".restoring")
	s := statusOf(t, h)
	if len(s.Blocks) != 2 || !s.Blocks[1].Problem ||
		s.Blocks[1].Line != "hold: the reload of frr.service that ends it failed; release it with chalkctl router release-hold --node r1" {
		t.Errorf("status with a failed end = %+v", s)
	}
}

// Once the router routes, release-hold ends the hold of an abandoned run like bgp-restore does. It
// removes the VRRP hold, the marker and the file of a failed end, and reloads frr.service. Without
// a hold it changes and reloads nothing.
func TestReleaseHold(t *testing.T) {
	h := vrrpRouter(t, func(s string) string { return strings.Replace(s, `"status":"Initialize"`, `"status":"Backup"`, 1) })
	if r := call(t, h, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("bgp-shutdown = %v", r)
	}
	reboot(t, h)
	touch(t, h.o.Marker+".restoring")
	run := h.o.Run.(*tooltest.Runner)
	run.ResetCalls()
	if r := call(t, h, "release-hold", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK ||
		r.GetMessage() != "r1 released its hold: it announces no graceful shutdown, and its virtual routers run again" {
		t.Errorf("release-hold = %v", r)
	}
	if !slices.Contains(run.Calls, "/bin/systemctl reload frr.service") {
		t.Errorf("release-hold ran %v, no reload of frr.service", run.Calls)
	}
	for _, f := range []string{h.o.VRRPHold, h.o.Marker, h.o.Marker + ".restoring"} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after release-hold: %v", f, err)
		}
	}
	run.ResetCalls()
	if r := call(t, h, "release-hold", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK || r.GetMessage() != "r1 holds nothing" || len(run.Calls) != 0 {
		t.Errorf("release-hold without a hold = %v, ran %v", r, run.Calls)
	}

	// Before the reboot, it also ends the graceful shutdown.
	if r := call(t, h, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("bgp-shutdown = %v", r)
	}
	if r := call(t, h, "release-hold", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("release-hold before the reboot = %v", r)
	}
	for _, f := range []string{h.o.VRRPHold, h.o.Marker} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after release-hold before the reboot: %v", f, err)
		}
	}
}

// release-hold counts a shut-down session as down, because an established session elsewhere, for
// example in another VRF, may not be an upstream for the gateway that the hold keeps. Unless
// forced, it denies with PEER_DOWN, even if another session is established.
func TestReleaseHoldWithShutDownSessions(t *testing.T) {
	held := func(neighbors string) *Hooks {
		h := vrrpRouter(t, func(s string) string { return strings.Replace(s, `"status":"Initialize"`, `"status":"Backup"`, 1) })
		h.o.Run.(*tooltest.Runner).Rules[0].Out = neighbors
		if r := call(t, h, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
			t.Fatalf("bgp-shutdown = %v", r)
		}
		reboot(t, h)
		return h
	}
	h := held(soleShutDown)
	if r := call(t, h, "release-hold", nil); r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != PeerDown ||
		r.GetMessage() != "r1 does not route yet, so its virtual routers stay held: BGP sessions not established: transit (203.0.113.254) shutdown; release it anyway with force" {
		t.Errorf("release-hold with its only session shut down = %v", r)
	}
	if _, err := os.Stat(h.o.VRRPHold); err != nil {
		t.Errorf("release-hold denied, yet the hold: %v", err)
	}
	if r := call(t, h, "release-hold", map[string]any{"force": true}); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Errorf("release-hold forced = %v", r)
	}
	if r := call(t, held(recording(t, "neighbors-shutdown.json")), "release-hold", nil); r.GetResult() != hookv1.RunResponse_RESULT_DENIED ||
		r.GetReason().GetReason() != PeerDown || !strings.Contains(r.GetMessage(), "transit (203.0.113.254) shutdown") {
		t.Errorf("release-hold with one session established beside a shut-down one = %v", r)
	}
}

// release-hold requires that the router routes, like a run's ready gate before bgp-restore. Unless
// forced, it denies with PEER_DOWN and keeps the hold while a virtual router is down.
func TestReleaseHoldWaitsForRouting(t *testing.T) {
	// guest0's virtual router is in Initialize.
	h := vrrpRouter(t, func(s string) string { return s })
	if r := call(t, h, "bgp-shutdown", nil); r.GetResult() != hookv1.RunResponse_RESULT_OK {
		t.Fatalf("bgp-shutdown = %v", r)
	}
	reboot(t, h)
	run := h.o.Run.(*tooltest.Runner)
	run.ResetCalls()
	r := call(t, h, "release-hold", nil)
	if r.GetResult() != hookv1.RunResponse_RESULT_DENIED || r.GetReason().GetReason() != PeerDown ||
		r.GetMessage() != "r1 does not route yet, so its virtual routers stay held: virtual routers not running: 2 on guest0 (ipv4) Initialize; release it anyway with force" {
		t.Errorf("release-hold while the router does not route = %v", r)
	}
	if _, err := os.Stat(h.o.VRRPHold); err != nil || slices.Contains(run.Calls, "/bin/systemctl reload frr.service") {
		t.Errorf("release-hold denied, yet the hold: %v, ran %v", err, run.Calls)
	}
	if r := call(t, h, "release-hold", map[string]any{"force": true}); r.GetResult() != hookv1.RunResponse_RESULT_OK ||
		r.GetMessage() != "r1 released its hold: it announces no graceful shutdown, and its virtual routers run again" {
		t.Errorf("release-hold forced = %v", r)
	}
	if _, err := os.Stat(h.o.VRRPHold); !errors.Is(err, os.ErrNotExist) || !slices.Contains(run.Calls, "/bin/systemctl reload frr.service") {
		t.Errorf("release-hold forced left the hold: %v, ran %v", err, run.Calls)
	}
}
