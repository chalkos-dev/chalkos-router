package render

import (
	"hash/fnv"
	"net/netip"

	"github.com/chalkos-dev/chalkos-router/pkg/keaconf"
)

// The DHCPv6 part of the output kea. Kea selects an IPv6 subnet by its link, so an IPv6 subnet has
// one link. Clients ask the server if the link's router advertisements tell them to.

// subnetID6 returns Kea's number for the IPv6 subnet p, the FNV-1a hash of its address and length.
// The renderer refuses two subnets of a server with the same number.
func subnetID6(p netip.Prefix) uint32 {
	h := fnv.New32a()
	a := p.Addr().As16()
	h.Write(a[:])
	h.Write([]byte{byte(p.Bits())})
	// Kea accepts subnet numbers from 1 to 4294967294.
	return min(max(h.Sum32(), 1), 4294967294)
}

// kea6Config returns the config of the DHCPv6 server srv. It has UDP sockets on the subnets' links,
// the control socket with the lease commands, the leases in a file and the subnets. If a subnet
// delegates prefixes, it also has the hook that records them, so that the router can route them.
func kea6Config(srv keaServer, subnets []servedSubnet, pdHook string) keaconf.Config {
	var links []string
	var subnet6 []keaconf.Subnet6
	delegates := false
	for _, s := range subnets {
		links = appendNew(links, s.Links[0])
		subnet6 = append(subnet6, kea6Subnet(s))
		delegates = delegates || s.Delegated.IsValid()
	}
	var hooks []keaconf.Hook
	if delegates {
		// Kea does not route the prefixes it delegates. The hook runs pdHook, which records each
		// delegated prefix and the link-local address that asked for it, and chalkos-router routes
		// them. Kea does not wait for the hook, so a release may run before its commit and leave a
		// record. Its route then lasts until the lease would have ended, at most the subnet's lease
		// time.
		hooks = append(hooks, keaconf.Hook{Library: "libdhcp_run_script.so", Parameters: &keaconf.HookParameters{Name: pdHook}})
	}
	return keaconf.Config{Dhcp6: &keaconf.Dhcp6{Server: keaServerConfig(srv, links, hooks), Subnet6: subnet6}}
}

// kea6Subnet returns the subnet s as an entry of Kea's subnet6, with its link, pools, delegated
// prefixes, options and reservations. Clients prefer their addresses for the whole lease time and
// renew after half of it.
func kea6Subnet(s servedSubnet) keaconf.Subnet6 {
	options := dnsOptions("dns-servers", s)
	if s.Spec.Domain != nil {
		options = append(options, keaconf.Option{Name: "domain-search", Data: *s.Spec.Domain})
	}
	subnet := keaconf.Subnet6{
		Subnet:            keaSubnet(s, options),
		Interface:         s.Links[0],
		PreferredLifetime: s.seconds,
	}
	if s.Delegated.IsValid() {
		subnet.PDPools = []keaconf.PDPool{{
			Prefix:       s.Delegated.Addr(),
			PrefixLen:    s.Delegated.Bits(),
			DelegatedLen: s.Length,
		}}
	}
	return subnet
}
