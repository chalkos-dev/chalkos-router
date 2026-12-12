package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"slices"
	"testing"
	"time"
)

// script answers the rounds of a test: in round i the addresses of rounds[i], and it ends the
// test's context in the round after the last.
type script struct {
	rounds [][]netip.Addr
	i      int
	cancel context.CancelFunc
}

func (s *script) Ping(_ context.Context, _ []netip.Addr, _ time.Duration) (map[netip.Addr]bool, error) {
	if s.i == len(s.rounds) {
		s.cancel()
		return nil, nil
	}
	answered := map[netip.Addr]bool{}
	for _, a := range s.rounds[s.i] {
		answered[a] = true
	}
	s.i++
	return answered, nil
}

// kernel records the calls that change a table, as "divert 200 v6" and "restore 200 v4", and
// "reset", and fails the calls that fail holds, once each.
type kernel struct {
	calls    []string
	fail     map[string]bool
	diverted map[uint32]bool
}

func (k *kernel) call(verb string, table uint32, v6 bool) error {
	family := map[bool]string{false: "v4", true: "v6"}[v6]
	c := fmt.Sprintf("%s %d %s", verb, table, family)
	if k.fail[c] {
		delete(k.fail, c)
		return errors.New("refused")
	}
	if down := verb == "divert"; k.diverted[table] != down {
		k.diverted[table] = down
		k.calls = append(k.calls, c)
	}
	return nil
}

func (k *kernel) Divert(table uint32, v6 bool) error  { return k.call("divert", table, v6) }
func (k *kernel) Restore(table uint32, v6 bool) error { return k.call("restore", table, v6) }
func (k *kernel) Reset() error                        { k.calls = append(k.calls, "reset"); return nil }

// rounds is n rounds in which addrs answer.
func rounds(n int, addrs ...netip.Addr) [][]netip.Addr {
	out := make([][]netip.Addr, n)
	for i := range out {
		out[i] = addrs
	}
	return out
}

// Watch removes the diversions first, diverts a hop's table after Rounds rounds without an answer
// from any of its addresses, restores it after Rounds rounds with one, keeps a hop up while one of
// its addresses answers, makes a failed change in the next round and a diversion that went away
// again.
func TestWatch(t *testing.T) {
	a, b := netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("192.0.2.54")
	c := netip.MustParseAddr("2001:db8::53")
	hops := []Hop{{Name: "b4", Table: 200, Addresses: []netip.Addr{a, b}}, {Name: "b6", Table: 201, Addresses: []netip.Addr{c}}}
	for name, tc := range map[string]struct {
		rounds [][]netip.Addr
		fail   []string
		want   []string
	}{
		"up":                  {rounds: rounds(20, a, c), want: []string{"reset"}},
		"one address answers": {rounds: rounds(20, b, c), want: []string{"reset"}},
		"a miss short of Rounds": {
			rounds: slices.Concat(rounds(Rounds-1, c), rounds(1, a, c), rounds(Rounds-1, c)),
			want:   []string{"reset"},
		},
		"down": {rounds: rounds(Rounds, c), want: []string{"reset", "divert 200 v4"}},
		"down and back": {
			rounds: slices.Concat(rounds(Rounds, c), rounds(Rounds-1, a, c), rounds(1, c), rounds(Rounds, a, c)),
			want:   []string{"reset", "divert 200 v4", "restore 200 v4"},
		},
		"both down": {rounds: rounds(Rounds), want: []string{"reset", "divert 200 v4", "divert 201 v6"}},
		"a failed diversion": {
			rounds: rounds(Rounds + 2),
			fail:   []string{"divert 201 v6"},
			want:   []string{"reset", "divert 200 v4", "divert 201 v6"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			k := &kernel{fail: map[string]bool{}, diverted: map[uint32]bool{}}
			for _, f := range tc.fail {
				k.fail[f] = true
			}
			if err := Watch(ctx, hops, &script{rounds: tc.rounds, cancel: cancel}, k, log.New(io.Discard, "", 0)); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(k.calls, tc.want) || len(k.fail) > 0 {
				t.Errorf("calls %q, want %q; failures left %v", k.calls, tc.want, k.fail)
			}
		})
	}
	t.Run("a diversion that went away", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		k := &kernel{fail: map[string]bool{}, diverted: map[uint32]bool{}}
		p := &script{rounds: rounds(Rounds+2, c), cancel: cancel}
		removed := false
		gone := &removing{kernel: k, after: 2, removed: &removed}
		if err := Watch(ctx, hops[:1], p, gone, log.New(io.Discard, "", 0)); err != nil {
			t.Fatal(err)
		}
		if want := []string{"reset", "divert 200 v4", "divert 200 v4"}; !removed || !slices.Equal(k.calls, want) {
			t.Errorf("calls %q, want %q", k.calls, want)
		}
	})
}

// removing is a kernel whose diversions go away once, before its call number after, as networkd
// removes routes it did not add.
type removing struct {
	*kernel
	after   int
	n       int
	removed *bool
}

func (r *removing) Divert(table uint32, v6 bool) error {
	r.n++
	if r.n == r.after && !*r.removed {
		*r.removed = true
		r.diverted = map[uint32]bool{}
	}
	return r.kernel.Divert(table, v6)
}

// An echo request carries the identifier, the sequence number and, for IPv4, a checksum that sums
// to zero, and isReply takes a reply of the same identifier and number alone.
func TestEcho(t *testing.T) {
	req := echo(false, 0x1234, 7)
	if req[0] != echoRequest4 || checksum(req) != 0 {
		t.Errorf("echo request %x: type %d, checksum over it %#x", req, req[0], checksum(req))
	}
	if req6 := echo(true, 0x1234, 7); req6[0] != echoRequest6 || req6[2] != 0 || req6[3] != 0 {
		t.Errorf("ICMPv6 echo request %x", req6)
	}
	reply := func(typ byte, id, seq uint16) []byte {
		b := echo(false, id, seq)
		b[0] = typ
		return b
	}
	for _, c := range []struct {
		msg  []byte
		v6   bool
		want bool
	}{
		{reply(echoReply4, 0x1234, 7), false, true},
		{reply(echoReply6, 0x1234, 7), true, true},
		{reply(echoReply6, 0x1234, 7), false, false},
		{reply(echoReply4, 0x1235, 7), false, false},
		{reply(echoReply4, 0x1234, 6), false, false},
		{reply(echoRequest4, 0x1234, 7), false, false},
		{reply(echoReply4, 0x1234, 7)[:7], false, false},
	} {
		if got := isReply(c.msg, c.v6, 0x1234, 7); got != c.want {
			t.Errorf("isReply(%x, v6 %t) = %t, want %t", c.msg, c.v6, got, c.want)
		}
	}
}
