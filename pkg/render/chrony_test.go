package render

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// A TimeServer renders an allow line per masked client range, a rate limit per client and, with
// localStratum, the local reference in orphan mode. A node without a TimeServer gets no file.
func TestChronyServer(t *testing.T) {
	timeServer := func(spec string) map[string][]any {
		return map[string][]any{"TimeServer": {routerDoc(t, "TimeServer", "ntp", spec)}}
	}
	got := renderedFile(t, []string{"chrony-server"}, inputOf(t, timeServer(`{"listen": ["2001:db8:1::1", "192.0.2.1"], "allow": ["2001:db8:1::1/64", "192.0.2.0/24"], "localStratum": 10}`)), ChronyServerFile)
	want := "# The node's TimeServer, rendered by chalkos-router render chrony-server.\n" +
		"allow 2001:db8:1::/64\n" +
		"allow 192.0.2.0/24\n" +
		"ratelimit interval 1 burst 16\n" +
		"local stratum 10 orphan\n"
	if got != want {
		t.Errorf("server.conf =\n%s\nwant\n%s", got, want)
	}
	got = renderedFile(t, []string{"chrony-server"}, inputOf(t, timeServer(`{"listen": ["2001:db8:1::1"], "allow": ["2001:db8:1::/64"], "localStratum": null}`)), ChronyServerFile)
	if want := "# The node's TimeServer, rendered by chalkos-router render chrony-server.\nallow 2001:db8:1::/64\nratelimit interval 1 burst 16\n"; got != want {
		t.Errorf("server.conf without localStratum =\n%s\nwant\n%s", got, want)
	}
	if got := renderedFiles(t, []string{"chrony-server"}, inputOf(t, map[string][]any{"TimeServer": {}})); got != "" {
		t.Errorf("files without a TimeServer = %q", got)
	}
	for spec, want := range map[string]string{
		`{"listen": ["2001:db8:1::1"], "allow": [], "localStratum": null}`:                "internal error: TimeServer ntp: allow names no range, so the firewall would accept NTP from every client",
		`{"listen": ["2001:db8:1::1"], "allow": ["2001:db8:1::/64"], "localStratum": 16}`: "internal error: TimeServer ntp: the local stratum 16 is outside 1 to 15",
	} {
		refused(t, []string{"chrony-server"}, timeServer(spec), want)
	}
	two := timeServer(`{"listen": ["2001:db8:1::1"], "allow": ["2001:db8:1::/64"], "localStratum": null}`)
	two["TimeServer"] = append(two["TimeServer"], routerDoc(t, "TimeServer", "other", `{"listen": ["2001:db8:1::1"], "allow": ["2001:db8:1::/64"], "localStratum": null}`))
	refused(t, []string{"chrony-server"}, two, "internal error: the input holds 2 TimeServer documents; a node has one")
}

// A listen address that Network documents only give to links of a VRF is refused, because chrony
// runs in the default VRF. An address that a link of the default VRF has too is accepted, and so is
// one that no Network gives a link.
func TestChronyServerListen(t *testing.T) {
	docs := func(listen string) map[string][]any {
		return map[string][]any{
			"VRF": {routerDoc(t, "VRF", "guest", `{"table": 300, "interfaces": ["eth3"]}`)},
			"Network": {
				doc(t, "Network", "10-eth0", `{"match": {"name": "eth0"}, "network": {"address": ["2001:db8:ffff::1/128", "2001:db8:3::9/64"]}}`),
				doc(t, "Network", "40-guest", `{"match": {"name": "eth3"}, "network": {"address": ["2001:db8:3::1/64", "2001:db8:3::9/64"]}}`),
			},
			"TimeServer": {routerDoc(t, "TimeServer", "ntp", `{"listen": ["2001:db8:ffff::2", "`+listen+`"], "allow": ["2001:db8::/32"], "localStratum": null}`)},
		}
	}
	for _, listen := range []string{"2001:db8:ffff::1", "2001:db8:3::9", "2001:db8:3::53"} {
		if err := ChronyServer(inputOf(t, docs(listen)), t.TempDir()); err != nil {
			t.Errorf("listen %s: %v", listen, err)
		}
	}
	refused(t, []string{"chrony-server"}, docs("2001:db8:3::1"),
		"TimeServer/ntp: spec.listen[1]: the address 2001:db8:3::1 of listen belongs to links of Network 40-guest in VRF guest alone, so the time server of VRF default never receives its queries; listen on an address of the VRF's links")
}

