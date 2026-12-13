// Package status reads BGP sessions and BGP and OSPF routes from the local FRR daemons.
package status

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Peer is a BGP session of the local FRR: its VRF, the name of its peer group without peer-, as a
// renderer names the group after the session's document, and its neighbour, the interface or
// address FRR keys it by.
type Peer struct {
	VRF      string `json:"vrf"`
	Name     string `json:"name"`
	Neighbor string `json:"neighbor"`
	// State is FRR's state of the session, such as Established or Active.
	State string `json:"state"`
	// Shutdown tells whether the config shuts the session or its instance down, which FRR reports
	// as Idle, as a failed session.
	Shutdown bool `json:"shutdown"`
	// UptimeSeconds is how long an established session has been up; zero otherwise.
	UptimeSeconds uint64 `json:"uptimeSeconds"`
	// Connections is how often the session was established since bgpd created it, which it does
	// as it starts and as a config adds the session.
	Connections      uint32 `json:"connections"`
	PrefixesReceived uint32 `json:"prefixesReceived"`
	PrefixesSent     uint32 `json:"prefixesSent"`
	// BFD is the session's BFD state, up, down, admin-down or unknown; empty without BFD.
	BFD string `json:"bfd,omitempty"`
}

// NeighborsCommand lists the sessions of every VRF's instance.
const NeighborsCommand = "show bgp vrf all neighbors json"

// ReadPeers reads FRR's local sessions through vtysh, the program of that path.
func ReadPeers(ctx context.Context, run tool.Runner, vtysh string) ([]*Peer, error) {
	out, err := Query(ctx, run, vtysh, NeighborsCommand)
	if err != nil {
		return nil, err
	}
	return ParsePeers(out)
}

// Query runs a fixed show command with vtysh, the program of that path, with a bounded wait.
func Query(ctx context.Context, run tool.Runner, vtysh, command string) ([]byte, error) {
	const timeout = 5 * time.Second
	budget, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := run.Exec(budget, tool.Cmd{Name: vtysh, Args: []string{"-c", command}, Quiet: true})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(budget.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("vtysh did not answer within %v", timeout)
		}
		return nil, err
	}
	return out, nil
}

func vrfOrder(name string) string {
	if name == "default" {
		return ""
	}
	return name
}

// neighbor is a session as show bgp vrf all neighbors json prints it.
type neighbor struct {
	PeerGroup         string `json:"peerGroup"`
	State             string `json:"bgpState"`
	AdminShutDown     bool   `json:"adminShutDown"`
	UpMsec            uint64 `json:"bgpTimerUpMsec"`
	Connections       uint32 `json:"connectionsEstablished"`
	AddressFamilyInfo map[string]struct {
		Accepted uint32 `json:"acceptedPrefixCounter"`
		Sent     uint32 `json:"sentPrefixCounter"`
	} `json:"addressFamilyInfo"`
	BFD *struct {
		Status string `json:"status"`
	} `json:"peerBfdInfo"`
}

// ParsePeers reads the sessions of show bgp vrf all neighbors json, an object per VRF of its
// vrfId, its vrfName and its sessions keyed by interface or address. It orders sessions by VRF,
// default first, then by BGPPeer document and neighbour. A session of no
// BGPPeer's peer group is left out; FRR prints {} without a BGP instance.
func ParsePeers(data []byte) ([]*Peer, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("bgpd did not answer")
	}
	var vrfs map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &vrfs); err != nil {
		return nil, fmt.Errorf("read FRR's BGP neighbours: %w", err)
	}
	var peers []*Peer
	for vrf, entries := range vrfs {
		for key, raw := range entries {
			// vrfId and vrfName are no sessions.
			if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
				continue
			}
			var n neighbor
			if err := json.Unmarshal(raw, &n); err != nil {
				return nil, fmt.Errorf("read FRR's BGP neighbour %s of the VRF %s: %w", key, vrf, err)
			}
			name, ok := strings.CutPrefix(n.PeerGroup, "peer-")
			if !ok {
				continue
			}
			p := &Peer{VRF: vrf, Name: name, Neighbor: key, State: n.State, Shutdown: n.AdminShutDown, Connections: n.Connections}
			if n.State == "Established" {
				p.UptimeSeconds = n.UpMsec / 1000
			}
			for _, af := range n.AddressFamilyInfo {
				p.PrefixesReceived += af.Accepted
				p.PrefixesSent += af.Sent
			}
			if n.BFD != nil {
				p.BFD = bfdState(n.BFD.Status)
			}
			peers = append(peers, p)
		}
	}
	slices.SortFunc(peers, func(a, b *Peer) int {
		return cmp.Or(strings.Compare(vrfOrder(a.VRF), vrfOrder(b.VRF)), strings.Compare(a.Name, b.Name), strings.Compare(a.Neighbor, b.Neighbor))
	})
	return peers, nil
}

// bfdState is FRR's BFD status, Up, Down, Admin Down or Unknown, as the status names it: up, down,
// admin-down or unknown.
func bfdState(s string) string {
	switch s := strings.ToLower(s); s {
	case "up", "down":
		return s
	case "admin down":
		return "admin-down"
	}
	return "unknown"
}
