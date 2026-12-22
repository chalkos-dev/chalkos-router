package probe

import (
	"context"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Ruleset is the name of the file in the output router-probe that declares NftTable.
const Ruleset = "probe.nft"

// NftTable is the nftables table inet router-probe of router-probe.service. Its set down has the
// routing tables of the next hops that do not answer. Its chain sends new connections for which the
// firewall chose such a table to the main table. The firewall only replaces the table inet router
// when it loads, so the set stays.
const NftTable = "router-probe"

// Firewall uses nft to divert the tables of next hops through the set down of NftTable.
type Firewall struct {
	Ctx context.Context
	Run tool.Runner
	// Ruleset is the path of the file Ruleset.
	Ruleset string
}

// Reset loads the table from Ruleset. This empties the set.
func (f Firewall) Reset() error {
	_, err := tool.Run(f.Ctx, f.Run, "nft", "-f", f.Ruleset)
	return err
}

// Divert adds the table to the set.
func (f Firewall) Divert(table uint32, _ bool) error {
	_, err := tool.Run(f.Ctx, f.Run, "nft", "add", "element", "inet", NftTable, "down", element(table))
	return err
}

// Restore removes the table from the set.
func (f Firewall) Restore(table uint32, _ bool) error {
	_, err := tool.Run(f.Ctx, f.Run, "nft", "destroy", "element", "inet", NftTable, "down", element(table))
	return err
}

// Remove removes the nftables table, for when no next hop has a probe.
func (f Firewall) Remove() error {
	_, err := tool.Run(f.Ctx, f.Run, "nft", "destroy", "table", "inet", NftTable)
	return err
}

func element(table uint32) string {
	return fmt.Sprintf("{ 0x%08x }", table)
}
