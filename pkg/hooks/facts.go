package hooks

import (
	"context"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// Facts are the facts that the orchestration reads from a router.
type Facts struct {
	// BGP is set if the image runs FRR.
	BGP bool `json:"bgp"`
	// Shutdown is set while the router announces a graceful shutdown, for example before its
	// reboot, and while the reload that ends it has not succeeded.
	Shutdown bool `json:"shutdown"`
	// Peers are the BGP sessions.
	Peers []PeerFact `json:"peers"`
	// VRRP are the virtual routers of each family.
	VRRP []VRRPFact `json:"vrrp"`
	// MasterOf and BackupOf are the gateways that the router is master of and runs as backup, one
	// "<vrid> (<family>) <address>" for each virtual address. The address tells apart gateways of
	// different links that have the same ID.
	MasterOf []string `json:"masterOf"`
	BackupOf []string `json:"backupOf"`
}

// VRRPFact is a virtual router of one family in the facts.
type VRRPFact struct {
	Interface string `json:"interface"`
	VRID      int    `json:"vrid"`
	Family    string `json:"family"`
	// State is Master, Backup or Initialize. A virtual router that is shut down is in Initialize.
	State string `json:"state"`
}

// PeerFact is a BGP session in the facts, with its router.
type PeerFact struct {
	Node        string `json:"node"`
	VRF         string `json:"vrf"`
	Name        string `json:"name"`
	Neighbor    string `json:"neighbor"`
	State       string `json:"state"`
	Established bool   `json:"established"`
	// Shutdown is set if the config shuts the session down, so it is down on purpose.
	Shutdown bool `json:"shutdown"`
	// EverEstablished is set if the session was established at least once since bgpd created it. It
	// is not set for a session that a config just added and whose peer has no config for it yet.
	EverEstablished bool `json:"everEstablished"`
}

// Facts reads the router's BGP sessions and virtual routers. It returns RETRY while FRR does not
// answer.
func (h *Hooks) Facts(ctx context.Context, c hook.Call, _ hook.None) hook.Result[Facts] {
	peers, err := h.peers(ctx)
	if err != nil {
		return hook.Retry[Facts](retryAfter, "FRR did not answer: %v", err)
	}
	routers, err := h.virtualRouters(ctx)
	if err != nil {
		return hook.Retry[Facts](retryAfter, "FRR did not answer: %v", err)
	}
	shutdown, err := h.holding()
	if err != nil {
		return hook.Retry[Facts](retryAfter, "%v", err)
	}
	f := Facts{BGP: h.o.Vtysh != "", Shutdown: shutdown, Peers: []PeerFact{}, VRRP: []VRRPFact{}, MasterOf: []string{}, BackupOf: []string{}}
	for _, p := range peers {
		f.Peers = append(f.Peers, PeerFact{Node: c.Self, VRF: p.VRF, Name: p.Name, Neighbor: p.Neighbor, State: p.State, Established: p.State == "Established", Shutdown: p.Shutdown, EverEstablished: p.Connections > 0})
	}
	for _, r := range routers {
		f.VRRP = append(f.VRRP, VRRPFact{Interface: r.Interface, VRID: r.VRID, Family: r.Family, State: r.State})
		switch r.State {
		case "Master":
			f.MasterOf = append(f.MasterOf, gatewaysOf(r)...)
		case "Backup":
			f.BackupOf = append(f.BackupOf, gatewaysOf(r)...)
		}
	}
	return hook.OK(f, "%d BGP sessions, %d established%s", len(f.Peers), established(peers), running(routers))
}
