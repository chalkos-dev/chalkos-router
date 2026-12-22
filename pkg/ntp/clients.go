// Package ntp has the diagnostic of the router's time server, which asks chronyd through chronyc.
package ntp

import (
	"context"
	"io"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Clients prints the NTP clients that chronyd has answered, in the format of chronyc -n clients,
// then an empty line and the counts of requests in the format of chronyc serverstats. chronyc is
// the path of the program, which asks the chronyd on the node's loopback addresses. If the first
// command fails, the second still runs, and Clients returns the second one's error.
func Clients(ctx context.Context, run tool.Runner, chronyc string, stdout io.Writer) error {
	out, _ := tool.Run(ctx, run, chronyc, "-h", "127.0.0.1,::1", "-n", "clients")
	if _, err := stdout.Write(append(out, '\n')); err != nil {
		return err
	}
	out, err := tool.Run(ctx, run, chronyc, "-h", "127.0.0.1,::1", "serverstats")
	if _, werr := stdout.Write(out); werr != nil {
		return werr
	}
	return err
}
