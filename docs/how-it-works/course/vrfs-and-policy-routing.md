---
title: "VRFs and policy routing"
description: "Chapter 5 of the course: how a router image gives groups of links routing tables of their own, and how the firewall's marks send a connection to a table that its destination would not pick"
---

# VRFs and policy routing

Chapter 5 of [the course](../index.md#the-course). It takes about 50 minutes: 15 for
this page and 35 for its readings. The homework is optional.

## The problem

A Linux router picks a packet's path by its destination, in one routing table. Two common needs
do not fit that. A tenant's links must share no routes with the uplink or with the link that
manages the router, even where their addresses overlap. And some traffic must leave by another
path than its destination's route: the servers through a second uplink, the guests through a
transit network.

The kernel has a tool for each. A VRF gives a group of links a table of its own, and a rule picks
a table by a packet's mark. Neither is safe as it comes:

- A lookup that finds no route in a VRF's table goes on to the main table.
- networkd keeps a VRF whose unit is gone, and never changes the table of one that exists.
- Only kernel settings keep the node's own sockets, such as chalkd's, off a VRF's link, and by
  their defaults a raw socket takes a VRF's packets.
- A mark that changes in the middle of a connection moves the connection to another uplink.
- A next hop that stops forwarding keeps the traffic that a rule sends to it.

The flavor adds no routing program of its own to close these gaps. It renders both mechanisms
into what the node already runs: networkd's units, the firewall's table and FRR's config. This
chapter shows what it renders and what each line is there for.

## The picture

Seven ideas carry the chapter. The first four are about VRFs, the last three about policy
routing.

- A VRF is a device and a table. A `VRF` document names both, and the links that belong to it.
  The links join through `VRF=` in the `Network` document that networkd applies to them.
- A table ends closed. The table of each VRF and of each next hop ends in unreachable default
  routes, so a lookup that finds nothing stops there.
- Management stays in the default VRF, which holds every link that no VRF holds. chalkd knows
  nothing of VRFs, and three kernel settings keep its sockets off the VRFs' links.
- networkd creates, and the flavor removes. A unit of the flavor deletes the devices that no
  unit declares any longer, before networkd reloads.
- A policy is a mark and a rule. The firewall marks the packets that a `PolicyRoute` matches, with
  one mark for each target table. A rule of the kernel for each mark picks the table.
- A connection keeps its table. The firewall stores the table in the connection's own mark, so
  only the first packet of a connection meets the rules.
- A probe moves new connections only. While a probed next hop does not answer, the connections
  that start take the main table, and those that are open stay where they are.

### A VRF is a device and a table

The figure shows the edge of the VRF example, `examples/vrf.yaml`, without its third VRF.
Choose a part to read what the flavor does with it.

<figure class="course-figure" id="fig-vrfs">
--8<-- "docs/how-it-works/course/figures/vrf-tables.svg"
<figcaption>The default VRF and two VRFs of one router, the units that make them and the programs that take part in them.</figcaption>
</figure>

<div class="course-explore" data-figure="fig-vrfs" markdown>

The device { data-part="dev-tenant" data-lit="netdev devnet t200" }
:   A kernel VRF is a link of the kind `vrf` that names one routing table. networkd creates it
    from `00-vrf-tenant.netdev`. A second unit, `00-vrf-tenant.network`, brings the device up,
    because networkd leaves a device without a matching `.network` down. A VRF is named as its
    device, so its name has 15 characters at most and is not `default`.

The units { data-part="netdev" data-lit="devnet member" }
:   chalkos has an output `networkd` of its own. On a router image the flavor replaces its
    renderer with `chalkos-router render networkd`. That program adds the VRFs' units to the
    node's `Network` and `NetDev` documents and hands all of them to chalkos's renderer. One
    output therefore owns `/run/systemd/network`. The renderer refuses a document that takes the
    name of a VRF's unit, and a `NetDev` that creates a device of a VRF's name.

The members { data-part="links-tenant" data-lit="member dev-tenant f-lookup" }
:   A link joins a VRF through `VRF=tenant` in its `.network` file. networkd applies to a link
    the first file, by name, whose `[Match]` matches it. The model of
    [chapter 2](the-model-and-the-renderers.md) reads the `Network` documents the same way, so
    the renderer adds `VRF=` to the file that networkd picks for `eth2`, `swp1` and `swp2`. Where
    the model cannot tell which file networkd picks, it refuses the delivery. A VRF's link that
    only a `Network` with other `[Match]` keys matches, such as `MACAddress=`, is such a case.

The table { data-part="t200" data-lit="f-lookup links-tenant closed" }
:   The kernel looks up a packet from a VRF's link in the VRF's table. Its rule at priority 1000,
    `lookup [l3mdev-table]`, does that for every VRF at once. The routes of the links themselves
    and of the VRF's BGP instance go into the same table. The kernel's own tables 253, 254 and
    255 belong to the default VRF, and a rule of the kind refuses them.

The closed end { data-part="closed" data-lit="closed-100 devnet" }
:   Without a match in table 200, the kernel's lookup goes on to the next rule and so to the
    main table. The tenant's traffic would then leave through the default VRF's links. The
    device's `.network` therefore adds an unreachable default route for each family, with the
    metric 4278198272. FRR reads the highest byte of a kernel route's metric as its distance,
    here 255, so any default route of BGP or of a member's `Network` wins.

router-vrf.service { data-part="prune" data-lit="dev-tenant dev-internet netdev" }
:   `networkctl reload` creates a new VRF and moves links in and out of VRFs. It neither removes
    a VRF whose `.netdev` is gone nor changes the table of one that exists. The unit runs
    `chalkos-router vrf prune`, which compares the kernel's devices with the `.netdev` files and
    deletes each VRF that no file declares with its table. The effect `vrf` reloads the unit
    before the effect `networkd` runs, so networkd creates a changed VRF anew. A change of
    `table` therefore ends the VRF's BGP sessions.

The default VRF { data-part="chalkd" data-lit="main eth0 f-lookup-main" }
:   chalkd, chrony and image pulls run in the default VRF. The output `router-sysctl` sets
    `net.ipv4.tcp_l3mdev_accept`, `udp_l3mdev_accept` and `raw_l3mdev_accept` to 0, which covers
    IPv6 too. A socket of the default VRF then takes nothing from a VRF's link, even where the
    firewall would let the packet in. While the node API answers on every interface, a rule of
    the kind wants one link that no VRF holds.

FRR { data-part="frr" data-lit="f-import t100 t200" }
:   The output `frr` renders one `router bgp` block for each `BGP` document, such as
    `router bgp 64512 vrf tenant`. Routes pass between VRFs through `import vrf` alone. zebra
    installs an imported route with the next hop it had, on a link of the other VRF.
    [Chapter 4](routing-with-frr.md) covers the rest of FRR's config.

The firewall { data-part="firewall" data-lit="dev-tenant links-tenant" }
:   nftables sees a packet from a VRF's link under two names. In the input and forward hooks,
    `iifname` is the VRF's device and `meta sdifname` is the link. A `FirewallZone` holds whole
    VRFs in `vrfs` or single links in `interfaces`, and the renderer picks the match for each.
    A VRF with `conntrackZone` keeps its connections apart from those of other VRFs with the
    same addresses.

Per-VRF services { data-part="services" data-lit="dev-tenant" }
:   A `Resolver` with `vrf` runs as `unbound@<vrf>.service`. The unit sets
    `BindNetworkInterface=` to the VRF's device, so systemd binds every socket to it and the
    unit keeps its sandbox. Kea's DHCP servers and the DHCP relays run the same way. systemd
    binds to the index the device has at the start, so a reconciler restarts a unit whose VRF
    was created anew.

</div>

### A mark picks the table

The second figure shows the router of the policy example, `examples/policy.yaml`. Its main table
routes the LAN out of `wana0`. Two documents send the servers through another router, at the far
end of `wanb0`:

```yaml title="examples/policy.yaml"
--8<-- "examples/policy.yaml:servers"
```

A rule's target is always a table: the table of a VRF, a table by its number, or the table of a
`NextHop`. The renderer sorts the distinct target tables by number and gives the table at index
`i` the mark `(i+1) << 16`. The example's rules target the tables 100, 200, 201 and 254, so table
200 has the mark `0x00020000`. The stepper follows the first packet of a server's connection,
then its later packets and its reply, and then takes the next hop away.

<figure class="course-figure" id="fig-policy">
--8<-- "docs/how-it-works/course/figures/vrf-policy.svg"
<figcaption>The way of a packet through the firewall's chains, the kernel's rules and a next hop's table.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-policy" markdown>

1. A server at `192.0.2.40` opens a connection to a host on the internet. Its first packet
   arrives on `lan0`. By its destination alone, the main table would send it out of `wana0`.
   { data-lit="packet lan0 r32766 f-lookupmain main viamain f-outmain wana0" }
2. The reverse-path filter runs first, at `mangle + 10`. It looks the packet's source up in the
   table of the link the packet came in on, and its lookup reads the packet's mark. The packet
   has no mark yet, so the filter judges it by the main table and accepts it. A mark set before
   the filter would make it ask the policy's table and drop the packet.
   { data-lit="lan0 f-in rpf" }
3. The chain `policy-routing` follows at `mangle + 20`. The connection is new, so the chain goes
   on to the rules. The rule `servers 1` matches a packet that comes in on `lan0` from
   `192.0.2.32/27`. It sets the packet's mark to `0x00020000`, the mark of table 200. It also
   stores the table itself, `0x000000c8`, as the connection's mark.
   { data-lit="f-rpf policy packet" data-text="pkt-mark='0x00020000, the mark of table 200' ct-mark='0x000000c8, which is table 200' policy-note='the rule servers 1 matched'" }
4. The table of `router-probe` changes nothing while its set is empty. The kernel then picks the
   route by its rules, in order of priority. The local table does not hold the destination. At
   priority 900 there is one rule for each target table, which compares the mark within
   `0xff0000`. The rule for `0x20000` sends the lookup to table 200, before the rule of the VRFs
   at 1000 and the main table at 32766.
   { data-lit="f-pol probe f-route r0 r900 f-lookup200 t200" }
5. Table 200 holds a default route through the next hop, `198.51.100.130` on `wanb0`. The
   renderer put that route into the `Network` of `wanb0`, so networkd adds it whenever the link
   comes up. The rules at priority 900 are in the `Network` of `lo`, which never goes down. The
   packet leaves through `wanb0`.
   { data-lit="t200 via200 f-out200 wanb0 networkd" }
6. The later packets from the server do not reach the rules. A line of the chain reads the
   connection's mark, `0x000000c8`, and gives each packet the mark that table 200 has now. A
   delivery that adds a target can give table 200 another mark, and the connection still keeps
   its table.
   { data-lit="lan0 policy packet r900 t200 via200 wanb0" data-text="pkt='192.0.2.40 to 198.18.7.9, a later packet' policy-note='restores the mark of the table'" }
7. The reply comes in on `wanb0`. The chain returns for the reply direction without a mark, so
   no rule at priority 900 matches. The main table routes the reply to the server through
   `lan0`.
   { data-lit="wanb0 policy packet r32766 f-lookupmain main lanroute lan0" data-text="pkt='198.18.7.9 to 192.0.2.40, the reply' pkt-mark=none policy-note='a reply takes no mark'" }
8. `wanb0` loses its carrier. The kernel removes the route through the next hop. Table 200 still
   ends in the unreachable default that networkd keeps on `lo`. The lookup for the server's next
   packet ends there, and the kernel drops the packet. Without that route the lookup would go
   on to the main table, and the servers' traffic would leave through `wana0` unnoticed.
   { data-lit="lan0 packet policy r900 f-lookup200 t200 via200 closed200 wanb0" data-set="via200=empty closed200=refused wanb0=bad f-out200=absent" data-text="pkt='192.0.2.40 to 198.18.7.9, a later packet' pkt-mark='0x00020000, the mark of table 200' policy-note='restores the mark of the table' via200='no route: wanb0 is down' wanb0-note='no carrier'" }
9. `wanb4` has a probe. `router-probe.service` sends an echo request to `198.18.0.53` every
   second, by a route through the next hop. After 5 rounds without an answer it adds table 200
   to the set `down`. Its chain at `mangle + 21` then takes the target off the first packet of
   each new connection that a rule sent to table 200. The connection gets the mark `0x80000000`,
   the mark of a connection that no rule routed. A new connection of the server leaves through
   `wana0`.
   { data-lit="lan0 policy f-pol probe packet r32766 f-lookupmain main viamain f-outmain wana0" data-set="probe=trial" data-text="set-down='set down: 0x000000c8' pkt='192.0.2.40 to 198.18.7.9, the first of a new connection' pkt-mark='0x01000000, no target' ct-mark='0x80000000, no table' policy-note='the rule servers 1 matched'" }
10. `wanb0` comes back, and networkd adds the route again. Once an address answers in 5 rounds in
    a row, the unit takes table 200 out of the set. The connections that start now take the next
    hop again. The connection of step 9 keeps its mark and stays on `wana0`. The one of step 3
    kept `0x000000c8` all along, and its packets leave through `wanb0` again.
    { data-lit="probe via200 f-out200 wanb0 packet" data-set="probe=none via200=none closed200=none wanb0=none f-out200=none" data-text="set-down='set down: empty' via200='default via 198.51.100.130' wanb0-note='to the next hop wanb4' pkt='192.0.2.40 to 198.18.7.9, the connection of step 3' pkt-mark='0x00020000, the mark of table 200' ct-mark='0x000000c8, which is table 200' policy-note='restores the mark of the table'" }

</div>

The stepper leaves out three cases. `wanb4` sets `routeReplies`, so a connection that comes in
on `wanb0` is answered through the next hop and not by the main table. A `PolicyRoute` with
`in: {zone: local}` routes the router's own connections, in a chain on the output hook. And a
packet from a VRF's link passes prerouting twice, which costs the chain a few more lines.
[Conntrack zones and marks in the kernel](conntrack-zones-and-marks-in-the-kernel.md) is the
deep dive on that order.

The outputs `router-nftables` and `networkd` both read the `PolicyRoute` and `NextHop` documents.
A delivery that changes them reloads the firewall and networkd in no set order, so until both
are done a packet may take another target's table or the main table.

## Read

Read these sections in this order. They take about 35 minutes. Each one comes with something to
look for.

1. [Management stays in the default VRF](../vrfs.md#management-stays-in-the-default-vrf),
   3 minutes. Look for the kernel default that makes the third setting necessary.
2. [The output networkd renders the VRFs](../vrfs.md#the-output-networkd-renders-the-vrfs) and
   [Membership follows how networkd picks a Network](../vrfs.md#membership-follows-how-networkd-picks-a-network),
   8 minutes. Look for the `Network` that the model refuses because it cannot tell what networkd
   does with it.
3. [router-vrf removes what networkd keeps](../vrfs.md#router-vrf-removes-what-networkd-keeps),
   3 minutes. Look for what the unit flushes before it deletes a VRF.
4. [FRR runs an instance per VRF](../vrfs.md#frr-runs-an-instance-per-vrf) and
   [Imported routes keep their next hop](../vrfs.md#imported-routes-keep-their-next-hop),
   5 minutes. Look for the delivery that a rule refuses because FRR cannot remove an instance.
5. [A mark per target table](../policy-routing.md#a-mark-per-target-table) and
   [A connection keeps the path of its first packet](../policy-routing.md#a-connection-keeps-the-path-of-its-first-packet),
   6 minutes. Look for what happens to an open connection when a delivery removes its target.
6. [The kernel's rules at priority 900](../policy-routing.md#the-kernels-rules-at-priority-900)
   and
   [networkd keeps the rules and the next hops' tables](../policy-routing.md#networkd-keeps-the-rules-and-the-next-hops-tables),
   6 minutes. Look for why chalkos-router runs no unit of its own for the rules.
7. [A missing next hop drops the traffic](../policy-routing.md#a-missing-next-hop-drops-the-traffic)
   and
   [A probed next hop falls back to the main table](../policy-routing.md#a-probed-next-hop-falls-back-to-the-main-table),
   4 minutes. Look for what a reply must carry back to count.

## In the code

| Part | File |
| --- | --- |
| The kinds `VRF`, `PolicyRoute` and `NextHop` and their rules | `modules/router/vrf/kinds.nix`, `modules/router/policy-routing/kinds.nix` |
| The renderer of `networkd`, the unit and the effect `vrf` | `modules/router/vrf/default.nix` |
| The units of a VRF and `VRF=` in its links' `Network` | `pkg/render/networkd.go` |
| Which `Network` networkd applies to a link, and the VRF of each | `pkg/derive/vrf.go`, `pkg/derive/match.go` |
| What `router-vrf.service` removes | `pkg/vrf/prune.go` |
| The three l3mdev settings | `pkg/render/sysctl.go` |
| A BGP instance for each VRF and `import vrf` | `pkg/render/frr.go` |
| Zones, peers' ports and conntrack zones of VRFs in the ruleset | `pkg/render/nftables.go` |
| The template unit and the reconciler of a per-VRF service | `modules/router/per-vrf.nix`, `pkg/services/run.go` |
| The tables of the VRFs and the next hops | `pkg/derive/policy.go` |
| Targets, marks, both chains, the kernel's rules and the next hops' routes | `pkg/render/policy.go` |
| The output `router-probe` and its nftables table | `pkg/render/probe.go` |
| The rounds, the echo requests and the set `down` | `pkg/probe/probe.go`, `pkg/probe/icmp.go`, `pkg/probe/nft.go` |
| The output, the effect and the unit `router-probe.service` | `modules/router/policy-routing/default.nix` |
| What both examples render to | `modules/router/tests/vrf`, `modules/router/tests/policy` |

Five numbers and two names hold policy routing together. Each bit of a mark has one owner:

```go title="pkg/render/policy.go"
--8<-- "pkg/render/policy.go:marks"
```

The probe's memory is two fields for each next hop. A round changes the state only after
`Rounds` rounds in a row disagreed with it, in either direction:

```go title="pkg/probe/probe.go"
--8<-- "pkg/probe/probe.go:health"
```

## Check yourself

Answer each question before you open it.

??? question "The table of the VRF `tenant` has no route to 198.51.100.7, and the main table has a default route. Where does a packet from `swp1` to that address go?"

    Nowhere. The lookup in table 200 ends at the unreachable default, and the kernel drops the
    packet.

    Without that route the lookup would go on to the rule at 32766 and find the main table's
    default route. The tenant's packet would leave through a link of the default VRF. The loose
    reverse-path filter would fail the same way: it would accept a source on `swp1` that only
    the default VRF has a route to.

??? question "A router's `Router` document names no management interfaces, so its firewall accepts chalkd's port on every interface. Can a host behind `swp1`, a link of the VRF `tenant`, reach chalkd?"

    No. The firewall lets the packet in, and then no socket takes it. chalkd's socket belongs to
    the default VRF, and with `tcp_l3mdev_accept` at 0 such a socket takes no connection from a
    VRF's link.

    This is why the three settings do not depend on the firewall's rules. A rule can be too
    wide, and the settings hold whatever the ruleset accepts.

??? question "A delivery adds a rule with `to: {table: 150}` to the policy example. A server's open connection carried the packet mark `0x00020000` before. Which mark do its next packets carry, and which table routes them?"

    `0x00030000`, and table 200 as before. The targets are now the tables 100, 150, 200, 201 and
    254, so table 200 moves from the second mark to the third. The connection's mark is the
    table, `0x000000c8`, and the chain's map translates it into the mark that the table has in
    the new ruleset.

    Had the connection stored the packet mark, its next packets would carry `0x00020000`, which
    is now the mark of table 150. The connection would change its uplink in the middle. Until
    the firewall and networkd have both reloaded, a packet may still take another table.

??? question "The next hop `wanb4` answers again after an outage of a minute. A download that a server started during the outage is still running. Through which uplink do its packets leave now?"

    Through `wana0`. The probe's chain gave the connection the mark `0x80000000` when it started,
    the mark of a connection that no rule routed. No line of `policy-routing` restores a packet
    mark for it, so it stays in the main table for as long as it lives.

    That is intended. With masquerade the connection took the address of `wana0`, and its
    replies come back there. Only the connections that start after 5 answered rounds take
    `wanb4` again.

??? question "An operator changes `spec.table` of the VRF `tenant` from 200 to 210. What does the delivery do to the VRF's BGP sessions?"

    It ends them, and they start over. networkd does not change the table of a VRF that exists.
    `router-vrf.service` finds the device `tenant` with table 200 where the `.netdev` says 210.
    It flushes the unreachable defaults from table 200 and deletes the device. networkd then
    creates the VRF with table 210 and puts its links back.

    The device is new, so its index is new too. The reconcilers restart the VRF's resolver and
    DHCP servers on it.

## Homework

Each exercise stands alone and needs a checkout of chalkos-router and Nix. None needs a virtual
machine. Run the commands from the repository's root, inside `nix develop`.

### Observe: run two renderers by hand

About 15 minutes. A renderer reads a node's documents as JSON from standard input and writes its
files to the directory `$OUT`. On a node chalkd writes that input, with every default of the
schemas filled in. This one holds only the fields that the two renderers read. Save it as
`/tmp/policy/input.json`:

```json
{
  "documents": {
    "Network": [
      {"metadata": {"name": "10-lan"}, "spec": {"match": {"name": "lan0"}}},
      {"metadata": {"name": "21-wanb"}, "spec": {"match": {"name": "wanb0"}}},
      {"metadata": {"name": "30-transit"}, "spec": {"match": {"name": "vt0"}}}
    ],
    "VRF": [
      {"metadata": {"name": "transit"}, "spec": {"table": 100, "interfaces": ["vt0"]}}
    ],
    "NextHop": [
      {"metadata": {"name": "wanb4"},
       "spec": {"address": "198.51.100.130", "interface": "wanb0", "table": 200}}
    ],
    "PolicyRoute": [
      {"metadata": {"name": "lan"}, "spec": {"in": {"interfaces": ["lan0"]}, "rules": [
        {"match": {"dscp": [46]}, "to": {"vrf": "transit"}},
        {"match": {"source": {"cidrs": ["192.0.2.32/27"]}}, "to": {"nextHop": "wanb4"}}
      ]}}
    ]
  }
}
```

Write down the mark of each target, the kernel's rules, and the file that gets the route through
the next hop. Then render the firewall and networkd's units:

```sh
mkdir -p /tmp/policy/nft /tmp/policy/networkd
OUT=/tmp/policy/nft go run ./cmd/chalkos-router render router-nftables 50000 \
  < /tmp/policy/input.json
OUT=/tmp/policy/networkd go run ./cmd/chalkos-router render networkd \
  pkg/render/testdata/networkd-schemas < /tmp/policy/input.json
grep -A 12 'chain policy-routing' /tmp/policy/nft/ruleset.nft
cat /tmp/policy/networkd/00-policy-routing.network /tmp/policy/networkd/21-wanb.network
```

??? success "What the renderers write"

    ```text
    	chain policy-routing {
    		type filter hook prerouting priority mangle + 20; policy accept;
    		meta mark & 0x00ff0000 != 0 return
    		ct direction original meta mark set ct mark map { 0x00000064 : 0x00010000, 0x000000c8 : 0x00020000 } return
    		ct direction reply return
    		iifname != { "transit" } ct mark != 0 return
    		ct status confirmed ct mark != 0 return
    		ct mark 0 ct mark set 0x80000000
    		fib daddr type local return
    		iifname { "lan0" } ip dscp { 46 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x00000064 return comment "lan 1"
    		iifname { "lan0" } ip6 dscp { 46 } counter meta mark set meta mark & 0xff00ffff | 0x00010000 ct mark set 0x00000064 return comment "lan 1"
    		iifname { "lan0" } ip saddr { 192.0.2.32/27 } counter meta mark set meta mark & 0xff00ffff | 0x00020000 ct mark set 0x000000c8 return comment "lan 2"
    	}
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

    [RoutingPolicyRule]
    Family=both
    FirewallMark=0x10000/0xff0000
    Priority=900
    Table=100

    [RoutingPolicyRule]
    Family=both
    FirewallMark=0x20000/0xff0000
    Priority=900
    Table=200

    [Match]
    Name=wanb0

    [Route]
    Gateway=198.51.100.130
    Table=200

    ```

    Table 100 takes the first mark and table 200 the second. Each rule sets the mark of its
    target and stores the table, `0x64` or `0xc8`, as the connection's mark. The rule of DSCP 46
    renders once for each family, and the rule of the IPv4 next hop for IPv4 alone. The rules
    and the unreachable defaults of table 200 are in a `Network` of `lo`. The route through the
    next hop is in the `Network` of `wanb0`. The VRF's table gets its unreachable defaults from
    `00-vrf-transit.network`, in the same directory.

Now add a rule between the two: `{"match": {"dscp": [10]}, "to": {"table": 150}}`, followed by a
comma. Write down which marks change and which connection marks change. Render the firewall
again and look at the map and the rules:

```sh
OUT=/tmp/policy/nft go run ./cmd/chalkos-router render router-nftables 50000 \
  < /tmp/policy/input.json
grep -m 1 'ct direction original' /tmp/policy/nft/ruleset.nft
```

??? success "The map after the change"

    ```text
    		ct direction original meta mark set ct mark map { 0x00000064 : 0x00010000, 0x00000096 : 0x00020000, 0x000000c8 : 0x00030000 } return
    ```

    Table 150 sorts between 100 and 200, so it takes the second mark and table 200 moves to the
    third. The keys of the map did not change. A connection that a rule sent to table 200 still
    carries `0xc8`, and the map gives its packets the new mark.

### Read: what router-vrf removes

About 10 minutes. `TestPruneDevices` in `pkg/vrf/prune_test.go` gives `Prune` two directories of
`.netdev` files and a list of the kernel's devices. Read both, and write down the `ip` commands
you expect for the VRFs `keep`, `moved`, `gone`, `local` and `masked`. Then read `want`, and
answer:

1. A unit declares `moved`. Why is it deleted?
2. The routes of table 400 are flushed, and no command deletes `gone`. What does the next run of
   the unit do?
3. A unit in the rendered directory declares `masked` with table 600, the table the device has.
   Why is it deleted?

??? success "Answers"

    1. The unit declares it with table 300, and the kernel's device has table 200. networkd
       would leave the device as it is, so `Prune` deletes it, and networkd creates it with the
       new table.
    2. The test makes the IPv6 flush of table 400 fail. `Prune` stops at the first command that
       fails for a VRF, so the device stays and the unit fails. The next run finds the VRF again
       and flushes once more. The order matters: an unreachable default that outlived its VRF
       would close the table for the next VRF that takes it.
    3. The first directory holds a link to `/dev/null` of the same file name. networkd takes the
       first file of a name in the order of its directories, so the unit is masked, and nothing
       declares the VRF. `Prune` reads the directories in the same order.

### Change: a next hop's table that fails open

About 15 minutes. In `withPolicyRoutes` in `pkg/render/policy.go`, one line adds the unreachable
defaults of each next hop's table:

```go
unreachable = append(unreachable, unreachableDefaults(h.Table)...)
```

Comment it out. Write down which step of the figure changes, and what an operator would see
when `wanb0` goes down. Then run the renderers' tests:

```sh
go test ./pkg/render -count=1 2>&1 | grep -E '^(---|FAIL|ok)|_test.go'
```

??? success "What the tests say"

    ```text
    --- FAIL: TestPolicyRouteUnits (0.00s)
        policy_test.go:243: the units without a Network of lo:
        policy_test.go:247: the units with a Network of other keys alone after 00-policy-routing:
        policy_test.go:252: the units with a Network of lo:
        policy_test.go:257: the units of a NextHop no rule names:
    FAIL
    FAIL	github.com/chalkos-dev/chalkos-router/pkg/render	0.024s
    ```

    Step 8 changes. With `wanb0` down, table 200 is empty, the lookup goes on to the main table,
    and the servers' traffic leaves through `wana0`. Nothing fails, so the operator sees no
    fault, only traffic on the wrong uplink. Without the `grep`, the test prints the units, and
    the `Network` of `lo` holds the rules alone. The VRF's table still ends closed, because
    `00-vrf-transit.network` adds its routes on its own. Put the line back, and the tests pass
    again.

## Next

Chapter 6, [Edge services](edge-services.md), puts a NAT64 and a resolver into a VRF.

To go deeper from here:

- [Conntrack zones and marks in the kernel](conntrack-zones-and-marks-in-the-kernel.md) is the
  deep dive on where the kernel keeps a connection's zone and mark, and on the order in which
  its hooks read them.
- [VRFs on a router](../vrfs.md) and [Policy routing on a router](../policy-routing.md) each end
  with their limits. Read them before you change either renderer.
- [Separate routing with VRFs](../../configure/vrfs.md) and
  [Route traffic by policy](../../configure/policy-routing.md) configure both examples on a
  router and check the result.
