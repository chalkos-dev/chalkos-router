// Package frr reloads FRR without a restart, so that unaffected sessions stay up. It parses
// frr.conf and FRR's running config into contexts, works out the commands that turn one into the
// other, and applies them with vtysh. It only knows the commands that chalkos's renderers write and
// the lines FRR shows for them. It refuses a config with other lines.
package frr

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A kind is a kind of context: the commands it can contain and the contexts they open.
type kind struct {
	name  string
	rules []rule
	// exit is the command that leaves the context.
	exit string
}

// A rule is a command that a context can contain.
type rule struct {
	re *regexp.Regexp
	// opens is the kind of context that the command enters, or nil if it enters none.
	opens *kind
	// slot identifies what the command sets, after expansion with re's groups. A line replaces
	// another line with the same slot, so that a changed value does not need a deletion. If slot is
	// empty, the whole command is its own slot.
	slot string
	// hidden is the line that FRR leaves out of its running config because it sets FRR's default.
	hidden string
	// ignore marks a line that the reload ignores on both sides, because FRR adds it by itself or
	// shows another value than frr.conf.
	ignore bool
	// defines marks the line that creates a neighbour n or a peer group n. Deleting it also deletes
	// the rest of its config.
	defines defines
	// byValue marks an entry of a community-list or as-path access-list. FRR identifies these by
	// their value: it refuses a value that is already in the list at any sequence number, and
	// deletes an entry by its value. The regular expression's groups list and value give the
	// entry's list and value.
	byValue bool
}

type defines int

const (
	definesNothing defines = iota
	// definesGroup is the line that creates a peer group.
	definesGroup
	// definesMember is the line that creates a neighbour in a peer group.
	definesMember
)

func r(pattern string) rule { return rule{re: regexp.MustCompile("^" + pattern + "$")} }

func (r rule) opening(k *kind) rule { r.opens = k; return r }

func (r rule) slotted(s string) rule { r.slot = s; return r }

func (r rule) hiding(line string) rule { r.hidden = line; return r }

func (r rule) ignored() rule { r.ignore = true; return r }

func (r rule) defining(what defines) rule { r.defines = what; return r }

func (r rule) keyedByValue() rule { r.byValue = true; return r }

// multipath is the maximum number of paths in FRR's build, set by --enable-multipath. It is the
// default of maximum-paths, so FRR's running config leaves it out.
const multipath = "64"

