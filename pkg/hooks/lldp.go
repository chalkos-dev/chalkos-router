package hooks

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// lldpAskTimeout limits the question to networkd, so that the status is ready in time. networkctl's
// varlink client would wait longer than a hook call may run.
const lldpAskTimeout = 2 * time.Second

// lldpLinks is the answer of networkctl lldp --json=short: the neighbours that networkd found, by
// link.
type lldpLinks struct {
	Neighbors []struct {
		InterfaceName string
		Neighbors     []struct {
			SystemName, PortID, ChassisID string
		}
	}
}

// lldpBlock returns the LLDP neighbours that networkd found on the links whose Network receives
// LLDP, with a row for each, sorted by interface. There is no block on an image without networkctl
// or a router without neighbours.
func (h *Hooks) lldpBlock(ctx context.Context) (display.Block, bool) {
	if h.o.Networkctl == "" {
		return display.Block{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, lldpAskTimeout)
	defer cancel()
	out, err := tool.Run(ctx, h.o.Run, h.o.Networkctl, "lldp", "--json=short")
	var links lldpLinks
	if err == nil {
		err = json.Unmarshal(out, &links)
	}
	if err != nil {
		return display.Block{Line: "lldp: unknown: " + err.Error(), Problem: true}, true
	}
	t := &display.Table{Columns: []string{"INTERFACE", "SYSTEM", "PORT", "CHASSIS"}}
	for _, l := range links.Neighbors {
		for _, n := range l.Neighbors {
			t.Rows = append(t.Rows, []string{l.InterfaceName, cmp.Or(n.SystemName, "-"), cmp.Or(n.PortID, "-"), cmp.Or(n.ChassisID, "-")})
		}
	}
	if len(t.Rows) == 0 {
		return display.Block{}, false
	}
	slices.SortFunc(t.Rows, slices.Compare)
	return display.Block{Line: "lldp:", Table: t}, true
}
