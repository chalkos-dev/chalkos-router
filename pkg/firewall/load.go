// The comments // --8<-- mark the section the docs include.

// Package firewall loads the router's rendered firewall ruleset or a fallback.
package firewall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// ErrRefused is returned by Load if nft refused the rendered ruleset and the fallback was loaded
// instead.
var ErrRefused = errors.New("nft refused the rendered ruleset; the fallback ruleset is loaded")

// --8<-- [start:load]

// Load loads the rendered ruleset with nft. If there is none, as in maintenance mode or when
// rendering failed, it loads the ruleset fallback, which forwards nothing. If nft refuses the
// rendered ruleset, Load loads the fallback and returns ErrRefused.
func Load(ctx context.Context, run tool.Runner, ruleset, fallback string, stderr io.Writer) error {
	loadFallback := func() error {
		if _, err := tool.Run(ctx, run, "nft", "-f", fallback); err != nil {
			return fmt.Errorf("load the fallback ruleset %s: %w", fallback, err)
		}
		return nil
	}
	if _, err := os.Stat(ruleset); err != nil {
		fmt.Fprintln(stderr, "the node has no rendered ruleset; loading the fallback ruleset, which forwards nothing")
		return loadFallback()
	}
	if _, err := tool.Run(ctx, run, "nft", "-f", ruleset); err == nil {
		return nil
	}
	fmt.Fprintf(stderr, "nft refused %s; loading the fallback ruleset, which forwards nothing\n", ruleset)
	if err := loadFallback(); err != nil {
		return err
	}
	return ErrRefused
}

// --8<-- [end:load]
