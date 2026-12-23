---
title: "Policy routing on a router"
description: "How a router image routes by policy: the firewall's marks, the chain after the reverse-path filter, networkd's rules at priority 900 and the next hops' tables that fail closed"
---

# Policy routing on a router

A router image routes by policy in two halves. The firewall marks the packets that a
`PolicyRoute` rule matches, and a rule of the kernel per mark picks the table the packet's route
comes from. networkd keeps the kernel's rules and the next hops' tables. For the example of
[Route traffic by policy](../configure/policy-routing.md), the output `router-nftables` renders this
chain:

```nft
chain policy-routing {
	type filter hook prerouting priority mangle + 20; policy accept;
	meta mark & 0x00ff0000 != 0 return
	iifname { "transit" } meta mark & 0x01000000 != 0 return
	ct direction original meta mark set ct mark map { 0x00000064 : 0x00010000, 0x000000c8 : 0x00020000, 0x000000c9 : 0x00030000, 0x000000fe : 0x00040000 } return
	ct direction reply meta mark set ct mark map { 0x800000c8 : 0x00020000 } return
	ct direction reply return
	iifname != { "transit" } ct mark != 0 return
	ct status confirmed ct mark != 0 return
	ct mark 0 ct mark set 0x80000000
	meta nfproto ipv4 iifname { "wanb0" } counter ct mark set 0x800000c8 comment "wanb4 replies"
	fib daddr type local return
	iifname { "lan0", "lan1" } ip daddr { 192.0.2.0/24 } counter meta mark set meta mark & 0xff00ffff | 0x00040000 ct mark set 0x000000fe return comment "lan 1"
	iifname { "lan0", "lan1" } ip6 daddr { 2001:db8:1::/64, 2001:db8:2::/64 } counter meta mark set meta mark & 0xff00ffff | 0x00040000 ct mark set 0x000000fe return comment "lan 1"
	iifname { "lan0", "lan1" } ip saddr @addresses-guests tcp dport { 443 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x00000064 return comment "lan 2"
	iifname { "lan0", "lan1" } ip dscp { 46 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x00000064 return comment "lan 3"
	iifname { "lan0", "lan1" } ip6 dscp { 46 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x00000064 return comment "lan 3"
	iifname { "lan0" } ip saddr { 192.0.2.32/27 } counter meta mark set meta mark & 0xff00ffff | 0x00020000 ct mark set 0x000000c8 return comment "servers 1"
	iifname { "lan0" } ip6 saddr { 2001:db8:1::20/123 } counter meta mark set meta mark & 0xff00ffff | 0x00030000 ct mark set 0x000000c9 return comment "servers 2"
}
```

The documents apply in the order of their names, and each document's rules in order. A rule
writes a line per family it matches, with the DSCP values in front, as nftables matches DSCP with
`ip dscp` and `ip6 dscp`. The first line that matches marks the packet and ends the chain. Without
`PolicyRoute` documents the ruleset has no such chain.

[VRFs and policy routing](course/vrfs-and-policy-routing.md), a chapter of the course, steps a
packet through the firewall's chains, the kernel's rules and a next hop's table.

## A mark per target table

A rule's target is a table: a VRF target is its VRF's table, a `table` target its table and a
`nextHop` target its `NextHop`'s table. The tables never collide. Each VRF and each `NextHop`
declares a table that no other document of its kind takes, a `NextHop`'s table is no VRF's, and a
`table` target is neither, which the schemas and the kinds' rules check before anything renders.
Rules that name the same VRF, table or `NextHop` therefore share one target. The renderer sorts
the distinct tables by number and gives the table at index `i` the mark `(i+1) << 16`. The
example's tables 100, 200, 201 and 254 take the marks `0x10000`, `0x20000`, `0x30000` and
`0x40000`. A `NextHop` that no rule names takes no mark, unless it routes replies. The marks use
the bits `0x00ff0000`, so the documents can send traffic to 255 tables at most, and the renderer
refuses more.

The statement `meta mark set meta mark & 0xff00ffff | 0x00010000` sets these bits and keeps every
other bit of the mark. `nft list ruleset` prints it as `meta mark & 0xff01ffff | 0x00010000`,
which sets the same bits. Kubernetes uses single bits outside `0x00ff0000`, and an image carries
the router flavor or the Kubernetes flavor, never both.

