package render

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/probe"
)

// RouterProbe renders the output router-probe: probe.File, the NextHops with a probe by table, and
// probe.Ruleset, the table of router-probe.service, in out; no file without a probe.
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

// probeRuleset is the table of router-probe.service. Its chain runs after the chain
// policy-routing and sends a new connection whose mark is the table of a next hop in the set down
// to the main table: it clears the packet's target and gives the connection connChose, which
// restores no mark, so the connection stays in the main table once the next hop answers again.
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
		ct state new ct mark @down counter meta mark set meta mark & 0x%08x ct mark set 0x%08x
	}
}
`, probe.NftTable, ^uint32(policyMarkMask), uint32(connChose))
}
