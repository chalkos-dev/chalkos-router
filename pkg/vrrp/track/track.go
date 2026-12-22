// Package track lowers the priority of a virtual router while a link or route that it tracks is
// down. frr.service's fill checks the kernel and writes the lowered priorities into FRR's config.
// chalkos-router vrrp track reloads frr.service whenever they change.
package track

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
)

// File is the name of the file with the tracked virtual routers in the output frr, next to
// frr.conf.
const File = "vrrp-track.json"

// Router is a virtual router that tracks links and routes. It runs at Priority while one of the
// links is down or the table has no route for one of the prefixes.
type Router struct {
	VRID     int            `json:"vrid"`
	Table    uint32         `json:"table"`
	Links    []string       `json:"links"`
	Routes   []netip.Prefix `json:"routes"`
	Priority int            `json:"priority"`
}

// Read reads the tracked virtual routers from the file at path. If there is no file, there are
// none.
func Read(path string) ([]Router, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var routers []Router
	if err := json.Unmarshal(data, &routers); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return routers, nil
}

// Kernel reports whether a link is up and whether a table has a route for a prefix that can carry
// traffic.
type Kernel interface {
	LinkUp(name string) (bool, error)
	HasRoute(table uint32, p netip.Prefix) (bool, error)
}

// Lowered returns the priorities, by VRID, of the routers with a link or route that is down. It
// also returns the reasons in the routers' order, as "virtual router <vrid> at priority <priority>:
// <what is down>".
func Lowered(k Kernel, routers []Router) (map[int]int, []string, error) {
	out := map[int]int{}
	var why []string
	for _, r := range routers {
		down, err := downOf(k, r)
		if err != nil {
			return nil, nil, err
		}
		if down != "" {
			out[r.VRID] = r.Priority
			why = append(why, fmt.Sprintf("virtual router %d at priority %d: %s", r.VRID, r.Priority, down))
		}
	}
	return out, why, nil
}

// downOf returns the first link or route of the router that is down, or "" if all are up.
func downOf(k Kernel, r Router) (string, error) {
	for _, l := range r.Links {
		up, err := k.LinkUp(l)
		if err != nil {
			return "", err
		}
		if !up {
			return "link " + l + " is down", nil
		}
	}
	for _, p := range r.Routes {
		ok, err := k.HasRoute(r.Table, p.Masked())
		if err != nil {
			return "", err
		}
		if !ok {
			return fmt.Sprintf("table %d holds no usable route of %s", r.Table, p.Masked()), nil
		}
	}
	return "", nil
}
