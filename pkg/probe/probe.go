// The comments // --8<-- mark the section the docs include.

// Package probe probes the next hops of the NextHop documents that have a probe. chalkos-router
// probe watch sends echo requests to each next hop's addresses every second. While none of them
// answers, new connections for which the firewall chose the next hop's table use the main table.
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/netip"
	"os"
	"time"
)

// File is the name of the file in the output router-probe with the next hops that have a probe.
const File = "probe.json"

const (
	// Interval is the time between two rounds of echo requests. A round also waits this long for
	// the replies.
	Interval = time.Second
	// Rounds is the number of consecutive rounds without any answer after which a next hop's table
	// is diverted, and of consecutive rounds with an answer after which it is restored.
	Rounds = 5
)

// Hop is a next hop with a probe in File. It has the routing table for the next hop and the
// addresses to probe, all of the next hop's family.
type Hop struct {
	Name      string       `json:"name"`
	Table     uint32       `json:"table"`
	Addresses []netip.Addr `json:"addresses"`
}

// Read reads the next hops from the file at path. If there is no file, there are none.
func Read(path string) ([]Hop, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var hops []Hop
	if err := json.Unmarshal(data, &hops); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return hops, nil
}

// Pinger sends an echo request to each address, waits for timeout and reports the addresses that
// answered in time.
type Pinger interface {
	Ping(ctx context.Context, addrs []netip.Addr, timeout time.Duration) (map[netip.Addr]bool, error)
}

// Kernel diverts the traffic of a next hop's table, for the next hop's family, to the main table
// and restores it.
type Kernel interface {
	Divert(table uint32, v6 bool) error
	Restore(table uint32, v6 bool) error
	// Reset restores every table.
	Reset() error
}

// --8<-- [start:health]

// health is a next hop's state. down is set while its table is diverted. It also counts the
// consecutive rounds that disagreed with the state.
type health struct {
	down   bool
	streak int
}

// round counts a round. answered tells whether any address of the next hop answered. round reports
// whether the next hop went down or came back.
func (h *health) round(answered bool) bool {
	if answered != h.down {
		h.streak = 0
		return false
	}
	h.streak++
	if h.streak < Rounds {
		return false
	}
	h.down, h.streak = !h.down, 0
	return true
}

// --8<-- [end:health]

// Watch removes all diversions and probes the hops until ctx ends. Every hop counts as up at the
// start. Watch diverts a hop's table after Rounds consecutive rounds without an answer from any of
// its addresses, and restores it after Rounds consecutive rounds with one. If a change fails, Watch
// tries again in the next round.
func Watch(ctx context.Context, hops []Hop, p Pinger, k Kernel, logger *log.Logger) error {
	if err := k.Reset(); err != nil {
		return fmt.Errorf("remove the diversions: %w", err)
	}
	var addrs []netip.Addr
	for _, h := range hops {
		addrs = append(addrs, h.Addresses...)
	}
	states := make([]health, len(hops))
	// applied tells whether the kernel has a hop's current state. It is false after a failed
	// change.
	applied := make([]bool, len(hops))
	for i := range applied {
		applied[i] = true
	}
	for {
		// A round takes the whole timeout, because replies may arrive until then.
		answered, err := p.Ping(ctx, addrs, Interval)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("probe: %w", err)
		}
		for i, h := range hops {
			if states[i].round(anyOf(answered, h.Addresses)) {
				applied[i] = false
				if states[i].down {
					logger.Printf("next hop %s is down: none of its probe addresses answered in %d rounds", h.Name, Rounds)
				} else {
					logger.Printf("next hop %s is up: a probe address answered in %d rounds", h.Name, Rounds)
				}
			}
			if !applied[i] {
				applied[i] = apply(k, h, states[i].down, logger)
			}
		}
	}
}

// apply diverts or restores the hop's table and reports whether that succeeded.
func apply(k Kernel, h Hop, down bool, logger *log.Logger) bool {
	change, verb := k.Restore, "restore"
	if down {
		change, verb = k.Divert, "divert"
	}
	if err := change(h.Table, h.Addresses[0].Is6()); err != nil {
		logger.Printf("%s the table %d of next hop %s: %v", verb, h.Table, h.Name, err)
		return false
	}
	return true
}

func anyOf(answered map[netip.Addr]bool, addrs []netip.Addr) bool {
	for _, a := range addrs {
		if answered[a] {
			return true
		}
	}
	return false
}
