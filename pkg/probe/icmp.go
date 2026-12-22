package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"time"
)

// These are the ICMP types of echo requests and replies.
const (
	echoRequest4 = 8
	echoReply4   = 0
	echoRequest6 = 128
	echoReply6   = 129
)

// tokenSize is the size in bytes of a round's token, which is the data of its echo requests.
const tokenSize = 16

// ICMP sends pings over raw ICMP sockets, one for each family it was opened for. The echo
// identifier is random. The data is a random token per round, which a reply must contain. A host
// that cannot see the requests therefore cannot forge replies.
type ICMP struct {
	v4, v6 net.PacketConn
	id     uint16
	seq    uint16
}

// NewICMP opens raw ICMP sockets for the families of addrs. This requires CAP_NET_RAW.
func NewICMP(addrs []netip.Addr) (*ICMP, error) {
	p := &ICMP{id: uint16(mrand.Uint32())}
	for _, a := range addrs {
		var err error
		switch {
		case a.Is4() && p.v4 == nil:
			p.v4, err = net.ListenPacket("ip4:icmp", "0.0.0.0")
		case a.Is6() && p.v6 == nil:
			p.v6, err = net.ListenPacket("ip6:ipv6-icmp", "::")
		}
		if err != nil {
			p.Close()
			return nil, err
		}
	}
	return p, nil
}

// Close closes the sockets.
func (p *ICMP) Close() {
	for _, c := range []net.PacketConn{p.v4, p.v6} {
		if c != nil {
			c.Close()
		}
	}
}

// Ping sends an echo request to each address and reports those whose reply arrived within timeout.
// An address without a route counts as one that did not answer.
func (p *ICMP) Ping(ctx context.Context, addrs []netip.Addr, timeout time.Duration) (map[netip.Addr]bool, error) {
	p.seq++
	token := rand.Text()[:tokenSize]
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	answered := map[netip.Addr]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range []net.PacketConn{p.v4, p.v6} {
		if c == nil {
			continue
		}
		if err := c.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		wg.Go(func() {
			buf := make([]byte, 1500)
			for {
				n, from, err := c.ReadFrom(buf)
				if err != nil {
					return
				}
				ip, ok := from.(*net.IPAddr)
				if !ok {
					continue
				}
				addr, _ := netip.AddrFromSlice(ip.IP)
				if isReply(buf[:n], addr.Unmap().Is6(), p.id, p.seq, []byte(token)) {
					mu.Lock()
					answered[addr.Unmap()] = true
					mu.Unlock()
				}
			}
		})
	}
	for _, a := range addrs {
		c := p.v4
		if a.Is6() {
			c = p.v6
		}
		// If the kernel refuses to send, for example without a route, the address counts as
		// unanswered.
		_, _ = c.WriteTo(echo(a.Is6(), p.id, p.seq, []byte(token)), &net.IPAddr{IP: a.AsSlice()})
	}
	wg.Wait()
	return answered, nil
}

// echo returns an echo request with the given identifier, sequence number and data. For ICMPv6, the
// kernel computes the checksum.
func echo(v6 bool, id, seq uint16, data []byte) []byte {
	b := append(make([]byte, 8, 8+len(data)), data...)
	b[0] = echoRequest4
	if v6 {
		b[0] = echoRequest6
	}
	binary.BigEndian.PutUint16(b[4:], id)
	binary.BigEndian.PutUint16(b[6:], seq)
	if !v6 {
		binary.BigEndian.PutUint16(b[2:], checksum(b))
	}
	return b
}

// isReply reports whether the message is an echo reply with the given identifier, sequence number
// and data.
func isReply(b []byte, v6 bool, id, seq uint16, data []byte) bool {
	want := byte(echoReply4)
	if v6 {
		want = echoReply6
	}
	return len(b) >= 8 && b[0] == want && b[1] == 0 && binary.BigEndian.Uint16(b[4:]) == id && binary.BigEndian.Uint16(b[6:]) == seq && bytes.Equal(b[8:], data)
}

// checksum returns the Internet checksum as defined by RFC 1071.
func checksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}
