package derive

import (
	"cmp"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"net/netip"
	"slices"
)

// NextHop is a NextHop document with its addresses parsed.
type NextHop struct {
	Name    string
	Address netip.Addr
	Link    string
	Table   uint32
	// RouteReplies sends the replies to connections that come in on Link through the next hop.
	RouteReplies bool
	// Probes are the addresses of the NextHop's probe, or empty without one.
	Probes []netip.Addr
}

// PolicyTables are the tables that a PolicyRoute rule's target can refer to. VRFs has the VRF
// documents' tables by name. NextHops has the NextHop documents by name, and Hops has them sorted
// by table.
type PolicyTables struct {
	VRFs     map[string]uint32
	NextHops map[string]NextHop
	Hops     []NextHop
}

// PolicyTables reads the tables of the VRF and NextHop documents. Table 0 is an internal error:
// networkd refuses it, and so does the schema's minimum.
func (d Model) PolicyTables() (PolicyTables, error) {
	t := PolicyTables{VRFs: map[string]uint32{}, NextHops: map[string]NextHop{}}
	for _, v := range d.VRFs {
		t.VRFs[v.Name] = v.Spec.Table
	}
	for _, h := range d.NextHops {
		if h.Spec.Table == 0 {
			return t, render.InternalErrorf("NextHop %s: table 0 is no table", h.Name)
		}
		hop := NextHop{Name: h.Name, Address: h.Spec.Address, Link: h.Spec.Interface, Table: h.Spec.Table, RouteReplies: h.Spec.RouteReplies}
		if h.Spec.Probe != nil {
			hop.Probes = h.Spec.Probe.Addresses
		}
		t.NextHops[h.Name] = hop
		t.Hops = append(t.Hops, hop)
	}
	slices.SortStableFunc(t.Hops, func(a, b NextHop) int { return cmp.Compare(a.Table, b.Table) })
	return t, nil
}

// Table returns the table of a rule's target: its VRF's table, its own table or its NextHop's
// table. It returns an internal error for what earlier checks refuse: a missing target, an unknown
// VRF or NextHop, and table 0.
func (t PolicyTables) Table(r PolicyRule) (uint32, error) {
	var table uint32
	switch to := r.To; {
	case to.VRF != nil:
		v, err := render.MustGet(t.VRFs, "VRF", *to.VRF)
		if err != nil {
			return 0, err
		}
		table = v
	case to.Table != nil:
		table = *to.Table
	case to.NextHop != nil:
		h, err := render.MustGet(t.NextHops, "NextHop", *to.NextHop)
		if err != nil {
			return 0, err
		}
		table = h.Table
	default:
		return 0, render.InternalErrorf("to names no target")
	}
	if table == 0 {
		return 0, render.InternalErrorf("table 0 is no table")
	}
	return table, nil
}
