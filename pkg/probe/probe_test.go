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

// script answers the rounds of a test. In round i, the addresses in rounds[i] answer. In the round
// after the last one, it ends the test's context.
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

// kernel records the calls, such as "divert 200 v6", "restore 200 v4" and "reset". Each call listed
// in fail fails once.
type kernel struct {
	calls []string
	fail  map[string]bool
}

func (k *kernel) call(verb string, table uint32, v6 bool) error {
	family := map[bool]string{false: "v4", true: "v6"}[v6]
	c := fmt.Sprintf("%s %d %s", verb, table, family)
	k.calls = append(k.calls, c)
	if k.fail[c] {
		delete(k.fail, c)
		return errors.New("refused")
	}
	return nil
}

func (k *kernel) Divert(table uint32, v6 bool) error  { return k.call("divert", table, v6) }
func (k *kernel) Restore(table uint32, v6 bool) error { return k.call("restore", table, v6) }
func (k *kernel) Reset() error                        { k.calls = append(k.calls, "reset"); return nil }

// rounds returns n rounds in which addrs answer.
func rounds(n int, addrs ...netip.Addr) [][]netip.Addr {
	out := make([][]netip.Addr, n)
	for i := range out {
		out[i] = addrs
	}
	return out
}

// Watch first removes all diversions. It diverts a hop's table after Rounds rounds without an
// answer from any of its addresses and restores it after Rounds rounds with one. A hop stays up
// while one of its addresses answers. A failed change is tried again in the next round.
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
			want:   []string{"reset", "divert 200 v4", "divert 201 v6", "divert 201 v6"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			k := &kernel{fail: map[string]bool{}}
			for _, f := range tc.fail {
				k.fail[f] = true
			}
			if err := Watch(ctx, hops, &script{rounds: tc.rounds, cancel: cancel}, k, log.New(io.Discard, "", 0)); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(k.calls, tc.want) {
				t.Errorf("calls %q, want %q", k.calls, tc.want)
			}
		})
	}
}

// An echo request has the identifier, the sequence number, the round's token as its data and, for
// IPv4, a checksum that sums to zero. isReply only accepts a reply with the same identifier, number
// and token, so a reply forged without the token does not count.
func TestEcho(t *testing.T) {
	token := []byte("0123456789abcdef")
	req := echo(false, 0x1234, 7, token)
	if req[0] != echoRequest4 || checksum(req) != 0 || string(req[8:]) != string(token) {
		t.Errorf("echo request %x: type %d, checksum over it %#x", req, req[0], checksum(req))
	}
	if req6 := echo(true, 0x1234, 7, token); req6[0] != echoRequest6 || req6[2] != 0 || req6[3] != 0 || string(req6[8:]) != string(token) {
		t.Errorf("ICMPv6 echo request %x", req6)
	}
	reply := func(typ byte, id, seq uint16, data []byte) []byte {
		b := echo(false, id, seq, data)
		b[0] = typ
		return b
	}
	for _, c := range []struct {
		msg  []byte
		v6   bool
		want bool
	}{
		{reply(echoReply4, 0x1234, 7, token), false, true},
		{reply(echoReply6, 0x1234, 7, token), true, true},
		{reply(echoReply6, 0x1234, 7, token), false, false},
		{reply(echoReply4, 0x1235, 7, token), false, false},
		{reply(echoReply4, 0x1234, 6, token), false, false},
		{reply(echoRequest4, 0x1234, 7, token), false, false},
		{reply(echoReply4, 0x1234, 7, token)[:7], false, false},
		{reply(echoReply4, 0x1234, 7, nil), false, false},
		{reply(echoReply4, 0x1234, 7, []byte("0123456789abcdeX")), false, false},
		{reply(echoReply4, 0x1234, 7, token)[:20], false, false},
	} {
		if got := isReply(c.msg, c.v6, 0x1234, 7, token); got != c.want {
			t.Errorf("isReply(%x, v6 %t) = %t, want %t", c.msg, c.v6, got, c.want)
		}
	}
}
