package render

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/probe"
)

// RouterProbe renders the output router-probe: probe.File in out, the NextHops with a probe, by
// table; no file without one.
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
	return os.WriteFile(filepath.Join(out, probe.File), append(data, '\n'), 0o644)
}
