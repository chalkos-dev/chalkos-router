package hooks

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// hangingRunner runs tools that do not answer until their context ends.
type hangingRunner struct{}

func (hangingRunner) Exec(ctx context.Context, _ tool.Cmd) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The status shows the LLDP neighbours that networkd found, by interface, with "-" for values that
// a neighbour does not announce. A router without neighbours shows no block. If networkctl fails or
// does not answer in time, the status says so.
func TestStatusLLDP(t *testing.T) {
	status := func(out string, err error) display.Status {
		t.Helper()
		run := &tooltest.Runner{Rules: []tooltest.Rule{{Prefix: "/bin/networkctl lldp --json=short", Out: out, Err: err}}}
		s, derr := display.Decode(call(t, New(Options{Run: run, Networkctl: "/bin/networkctl"}), "status", nil).GetFacts().AsMap())
		if derr != nil {
			t.Fatal(derr)
		}
		return s
	}

	// lldp1's neighbour is networkd's own announcement, as printed by networkctl of systemd 262 in
	// the dataplane check. eth2's is a switch without a system name.
	s := status(`{"Neighbors":[
		{"InterfaceIndex":9,"InterfaceName":"lldp1","Neighbors":[{"ChassisID":"7a86a386651341a0aa1f50c419807541","RawChassisID":[7,55,97,56,54,97,51,56,54,54,53,49,51,52,49,97,48,97,97,49,102,53,48,99,52,49,57,56,48,55,53,52,49],"PortID":"lldp0","RawPortID":[5,108,108,100,112,48],"SystemName":"machine","EnabledCapabilities":128}]},
		{"InterfaceIndex":4,"InterfaceName":"eth2","Neighbors":[{"ChassisID":"52:54:00:00:00:02","RawChassisID":[4,82,84,0,0,0,2],"PortID":"swp2","RawPortID":[5,115,119,112,50],"EnabledCapabilities":4}]}
	]}`, nil)
	want := [][]string{
		{"eth2", "-", "swp2", "52:54:00:00:00:02"},
		{"lldp1", "machine", "lldp0", "7a86a386651341a0aa1f50c419807541"},
	}
	if len(s.Blocks) != 1 || s.Blocks[0].Line != "lldp:" || s.Blocks[0].Problem || s.Blocks[0].Table == nil || !reflect.DeepEqual(s.Blocks[0].Table.Rows, want) {
		t.Errorf("status = %+v, want an lldp block with rows %q", s, want)
	}

	if s := status(`{"Neighbors":[]}`, nil); len(s.Blocks) != 0 {
		t.Errorf("a router without neighbours shows %+v", s)
	}

	if s := status("", errors.New("networkd is not running")); len(s.Blocks) != 1 || s.Blocks[0].Line != "lldp: unknown: networkd is not running" || !s.Blocks[0].Problem {
		t.Errorf("a failed networkctl shows %+v", s)
	}

	hs, err := display.Decode(call(t, New(Options{Run: hangingRunner{}, Networkctl: "/bin/networkctl"}), "status", nil).GetFacts().AsMap())
	if err != nil || len(hs.Blocks) != 1 || hs.Blocks[0].Line != "lldp: unknown: "+context.DeadlineExceeded.Error() || !hs.Blocks[0].Problem {
		t.Errorf("a networkctl that does not answer shows %+v, %v", hs, err)
	}
}
