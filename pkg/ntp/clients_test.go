package ntp

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// Clients prints chronyc's clients, an empty line and its server statistics, even if the first
// command fails. It fails if the second one does.
func TestClients(t *testing.T) {
	second := errors.New("exit status 2")
	r := &tooltest.Runner{Rules: []tooltest.Rule{
		{Prefix: "/bin/chronyc -h 127.0.0.1,::1 -n clients", Out: "Hostname NTP\n", Err: errors.New("exit status 1")},
		{Prefix: "/bin/chronyc -h 127.0.0.1,::1 serverstats", Out: "NTP packets received : 3\n", Err: second},
	}}
	var out bytes.Buffer
	if err := Clients(context.Background(), r, "/bin/chronyc", &out); !errors.Is(err, second) {
		t.Errorf("error %v, want %v", err, second)
	}
	if got := out.String(); got != "Hostname NTP\n\nNTP packets received : 3\n" {
		t.Errorf("printed %q", got)
	}
}
