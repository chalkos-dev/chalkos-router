// Package probe probes the next hops of the NextHop documents that have a probe: chalkos-router
// probe watch sends echo requests to each next hop's addresses every second and diverts the next
// hop's table to the main table while none of them answers.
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

// File is the file of the output router-probe: the next hops with a probe.
const File = "probe.json"

const (
	// Interval is the time between two rounds of echo requests, and how long a round waits for
	// the replies.
	Interval = time.Second
	// Rounds is the number of rounds in a row in which none of a next hop's addresses answered
	// that divert its table, and in which one answered that restore it.
	Rounds = 5
)

// Hop is a next hop with a probe, in File: the table it routes and the addresses it probes, all of
// the next hop's family.
type Hop struct {
	Name      string       `json:"name"`
	Table     uint32       `json:"table"`
	Addresses []netip.Addr `json:"addresses"`
}

// Read reads the next hops of the file at path; none without the file.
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

// Pinger sends an echo request to each address and reports, once timeout passed, the addresses
// that answered within it.
type Pinger interface {
	Ping(ctx context.Context, addrs []netip.Addr, timeout time.Duration) (map[netip.Addr]bool, error)
}

// Kernel diverts a next hop's table to the main table and restores it.
type Kernel interface {
	// Divert sends the traffic of the table's family on to the main table.
	Divert(table uint32, v6 bool) error
	// Restore removes the table's diversion.
	Restore(table uint32, v6 bool) error
	// Reset removes every diversion.
	Reset() error
}

// health is a next hop's state: down while its table is diverted, and the rounds in a row that
// went against it.
type health struct {
	down   bool
	streak int
}

// round counts a round in which an address of the next hop answered or none did, and reports
// whether the next hop went down or came back with it.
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

// Watch removes every diversion and probes the hops until ctx ends, taking each as up at the start.
// It diverts a hop's table once none of its addresses answered for Rounds rounds and restores it
// once one answered for Rounds rounds. A diversion that fails is tried again in the next round.
func Watch(ctx context.Context, hops []Hop, p Pinger, k Kernel, logger *log.Logger) error {
	if err := k.Reset(); err != nil {
		return fmt.Errorf("remove the diversions: %w", err)
	}
	var addrs []netip.Addr
	for _, h := range hops {
		addrs = append(addrs, h.Addresses...)
	}
	states := make([]health, len(hops))
	// applied is whether the kernel holds a hop's state, false after a failed change.
	applied := make([]bool, len(hops))
	for i := range applied {
		applied[i] = true
	}
	for {
		// A round lasts the timeout, which the replies have to arrive in.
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

// apply diverts or restores the hop's table and reports whether that worked.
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