## A connection keeps the path of its first packet

A rule that matches also keeps its target's table as the connection's mark, `ct mark set
0x000000c8` for table 200. The chain's third line gives each later packet of the connection in
its original direction that table's mark again. The replies take no mark and follow the routes of
their own direction, `ct direction reply return`, unless a next hop routes them, see below.

A new connection that no rule routed keeps `0x80000000`, the highest bit, which says the chain
has seen it. `ct mark != 0 return` ends the chain for every later packet of a connection with a
mark, so the rules see only its first packet. A connection whose first packet carries DSCP 0
stays on the main table when its later packets carry DSCP 46, and one whose first packet matched
a rule keeps the rule's target, whatever its later packets carry. With masquerade, a connection
therefore keeps the uplink whose address it took. A connection opened before the chain existed
has no mark and meets the rules once more, so an upgrade keeps the connections that a rule routed
by their packets.

With VRFs, the line reads `iifname != { "transit" } ct mark != 0 return`, and `ct status
confirmed ct mark != 0 return` follows it: the second pass of a connection's first packet from a
VRF's link, with the VRF's device, meets the rules again, before conntrack confirms the
connection. A later packet of a connection without a reply keeps the path of the first.

The connection's mark is the table, not the packet's mark. A delivery that adds or removes a
target can renumber the marks, but a connection keeps its table, and one whose table no rule
targets any longer takes the main table. A table that moves to another next hop takes its open
connections along. A delivery that changes the rules routes the connections that start after it.
The highest bit is the chain's, so a rule's target table stays below 2147483648, and the renderer
refuses a higher one.

## Replies leave through the next hop they came in by

