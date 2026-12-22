package nat64

import (
	"context"
	"io"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Sessions prints the TCP, UDP and ICMP sessions of the NAT64 instance, in the format of jool
// session display. jool is the path of the program, which only sees the network namespace it runs
// in. If jool fails for a protocol, Sessions stops and returns the error.
func Sessions(ctx context.Context, run tool.Runner, jool, instance string, stdout io.Writer) error {
	for _, protocol := range []string{"--tcp", "--udp", "--icmp"} {
		out, err := tool.Run(ctx, run, jool, "-i", instance, "session", "display", "--numeric", protocol)
		if _, werr := stdout.Write(out); werr != nil {
			return werr
		}
		if err != nil {
			return err
		}
	}
	return nil
}
