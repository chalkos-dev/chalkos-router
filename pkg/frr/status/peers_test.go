package status

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Reads the peers of show bgp vrf all neighbors json. The default VRF's sessions were recorded from
// FRR 10.7 on a fabric edge, where BFD then ended the session on eth2. The session of a tenant VRF
// on swp1 was written by hand, in the format of FRR 10.7.1 in the lab. There is one entry per
// session, sorted by VRF (default first), BGPPeer and neighbour. It has the VRF, the state, the
// uptime if established, how often the session was established, its routes of all families and its
// BFD state.
func TestParsePeers(t *testing.T) {
	peers, err := ParsePeers(readTestdata(t, "neighbors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range peers {
		got = append(got, fmt.Sprintf("%s %s %s %s up=%d conns=%d rcvd=%d sent=%d bfd=%q", p.VRF, p.Name, p.Neighbor, p.State, p.UptimeSeconds, p.Connections, p.PrefixesReceived, p.PrefixesSent, p.BFD))
	}
	want := []string{
		`default fabric eth1 Established up=3723 conns=1 rcvd=1 sent=2 bfd="up"`,
		`default fabric eth2 Idle up=0 conns=1 rcvd=0 sent=0 bfd="down"`,
		`default transit 203.0.113.254 Active up=0 conns=0 rcvd=0 sent=0 bfd=""`,
		`tenant leaves swp1 Established up=21 conns=1 rcvd=1 sent=2 bfd=""`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("peers:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A session that the config shuts down, written by hand in the format of FRR 10.7.1's
// bgp_show_peer. FRR reports it as Idle, like a failed one. It only prints adminShutDown while the
// session or its instance is shut down.
func TestParsePeersShutDown(t *testing.T) {
	peers, err := ParsePeers(readTestdata(t, "neighbors-shutdown.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) != 2 || peers[0].Name != "fabric" || peers[0].Shutdown ||
		peers[1].Name != "transit" || peers[1].State != "Idle" || !peers[1].Shutdown {
		t.Errorf("peers = %+v, want fabric up and transit shut down", peers)
	}
}

// A session that a host opened from a listen range, written by hand. FRR identifies it by the
// host's address and puts it in the range's peer group, so it belongs to the range's BGPPeer.
func TestParsePeersOfAListenRange(t *testing.T) {
	peers, err := ParsePeers(readTestdata(t, "neighbors-listen.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) != 1 || peers[0].VRF != "default" || peers[0].Name != "hosts" || peers[0].Neighbor != "2001:db8:1::5" || peers[0].State != "Established" {
		t.Errorf("peers = %v, want the session of hosts with 2001:db8:1::5", peers)
	}
}

// FRR prints an object for a VRF without sessions, and {} without any instance. A VRF's vrfId and
// vrfName are not sessions, and neither is the vrfId -1 of an instance whose VRF is missing in the
// kernel. A session that is not in a BGPPeer's peer group is left out. Output that is not JSON is
// an error.
func TestParsePeersWithout(t *testing.T) {
	for _, data := range []string{"{\n}\n", `{}`, `{"default": {"vrfId": 0, "vrfName": "default"}}`, `{"tenant": {"vrfId": -1, "vrfName": "tenant"}}`, `{"default": {"vrfId": 0, "vrfName": "default", "eth9": {"bgpState": "Idle"}}}`} {
		if peers, err := ParsePeers([]byte(data)); err != nil || len(peers) != 0 {
			t.Errorf("%s: %v, %v", data, peers, err)
		}
	}
	if _, err := ParsePeers([]byte("% Unknown command")); err == nil || !strings.Contains(err.Error(), "read FRR's BGP neighbours") {
		t.Errorf("err = %v", err)
	}
	// vtysh prints nothing while bgpd is not running.
	if _, err := ParsePeers([]byte(" \n")); err == nil || !strings.Contains(err.Error(), "bgpd did not answer") {
		t.Errorf("err of no output = %v", err)
	}

}

// FRR 10.7 shows a session's BFD status as Up, Down, Admin Down or Unknown. TestParsePeers reads
// the others.
func TestBFDState(t *testing.T) {
	for in, want := range map[string]string{"Admin Down": "admin-down", "Unknown": "unknown", "": "unknown"} {
		if got := bfdState(in); got != want {
			t.Errorf("bfdState(%q) = %q, want %q", in, got, want)
		}
	}
}