var (
	addressFamily = &kind{name: "address-family", exit: "exit-address-family", rules: []rule{
		// A route-map of a network, a redistribution or a default route can be changed in place.
		// Adding or removing one makes it a different command.
		r(`network (?P<p>\S+)(?:(?P<rm> route-map) \S+)?`).slotted("network ${p}${rm}"),
		r(`redistribute (?P<t>kernel|connected) route-map \S+`).slotted("redistribute $t"),
		r(`maximum-paths \d+`).slotted("maximum-paths").hiding("maximum-paths " + multipath),
		r(`maximum-paths ibgp \d+`).slotted("maximum-paths ibgp").hiding("maximum-paths ibgp " + multipath),
		r(`neighbor (?P<n>\S+) activate`),
		r(`neighbor (?P<n>\S+) default-originate(?:(?P<rm> route-map) \S+)?`).slotted("neighbor ${n} default-originate${rm}"),
		r(`neighbor (?P<n>\S+) route-map \S+ (?P<d>in|out)`).slotted("neighbor $n route-map $d"),
		r(`neighbor (?P<n>\S+) maximum-prefix \d+`).slotted("neighbor $n maximum-prefix"),
		r(`neighbor (?P<n>\S+) advertise-map \S+ (?:exist-map|non-exist-map) \S+`).slotted("neighbor $n advertise-map"),
		r(`import vrf route-map \S+`).slotted("import vrf route-map"),
		r(`import vrf \S+`),
	}}
	bgp = &kind{name: "router bgp", exit: "exit", rules: []rule{
		r(`address-family (ipv4|ipv6) unicast`).opening(addressFamily),
		r(`bgp router-id \S+`).slotted("bgp router-id"),
		r(`no bgp default ipv4-unicast`),
		// chalkos-k8s uses this to stop bgpd from sending router advertisements on the links of
		// numbered sessions with extended next hops, which do not need them.
		r(`no bgp ipv6-auto-ra`),
		r(`bgp bestpath as-path multipath-relax`),
		r(`bgp graceful-restart`),
		// Added by chalkos-router-frr fill during the hold of a reboot.
		r(`bgp graceful-shutdown`),
		r(`bgp listen range \S+ peer-group \S+`),
		r(`neighbor (?P<n>\S+) peer-group`).defining(definesGroup),
		r(`neighbor (?P<n>\S+) (interface )?peer-group (?P<g>\S+)`).defining(definesMember),
		r(`neighbor (?P<n>\S+) remote-as \S+`).slotted("neighbor $n remote-as"),
		r(`neighbor (?P<n>\S+) local-as \d+ no-prepend replace-as`).slotted("neighbor $n local-as"),
		r(`neighbor (?P<n>\S+) description .+`).slotted("neighbor $n description"),
		r(`neighbor (?P<n>\S+) password \S+`).slotted("neighbor $n password"),
		r(`neighbor (?P<n>\S+) bfd`),
		r(`neighbor (?P<n>\S+) bfd profile \S+`).slotted("neighbor $n bfd profile"),
		r(`neighbor (?P<n>\S+) capability extended-nexthop`),
		r(`neighbor (?P<n>\S+) disable-connected-check`),
		r(`neighbor (?P<n>\S+) shutdown`),
		r(`neighbor (?P<n>\S+) timers connect \d+`).slotted("neighbor $n timers connect"),
		r(`neighbor (?P<n>\S+) interface \S+`).slotted("neighbor $n interface"),
	}}
	routeMap = &kind{name: "route-map", exit: "exit", rules: []rule{
		r(`match (?P<f>ip|ipv6) address prefix-list \S+`).slotted("match $f address prefix-list"),
		r(`match (?P<k>community|large-community) \S+`).slotted("match $k"),
		r(`match as-path \S+`).slotted("match as-path"),
		r(`match interface \S+`).slotted("match interface"),
		r(`match (ip|ipv6) next-hop type blackhole`),
		r(`set local-preference \d+`).slotted("set local-preference"),
		r(`set metric \d+`).slotted("set metric"),
		r(`set (?P<k>community|large-community) .+`).slotted("set $k"),
		r(`set (?P<k>comm-list|large-comm-list) \S+ delete`).slotted("set $k"),
		r(`set as-path prepend [0-9 ]+`).slotted("set as-path prepend"),
		r(`set distance \d+`).slotted("set distance"),
		r(`set src \S+`).slotted("set src"),
		r(`set weight \d+`).slotted("set weight"),
		r(`call \S+`).slotted("call"),
	}}
	iface = &kind{name: "interface", exit: "exit", rules: []rule{
		r(`ipv6 nd ra-lifetime \d+`).slotted("ipv6 nd ra-lifetime"),
		// bgpd enables router advertisements on an unnumbered neighbour's link by itself.
		r(`ipv6 nd ra-interval \d+`).ignored(),
		r(`no ipv6 nd suppress-ra`).ignored(),
		// These have no slot, because the old value must be deleted first. ospfd and ospf6d refuse
		// a new area until then, and ospfd refuses a new MD5 key with the same key ID.
		r(`ip ospf area \S+`),
		r(`ip ospf cost \d+`).slotted("ip ospf cost"),
		r(`ip ospf network point-to-point`),
		r(`ip ospf passive`),
		r(`ip ospf bfd`),
		r(`ip ospf bfd profile \S+`).slotted("ip ospf bfd profile"),
		r(`ip ospf authentication message-digest`),
		r(`ip ospf message-digest-key \d+ md5 \S+`),
		r(`ipv6 ospf6 area \S+`),
		r(`ipv6 ospf6 cost \d+`).slotted("ipv6 ospf6 cost"),
		r(`ipv6 ospf6 network point-to-point`),
		r(`ipv6 ospf6 passive`),
		r(`ipv6 ospf6 bfd`),
		r(`ipv6 ospf6 bfd profile \S+`).slotted("ipv6 ospf6 bfd profile"),
		r(`ipv6 ospf6 authentication key-id \d+ hash-algo \S+ key \S+`).slotted("ipv6 ospf6 authentication"),
		// FRR shows this line first in a virtual router's config. The reload deletes it last, which
		// deletes the virtual router.
		r(`vrrp \d+ version 3`),
		r(`vrrp (?P<v>\d+) priority \d+`).slotted("vrrp $v priority"),
		r(`vrrp (?P<v>\d+) advertisement-interval \d+`).slotted("vrrp $v advertisement-interval"),
		r(`no vrrp \d+ preempt`),
		r(`vrrp \d+ ip \S+`),
		r(`vrrp \d+ ipv6 \S+`),
		// Added by chalkos-router-frr fill during the hold of a reboot.
		r(`vrrp \d+ shutdown`),
	}}
	// ospfd and ospf6d only use a new router ID after their instance restarts. The OSPF kind does
	// not allow changing it.
	ospfRouter = &kind{name: "router ospf", exit: "exit", rules: []rule{
		r(`ospf router-id \S+`).slotted("ospf router-id"),
		r(`maximum-paths \d+`).slotted("maximum-paths").hiding("maximum-paths " + multipath),
		r(`redistribute (?P<t>\S+)(?:(?P<rm> route-map) \S+)?`).slotted("redistribute ${t}${rm}"),
		r(`default-information originate( always)?`).slotted("default-information originate"),
		// Added by chalkos-router-frr fill during the hold of a reboot.
		r(`max-metric router-lsa administrative`),
	}}
	ospf6Router = &kind{name: "router ospf6", exit: "exit", rules: []rule{
		r(`ospf6 router-id \S+`).slotted("ospf6 router-id"),
		r(`maximum-paths \d+`).slotted("maximum-paths").hiding("maximum-paths " + multipath),
		r(`redistribute (?P<t>\S+)(?:(?P<rm> route-map) \S+)?`).slotted("redistribute ${t}${rm}"),
		r(`default-information originate( always)?`).slotted("default-information originate"),
	}}
	bfdProfile = &kind{name: "profile", exit: "exit", rules: []rule{
		r(`receive-interval \d+`).slotted("receive-interval").hiding("receive-interval 300"),
		r(`transmit-interval \d+`).slotted("transmit-interval").hiding("transmit-interval 300"),
		r(`detect-multiplier \d+`).slotted("detect-multiplier").hiding("detect-multiplier 3"),
	}}
	bfd = &kind{name: "bfd", exit: "exit", rules: []rule{
		r(`profile \S+`).opening(bfdProfile),
	}}
	// zebra applies this route-map to the routes a protocol installs, for example to set the source
	// address of BGP's routes.
	protocolRouteMap = r(`(?P<f>ip|ipv6) protocol (?P<p>\S+) route-map \S+`).slotted("$f protocol $p")
	// FRR may show a VRF without any lines from chalkos.
	vrf  = &kind{name: "vrf", exit: "exit-vrf", rules: []rule{protocolRouteMap}}
	root = &kind{name: "the top level", rules: []rule{
		// The AS number is not a slot. FRR cannot change it, so an instance with a new one replaces
		// the old instance.
		r(`router bgp \d+( vrf \S+)?`).opening(bgp),
		r(`router ospf( vrf \S+)?`).opening(ospfRouter),
		r(`router ospf6( vrf \S+)?`).opening(ospf6Router),
		r(`route-map (?P<m>\S+) (permit|deny) (?P<s>\d+)`).slotted("route-map $m $s").opening(routeMap),
		// FRR may add the VRF to the line of a link outside the default VRF.
		r(`interface (?P<i>\S+)( vrf \S+)?`).slotted("interface $i").opening(iface),
		r(`bfd`).opening(bfd),
		r(`vrf \S+`).opening(vrf),
		r(`frr version .+`).ignored(),
		r(`frr defaults \S+`).ignored(),
		r(`service integrated-vtysh-config`).ignored(),
		// FRR shows the system's host name, whatever frr.conf sets. Parse stores the one from
		// frr.conf in Config.hostname.
		r(`hostname \S+`).ignored(),
		r(`log syslog \S+`).slotted("log syslog"),
		protocolRouteMap,
		// FRR identifies the entries of a prefix-list by their sequence number.
		r(`(?P<l>(ip|ipv6) prefix-list \S+ seq \d+) (permit|deny) \S+( ge \d+)?( le \d+)?`).slotted("$l"),
		r(`bgp (?P<list>(community-list|large-community-list) standard \S+) seq \d+ (?P<value>(permit|deny) .+)`).keyedByValue(),
		r(`bgp (?P<list>as-path access-list \S+) seq \d+ (?P<value>(permit|deny) .+)`).keyedByValue(),
	}}
)

