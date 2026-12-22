package firewall

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// Load loads the rendered ruleset, or the fallback if there is none. If nft refuses the rendered
// ruleset, it loads the fallback and fails.
func TestLoad(t *testing.T) {
	const fallback = "/nix/store/x-fallback.nft"
	for name, c := range map[string]struct {
		rendered, refuse bool
		loads            []string
		says             string
		refused          bool
	}{
		"rendered":    {rendered: true, loads: []string{"ruleset"}},
		"none":        {loads: []string{fallback}, says: "the node has no rendered ruleset; loading the fallback ruleset"},
		"refused":     {rendered: true, refuse: true, loads: []string{"ruleset", fallback}, says: "; loading the fallback ruleset, which forwards nothing", refused: true},
		"none failed": {refuse: true, loads: []string{fallback}, says: "the node has no rendered ruleset"},
	} {
		t.Run(name, func(t *testing.T) {
			r := &tooltest.Runner{}
			ruleset := filepath.Join(t.TempDir(), "ruleset.nft")
			if c.rendered {
				if err := os.WriteFile(ruleset, []byte("table inet router {}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.refuse {
				r.Rules = append(r.Rules, tooltest.Rule{Prefix: "nft -f ", Err: errors.New("exit status 1"), Times: 1})
			}
			var stderr bytes.Buffer
			err := Load(context.Background(), r, ruleset, fallback, &stderr)
			switch {
			case c.refused && !errors.Is(err, ErrRefused):
				t.Errorf("error %v, want ErrRefused", err)
			case !c.refused && (err != nil) != c.refuse:
				t.Errorf("error %v", err)
			}
			var want []string
			for _, l := range c.loads {
				want = append(want, "nft -f "+strings.Replace(l, "ruleset", ruleset, 1))
			}
			if !slices.Equal(r.Calls, want) {
				t.Errorf("calls = %q, want %q", r.Calls, want)
			}
			if !strings.Contains(stderr.String(), c.says) || (c.says == "") != (stderr.Len() == 0) {
				t.Errorf("said %q, want %q", stderr.String(), c.says)
			}
		})
	}
}
