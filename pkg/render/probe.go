package render

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/probe"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// RouterProbe renders the output router-probe into out: probe.File with the probed NextHops by
// table, and probe.Ruleset with the table of router-probe.service. Without a probe there are no
// files. It refuses a probe whose table has the bit connChose, because its mark in the set would be
// that of another next hop's replies.
func RouterProbe(in derive.Input, out string) error {
	d, err := derive.Build(in)
	if err != nil {
		return err
	}
	tables, err := d.PolicyTables()
	if err != nil {
		return err
	}
	var hops []probe.Hop
	for _, h := range tables.Hops {
		if len(h.Probes) > 0 {
			if h.Table&connChose != 0 {
				return refusals.Errorf("NextHop", h.Name, "spec.table", "NextHop %s probes with table %d, whose highest bit the connections' marks keep for themselves; take a table below 2147483648", h.Name, h.Table)
			}
			hops = append(hops, probe.Hop{Name: h.Name, Table: h.Table, Addresses: h.Probes})
		}
	}
	if len(hops) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(hops, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, probe.File), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, probe.Ruleset), []byte(probeRuleset()), 0o644)
}

// probeRuleset returns the nftables table of router-probe.service. Its chain runs after
// policy-routing. If a rule gave a connection's first packet the table of a next hop in the set
// down, the chain sends the connection to the main table. For this, it removes the packet's target
// and sets probeDiverted for the pass with a VRF's device.
//
// The connection gets the mark connChose, for which no packet mark is restored. It therefore stays
// in the main table when the next hop answers again. Only connections that are not confirmed yet
// are changed, so existing ones keep their path.
func probeRuleset() string {
	return fmt.Sprintf(`# The table of router-probe.service, rendered by chalkos-router render router-probe. Loading the
# file replaces the table inet %[1]s, whose set down router-probe.service fills.
table inet %[1]s
delete table inet %[1]s
table inet %[1]s {
	set down {
		type mark
	}

	chain prerouting {
		type filter hook prerouting priority mangle + 21; policy accept;
		ct status ! confirmed ct mark @down counter meta mark set meta mark & 0x%08x | 0x%08x ct mark set 0x%08x
	}
}
`, probe.NftTable, ^uint32(policyMarkMask), uint32(probeDiverted), uint32(connChose))
}
