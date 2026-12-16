package hooks

import (
	"context"

	"github.com/chalkos-dev/chalkos/pkg/hook"
)

// Facts are what the orchestration reads of a router.
type Facts struct {
	// BGP tells whether the image runs FRR.
	BGP bool `json:"bgp"`
	// Shutdown tells whether the router announces a graceful shutdown, as before its reboot, or
	// ends one whose reload has not succeeded yet.
	Shutdown bool `json:"shutdown"`
	// Peers are the BGP sessions.
	Peers []PeerFact `json:"peers"`
	// VRRP are the virtual routers of each family.
	VRRP []VRRPFact `json:"vrrp"`
}

// VRRPFact is a virtual router of one family as the facts give it.
type VRRPFact struct {
	Interface string `json:"interface"`
	VRID      int    `json:"vrid"`
	Family    string `json:"family"`
	// State is Master, Backup or Initialize, as while it is shut down.
	State string `json:"state"`
}

// PeerFact is a BGP session as the facts give it, with the router it is a session of.
type PeerFact struct {
	Node        string `json:"node"`
	VRF         string `json:"vrf"`
	Name        string `json:"name"`
	Neighbor    string `json:"neighbor"`
	State       string `json:"state"`
	Established bool   `json:"established"`
	// Shutdown tells whether the config shuts the session down, so it is down on purpose.
	Shutdown bool `json:"shutdown"`
	// EverEstablished tells whether the session was established since bgpd created it: a session
	// a config just added, whose peer has no config for it yet, was not.
	EverEstablished bool `json:"everEstablished"`
}

// Facts reads the router's BGP sessions and virtual routers. While FRR does not answer, it
// answers RETRY.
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
	f := Facts{BGP: h.o.Vtysh != "", Shutdown: shutdown, Peers: []PeerFact{}, VRRP: []VRRPFact{}}
	for _, p := range peers {
		f.Peers = append(f.Peers, PeerFact{Node: c.Self, VRF: p.VRF, Name: p.Name, Neighbor: p.Neighbor, State: p.State, Established: p.State == "Established", Shutdown: p.Shutdown, EverEstablished: p.Connections > 0})
	}
	for _, r := range routers {
		f.VRRP = append(f.VRRP, VRRPFact{Interface: r.Interface, VRID: r.VRID, Family: r.Family, State: r.State})
	}
	return hook.OK(f, "%d BGP sessions, %d established%s", len(f.Peers), established(peers), running(routers))
}
