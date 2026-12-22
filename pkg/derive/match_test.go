package derive

import (
	"slices"
	"testing"
)

// The links of the Network documents are the plain names in their [Match] sections' Name=. If a
// value's first name starts with !, systemd negates all its names, so it adds no links.
func TestNetworkLinks(t *testing.T) {
	network := func(match any) Named[map[string]any] {
		return Named[map[string]any]{Name: "n", Spec: map[string]any{"match": match}}
	}
	got := networkLinks([]Named[map[string]any]{
		network(map[string]any{"name": "swp1 swp2"}),
		network([]any{map[string]any{"name": []any{"eth0", "!eth1 eth2"}}, map[string]any{"name": "swp* eth3 !eth4"}}),
		network(map[string]any{"name": "!eth5 eth6"}),
		network(map[string]any{"name": []any{"eth7", ""}}),
	})
	if want := []string{"eth0", "eth3", "swp1", "swp2"}; !slices.Equal(got, want) {
		t.Errorf("networkLinks = %v, want %v", got, want)
	}
}

// Name= matches like in systemd: words are split at spaces, tabs and line breaks, and each is a
// glob. A ! before the first word negates every word, before a later word only that one. A value of
// only whitespace discards the values before it. Words that are not interface names, such as an
// interface index, are ignored. A backslash and a [ in a bracket expression are refused, because
// fnmatch and path.Match read them differently.
func TestNameMatch(t *testing.T) {
	for _, c := range []struct {
		names   any
		matches []string
		misses  []string
	}{
		{"eth0", []string{"eth0"}, []string{"eth1", "eth00"}},
		{"eth* swp[12]", []string{"eth0", "swp2"}, []string{"swp3", "lo"}},
		{"swp[!1]", []string{"swp2", "swp!"}, []string{"swp1", "swp"}},
		{"!eth0 eth1", []string{"lo", "eth2"}, []string{"eth0", "eth1"}},
		{"eth* !eth1", []string{"eth0"}, []string{"eth1", "lo"}},
		{[]any{"eth0", "eth1"}, []string{"eth0", "eth1"}, []string{"eth2"}},
		{[]any{"eth0", "", "eth1"}, []string{"eth1"}, []string{"eth0"}},
		{[]any{"eth0", ""}, []string{"eth0", "lo"}, nil},
		{"eth0:1 eth1", []string{"eth1"}, []string{"eth0:1", "lo"}},
		{nil, []string{"eth0"}, nil},
		{[]any{"eth0", " \t "}, []string{"eth0", "lo"}, nil},
		{"eth1 eth0\veth2", []string{"eth1"}, []string{"eth0", "eth2", "eth0\veth2"}},
		{"0x1f 0b1 0o7 +5 017 08 0 eth1", []string{"eth1"}, []string{"0x1f", "0b1", "0o7", "+5", "017", "08", "0"}},
		{"-5 0x 0x100000000 eth1", []string{"-5", "0x", "0x100000000", "eth1"}, []string{"lo"}},
		{"0x7fffffff 0x80000000 eth1", []string{"0x80000000", "eth1"}, []string{"0x7fffffff"}},
		{"0b0b1 +0b1 0b+1 eth1", []string{"eth1"}, []string{"0b0b1", "+0b1", "0b+1"}},
	} {
		m, err := parseNameMatch("n", map[string]any{"match": map[string]any{"name": c.names}})
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range c.matches {
			if !m.Matches(l) {
				t.Errorf("Name=%v misses %s", c.names, l)
			}
		}
		for _, l := range c.misses {
			if m.Matches(l) {
				t.Errorf("Name=%v matches %s", c.names, l)
			}
		}
	}
	for _, name := range []string{"eth[0", `eth\0`, `eth1 eth\`, "eth[[=a=]]", "eth[[.a.]]", "eth[a[]"} {
		if _, err := parseNameMatch("n", map[string]any{"match": map[string]any{"name": name}}); err == nil {
			t.Errorf("parseNameMatch takes Name=%s", name)
		}
	}
}
