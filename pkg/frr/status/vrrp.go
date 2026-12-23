package status

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// VRRPCommand is the vtysh command that shows vrrpd's virtual routers.
const VRRPCommand = "show vrrp json"

// VRRPRouter is a virtual router of one family.
type VRRPRouter struct {
	Interface string `json:"interface"`
	VRID      int    `json:"vrid"`
	Family    string `json:"family"`
	// State is Master, Backup or Initialize. A virtual router is in Initialize while it is shut
	// down or cannot run, for example on a link without a carrier.
	State    string `json:"state"`
	Priority int    `json:"priority"`
	// Shutdown is set if the virtual router is shut down, for example during the hold of a reboot.
	Shutdown bool `json:"shutdown"`
	// Addresses are the virtual addresses of the family, without a prefix length.
	Addresses []string `json:"addresses"`
}

// Running reports whether vrrpd runs the virtual router as master or backup.
func (r *VRRPRouter) Running() bool {
	return r.State == "Master" || r.State == "Backup"
}

// ParseVRRP reads vrrpd's answer to VRRPCommand, sorted by interface and ID. For each virtual
// router, it returns one entry per family that has addresses, IPv4 first. An empty answer has no
// virtual routers.
func ParseVRRP(data []byte) ([]*VRRPRouter, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	type family struct {
		Status    string   `json:"status"`
		Priority  int      `json:"effectivePriority"`
		Addresses []string `json:"addresses"`
	}
	var routers []struct {
		VRID      int    `json:"vrid"`
		Shutdown  bool   `json:"shutdown"`
		Interface string `json:"interface"`
		V4        family `json:"v4"`
		V6        family `json:"v6"`
	}
	if err := json.Unmarshal(data, &routers); err != nil {
		return nil, fmt.Errorf("read vrrpd's virtual routers: %w", err)
	}
	var out []*VRRPRouter
	for _, r := range routers {
		for _, f := range []struct {
			name string
			family
		}{{"ipv4", r.V4}, {"ipv6", r.V6}} {
			if len(f.Addresses) == 0 {
				continue
			}
			out = append(out, &VRRPRouter{Interface: r.Interface, VRID: r.VRID, Family: f.name, State: f.Status, Priority: f.Priority, Shutdown: r.Shutdown, Addresses: f.Addresses})
		}
	}
	return out, nil
}
