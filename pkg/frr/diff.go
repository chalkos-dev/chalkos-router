// The comments // --8<-- mark the section the docs include.

package frr

import (
	"regexp"
	"slices"
	"strings"
)

// An Op is a command and the contexts that vtysh enters to run it.
type Op struct {
	Keys []string
	// Cmd is the command. If it is empty, the op only enters the contexts, which creates them.
	Cmd   string
	exits []string
}

// --8<-- [start:plan]

// A Plan turns FRR's running config into frr.conf. vtysh runs its parts in this order.
type Plan struct {
	// Remove deletes what frr.conf no longer has, in this order: commands in contexts, neighbours
	// and peer groups, BGP instances (also those whose AS number changed), and OSPF instances.
	Remove []Op
	// Add creates the missing contexts and commands in frr.conf's order. There, everything is
	// defined before a command refers to it.
	Add []Op
	// Drop deletes the route-map entries, BFD profiles and lists that frr.conf no longer has. This
	// comes last, when nothing refers to them any more.
	Drop []Op
}

// --8<-- [end:plan]

// Empty reports whether FRR already runs frr.conf.
func (p Plan) Empty() bool { return len(p.Remove)+len(p.Add)+len(p.Drop) == 0 }

// Script returns the plan as a file for vtysh -f. Consecutive ops in the same contexts share them.
func (p Plan) Script() string {
	var b strings.Builder
	var open Op
	leave := func(depth int) {
		for i := len(open.Keys) - 1; i >= depth; i-- {
			b.WriteString(strings.Repeat(" ", i) + open.exits[i] + "\n")
		}
	}
	for _, o := range slices.Concat(p.Remove, p.Add, p.Drop) {
		same := 0
		for same < min(len(open.Keys), len(o.Keys)) && open.Keys[same] == o.Keys[same] {
			same++
		}
		leave(same)
		for i := same; i < len(o.Keys); i++ {
			b.WriteString(strings.Repeat(" ", i) + o.Keys[i] + "\n")
		}
		if o.Cmd != "" {
			b.WriteString(strings.Repeat(" ", len(o.Keys)) + o.Cmd + "\n")
		}
		open = o
	}
	leave(0)
	return b.String()
}

var password = regexp.MustCompile(`( password | md5 | key )\S+`)

// hide replaces the peers' passwords and the OSPF keys in s.
func hide(s string) string { return password.ReplaceAllString(s, "${1}<hidden>") }

// String returns the script for the log, without the peers' passwords and the OSPF keys.
func (p Plan) String() string { return hide(p.Script()) }

func negate(cmd string) string {
	if c, ok := strings.CutPrefix(cmd, "no "); ok {
		return c
	}
	return "no " + cmd
}

func (ctx *Context) op(cmd string) Op { return Op{Keys: ctx.Keys, Cmd: cmd, exits: ctx.exits()} }

// parentOp returns an op that runs cmd in the context's parent.
func (ctx *Context) parentOp(cmd string) Op {
	n := len(ctx.Keys) - 1
	return Op{Keys: ctx.Keys[:n], Cmd: cmd, exits: ctx.exits()[:n]}
}

func (ctx *Context) exits() []string {
	exits := make([]string, len(ctx.Keys))
	k := root
	for i, key := range ctx.Keys {
		rl, _ := k.match(key)
		k = rl.opens
		exits[i] = k.exit
	}
	return exits
}

// neighbours describes the neighbours and peer groups that are deleted from a BGP instance.
type neighbours struct {
	// gone are the neighbours and peer groups that FRR deletes together with their config: those
	// that frr.conf no longer creates, and the members of a deleted peer group.
	gone map[string]bool
	// members and groups are the commands that delete them. The members come first.
	members, groups []Op
}

// deletedNeighbours finds the neighbours in the instance rc that are missing from tc, the same
// instance in frr.conf.
func deletedNeighbours(rc, tc *Context) neighbours {
	n := neighbours{gone: map[string]bool{}}
	groupOf := map[string]string{}
	for _, l := range rc.Lines {
		if l.rule.defines == definesMember {
			groupOf[l.neighbour] = l.group
		}
	}
	for _, l := range rc.Lines {
		if l.rule.defines != definesNothing && !tc.has(l.Text) {
			n.gone[l.neighbour] = true
		}
	}
	for _, l := range rc.Lines {
		switch {
		case l.rule.defines == definesGroup && n.gone[l.neighbour]:
			n.groups = append(n.groups, rc.op(negate(l.Text)))
		case l.rule.defines == definesMember && !tc.has(l.Text) && !n.gone[l.group]:
			n.members = append(n.members, rc.op(negate(l.Text)))
		}
	}
	for m, g := range groupOf {
		if n.gone[g] {
			n.gone[m] = true
		}
	}
	return n
}