A `NextHop` with `routeReplies: true`, as the example's `wanb4`, sends the replies to the
connections that come in on its link through itself, not by the main table. The line `meta
nfproto ipv4 iifname { "wanb0" } ... ct mark set 0x800000c8` gives such a connection, of the next
hop's family, the next hop's table with the highest bit. The set holds the devices of the link's
virtual routers too, which the packets to a virtual address come in through. The fourth line gives
its forwarded replies the next hop's mark, `0x00020000`, and the route chain `output-routing` the
router's own, such as those of a WireGuard endpoint or SSH on `wanb0`, see
[The router's own traffic](#the-routers-own-traffic).

A rule that routes the connection sets the rule's table instead. The line comes before `fib daddr
type local return`: a port forward's packets are to an address of the router until DNAT, which
follows the chain. A `NextHop` that routes replies takes a mark even when no rule names it, its
table stays below 2147483648, and one `NextHop` of a link and family routes its replies, on a link
outside the VRFs.

## The chain follows the reverse-path filter

The chain hooks prerouting at `mangle + 20`, after the reverse-path filter at `mangle + 10`. The
filter judges a packet by the table of the link it came in on, and its lookup takes the mark into
account: the strict filter's `fib saddr . mark . iif` and the loose filter's `fib saddr . mark`
alike. A mark set first would make the filter look
the source up in the policy's table and drop the packet. The routing decision follows every
prerouting chain, so the mark still picks the table.

The chain also runs before the firewall's DNAT rules, which hook prerouting at `dstnat`. A rule's
`destination` therefore matches the address before DNAT translates it.

A packet from a VRF's link passes prerouting twice. The first pass sees the link's own name, and
the second the VRF's device, after DNAT. `in` matches on the first pass, where the chain sets the
mark. `meta mark & 0x00ff0000 != 0 return` then keeps that mark on the second pass, so the first
rule that matched still decides. A packet that no rule marked on its first pass meets the rules
again on the second, where only a document without `in` matches it, by its translated address.
`meta sdifname` does not exist in prerouting, which is why `in` names the links themselves.

With `PolicyRoute` documents and VRFs, the filter accepts a marked packet on a VRF device's second
pass before its fib rule. The first pass judged the packet before it had a mark:

```nft
chain prerouting {
	type filter hook prerouting priority mangle + 10; policy drop;
	iifname { "transit" } meta mark & 0x00ff0000 != 0 accept
	meta nfproto ipv4 udp sport . udp dport { 67 . 68, 68 . 67 } accept
	fib saddr . mark oif exists accept
}
```

## The router's own addresses take no policy

The chain's line `fib daddr type local return` ends the chain for a packet to an
address of the router before any rule can mark it. Without `iif`, nftables looks the destination
up in the table of the VRF that the packet's link belongs to: the local table for the default
VRF, the VRF's table for a VRF's link and for the VRF's device. The line therefore matches on
both passes of a VRF's packet, and it matches an address on any link of the VRF or on its
device. With `iif`, nftables would call an address local only when it is on the very link the
packet came in on. That excludes the VRF device's pass and the addresses on the VRF's device.

The router's own traffic in a VRF, such as BGP, BFD and the VRF's resolver, therefore stays in
the VRF however broadly a document matches. Without the line, a document without `in` and with
`source: {cidrs: [0.0.0.0/0]}`, or with `dscp: [48]`, the class FRR's BGP sends with, would mark
the packets of a VRF's BGP sessions. The mark's rule at priority 900 would then route them by the
target table, away from the router. An address of another VRF is not local in the packet's VRF,
so a policy may still send traffic to it.

## The router's own traffic

A document with `in: {zone: local}`, as the example's `router`, routes the router's own
connections. Its rules go into the route chain `output-routing`, which hooks output and routes a
packet again when the chain changes its mark:

```nft
chain output-routing {
	type route hook output priority mangle; policy accept;
	meta mark & 0x00ff0000 != 0 return
	ct direction reply meta mark set ct mark map { 0x800000c8 : 0x00020000 } return
	oifname { "transit", "vt0" } return
	ct direction original meta mark set ct mark map { 0x00000064 : 0x00010000, 0x000000c8 : 0x00020000, 0x000000c9 : 0x00030000, 0x000000fe : 0x00040000 } return
	ct state != new return
	ct status confirmed return
	fib daddr type local return
	ip daddr { 198.18.0.53 } return
	ip6 daddr { 2001:db8:ffff::53 } return
	ip saddr { 198.51.100.129/32 } counter meta mark set meta mark & 0xff00ffff | 0x00020000 ct mark set 0x000000c8 return comment "router 1"
	ip6 saddr { 2001:db8:b::1/128 } counter meta mark set meta mark & 0xff00ffff | 0x00030000 ct mark set 0x000000c9 return comment "router 2"
}
```

The second line gives the router's replies to a connection that came in by a `NextHop` that routes
replies that next hop's mark. Other replies take no rule. `oifname { "transit", "vt0" } return`
leaves the traffic of the VRFs alone, on their devices, links, NAT64s' links and virtual routers'
devices: a packet from a socket in a VRF passes output with the VRF's device, then with its link,
and a mark would send it past the VRF's rule at priority 1000. The next line gives the later packets
of a connection that a rule routed its table's mark again, while a rule of any document targets the
table. Without a document from `local`, the chain ends there, so the router's open connections keep
their tables when the last such document goes. Only the first packet of a connection, which
conntrack has not confirmed yet, meets the rules: `ct status confirmed return` keeps the later
packets of the others on their path, those of a connection opened before the chain too. The
probe addresses of the `NextHop` documents return before the rules, so the probes of
`router-probe.service` keep the main table's route through their next hop.

The kernel picks the source address and the first route of the router's connection by the main
table, before the chain. A rule that matches by `source`, as the example's, sends the address of
the link the traffic leaves through. A rule that matches by `destination` alone keeps the address
the main table picked, so the next hop's link needs source NAT, such as masquerade.

## The kernel's rules at priority 900

The kernel looks a packet's route up through its rules in order of priority. On the example's
router `ip -6 rule show` prints:

```text
0:	from all lookup local
900:	from all fwmark 0x10000/0xff0000 lookup 100 proto static
900:	from all fwmark 0x20000/0xff0000 lookup 200 proto static
900:	from all fwmark 0x30000/0xff0000 lookup 201 proto static
900:	from all fwmark 0x40000/0xff0000 lookup main proto static
1000:	from all lookup [l3mdev-table]
32766:	from all lookup main
```

Each target table has a rule that matches its mark within `0xff0000`. Priority 900 comes before
the VRFs' rule at 1000, so a policy sends a VRF link's traffic out of the VRF, and the default
VRF's traffic into one. The local table's rule at priority 0 still comes first, but the local
table holds only the default VRF's addresses. The kernel puts the local routes of a VRF's links
and device into the VRF's table, which only the rule at 1000 reaches. A mark would send a packet
to such an address past that rule, so the chain leaves these packets unmarked, as
[The router's own addresses take no policy](#the-routers-own-addresses-take-no-policy) describes.

## networkd keeps the rules and the next hops' tables

On a router image the output `networkd` reads the `PolicyRoute` and `NextHop` documents, and
`chalkos-router render networkd` writes the kernel's rules and the next hops' tables into
networkd's units. The rules and the unreachable defaults of each `NextHop`'s table go into the
`Network` of `lo`. Every `NextHop` gets its table, also one that no rule names, so the units do
not change when a rule starts or stops naming a `NextHop`. Without a `Network` of the config that
matches `lo` by `Name=lo` alone, the renderer writes `00-policy-routing.network`:

```ini
[Match]
Name=lo

[Route]
Destination=0.0.0.0/0
Metric=4278198272
Table=200
Type=unreachable

[Route]
Destination=::/0
Metric=4278198272
Table=200
Type=unreachable

...

[RoutingPolicyRule]
Family=both
FirewallMark=0x10000/0xff0000
Priority=900
Table=100

...
```

networkd removes a link's routes and rules when the link goes down or loses its carrier, and
`lo` never goes down. The rules and the unreachable defaults therefore stay while a next hop's
link is down.

The route through a next hop goes into the `Network` of the next hop's link. The renderer adds
these sections to `21-wanb.network`:

```ini
[Route]
Gateway=198.51.100.130
Table=200

[Route]
Gateway=2001:db8:b::2
Table=201
```

The kernel removes the route when `wanb0` goes down and does not add it back. networkd adds it
again once the link comes up. The `Network` must match the next hop's link alone by its `Name=`.
networkd leaves a link `configuring` while its `Network` has a gateway that the link's addresses
do not reach, so a `Network` of several links would hold back those that do not reach the next
hop.

A `Network` of the config that matches `lo` by `Name=lo` alone takes the sections in place of
`00-policy-routing`. The renderer refuses a `Network` that may match `lo` by other `[Match]` keys,
and one that matches `lo` by a glob together with other links, such as `Name=*`. networkd applies
the first `Network` that matches a link, so such a `Network` would hide the rules from `lo` or
carry them to every link it matches. A `Network` of `Name=lo` alone, sorted before it, fixes the
refusal.

chalkos-router runs no unit of its own for the rules. networkd removes the rules it does not know
whenever it configures a link that has rules of its own, and no event tells a unit that a link
came up, so the unit could not add a next hop's route again.

## A missing next hop drops the traffic

A next hop's table holds the default route through the next hop and, after it, an unreachable
default of metric 4278198272, as each VRF's table ends. While the next hop's link is down, the
lookup ends at the unreachable default, and the kernel drops the packet instead of looking on in
the main table. A `table` target gets no unreachable default, so a destination its table has no
route to takes the route it would take without the policy.

## A probed next hop falls back to the main table

The output `router-probe` lists the `NextHop` documents with a probe, and `router-probe.service`
sends an echo request to each of their addresses every second over a raw ICMP socket. A request
carries a random identifier and a random token per round as its data, and only a reply that
carries both back counts, so a host that does not see the requests cannot forge their replies. The
main table routes each probe address through its next hop, by a route networkd adds in the `Network`
of the next hop's link, and the chain `output-routing` returns for the probe addresses before the
rules from `local`, so the probes leave through the next hop whatever those rules match.
While the link is down and that route is gone, an unreachable route of the address in the
`Network` of `lo` keeps the probes from answering through another uplink.

The output also renders the table `inet router-probe` of the unit, which loads it when it starts:
a set `down` and a chain after `policy-routing`, at priority `mangle + 21`:

```nft
ct status ! confirmed ct mark @down counter meta mark set meta mark & 0xff00ffff | 0x01000000 ct mark set 0x80000000
```

Once none of a next hop's addresses answered in 5 rounds in a row, the unit adds the next hop's
table to `down`; once an address answered in 5 rounds in a row, it removes it. A rule gives a new
connection its target's table as the connection's mark, so the chain takes the target off the
first packet of a connection whose next hop is down, the one whose connection the kernel has not
confirmed yet, and gives the connection the mark of one that no rule routed: its later packets
restore no mark and stay in the main table, also once the next hop is back. Connections that
started through the next hop keep their mark, also while they wait for a reply. Traffic from a
VRF's link takes the VRF's table instead, as it would without the policy: the chain also sets
the bit `0x01000000` of the packet's mark, outside the targets' bits, and with VRFs
`policy-routing` returns for it on the pass with a VRF's device, so that pass meets no rule that
would give the packet another target. The firewall's loads replace the table `inet router` alone
and keep the set.

The unit removes the table when it stops or fails, so no next hop stays diverted without it. It
loads the table again when it starts, which empties the set, and takes each next hop as up, so
after a restart a next hop that does not answer drops its new connections for 5 seconds before
they fall back again. A delivery that changes the output restarts the unit, and one
without a probed next hop starts it once to remove the table.

## A delivery reloads the firewall and networkd

The outputs `router-nftables` and `networkd` both read the `PolicyRoute` and `NextHop`
documents. A delivery that changes them reloads `router-firewall.service` and
`systemd-networkd.service`, in no set order. A new target's traffic takes the route it had before
until both have reloaded. A delivery that adds or removes a target table can renumber the marks.
Until both reloads are done, a packet may take another target's table or the main table.
Connections keep their tables across the reload.

## Limits

- `rpFilter: strict` drops the replies that come back through a next hop's link, and the
  connections that come in on it, unless the main table routes their source through that link too.
- The replies to traffic sent into a VRF come back in the VRF and need a route back in its table,
  from a BGP import or a `Network`'s `[Route] Table=`.
- The replies to traffic that a rule sends into or out of a VRF with `conntrackZone` come back on
  a link of another conntrack zone, where conntrack has no entry for their connection.
- A delivery that adds or removes a target table can renumber the marks. The firewall and networkd
  reload in the same delivery, in no set order. While they reload, a packet may take another
  target's table or the main table.
- The router's own traffic takes a policy from the documents from `local` and the `NextHop`
  documents that route replies, and none in a VRF. It needs a route to its destination in the
  main table: the kernel looks one up before `output-routing` marks it, and without one the
  router's connection or reply fails.
- The replies to the router's own connection that a rule sends into a VRF come back in the VRF,
  where the sockets outside it do not take them. The renderer refuses a VRF, or a `NextHop` on a
  VRF's link, as a target of a document from `local`; a `table` that routes into a VRF passes.
- A delivery that changes the rules routes the connections that start after it. A connection
  already open keeps its path until conntrack forgets it.
- A rule matches the first packet of a connection, never its replies.
- A packet from a VRF's link meets the rules again with the VRF's device while conntrack calls its
  connection new. A document without `in` can therefore route a one-way flow through a VRF's link
  by a later packet.
- The replies to a connection that came in through an uplink leave by the main table, unless its
  `NextHop` sets `routeReplies`.
- A rule's `destination` matches the address before the firewall's DNAT rules translate it. A
  packet from a VRF's link that no rule marked meets the chain again with the VRF's device, after
  DNAT, where a document without `in` matches its translated address.
- A connection from a VRF's link whose next hop's probe failed meets the rules again with the VRF's
  device, as one that no rule marked does. A later rule without `in` can route it there instead of
  the VRF's table
  ([#118](https://github.com/chalkos-dev/chalkos-router/issues/118)).
- networkd adds a next hop's route only once the addresses of its link reach the gateway. Until
  then the link stays `configuring`, and the next hop's traffic is dropped. This holds for a
  `NextHop` that no rule names too.

## Related pages

- [Route traffic by policy](../configure/policy-routing.md) for the documents.
- [The router's firewall](firewall.md): the table, its chains and the reverse-path filter.
- [VRFs on a router](vrfs.md): the VRFs' tables and their unreachable defaults.
- [Ports and firewall](https://chalkos.dev/reference/ports-and-firewall/) for the ports of every
  chalkos node.
