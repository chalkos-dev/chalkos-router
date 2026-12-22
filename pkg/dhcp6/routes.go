package dhcp6

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos-router/pkg/derive"
	"github.com/chalkos-dev/chalkos-router/pkg/keaconf"
)

// Kea does not install routes for the prefixes its DHCPv6 servers delegate. Two programs do this
// instead:
//
//   - chalkos-router-dhcp6-pd is Kea's run_script hook and runs as the user kea. It records each
//     delegated prefix in PDRecordDir as a file <link>_<address>_<length> with the client's
//     link-local address and the lease's end in Unix seconds. It removes the file when the lease ends.
//   - chalkos-router dhcp6 routes runs as root. It routes each recorded prefix that the rendered
//     configs delegate on its link, and removes the other routes with the protocol PDProtocol.
//
// The second does not trust the records. It follows no links, only reads a few bytes of regular
// files and removes no file.

// PDRecordDir is where chalkos-router-dhcp6-pd records the delegated prefixes. The user kea owns
// it, but not its parent, so kea cannot replace the directory. The hook first writes a record to
// PDRecordDir.new in the same parent and then renames it. Kea's sandbox binds the whole parent,
// because a rename must stay on one mount.
const PDRecordDir = "/var/lib/router-dhcp6-pd/records"

// MaxPDRecords limits the live records that ReadPDRecords routes; the renderer keeps all pools
// within this limit. maxPDRecordSize limits a record's size in bytes; longer files are ignored.
const (
	MaxPDRecords    = derive.MaxDelegated
	maxPDRecordSize = 128
)

// PDProtocol is the protocol number of the routes of delegated prefixes. The routes hook shows it
// as dhcp-pd.
const PDProtocol = 65

// PDPool is a range from which an IPv6 subnet of the output kea delegates prefixes of length Length
// to clients on its link in the VRF. A lease lasts at most Valid.
type PDPool struct {
	VRF, Link string
	Range     netip.Prefix
	Length    int
	Valid     time.Duration
}

// ParseKea6Pools reads the ranges of delegated prefixes from a DHCPv6 config of the output kea. vrf
// is the VRF of the config's server.
func ParseKea6Pools(vrf string, data []byte) ([]PDPool, error) {
	var c keaconf.Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("read Kea's config: %w", err)
	}
	if c.Dhcp6 == nil {
		return nil, nil
	}
	var out []PDPool
	for _, s := range c.Dhcp6.Subnet6 {
		for _, p := range s.PDPools {
			if !p.Prefix.IsValid() {
				return nil, errors.New("read Kea's config: a pd-pool names no prefix")
			}
			r, err := p.Prefix.Prefix(p.PrefixLen)
			if err != nil {
				return nil, fmt.Errorf("read Kea's config: %w", err)
			}
			out = append(out, PDPool{VRF: vrf, Link: s.Interface, Range: r, Length: p.DelegatedLen, Valid: time.Duration(s.ValidLifetime) * time.Second})
		}
	}
	return out, nil
}

// PDRoute is the route of a delegated prefix. It goes to the link-local address Via on Link, in the
// VRF, until Ends.
type PDRoute struct {
	VRF, Link string
	Prefix    netip.Prefix
	Via       netip.Addr
	Ends      time.Time
}

// pdRecordName parses a record's file name into its link and delegated prefix. The link's name may
// contain underscores.
func pdRecordName(name string) (string, netip.Prefix, bool) {
	i := strings.LastIndexByte(name, '_')
	if i < 0 {
		return "", netip.Prefix{}, false
	}
	j := strings.LastIndexByte(name[:i], '_')
	if j <= 0 {
		return "", netip.Prefix{}, false
	}
	link, address, length := name[:j], name[j+1:i], name[i+1:]
	a, err := netip.ParseAddr(address)
	if err != nil || !a.Is6() || a.Zone() != "" {
		return "", netip.Prefix{}, false
	}
	bits, err := strconv.Atoi(length)
	if err != nil {
		return "", netip.Prefix{}, false
	}
	p, err := a.Prefix(bits)
	if err != nil || p.Addr() != a {
		return "", netip.Prefix{}, false
	}
	return link, p, true
}

// pdRecord parses a record's link-local address and end. via is invalid if the record has no valid
// address.
func pdRecord(data []byte) (via netip.Addr, ends time.Time, ok bool) {
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return via, ends, false
	}
	end, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return via, ends, false
	}
	if a, err := netip.ParseAddr(fields[0]); err == nil && a.Is6() && a.IsLinkLocalUnicast() && a.Zone() == "" {
		via = a
	}
	return via, time.Unix(end, 0), true
}

// pdRoute returns the route of a record to via until ends. There is none if via is invalid or no
// pool delegates the prefix on the link. The route ends at the latest when a lease of the pool
// would.
func pdRoute(link string, prefix netip.Prefix, via netip.Addr, ends time.Time, pools []PDPool, now time.Time) (PDRoute, bool) {
	if !via.IsValid() {
		return PDRoute{}, false
	}
	for _, p := range pools {
		if p.Link == link && p.Length == prefix.Bits() && p.Range.Contains(prefix.Addr()) {
			if p.Valid > 0 && ends.After(now.Add(p.Valid)) {
				ends = now.Add(p.Valid)
			}
			return PDRoute{VRF: p.VRF, Link: link, Prefix: prefix, Via: via, Ends: ends}, true
		}
	}
	return PDRoute{}, false
}
