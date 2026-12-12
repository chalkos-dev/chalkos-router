package probe

import (
	"context"
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Ruleset is the file of the output router-probe that declares NftTable.
const Ruleset = "probe.nft"

// NftTable is the nftables table of router-probe.service, inet router-probe: a set down of the
// tables of the next hops that do not answer, and a chain that sends the new connections the
// firewall gave such a table to the main table. The firewall's loads replace the table inet router
// alone, so they keep the set.
const NftTable = "router-probe"

// Firewall diverts next hops' tables by the set down of NftTable, with nft.
type Firewall struct {
	Ctx context.Context
	Run tool.Runner
	// Ruleset is the path of the file Ruleset.
	Ruleset string
}

// Reset loads the table from Ruleset, which empties the set.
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

// Remove removes the table, as without a probed next hop.
func (f Firewall) Remove() error {
	_, err := tool.Run(f.Ctx, f.Run, "nft", "destroy", "table", "inet", NftTable)
	return err
}

func element(table uint32) string {
	return fmt.Sprintf("{ 0x%08x }", table)
}
