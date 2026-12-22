package nat64

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// Sessions prints the sessions of each protocol and stops at the first one for which jool fails.
func TestSessions(t *testing.T) {
	r := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "jool -i edge session display --numeric --tcp", Out: "tcp\n"},
		{Prefix: "jool -i edge session display --numeric --udp", Out: "udp\n", Err: errors.New("exit status 3")},
	}}
	var out bytes.Buffer
	if err := Sessions(context.Background(), r, "jool", "edge", &out); err == nil {
		t.Error("a failing jool passed")
	}
	if out.String() != "tcp\nudp\n" || !slices.Equal(r.Calls, []string{"jool -i edge session display --numeric --tcp", "jool -i edge session display --numeric --udp"}) {
		t.Errorf("printed %q after %q", out.String(), r.Calls)
	}
}
