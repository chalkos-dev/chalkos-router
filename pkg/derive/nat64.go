package derive

import (
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"hash/fnv"
	"net/netip"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// NAT64LinkPrefix starts the name of a NAT64's link in its VRF, n64-<name>.
const NAT64LinkPrefix = "n64-"

// NAT64Peer is the name of the veth pair's end in the NAT64's namespace.
const NAT64Peer = "nat64"

// TaygaPool is the dynamic pool from which TAYGA gives each IPv6 host its own IPv4 address. The
// addresses stay in the instance's namespace, whose source NAT translates them to the inner address
// or the explicit pool. All instances can therefore use the same pool. TAYGA's own IPv4 address is
// the pool's first host, and its IPv6 address is that address in the prefix. IPv4 hosts with
// addresses in this pool cannot be reached through the NAT64.
var TaygaPool = netip.MustParsePrefix("198.18.0.0/16")

// TaygaDevice is TAYGA's TUN device in the instance's namespace.
const TaygaDevice = "tayga"

// nat64Range has one /30 per NAT64 for its veth pair: the outer address in the VRF and the inner
// address in the namespace. An empty pool4 uses the inner address.
var nat64Range = netip.MustParsePrefix("169.254.64.0/18")

// nat64Slots is the number of /30s in nat64Range.
const nat64Slots = 1 << (30 - 18)

// mainTable is the kernel's main routing table, which the default VRF uses.
const mainTable = 254

// vrfTables returns the routing table of each VRF by name, including the default VRF.
func (d Model) vrfTables() map[string]uint32 {
	tables := map[string]uint32{DefaultVRF: mainTable}
	for _, v := range d.VRFs {
		tables[v.Name] = v.Spec.Table
	}
	return tables
}

// The kernel's ephemeral ports. The router's own connections use them, and Jool refuses them in a
// pool.
const (
	ephemeralFirst = 32768
	ephemeralLast  = 60999
)

// PoolProtocols are the protocols of a pool entry, in the order of Jool's entries.
var PoolProtocols = []string{"tcp", "udp", "icmp"}

// NAT64Instance is a NAT64 document as the translator and the firewall need it: its link n64-<name>
// in its VRF, the addresses of the link's ends and its pools.
type NAT64Instance struct {
	Name, VRF string
	// Table is the routing table of the VRF.
	Table uint32
	// Prefix is the NAT64's masked prefix, Jool's pool6.
	Prefix netip.Prefix
	// Pool4 are the entries of an explicit pool4. If it is empty, the inner address is used.
	Pool4 []PoolRange
	// Outer and Inner are the addresses of the link's end in the VRF and of its end in the
	// namespace, with the prefix length 30.
	Outer, Inner netip.Prefix
	// Pools are the distinct prefixes of an explicit pool4, in the order of its entries.
	Pools []netip.Prefix
}

// PoolRange is an entry of a NAT64's pool4: its masked prefix, its first and last port, and its
// protocols in Jool's order.
type PoolRange struct {
	Prefix      netip.Prefix
	First, Last int
	Protocols   []string
}

// NAT64Instances returns the instances of the NAT64 documents. It refuses what nat64Pools refuses,
// and a NAT64 whose name's hash gives the same link addresses as an earlier one.
func (d Model) NAT64Instances() ([]NAT64Instance, error) {
	out, err := nat64Pools(d.NAT64)
	if err != nil {
		return nil, err
	}
	var errs []error
	tables := d.vrfTables()
	// taken has the NAT64 of each slot in use.
	taken := map[int]string{}
	for i := range out {
		n := &out[i]
		table, err := render.MustGet(tables, "VRF", n.VRF)
		if err != nil {
			return nil, render.Within("NAT64 "+n.Name, err)
		}
		slot := nat64Slot(n.Name)
		n.Table = table
		n.Outer, n.Inner = nat64LinkAddresses(slot)
		if o, ok := taken[slot]; ok {
			errs = append(errs, refusals.Errorf("NAT64", n.Name, "metadata.name", "NAT64 %s and NAT64 %s both take the link addresses %s, which the hashes of their names pick; rename NAT64 %s", n.Name, o, n.Outer.Masked(), n.Name))
		} else {
			taken[slot] = n.Name
		}
		// Several entries may have the same prefix.
		for _, e := range n.Pool4 {
			if !slices.Contains(n.Pools, e.Prefix) {
				n.Pools = append(n.Pools, e.Prefix)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// nat64Slot returns the slot in nat64Range of the NAT64 name, from the FNV-1a hash of the name. It
// does not depend on other NAT64s. A NAT64 therefore keeps its link's addresses, and the
// connections tracked by its masquerading, when others are added or removed.
func nat64Slot(name string) int {
	h := fnv.New32a()
	h.Write([]byte(name))
	return int(h.Sum32() % nat64Slots)
}

// nat64LinkAddresses returns the addresses of the outer and inner end of the link in slot s, the
// first and second host of its /30.
func nat64LinkAddresses(s int) (outer, inner netip.Prefix) {
	base := nat64Range.Addr().As4()
	first := netip.AddrFrom4([4]byte(binary.BigEndian.AppendUint32(nil, binary.BigEndian.Uint32(base[:])+uint32(4*s))))
	return netip.PrefixFrom(first.Next(), 30), netip.PrefixFrom(first.Next().Next(), 30)
}

// nat64Pools returns the NAT64 documents' names, VRFs, prefixes and pools in Jool's format. It
// refuses NAT64s in one VRF with overlapping prefixes, and NAT64s whose pools share an address. The
// rules cannot check these cheaply, because they compare documents in pairs. It returns an internal
// error for values that jool file check accepts but the kernel refuses when the instance is loaded.
func nat64Pools(docs []Named[NAT64Spec]) ([]NAT64Instance, error) {
	var out []NAT64Instance
	var errs []error
	// pools are the pool prefixes of the previous documents.
	var pools []Named[netip.Prefix]
	for _, n := range docs {
		what := "NAT64 " + n.Name
		// The kernel refuses a link name n64-<name> with more than 15 characters. decodeKind has
		// already refused characters that are invalid in an interface name.
		if link := NAT64LinkPrefix + n.Name; !PlainInterface.MatchString(link) {
			return nil, render.InternalErrorf("%s: its link %s is longer than an interface name's 15 characters", what, link)
		}
		p, err := NAT64Prefix(n.Spec.Prefix)
		if err != nil {
			return nil, render.Within(what, err)
		}
		vrf := VRFOf(n.Spec.VRF)
		for _, o := range out {
			if o.VRF == vrf && o.Prefix.Overlaps(p) {
				errs = append(errs, refusals.Errorf("NAT64", n.Name, "spec.prefix", "NAT64 %s and NAT64 %s both translate addresses of %s in VRF %s; give each NAT64 of a VRF a prefix of its own", n.Name, o.Name, p, vrf))
			}
		}
		inst := NAT64Instance{Name: n.Name, VRF: vrf, Prefix: p}
		for i, e := range n.Spec.Pool4 {
			at := fmt.Sprintf("%s: pool entry %d", what, i+1)
			prefix, first, last, err := poolEntryRange(e)
			if err != nil {
				return nil, render.Within(at, err)
			}
			for _, o := range pools {
				if o.Spec.Overlaps(prefix) {
					errs = append(errs, refusals.Errorf("NAT64", n.Name, fmt.Sprintf("spec.pool4[%d]", i), "the entry shares addresses with the pool of NAT64 %s; give each NAT64 a pool of its own", o.Name))
				}
			}
			// The schema only accepts protocols that Jool knows. An entry without any would be
			// dropped, and a pool without entries would masquerade with the link's address.
			r := PoolRange{Prefix: prefix, First: first, Last: last}
			for _, proto := range PoolProtocols {
				if slices.Contains(e.Protocols, proto) {
					r.Protocols = append(r.Protocols, proto)
				}
			}
			if len(r.Protocols) == 0 {
				return nil, render.InternalErrorf("%s names no protocol Jool takes", at)
			}
			inst.Pool4 = append(inst.Pool4, r)
		}
		for _, r := range inst.Pool4 {
			pools = append(pools, Named[netip.Prefix]{Name: n.Name, Spec: r.Prefix})
		}
		out = append(out, inst)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// poolEntryRange returns the masked prefix and the first and last port of e. It returns an internal
// error if the prefix is not an IPv4 range of at most 65536 addresses, because Jool's module adds
// an entry per address. The same goes for ports in the kernel's ephemeral range, 32768 to 60999,
// which the module refuses in a namespace with that range.
func poolEntryRange(e PoolEntry) (netip.Prefix, int, int, error) {
	p := e.Prefix
	if !p.Addr().Is4() || p.Bits() < 16 {
		return netip.Prefix{}, 0, 0, render.InternalErrorf("%s is no IPv4 range of 16 bits or more", p)
	}
	first, last := e.Ports.bounds()
	if last >= ephemeralFirst && first <= ephemeralLast {
		return netip.Prefix{}, 0, 0, render.InternalErrorf("the ports %s take the kernel's ephemeral ports, %d to %d, which Jool refuses", e.Ports, ephemeralFirst, ephemeralLast)
	}
	return p.Masked(), first, last, nil
}
