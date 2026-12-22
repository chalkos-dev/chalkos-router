package probe

import (
	"context"
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// Firewall loads the nftables table on a reset, adds a table's mark to the set and removes it, and
// removes the nftables table.
func TestFirewall(t *testing.T) {
	r := &tooltest.Runner{}
	fw := Firewall{Ctx: context.Background(), Run: r, Ruleset: "/out/probe.nft"}
	for _, err := range []error{fw.Reset(), fw.Divert(200, false), fw.Restore(200, false), fw.Remove()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"nft -f /out/probe.nft",
		"nft add element inet router-probe down { 0x000000c8 }",
		"nft destroy element inet router-probe down { 0x000000c8 }",
		"nft destroy table inet router-probe",
	}
	if !slices.Equal(r.Calls, want) {
		t.Errorf("calls %q, want %q", r.Calls, want)
	}
}
