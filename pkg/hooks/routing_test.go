package hooks

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/frr/status"
	"github.com/chalkos-dev/chalkos-router/pkg/kernel"
	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

func TestIncompleteRoutingSnapshot(t *testing.T) {
	interrupted := errors.New("interrupted")
	markers := holdStatus{held: true, rebooted: true, record: &hold{BootID: "previous", Since: time.Unix(1, 0).UTC()}}
	for name, s := range map[string]routingSnapshot{
		"BGP":          {peersErr: interrupted},
		"OSPF":         {neighboursErr: interrupted},
		"VRRP":         {routersErr: interrupted},
		"gateway VRFs": {gatewaysErr: interrupted},
	} {
		t.Run(name, func(t *testing.T) {
			// Incomplete data must not allow a release, even if it looks healthy.
			s.peers = []*status.Peer{{Name: "fabric", State: "Established"}}
			s.routers = []*status.VRRPRouter{{Interface: "lan0", State: "Backup"}}
			for _, check := range []routingCheck{readyGate, manualRelease} {
				if why, err := s.readiness(check); !errors.Is(err, interrupted) || why != "" {
					t.Fatalf("readiness(%v) = %q, %v", check, why, err)
				}
			}
			blocks := routingBlocks("r1", s, markers)
			if len(blocks) < 2 || !strings.HasPrefix(blocks[len(blocks)-1].Line, "vrrp: held for an upgrade since ") {
				t.Fatalf("incomplete observations suggested releasing a hold: %+v", blocks)
			}
			if s.peersErr == nil && (blocks[0].Table == nil || blocks[0].Table.Rows[0][1] != "fabric") {
				t.Fatalf("lost the independent BGP observation: %+v", blocks)
			}
		})
	}
}

func TestReadinessPolicies(t *testing.T) {
	s := routingSnapshot{peers: []*status.Peer{
		{Name: "active", State: "Established"},
		{Name: "maintenance", Neighbor: "eth2", Shutdown: true, State: "Idle"},
	}}
	if why, err := s.readiness(readyGate); why != "" || err != nil {
		t.Fatalf("ready gate: %q, %v", why, err)
	}
	if why, err := s.readiness(manualRelease); err != nil || why != "BGP sessions not established: maintenance (eth2) shutdown" {
		t.Fatalf("manual release: %q, %v", why, err)
	}
}

func TestReleaseHoldRetriesOnIncompleteLinks(t *testing.T) {
	h := vrrpRouter(t, func(s string) string { return strings.ReplaceAll(s, "Initialize", "Backup") })
	run := h.o.Run.(*tooltest.Runner)
	run.Rules[0].Out = tenantSessions("Established")
	h.o.Links = func() ([]kernel.Link, error) {
		return []kernel.Link{{Name: "lan0"}, {Name: "guest0"}}, errors.New("interrupted dump")
	}
	touch(t, h.o.VRRPHold)
	r := call(t, h, "release-hold", nil)
	if r.GetResult() != hookv1.RunResponse_RESULT_RETRY || !strings.Contains(r.GetMessage(), "interrupted dump") {
		t.Fatalf("release-hold = %v", r)
	}
	if _, err := os.Stat(h.o.VRRPHold); err != nil || slices.Contains(run.Calls, "/bin/systemctl reload frr.service") {
		t.Fatalf("hold = %v, calls = %v", err, run.Calls)
	}
	if _, err := os.Stat(h.restoring()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restoring marker: %v", err)
	}
}