// A TimeServer opens NTP over UDP from its clients' ranges to the addresses it listens on, in the
// default VRF. An empty listen or allow, which would open the port further, is an internal error.
func TestTimeServerOpenings(t *testing.T) {
	got, err := timeServerOpenings([]derive.Named[derive.TimeServerSpec]{
		{Name: "ntp", Spec: derive.TimeServerSpec{Listen: addrs("2001:db8:1::1", "192.0.2.1"), Allow: ranges("2001:db8:1::1/64", "192.0.2.0/24")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []opening{{comment: "TimeServer ntp", protocol: "udp", ports: []derive.PortRange{"123"}, sources: ranges("2001:db8:1::/64", "192.0.2.0/24"), destinations: ranges("2001:db8:1::1/128", "192.0.2.1/32")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("timeServerOpenings =\n%+v\nwant\n%+v", got, want)
	}
	if lines := got[0].lines(); !reflect.DeepEqual(lines, []string{
		`ip saddr { 192.0.2.0/24 } ip daddr { 192.0.2.1/32 } udp dport { 123 } accept comment "TimeServer ntp"`,
		`ip6 saddr { 2001:db8:1::/64 } ip6 daddr { 2001:db8:1::1/128 } udp dport { 123 } accept comment "TimeServer ntp"`,
	}) {
		t.Errorf("lines = %q", lines)
	}
	if _, err := timeServerOpenings([]derive.Named[derive.TimeServerSpec]{{Name: "ntp", Spec: derive.TimeServerSpec{Allow: ranges("2001:db8:1::/64")}}}); err == nil ||
		!strings.Contains(err.Error(), "internal error: TimeServer ntp: listen names no address, so the firewall would accept NTP on every address of the router") {
		t.Errorf("err = %v", err)
	}
}

// The check gives chronyd a config with the output's directory as its confdir. It then refuses
// lines that the renderer never writes. A directory without server.conf passes.
func TestCheckChronyServer(t *testing.T) {
	out := t.TempDir()
	r := &tooltest.Runner{}
	if err := CheckChronyServer(context.Background(), r, "/bin/chronyd", out); err != nil {
		t.Fatal(err)
	}
	if len(r.Calls) != 1 || !strings.HasPrefix(r.Calls[0], "/bin/chronyd -p -f ") {
		t.Errorf("calls = %q", r.Calls)
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(out, ChronyServerFile), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("# The node's TimeServer.\nallow 2001:db8:1::/64\nratelimit interval 1 burst 16\nlocal stratum 10 orphan\n")
	if err := CheckChronyServer(context.Background(), r, "/bin/chronyd", out); err != nil {
		t.Errorf("a rendered file: %v", err)
	}
	for _, line := range []string{"allow all", "allow 10", "local stratum 16 orphan", "server 192.0.2.1"} {
		write(line + "\n")
		if err := CheckChronyServer(context.Background(), r, "/bin/chronyd", out); err == nil || err.Error() != "server.conf:1 is no allow, local or ratelimit directive of the renderer" {
			t.Errorf("%q: err = %v", line, err)
		}
	}
	failed := errors.New("exit status 1")
	r = &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/bin/chronyd -p", Err: failed}}}
	if err := CheckChronyServer(context.Background(), r, "/bin/chronyd", out); !errors.Is(err, failed) {
		t.Errorf("a failing chronyd: err = %v", err)
	}
}