// A Line is a command of a context.
type Line struct {
	Text string
	rule *rule
	// slot is what the command sets. neighbour is the neighbour or peer group it configures. group
	// is the peer group that a member's line refers to. list and value are set for list entries
	// that FRR identifies by value.
	slot, neighbour, group, list, value string
}

// A Context is a context of FRR's config with its commands, such as a route-map entry or a BGP
// instance's address family. The top level is the context without keys.
type Context struct {
	// Keys are the lines that enter the context, starting at the top level.
	Keys  []string
	Lines []Line
	kind  *kind
	// id identifies the same context in two configs. It consists of the slots of its keys.
	id string
}

// Config is a config as a list of contexts in their order, with the top level first.
type Config struct {
	Contexts []*Context
	byID     map[string]*Context
	// hostname is the config's hostname line, which is not compared.
	hostname string
}

func (c *Config) context(keys, ids []string, k *kind) *Context {
	id := strings.Join(ids, "\n")
	if ctx, ok := c.byID[id]; ok {
		return ctx
	}
	ctx := &Context{Keys: keys, kind: k, id: id}
	c.Contexts = append(c.Contexts, ctx)
	c.byID[id] = ctx
	return ctx
}

// UnknownError is a line that the package does not know.
type UnknownError struct {
	Line    int
	Text    string
	Context string
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("line %d: %q in %s is no command chalkos writes", e.Line, e.Text, e.Context)
}

