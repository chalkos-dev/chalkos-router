package derive

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// input returns a renderer's input. byKind maps each kind to its documents' specs in JSON, by name.
func input(t *testing.T, byKind map[string]map[string]string) Input {
	t.Helper()
	in := Input{Documents: map[string][]any{}}
	for kind, specs := range byKind {
		for name, spec := range specs {
			var s any
			if err := json.Unmarshal([]byte(spec), &s); err != nil {
				t.Fatalf("%s %s: %v", kind, name, err)
			}
			in.Documents[kind] = append(in.Documents[kind], map[string]any{"kind": kind, "metadata": map[string]any{"name": name}, "spec": s})
		}
	}
	return in
}

// peer returns the spec of a BGPPeer with an external AS that exchanges IPv6 routes. more adds
// fields in JSON.
func peer(more string) string {
	return `{"remoteAS": "external", "families": {"ipv6": {}}, ` + more + `}`
}

// A peer's sessions are its address, its interface or the links its globs match, named as in bgpd.
// A peer with a listen range has no sessions.
func TestSessions(t *testing.T) {
	m, err := Build(input(t, map[string]map[string]string{
		"Network": {"10-eth": `{"match": {"name": "eth0 eth1"}}`, "20-swp": `{"match": {"name": "swp1"}}`, "30-swp": `{"match": {"name": "swp*"}}`},
		"BGPPeer": {
			"a": peer(`"address": "2001:DB8::1"`),
			"b": peer(`"interface": "eth0"`),
			"c": peer(`"interfaces": ["eth1*", "swp*"]`),
			"l": peer(`"listen": {"range": "2001:db8:1::/64"}`),
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Session{
		"a": {{Neighbour: "2001:db8::1"}},
		"b": {{Neighbour: "eth0", OnLink: true}},
		"c": {{Neighbour: "eth1", OnLink: true}, {Neighbour: "swp1", OnLink: true}},
		"l": nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Sessions() = %v, want %v", got, want)
	}
}

// Two peers with the same session and overlapping listen ranges are refused. Values that frr.conf
// and the firewall would read as syntax are internal errors.
func TestSessionRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		docs map[string]map[string]string
		want string
	}{
		"two peers of one session": {map[string]map[string]string{"BGPPeer": {"a": peer(`"interface": "eth1"`), "b": peer(`"interface": "eth1"`)}},
			"both name eth1 in the VRF default; give each session one peer"},
		"listen ranges that overlap": {map[string]map[string]string{"BGPPeer": {"a": peer(`"listen": {"range": "2001:db8:1::/64"}`), "b": peer(`"listen": {"range": "2001:db8:1::/48"}`)}},
			"spec.listen.range: the listen range"},
		"a link that reads as an address": {map[string]map[string]string{"BGPPeer": {"a": peer(`"interfaces": ["*"]`)}, "Network": {"n": `{"match": {"name": "192.0.2.10"}}`}},
			`BGPPeer/a: spec.interfaces[0]: interface "192.0.2.10" is an address, which FRR cannot tell from a neighbour's`},
		// Values that frr.conf and the firewall write unquoted.
		"an address that adds an argument": {map[string]map[string]string{"BGPPeer": {"a": peer(`"address": "192.0.2.9 remote-as 64999"`)}},
			`internal error: BGPPeer a: `},
		"an interface that adds a command": {map[string]map[string]string{"BGPPeer": {"a": peer(`"interface": "eth1\n neighbor 192.0.2.9 remote-as 64999"`)}},
			`internal error: BGPPeer a: interface "eth1\n neighbor 192.0.2.9 remote-as 64999" is no interface name`},
		"interfaces that add a command": {map[string]map[string]string{"BGPPeer": {"a": peer(`"interfaces": ["eth1 remote-as 64999"]`)}},
			`internal error: BGPPeer a: interfaces: "eth1 remote-as 64999" is no interface name or glob`},
		"a peer of nothing": {map[string]map[string]string{"BGPPeer": {"a": `{"remoteAS": "external", "families": {"ipv6": {}}}`}},
			"internal error: BGPPeer a: interfaces names no interface"},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := Build(input(t, c.docs))
			if err == nil {
				_, err = m.Sessions()
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
		})
	}
}
