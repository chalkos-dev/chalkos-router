package frr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// goldens returns the frr.conf files in testdata by name. They are the router renderer's golden
// files for the examples none, leaf, edge and vrf, for a tracked default route and for the image
// test bgp-route-source, and FRR's own test fixtures.
func goldens(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("testdata/*.conf")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no goldens in testdata: %v", err)
	}
	texts := map[string]string{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		texts["router-"+strings.TrimSuffix(filepath.Base(p), ".conf")] = string(b)
	}
	return texts
}

func mustParse(t *testing.T, text string) *Config {
	t.Helper()
	c, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// canonical returns a config as sets: each context's key path with its lines sorted, and the
// contexts that FRR shows without lines. It leaves out empty interfaces, VRFs and the bfd node,
// because they have no effect.
func canonical(c *Config) []string {
	var out []string
	for _, ctx := range c.Contexts {
		path := strings.Join(ctx.Keys, " > ")
		switch {
		case len(ctx.Lines) > 0:
			for _, l := range ctx.Lines {
				out = append(out, path+" : "+l.Text)
			}
		case ctx.kind == routeMap || ctx.kind == bfdProfile || ctx.kind == bgp || ctx.kind == addressFamily:
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// simulate runs the plan on c like FRR would. A no command deletes a command, a context, or a
// neighbour with its config. A command replaces the one with the same slot. A community-list or
// as-path access-list refuses a value it already has and deletes an entry by its value. simulate
// uses the implementation's own rules, so it cannot detect a rule that describes FRR wrongly. The
// frr-reload check does that by reloading a real FRR.
func simulate(t *testing.T, c *Config, p Plan) {
	t.Helper()
	find := func(keys []string) *Context {
		for _, ctx := range c.Contexts {
			if slices.Equal(ctx.Keys, keys) {
				return ctx
			}
		}
		return nil
	}
	enter := func(keys []string) *Context {
		ids := []string{}
		k := root
		ctx := c.byID[""]
		for i, key := range keys {
			o, m := k.match(key)
			if o == nil || o.opens == nil {
				t.Fatalf("%q opens no context in %s", key, k.name)
			}
			ids = append(ids, o.line(key, m).slot)
			k = o.opens
			ctx = c.context(slices.Clone(keys[:i+1]), slices.Clone(ids), k)
			ctx.Keys = slices.Clone(keys[:i+1])
		}
		return ctx
	}
	forget := func(instance, n string) {
		for _, ctx := range c.Contexts {
			if len(ctx.Keys) > 0 && ctx.Keys[0] == instance {
				ctx.Lines = slices.DeleteFunc(ctx.Lines, func(l Line) bool { return l.neighbour == n })
			}
		}
	}
	for _, o := range slices.Concat(p.Remove, p.Add, p.Drop) {
		if o.Cmd == "" {
			enter(o.Keys)
			continue
		}
		if cmd, ok := strings.CutPrefix(o.Cmd, "no "); ok && find(append(slices.Clone(o.Keys), cmd)) != nil {
			whole := append(slices.Clone(o.Keys), cmd)
			c.Contexts = slices.DeleteFunc(c.Contexts, func(ctx *Context) bool {
				if len(ctx.Keys) >= len(whole) && slices.Equal(ctx.Keys[:len(whole)], whole) {
					delete(c.byID, ctx.id)
					return true
				}
				return false
			})
			continue
		}
		ctx := enter(o.Keys)
		text := o.Cmd
		del := false
		if cmd, ok := strings.CutPrefix(o.Cmd, "no "); ok {
			if r, _ := ctx.kind.match(o.Cmd); r == nil {
				text, del = cmd, true
			}
		} else if r, _ := ctx.kind.match(o.Cmd); r == nil {
			// A command whose no form is itself the line. For example, vrrp <vrid> preempt is
			// deleted by no vrrp <vrid> preempt.
			text, del = "no "+o.Cmd, true
		}
		rl, m := ctx.kind.match(text)
		if rl == nil || rl.opens != nil {
			t.Fatalf("%q is no command of %s", text, ctx.describe())
		}
		if rl.ignore {
			// The hostname that each plan sets.
			continue
		}
		l := rl.line(text, m)
		n := l.neighbour
		// FRR identifies the entries of a community-list or as-path access-list by value.
		sameValue := func(x Line) bool { return x.rule.byValue && x.list == l.list && x.value == l.value }
		if del {
			if rl.byValue {
				if !slices.ContainsFunc(ctx.Lines, sameValue) {
					t.Fatalf("deletes %q, whose value FRR's list lacks", text)
				}
				ctx.Lines = slices.DeleteFunc(ctx.Lines, sameValue)
				continue
			}
			if !ctx.has(text) {
				t.Fatalf("%s deletes %q, which FRR does not run", ctx.describe(), text)
			}
			switch rl.defines {
			case definesGroup:
				var members []string
				for _, l := range ctx.Lines {
					if l.rule.defines == definesMember && l.group == n {
						members = append(members, l.neighbour)
					}
				}
				for _, m := range append(members, n) {
					forget(ctx.Keys[0], m)
				}
			case definesMember:
				forget(ctx.Keys[0], n)
			}
			ctx.Lines = slices.DeleteFunc(ctx.Lines, func(l Line) bool { return l.Text == text })
			continue
		}
		if rl.byValue && slices.ContainsFunc(ctx.Lines, sameValue) {
			// FRR refuses a value that is already in the list, at any sequence number.
			continue
		}
		if n != "" && rl.defines == definesNothing && !slices.ContainsFunc(c.byID[instanceID(ctx.id)].Lines, func(l Line) bool {
			return l.rule.defines != definesNothing && l.neighbour == n
		}) {
			t.Fatalf("%s configures %s before it exists", ctx.describe(), n)
		}
		ctx.Lines = slices.DeleteFunc(ctx.Lines, func(x Line) bool { return x.slot == l.slot })
		ctx.Lines = append(ctx.Lines, l)
	}
}

func TestGoldensParseAndHoldNoChange(t *testing.T) {
	for name, text := range goldens(t) {
		c := mustParse(t, text)
		if p := Diff(c, mustParse(t, text)); !p.Empty() {
			t.Errorf("%s: a config differs from itself by:\n%s", name, p)
		}
	}
}

// Turns each golden file into each other one, which deletes what the target does not have.
func TestGoldenTransitions(t *testing.T) {
	texts := goldens(t)
	for from, a := range texts {
		for to, b := range texts {
			if from == to {
				continue
			}
			t.Run(from+"/"+to, func(t *testing.T) {
				running, target := mustParse(t, a), mustParse(t, b)
				p := Diff(running, target)
				simulate(t, running, p)
				if got, want := canonical(running), canonical(target); !slices.Equal(got, want) {
					t.Errorf("the plan\n%s\nleaves\n%s\nnot\n%s", p, strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
				if again := Diff(running, target); !again.Empty() {
					t.Errorf("a second plan follows:\n%s", again)
				}
			})
		}
	}
}

const base = `frr defaults traditional
hostname r1
log syslog informational
service integrated-vtysh-config
ip prefix-list pl-a seq 5 permit 192.0.2.0/24
bgp community-list standard cl-a seq 5 permit 65000:1
bgp community-list standard cl-a seq 10 permit 65000:2
bgp community-list standard cl-a seq 15 permit 65000:3
route-map rp-a permit 10
 match ip address prefix-list pl-a
exit
route-map rp-a deny 65535
exit
interface eth1
 ipv6 nd ra-lifetime 0
exit
router bgp 64512
 bgp router-id 192.0.2.1
 no bgp default ipv4-unicast
 neighbor peer-a peer-group
 neighbor peer-a remote-as 65001
 neighbor peer-a password one
 neighbor peer-a bfd
 neighbor peer-a bfd profile chalkos
 neighbor 192.0.2.2 peer-group peer-a
 neighbor peer-b peer-group
 neighbor peer-b remote-as external
 neighbor eth1 interface peer-group peer-b
 neighbor fd00::1 peer-group peer-b
 neighbor fd00::1 interface eth1
 !
 address-family ipv4 unicast
  network 192.0.2.0/24 route-map rp-a
  redistribute connected route-map rp-a
  maximum-paths 64
  maximum-paths ibgp 1
  neighbor peer-a activate
  neighbor peer-a default-originate route-map rp-a
  neighbor peer-a route-map rp-a in
 exit-address-family
 !
 address-family ipv6 unicast
  neighbor peer-b activate
 exit-address-family
exit
bfd
 profile chalkos
  receive-interval 100
 exit
exit
end
`

// edit returns base with each pair of old and new lines replaced. An empty new line deletes the old
// one.
func edit(t *testing.T, pairs ...string) string {
	t.Helper()
	lines := strings.Split(base, "\n")
	for i := 0; i < len(pairs); i += 2 {
		j := slices.Index(lines, pairs[i])
		if j < 0 {
			t.Fatalf("base has no line %q", pairs[i])
		}
		if pairs[i+1] == "" {
			lines = slices.Delete(lines, j, j+1)
		} else {
			lines[j] = pairs[i+1]
		}
	}
	return strings.Join(lines, "\n")
}

func TestPlans(t *testing.T) {
	// Every plan that changes something first sets base's hostname.
	const host = "hostname r1\n"
	for _, tc := range []struct {
		name   string
		target string
		want   string
		// prefix is set to compare only the start of the plan, when a whole instance follows.
		prefix bool
	}{{
		name: "a removed peer group takes its members and config",
		target: edit(t,
			" neighbor peer-a peer-group", "",
			" neighbor peer-a remote-as 65001", "",
			" neighbor peer-a password one", "",
			" neighbor peer-a bfd", "",
			" neighbor peer-a bfd profile chalkos", "",
			" neighbor 192.0.2.2 peer-group peer-a", "",
			"  neighbor peer-a activate", "",
			"  neighbor peer-a default-originate route-map rp-a", "",
			"  neighbor peer-a route-map rp-a in", ""),
		want: "router bgp 64512\n no neighbor peer-a peer-group\nexit\n" + host,
	}, {
		name:   "a removed member goes alone",
		target: edit(t, " neighbor eth1 interface peer-group peer-b", ""),
		want:   "router bgp 64512\n no neighbor eth1 interface peer-group peer-b\nexit\n" + host,
	}, {
		name:   "a member that moves comes back with its config",
		target: edit(t, " neighbor fd00::1 peer-group peer-b", " neighbor fd00::1 peer-group peer-a"),
		want:   "router bgp 64512\n no neighbor fd00::1 peer-group peer-b\nexit\n" + host + "router bgp 64512\n neighbor fd00::1 peer-group peer-a\n neighbor fd00::1 interface eth1\nexit\n",
	}, {
		name:   "a new password and route-map replace the old without a deletion",
		target: edit(t, " neighbor peer-a password one", " neighbor peer-a password two", "  neighbor peer-a route-map rp-a in", "  neighbor peer-a route-map rp-b in"),
		want:   host + "router bgp 64512\n neighbor peer-a password two\n address-family ipv4 unicast\n  neighbor peer-a route-map rp-b in\n exit-address-family\nexit\n",
	}, {
		name: "a renamed route-map of a network, a redistribution and a default route replaces the old",
		target: edit(t,
			"  network 192.0.2.0/24 route-map rp-a", "  network 192.0.2.0/24 route-map rp-b",
			"  redistribute connected route-map rp-a", "  redistribute connected route-map rp-b",
			"  neighbor peer-a default-originate route-map rp-a", "  neighbor peer-a default-originate route-map rp-b"),
		want: host + "router bgp 64512\n address-family ipv4 unicast\n  network 192.0.2.0/24 route-map rp-b\n  redistribute connected route-map rp-b\n" +
			"  neighbor peer-a default-originate route-map rp-b\n exit-address-family\nexit\n",
	}, {
		name:   "an added advertise-map is a new command",
		target: edit(t, "  neighbor peer-a route-map rp-a in", "  neighbor peer-a route-map rp-a in\n  neighbor peer-a advertise-map am-a-ipv4 exist-map cm-a-ipv4"),
		want:   host + "router bgp 64512\n address-family ipv4 unicast\n  neighbor peer-a advertise-map am-a-ipv4 exist-map cm-a-ipv4\n exit-address-family\nexit\n",
	}, {
		name:   "a network that loses its route-map is a new command",
		target: edit(t, "  network 192.0.2.0/24 route-map rp-a", "  network 192.0.2.0/24"),
		want: "router bgp 64512\n address-family ipv4 unicast\n  no network 192.0.2.0/24 route-map rp-a\n exit-address-family\nexit\n" +
			host + "router bgp 64512\n address-family ipv4 unicast\n  network 192.0.2.0/24\n exit-address-family\nexit\n",
	}, {
		name:   "BFD off deletes the profile before bfd",
		target: edit(t, " neighbor peer-a bfd", "", " neighbor peer-a bfd profile chalkos", ""),
		want:   "router bgp 64512\n no neighbor peer-a bfd profile chalkos\n no neighbor peer-a bfd\nexit\n" + host,
	}, {
		name:   "a removed route-map entry goes after what names it",
		target: edit(t, "route-map rp-a deny 65535", "", "exit", "", "  neighbor peer-a route-map rp-a in", ""),
		want: "router bgp 64512\n address-family ipv4 unicast\n  no neighbor peer-a route-map rp-a in\n exit-address-family\nexit\n" +
			host + "no route-map rp-a deny 65535\n",
	}, {
		name:   "a route-map entry that changes its action is entered with the new one",
		target: edit(t, "route-map rp-a deny 65535", "route-map rp-a permit 65535"),
		want:   host + "route-map rp-a permit 65535\nexit\n",
	}, {
		name:   "a prefix-list entry is replaced by its sequence number",
		target: edit(t, "ip prefix-list pl-a seq 5 permit 192.0.2.0/24", "ip prefix-list pl-a seq 5 deny 192.0.2.0/24"),
		want:   host + "ip prefix-list pl-a seq 5 deny 192.0.2.0/24\n",
	}, {
		name: "a community-list's entries that move go before the adds, as FRR keys them by value",
		target: edit(t,
			"bgp community-list standard cl-a seq 5 permit 65000:1", "bgp community-list standard cl-a seq 5 permit 65000:2",
			"bgp community-list standard cl-a seq 10 permit 65000:2", "bgp community-list standard cl-a seq 10 permit 65000:3",
			"bgp community-list standard cl-a seq 15 permit 65000:3", ""),
		want: "no bgp community-list standard cl-a seq 15 permit 65000:3\nno bgp community-list standard cl-a seq 10 permit 65000:2\n" +
			"no bgp community-list standard cl-a seq 5 permit 65000:1\n" + host +
			"bgp community-list standard cl-a seq 5 permit 65000:2\nbgp community-list standard cl-a seq 10 permit 65000:3\n",
	}, {
		name:   "a community-list's entry that stays at its sequence number stays",
		target: edit(t, "bgp community-list standard cl-a seq 15 permit 65000:3", "bgp community-list standard cl-a seq 15 permit 65000:4"),
		want:   "no bgp community-list standard cl-a seq 15 permit 65000:3\n" + host + "bgp community-list standard cl-a seq 15 permit 65000:4\n",
	}, {
		name: "a removed community-list goes last",
		target: edit(t,
			"bgp community-list standard cl-a seq 5 permit 65000:1", "",
			"bgp community-list standard cl-a seq 10 permit 65000:2", "",
			"bgp community-list standard cl-a seq 15 permit 65000:3", ""),
		want: host + "no bgp community-list standard cl-a seq 15 permit 65000:3\nno bgp community-list standard cl-a seq 10 permit 65000:2\n" +
			"no bgp community-list standard cl-a seq 5 permit 65000:1\n",
	}, {
		name:   "a removed address family's commands go one by one",
		target: edit(t, " address-family ipv6 unicast", "", "  neighbor peer-b activate", "", " exit-address-family", ""),
		want:   "router bgp 64512\n address-family ipv6 unicast\n  no neighbor peer-b activate\n exit-address-family\nexit\n" + host,
	}, {
		name:   "a default maximum-paths is FRR's own",
		target: edit(t, "  maximum-paths 64", "", "  maximum-paths ibgp 1", "  maximum-paths ibgp 64"),
		want:   "router bgp 64512\n address-family ipv4 unicast\n  no maximum-paths ibgp 1\n exit-address-family\nexit\n" + host,
	}, {
		name:   "router advertisements of bgpd go off",
		target: edit(t, " no bgp default ipv4-unicast", " no bgp default ipv4-unicast\n no bgp ipv6-auto-ra"),
		want:   host + "router bgp 64512\n no bgp ipv6-auto-ra\nexit\n",
	}, {
		name:   "routes of BGP take a source address",
		target: edit(t, "route-map rp-a deny 65535", "route-map rp-src permit 10\n set src 2001:db8::11\nexit\nipv6 protocol bgp route-map rp-src\nroute-map rp-a deny 65535"),
		// zebra accepts a protocol's route-map before the route-map exists.
		want: host + "ipv6 protocol bgp route-map rp-src\nroute-map rp-src permit 10\n set src 2001:db8::11\nexit\n",
	}, {
		name:   "a removed interface keeps its node",
		target: edit(t, " ipv6 nd ra-lifetime 0", ""),
		want:   "interface eth1\n no ipv6 nd ra-lifetime 0\nexit\n" + host,
	}, {
		name:   "the default BFD timers delete the profile's",
		target: edit(t, "  receive-interval 100", "  receive-interval 300"),
		want:   "bfd\n profile chalkos\n  no receive-interval 100\n exit\nexit\n" + host,
	}, {
		name:   "a new AS number replaces the instance",
		target: edit(t, "router bgp 64512", "router bgp 64513"),
		want:   "no router bgp 64512\n" + host + "router bgp 64513\n bgp router-id 192.0.2.1\n",
		prefix: true,
	}, {
		name:   "a new hostname alone plans nothing",
		target: edit(t, "hostname r1", "hostname r2"),
	}, {
		name:   "a plan sets the target's hostname",
		target: edit(t, "hostname r1", "hostname r2", "ip prefix-list pl-a seq 5 permit 192.0.2.0/24", "ip prefix-list pl-a seq 5 deny 192.0.2.0/24"),
		want:   "hostname r2\nip prefix-list pl-a seq 5 deny 192.0.2.0/24\n",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			running, target := mustParse(t, base), mustParse(t, tc.target)
			p := Diff(running, target)
			got := p.Script()
			if tc.prefix && len(got) > len(tc.want) {
				got = got[:len(tc.want)]
			}
			if got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
			simulate(t, running, p)
			if again := Diff(running, target); !again.Empty() {
				t.Errorf("a second plan follows:\n%s", again)
			}
		})
	}
}

// The entries of a list move down one sequence number. Deleting 10:B after adding 5:B would delete
// the new entry by its value, and FRR would refuse 5:B while 10:B exists.
func TestCommunityListShift(t *testing.T) {
	list := func(entries ...string) string {
		var b strings.Builder
		for i, e := range entries {
			fmt.Fprintf(&b, "bgp community-list standard cl seq %d permit %s\n", 5*(i+1), e)
		}
		return b.String()
	}
	running, target := mustParse(t, list("65000:1", "65000:2", "65000:3")), mustParse(t, list("65000:2", "65000:3"))
	simulate(t, running, Diff(running, target))
	if got, want := canonical(running), canonical(target); !slices.Equal(got, want) {
		t.Errorf("the list holds\n%s\nnot\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestParseRefusesUnknownCommands(t *testing.T) {
	for _, text := range []string{
		"router bgp 1\n neighbor x ebgp-multihop 2\nexit\n",
		"router rip\nexit\n",
		"route-map x permit 10\n set tag 5\nexit\n",
		"ip route 0.0.0.0/0 192.0.2.1\n",
	} {
		_, err := Parse(text)
		if _, ok := errors.AsType[*UnknownError](err); !ok {
			t.Errorf("Parse(%q) = %v, want an *UnknownError", text, err)
		}
	}
}

func TestStringHidesPasswords(t *testing.T) {
	p := Diff(mustParse(t, base), mustParse(t, edit(t, " neighbor peer-a password one", " neighbor peer-a password secret")))
	if s := p.String(); strings.Contains(s, "secret") || !strings.Contains(s, "password <hidden>") {
		t.Errorf("String() = %q", s)
	}
	keys := func(key string) *Config {
		return mustParse(t, "interface eth1\n ip ospf message-digest-key 1 md5 "+key+"\n ipv6 ospf6 authentication key-id 1 hash-algo hmac-sha-256 key "+key+"\nexit\n")
	}
	p = Diff(keys("old"), keys("secret"))
	if s := p.String(); strings.Contains(s, "secret") || strings.Contains(s, "old") || !strings.Contains(s, "md5 <hidden>") || !strings.Contains(s, "key <hidden>") {
		t.Errorf("String() of OSPF keys = %q", s)
	}
}

// An interface's old area and MD5 key are deleted before the new ones are added, because ospfd and
// ospf6d keep the old ones until then. A new cost replaces the old one in place.
func TestDiffOSPFInterface(t *testing.T) {
	iface := func(area, cost, key string) *Config {
		return mustParse(t, "interface eth1\n ip ospf area "+area+"\n ip ospf cost "+cost+"\n ip ospf message-digest-key 1 md5 "+key+
			"\n ipv6 ospf6 area "+area+"\nexit\nrouter ospf\n ospf router-id 192.0.2.1\nexit\n")
	}
	got := Diff(iface("0.0.0.0", "10", "one"), iface("0.0.0.1", "20", "two")).Script()
	want := "interface eth1\n" +
		" no ipv6 ospf6 area 0.0.0.0\n no ip ospf message-digest-key 1 md5 one\n no ip ospf area 0.0.0.0\n" +
		" ip ospf area 0.0.0.1\n ip ospf cost 20\n ip ospf message-digest-key 1 md5 two\n ipv6 ospf6 area 0.0.0.1\nexit\n"
	if got != want {
		t.Errorf("plan:\n%s\nwant:\n%s", got, want)
	}
	if got, want := Diff(iface("0.0.0.0", "10", "one"), mustParse(t, "")).Script(), "interface eth1\n no ipv6 ospf6 area 0.0.0.0\n no ip ospf message-digest-key 1 md5 one\n no ip ospf cost 10\n no ip ospf area 0.0.0.0\nexit\nno router ospf\n"; got != want {
		t.Errorf("plan without OSPF:\n%s\nwant:\n%s", got, want)
	}
}

func TestDiffVRRP(t *testing.T) {
	running := mustParse(t, "interface lan0\n vrrp 1 version 3\n vrrp 1 priority 200\n vrrp 1 ip 192.0.2.1\n vrrp 1 ipv6 2001:db8::1\n no vrrp 1 preempt\nexit\n")
	target := mustParse(t, "interface lan0\n vrrp 1 version 3\n vrrp 1 priority 150\n vrrp 1 ip 192.0.2.1\nexit\n")
	got := Diff(running, target).Script()
	want := "interface lan0\n vrrp 1 preempt\n no vrrp 1 ipv6 2001:db8::1\n vrrp 1 priority 150\nexit\n"
	if got != want {
		t.Errorf("plan:\n%s\nwant:\n%s", got, want)
	}
	if got, want := Diff(running, mustParse(t, "")).Script(), "interface lan0\n vrrp 1 preempt\n no vrrp 1 ipv6 2001:db8::1\n no vrrp 1 ip 192.0.2.1\n no vrrp 1 priority 200\n no vrrp 1 version 3\nexit\n"; got != want {
		t.Errorf("plan without VRRP:\n%s\nwant:\n%s", got, want)
	}
}

// The route-map of a VRF's protocol changes in place. It is deleted without the VRF, which FRR
// keeps.
func TestDiffVRFProtocol(t *testing.T) {
	vrf := func(lines string) *Config { return mustParse(t, "vrf tenant\n"+lines+"exit-vrf\n") }
	running := vrf(" ip protocol bgp route-map src-a\n ipv6 protocol bgp route-map src-a6\n")
	if got, want := Diff(running, vrf(" ip protocol bgp route-map src-b\n")).Script(), "vrf tenant\n no ipv6 protocol bgp route-map src-a6\n ip protocol bgp route-map src-b\nexit-vrf\n"; got != want {
		t.Errorf("plan:\n%s\nwant:\n%s", got, want)
	}
	if got, want := Diff(running, mustParse(t, "")).Script(), "vrf tenant\n no ipv6 protocol bgp route-map src-a6\n no ip protocol bgp route-map src-a\nexit-vrf\n"; got != want {
		t.Errorf("plan without the route-maps:\n%s\nwant:\n%s", got, want)
	}
}

// A peer group's local-as changes in place and is deleted with its whole line.
func TestPlanLocalAS(t *testing.T) {
	const host = "hostname r1\n"
	with := func(as string) string {
		return edit(t, " neighbor peer-a remote-as 65001", " neighbor peer-a remote-as 65001\n neighbor peer-a local-as "+as+" no-prepend replace-as")
	}
	for _, tc := range []struct{ name, running, target, want string }{{
		name:    "added",
		running: base,
		target:  with("64511"),
		want:    host + "router bgp 64512\n neighbor peer-a local-as 64511 no-prepend replace-as\nexit\n",
	}, {
		name:    "changed",
		running: with("64511"),
		target:  with("64510"),
		want:    host + "router bgp 64512\n neighbor peer-a local-as 64510 no-prepend replace-as\nexit\n",
	}, {
		name:    "removed",
		running: with("64511"),
		target:  base,
		want:    "router bgp 64512\n no neighbor peer-a local-as 64511 no-prepend replace-as\nexit\n" + host,
	}} {
		t.Run(tc.name, func(t *testing.T) {
			running, target := mustParse(t, tc.running), mustParse(t, tc.target)
			p := Diff(running, target)
			if got := p.Script(); got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
			simulate(t, running, p)
			if again := Diff(running, target); !again.Empty() {
				t.Errorf("a second plan follows:\n%s", again)
			}
		})
	}
}

// An advertise-map with either condition is a command of its own. It changes in place, whatever its
// maps and condition are, and is deleted with its whole line.
func TestPlanAdvertiseMap(t *testing.T) {
	const host = "hostname r1\n"
	with := func(line string) string {
		return edit(t, "  neighbor peer-a route-map rp-a in", "  neighbor peer-a route-map rp-a in\n  neighbor peer-a advertise-map "+line)
	}
	for _, tc := range []struct{ name, running, target, want string }{{
		name:    "replaced",
		running: with("am-a-ipv4 exist-map cm-a-ipv4"),
		target:  with("am-b-ipv4 non-exist-map cm-b-ipv4"),
		want:    host + "router bgp 64512\n address-family ipv4 unicast\n  neighbor peer-a advertise-map am-b-ipv4 non-exist-map cm-b-ipv4\n exit-address-family\nexit\n",
	}, {
		name:    "replaced back",
		running: with("am-b-ipv4 non-exist-map cm-b-ipv4"),
		target:  with("am-a-ipv4 exist-map cm-a-ipv4"),
		want:    host + "router bgp 64512\n address-family ipv4 unicast\n  neighbor peer-a advertise-map am-a-ipv4 exist-map cm-a-ipv4\n exit-address-family\nexit\n",
	}, {
		name:    "added with non-exist-map",
		running: base,
		target:  with("am-a-ipv4 non-exist-map cm-a-ipv4"),
		want:    host + "router bgp 64512\n address-family ipv4 unicast\n  neighbor peer-a advertise-map am-a-ipv4 non-exist-map cm-a-ipv4\n exit-address-family\nexit\n",
	}, {
		name:    "removed",
		running: with("am-a-ipv4 exist-map cm-a-ipv4"),
		target:  base,
		want:    "router bgp 64512\n address-family ipv4 unicast\n  no neighbor peer-a advertise-map am-a-ipv4 exist-map cm-a-ipv4\n exit-address-family\nexit\n" + host,
	}, {
		name:    "removed with non-exist-map",
		running: with("am-a-ipv4 non-exist-map cm-a-ipv4"),
		target:  base,
		want:    "router bgp 64512\n address-family ipv4 unicast\n  no neighbor peer-a advertise-map am-a-ipv4 non-exist-map cm-a-ipv4\n exit-address-family\nexit\n" + host,
	}} {
		t.Run(tc.name, func(t *testing.T) {
			running, target := mustParse(t, tc.running), mustParse(t, tc.target)
			p := Diff(running, target)
			if got := p.Script(); got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
			simulate(t, running, p)
			if again := Diff(running, target); !again.Empty() {
				t.Errorf("a second plan follows:\n%s", again)
			}
			wantRefresh := ""
			if tc.target == base {
				wantRefresh = "router bgp 64512\n address-family ipv4 unicast\n  no neighbor peer-a route-map am-a-ipv4 out\n exit-address-family\nexit\n"
			}
			if got := Refresh(p).Script(); got != wantRefresh {
				t.Errorf("refresh\n%s\nwant\n%s", got, wantRefresh)
			}
		})
	}
}