// match returns the rule of the kind that matches line, and the indices of its groups.
func (k *kind) match(line string) (*rule, []int) {
	for i := range k.rules {
		if m := k.rules[i].re.FindStringSubmatchIndex(line); m != nil {
			return &k.rules[i], m
		}
	}
	return nil, nil
}

// line returns the Line for text, given the match m of the rule.
func (r *rule) line(text string, m []int) Line {
	group := func(name string) string {
		if i := r.re.SubexpIndex(name); i >= 0 && m[2*i] >= 0 {
			return text[m[2*i]:m[2*i+1]]
		}
		return ""
	}
	l := Line{Text: text, rule: r, slot: text, neighbour: group("n"), group: group("g"), list: group("list"), value: group("value")}
	if r.slot != "" {
		l.slot = string(r.re.ExpandString(nil, r.slot, text, m))
	}
	return l
}

// Parse reads a config: frr.conf, or the running config that vtysh shows. It drops comments, blank
// lines and the header of show running-config. It also drops lines that FRR leaves out because they
// set defaults, so that the two configs can be compared. Every other line must be a command that
// chalkos writes, or one that FRR shows for it, in the right context. Otherwise Parse returns an
// *UnknownError.
func Parse(text string) (*Config, error) {
	c := &Config{byID: map[string]*Context{}}
	type level struct {
		ctx *Context
		ids []string
	}
	stack := []level{{ctx: c.context(nil, nil, root)}}
	for n, raw := range strings.Split(text, "\n") {
		line := strings.Join(strings.Fields(raw), " ")
		top := stack[len(stack)-1]
		switch {
		case line == "" || strings.HasPrefix(line, "!") || line == "Building configuration..." || line == "Current configuration:":
			continue
		case line == "end":
			stack = stack[:1]
			continue
		case len(stack) > 1 && line == top.ctx.kind.exit:
			stack = stack[:len(stack)-1]
			continue
		}
		rl, m := top.ctx.kind.match(line)
		switch {
		case rl == nil:
			return nil, &UnknownError{Line: n + 1, Text: line, Context: top.ctx.describe()}
		case strings.HasPrefix(line, "hostname ") && top.ctx.kind == root:
			c.hostname = line
		case rl.opens != nil:
			ids := append(slices.Clone(top.ids), rl.line(line, m).slot)
			keys := append(slices.Clone(top.ctx.Keys), line)
			stack = append(stack, level{ctx: c.context(keys, ids, rl.opens), ids: ids})
		case !rl.ignore && line != rl.hidden:
			top.ctx.Lines = append(top.ctx.Lines, rl.line(line, m))
		}
	}
	return c, nil
}

func (ctx *Context) describe() string {
	if len(ctx.Keys) == 0 {
		return ctx.kind.name
	}
	return strings.Join(ctx.Keys, " > ")
}

func (ctx *Context) has(text string) bool {
	return slices.ContainsFunc(ctx.Lines, func(l Line) bool { return l.Text == text })
}

func (ctx *Context) hasSlot(slot string) bool {
	return slices.ContainsFunc(ctx.Lines, func(l Line) bool { return l.slot == slot })
}