// instanceID returns the id of the BGP instance that contains the context with the given id.
func instanceID(id string) string {
	instance, _, _ := strings.Cut(id, "\n")
	return instance
}

// Diff returns the plan that turns the running config into the target.
//
// A command is not deleted if the target has another value for its slot, because the new line
// replaces it. This way a route-map or password always stays in effect while it changes. For lists
// that FRR identifies by value, an entry is deleted first unless the target has it at the same
// sequence number. Otherwise FRR would refuse the value as a duplicate and later delete the new
// entry together with the old one.
//
// A non-empty plan also sets the target's hostname. The hostname is not compared, because FRR shows
// the system's. If only the hostname changes, it takes effect at the next reload with other changes
// or at a restart.
func Diff(running, target *Config) Plan {
	var p Plan
	var values, lines, mainLines, members, groups, vrfInstances, instances []Op
	// lists has the lists in frr.conf whose entries FRR identifies by value.
	lists := map[string]bool{}
	for _, l := range target.byID[""].Lines {
		if l.rule.byValue {
			lists[l.list] = true
		}
	}
	// deleted has the deleted neighbours of each BGP instance that is in both configs, by the
	// instance's key.
	deleted := map[string]neighbours{}
	for _, rc := range running.Contexts {
		if tc := target.byID[rc.id]; rc.kind == bgp && tc != nil {
			n := deletedNeighbours(rc, tc)
			deleted[rc.Keys[0]] = n
			members = append(members, n.members...)
			groups = append(groups, n.groups...)
		}
	}
	for _, rc := range running.Contexts {
		tc := target.byID[rc.id]
		if tc == nil {
			switch rc.kind {
			case bgp, ospfRouter, ospf6Router:
				if strings.Contains(rc.Keys[0], " vrf ") {
					vrfInstances = append(vrfInstances, rc.parentOp(negate(rc.Keys[0])))
				} else {
					instances = append(instances, rc.parentOp(negate(rc.Keys[0])))
				}
				continue
			case routeMap, bfdProfile:
				p.Drop = append(p.Drop, rc.parentOp(negate(rc.Keys[len(rc.Keys)-1])))
				continue
			case addressFamily:
				// Delete an instance that is not in frr.conf as a whole.
				if target.byID[instanceID(rc.id)] == nil {
					continue
				}
			}
			// Interfaces and VRFs stay, and address families cannot be deleted with no. Only their
			// commands are deleted.
		}
		var gone map[string]bool
		if len(rc.Keys) > 0 {
			gone = deleted[rc.Keys[0]].gone
		}
		for _, l := range slices.Backward(rc.Lines) {
			if tc != nil && (tc.has(l.Text) || l.slot != l.Text && tc.hasSlot(l.slot)) || gone[l.neighbour] {
				continue
			}
			op := rc.op(negate(l.Text))
			switch {
			case l.rule.byValue && lists[l.list]:
				values = append(values, op)
			case rc.kind == root:
				p.Drop = append(p.Drop, op)
			case rc.kind == bgp:
				mainLines = append(mainLines, op)
			default:
				lines = append(lines, op)
			}
		}
	}
	p.Remove = slices.Concat(values, lines, mainLines, members, groups, vrfInstances, instances)

	for _, tc := range target.Contexts {
		rc := running.byID[tc.id]
		var gone map[string]bool
		if len(tc.Keys) > 0 {
			gone = deleted[tc.Keys[0]].gone
		}
		if len(tc.Lines) == 0 && (rc == nil || !slices.Equal(rc.Keys, tc.Keys)) {
			// This is a new context, or a route-map entry with another action.
			p.Add = append(p.Add, tc.op(""))
		}
		for _, l := range tc.Lines {
			// If FRR deletes a neighbour that frr.conf still has, its config must be added again.
			if rc == nil || !rc.has(l.Text) || gone[l.neighbour] || !slices.Equal(rc.Keys, tc.Keys) {
				p.Add = append(p.Add, tc.op(l.Text))
			}
		}
	}
	if !p.Empty() && target.hostname != "" {
		p.Add = slices.Insert(p.Add, 0, target.byID[""].op(target.hostname))
	}
	return p
}
