---
title: "Conntrack zones and marks in the kernel"
description: "A deep dive of the course: the order of the kernel's hooks on a router, and where a connection's zone and its marks are set, kept and read"
---

# Conntrack zones and marks in the kernel

A deep dive of [the course](../index.md#the-course), to read after
[chapter 5](vrfs-and-policy-routing.md). It takes about 45 minutes: 15 for this page and 30 for
its readings. The homework is optional.

## The problem

A ruleset is a list of chains, and the file gives them no order in time. The kernel runs them at
fixed points of a packet's way. A VRF's conntrack zone and a policy route's mark work only
because their chains run at the right point.

The zone has to be known before conntrack looks the packet's connection up.
Otherwise two hosts with one address, in two VRFs, share a connection. A policy route's mark has
to be set after the reverse-path filter and before the routing decision. Set too early, it makes
the filter judge the packet by the wrong table. Set too late, it changes no route.

The mark has a problem of its own. It lives with one packet, inside one kernel. The second packet
of a connection arrives without it, and so does every reply.

This page follows a forwarded packet through the kernel and shows where its zone and its marks
are set, kept and read.

## The picture

Five ideas carry the page:

- A hook is a point on a packet's way through the kernel. A forwarded packet passes the hooks
  prerouting, forward and postrouting. The routing decision lies between prerouting and forward.
  A packet to the router passes prerouting and input, and one from the router passes output and
  postrouting.
- A base chain names its hook and a priority. The chains of one hook run from the lowest priority
  to the highest. conntrack sits in the same hooks, at priorities of its own.
- The zone is part of a connection's key. conntrack tells connections apart by their addresses,
  ports, protocol and zone.
- The packet mark is a number that travels with one packet inside this kernel and never goes
  onto the wire. nftables sets and reads it, and so do the kernel's routing rules.
- The connection mark is a number in the connection's entry in conntrack. It lasts as long as
  the entry, so it carries a decision from the first packet to every later one.

The table `inet router` and conntrack meet a forwarded packet in this order. The names of the
priorities stand for numbers, which the
[nftables wiki](https://wiki.nftables.org/wiki-nftables/index.php/Netfilter_hooks) lists.

| Hook | Priority | Chain | What it does |
| --- | --- | --- | --- |
| prerouting | `raw`, -300 | `ct-prerouting` | Sets the zone of a packet from a link of a VRF with a zone. |
| prerouting | -200 | conntrack's own | Finds the packet's connection in its zone, or creates one. |
| prerouting | `mangle + 10`, -140 | `prerouting` | Filters reverse paths. |
| prerouting | `mangle + 20`, -130 | `policy-routing` | Restores a connection's mark to the packet, or lets a rule set both. |
| prerouting | `mangle + 21`, -129 | `prerouting` of the table `inet router-probe` | Takes the target off a new connection whose next hop does not answer. |
| prerouting | `dstnat`, -100 | `dstnat` | Translates a destination. |
| forward | `filter`, 0 | `forward` | Lets the zones and their policies decide. |
| postrouting | `srcnat`, 100 | `srcnat` | Translates a source. |
| postrouting | the highest | conntrack's own | Confirms a new connection, which enters conntrack's table. |

The renderer writes a chain only when a document needs it. A router without a zone has no
`ct-prerouting`. A router marks nothing if it has neither a `PolicyRoute` document nor a `NextHop`
with `routeReplies: true`.

### A zone before the lookup

In `examples/vrf.yaml`, the VRF `guest` holds `eth3` with the address 192.0.2.1/24 and `eth4`
with 203.0.113.1/24. Both ranges exist a second time on the router, on `eth0` of the default VRF
and on `eth1` of the VRF `internet`. The VRF has `conntrackZone: 1`. The figure follows a guest's
connection to a web server, first out and then back.

<figure class="course-figure" id="fig-zone">
--8<-- "docs/how-it-works/course/figures/kernel-hooks.svg"
<figcaption>The hooks of a forwarded packet. The two panels show what the packet carries and what conntrack holds for its connection.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-zone" markdown>

1. A guest at 192.0.2.50 sends the first packet of a connection to a web server at 198.18.7.9.
   It arrives on `eth3`. `ct-prerouting` runs first and names `eth3`, so the packet is in zone 1
   before anything reads its addresses. The example has no `PolicyRoute`, so its ruleset has no
   chain `policy-routing`.
   { data-lit="packet raw conn pr" data-set="pr=empty" data-text="pkt-in=eth3 pkt-addr='192.0.2.50 to 198.18.7.9' pkt-mark=0 ct-zone='1, from the link eth3' ct-mark=0 ct-status='not looked up yet' raw-note='eth3 is a link of the VRF guest: zone 1' pr-note='not rendered: the example has no PolicyRoute'" }
2. conntrack looks the packet up among the connections of zone 1. It finds none and creates one,
   which is new and not confirmed. A host on `eth0` may have the address 192.0.2.50 too. Its
   connections are in zone 0 and are no candidates.
   { data-lit="f-1 ct conn" data-text="ct-status='new, not confirmed' ct-note='zone 1 has no such connection: creates it'" }
3. The reverse-path filter looks the source up in the table of the VRF and finds the route
   through `eth3`. No rule of `dstnat` matches. Then the packet passes the prerouting hook a
   second time, with the VRF's device `guest` as the interface it arrived on. `ct-prerouting`
   names links alone, and the packet keeps the connection of its first pass.
   { data-lit="f-2 rp f-3 f-4 dnat f-again raw packet" data-set="f-again=none" data-text="pkt-in='guest, on its second pass' rp-note='the table of guest routes the source' dnat-note='no rule matches a packet from eth3'" }
4. The packet has no mark, so none of the kernel's rules at priority 900 matches. The rule at
   1000 sends a packet from a VRF's device to the VRF's table, here table 300. Its default route
   leads out through `eth4`.
   { data-lit="f-route route" data-text="route-note='rule 1000: table 300, out through eth4'" }
5. `forward` sees a new connection from `eth3` to `eth4` and jumps to the chain of the policy
   `guest-out`, which accepts it.
   { data-lit="f-6 fwd" data-set="fwd=trusted" data-text="fwd-note='policy-guest-out accepts'" }
6. `srcnat` masquerades the packet behind the address of `eth4`, and the connection keeps the
   translation. As the last step of postrouting, conntrack confirms the connection. From now on
   it is in conntrack's table, in zone 1.
   { data-lit="f-7 snat f-8 confirm conn packet" data-set="confirm=trusted" data-text="pkt-addr='203.0.113.1 to 198.18.7.9' snat-note='masquerades behind the address of eth4' ct-status='confirmed, in zone 1' confirm-note='the connection enters the table'" }
7. The reply arrives on `eth4`, addressed to 203.0.113.1. `ct-prerouting` names `eth4` as well,
   so the reply is in zone 1 and conntrack finds the connection. Had the chain named `eth3`
   alone, the lookup would run in zone 0 and find nothing.
   { data-lit="packet raw f-1 ct conn" data-set="ct=trusted fwd=none confirm=none" data-text="pkt-in=eth4 pkt-addr='198.18.7.9 to 203.0.113.1' ct-zone='1, from the link eth4' raw-note='eth4 is a link of the VRF guest: zone 1' ct-note='finds the connection in zone 1' ct-status='confirmed, a reply' rp-note='the reverse-path filter looks the source up' dnat-note='translates the destination of a first packet' snat-note='translates the source of a first packet' route-note='not decided yet' fwd-note='the zones and their policies decide' confirm-note='a new connection enters the table'" }
8. The connection holds the translation, so the kernel turns the destination back into the
   guest's address where `dstnat` hooks, without asking the chain's rules. After the second pass
   with `guest`, table 300 routes the reply out through `eth3`. `forward` accepts it by its first
   rule, because its connection is established.
   { data-lit="dnat f-again f-route route f-6 fwd packet" data-set="fwd=trusted" data-text="pkt-in='guest, on its second pass' pkt-addr='198.18.7.9 to 192.0.2.50' dnat-note='the connection translates the destination back' route-note='rule 1000: table 300, out through eth3' fwd-note='ct state established: accepts'" }

</div>

The zone has to come from the link. At the raw priority the kernel knows nothing else about the
packet that tells the two hosts apart. That is also why a zone holds every link a connection's
packets arrive on: both ends of the VRF, the link of its NAT64 and the devices of its virtual
routers.

### A mark from the first packet to the last

In `examples/policy.yaml`, the rule `servers 1` sends what the servers at 192.0.2.32/27 send in
on `lan0` to the `NextHop` `wanb4`, whose table is 200. The main table would route it out through
`wana0`. The figure is the same, with another router's ruleset.

<figure class="course-figure" id="fig-mark">
--8<-- "docs/how-it-works/course/figures/kernel-hooks.svg"
<figcaption>The same hooks on the router of the policy example. The packet mark and the connection's mark change in the panels.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-mark" markdown>

1. A server at 192.0.2.40 sends the first packet of a connection to 198.18.7.9. It arrives on
   `lan0`. No VRF of this example has a zone, so the ruleset has no chain `ct-prerouting` and
   every connection is in zone 0. The example translates nothing either. conntrack creates a
   connection, whose mark is 0.
   { data-lit="packet raw ct conn dnat snat" data-set="raw=empty dnat=empty snat=empty" data-text="pkt-in=lan0 pkt-addr='192.0.2.40 to 198.18.7.9' pkt-mark=0 ct-zone=0 ct-mark=0 ct-status='new, not confirmed' raw-note='not rendered: no VRF has a zone' ct-note='zone 0 has no such connection: creates it' dnat-note='not rendered: the example has no NATRule' snat-note='not rendered: the example has no NATRule'" }
2. The reverse-path filter runs before any mark exists. Its lookup takes the packet mark into
   account, which is still 0, so it judges the source by the main table and finds the route
   through `lan0`.
   { data-lit="f-2 rp" data-text="rp-note='looks the source up with the mark 0: accepts'" }
3. `policy-routing` finds no mark on the packet and none on the connection, so the packet
   reaches the rules. The line of `servers 1` matches. It sets the packet mark of table 200 for
   the routing decision, and it stores the table itself as the connection's mark.
   { data-lit="f-3 pr packet conn" data-set="pr=active" data-text="pkt-mark=0x00020000 ct-mark='0x000000c8, the table 200' pr-note='the rule servers 1 sets both marks'" }
4. The routing decision reads the packet mark. The kernel's rule at priority 900 for the mark
   `0x20000/0xff0000` picks table 200, whose default route leads to the next hop on `wanb0`. The
   VRFs' rule at 1000 and the main table at 32766 are never asked.
   { data-lit="f-4 f-route route packet" data-text="route-note='rule 900: table 200, out through wanb0'" }
5. The example has no `FirewallPolicy`, so `forward` accepts everything. conntrack confirms the
   connection as the last step of postrouting. The packet leaves on `wanb0` without its mark.
   The connection keeps its own.
   { data-lit="f-6 fwd f-7 f-8 confirm conn packet" data-set="confirm=trusted" data-text="fwd-note='no policy between zones: accepts' ct-status=confirmed pkt-mark='gone with the packet' confirm-note='the connection enters the table'" }
6. The server's second packet arrives with the mark 0, as every packet does. conntrack finds its
   connection. `policy-routing` asks no rule this time. Its third line maps the connection's
   mark `0x000000c8` to the packet mark `0x00020000` and returns. The routing decision picks
   table 200 again.
   { data-lit="packet ct conn pr route" data-set="ct=trusted confirm=none" data-text="pkt-mark=0x00020000 ct-status='confirmed, original direction' ct-note='finds the connection in zone 0' pr-note='restores the mark from the connection' confirm-note='a new connection enters the table'" }
7. The reply arrives on `wanb0`. conntrack finds the connection, in the reply direction.
   `policy-routing` restores this connection's mark in the original direction alone. The reply
   leaves the chain at `ct direction reply return` and keeps the mark 0.
   { data-lit="packet ct conn pr" data-set="pr=none" data-text="pkt-in=wanb0 pkt-addr='198.18.7.9 to 192.0.2.40' pkt-mark=0 ct-status='confirmed, reply direction' pr-note='a reply of this connection takes no mark' route-note='not decided yet'" }
8. Without a mark, no rule at 900 matches, and the main table routes the reply to the server
   through `lan0`. Each direction follows its own routes, and only the original direction needed
   the policy.
   { data-lit="f-route route f-6 fwd" data-text="route-note='rule 32766: the main table, out through lan0'" }

</div>

The confirmation at the end of postrouting is what the chain's lines `ct status confirmed` rely
on. Until then a connection belongs to its first packet alone. The second pass of that packet,
with a VRF's device, therefore still sees a connection that is not confirmed, while every later
packet sees a confirmed one.

Each of the three facts has one place where it lives:

| Fact | Lives in | Set by | Read by |
| --- | --- | --- | --- |
| The zone | The connection's key | `ct-prerouting` and `ct-output`, by the link | conntrack, at every lookup |
| The packet mark, bits `0x00ff0000` | The packet, in this kernel | `policy-routing` and `output-routing` | The reverse-path filter and the kernel's rules at priority 900 |
| The packet mark, bit `0x01000000` | The packet, in this kernel | The table `inet router-probe` | `policy-routing`, on the pass with a VRF's device |
| The connection's mark | The connection's entry | `policy-routing` and `output-routing`, at the first packet | The same chains, at every later packet |

### The router's own packets

A packet that the router sends passes the output hook, and never prerouting. The kernel picks its
route before the hook runs, so `ct-output` can match the link the packet leaves through, as
`oifname`, where `ct-prerouting` matches `iifname`. `output-routing` is a chain of the type
`route`: when it changes a packet's mark, the kernel routes the packet again. A packet from a
socket in a VRF passes output twice, first with the VRF's device, untracked, and then with the
link.

A packet to the router passes prerouting and then the input hook. `policy-routing` leaves the
chain at `fib daddr type local return` before any rule, so such a packet carries no mark. A mark
would send it to a target's table at priority 900, past the VRF's table, where the kernel keeps
the local routes of a VRF's addresses.

## Read

Read these sections in this order. They take about 30 minutes. Each one comes with something to
look for.

1. [Zones of VRFs](../firewall.md#zones-of-vrfs), 4 minutes. Look for the name each hook gives a
   packet from a VRF's link.
2. [Conntrack zones](../firewall.md#conntrack-zones), 3 minutes. Look for what happens to a
   VRF's open connections when its zone changes.
3. [The reverse-path filter](../firewall.md#the-reverse-path-filter), 6 minutes. Look for the
   rule that the strict filter needs on the VRFs' devices, and for the pass that makes it
   necessary.
4. [A connection keeps the path of its first packet](../policy-routing.md#a-connection-keeps-the-path-of-its-first-packet)
   and
   [Replies leave through the next hop they came in by](../policy-routing.md#replies-leave-through-the-next-hop-they-came-in-by),
   6 minutes. Look for what the highest bit of a connection's mark says.
5. [The chain follows the reverse-path filter](../policy-routing.md#the-chain-follows-the-reverse-path-filter)
   and
   [The router's own addresses take no policy](../policy-routing.md#the-routers-own-addresses-take-no-policy),
   6 minutes. Look for why `fib daddr type local` carries no `iif`.
6. [The router's own traffic](../policy-routing.md#the-routers-own-traffic) and
   [The kernel's rules at priority 900](../policy-routing.md#the-kernels-rules-at-priority-900),
   5 minutes. Look for the address the kernel picks before `output-routing` runs.

## In the code

| Part | File |
| --- | --- |
| The chains of the table, each with its hook and priority | `pkg/render/nftables.go` |
| `ct-prerouting` and `ct-output` | `conntrackZones` in `pkg/render/nftables.go` |
| The reverse-path filter and what it accepts first | `prerouting` in `pkg/render/nftables.go` |
| The bits of the two marks, and the lines of `policy-routing` and `output-routing` | `pkg/render/policy.go` |
| The kernel's rules at priority 900, as sections of networkd's units | `pkg/render/policy.go` |
| The table `inet router-probe` at `mangle + 21` | `pkg/render/probe.go` |
| Adding a next hop's table to the set `down` and removing it | `pkg/probe/nft.go` |
| `conntrackZone` and the rule against imports | `modules/router/vrf/kinds.nix` |
| The rulesets of the two examples, which the image's tests compare | `modules/router/tests/vrf/router-nftables/ruleset.nft`, `modules/router/tests/policy/router-nftables/ruleset.nft` |
| The check that reads the marks of connections on a running router | `nix/checks/dataplane/default.nix` |

The renderer writes the chains in an order that is close to a packet's way, with the chains for
NAT last. The order in the file decides nothing. Each call below writes its hook and priority
into the chain, and the kernel sorts by those:

```go title="pkg/render/nftables.go"
--8<-- "pkg/render/nftables.go:order"
```

The zone chains are short enough to read whole. One loop writes both, and the only difference is
the side of the packet that names the link:

```go title="pkg/render/nftables.go"
--8<-- "pkg/render/nftables.go:zones"
```

## Check yourself

Answer each question before you open it.

??? question "A change moves `ct-prerouting` from the priority `raw` to `mangle`. The ruleset loads, and every rule still matches. What breaks?"

    The zones stop keeping connections apart. conntrack runs at -200, before `mangle` at -150.
    It has looked the packet up in zone 0 by the time the chain runs, and the statement cannot
    move a packet that already has its connection. A guest at 192.0.2.50 and a host with the
    same address on `eth0` share connections again, without any error.

??? question "A router has `rpFilter: strict`. Suppose `policy-routing` ran at `mangle + 5`, before the filter. What happens to the first packet of the server at 192.0.2.40?"

    The filter drops it. Its line `fib saddr . mark . iif oif exists` looks the source up with
    the packet's mark, so the kernel's rule at priority 900 answers from table 200. That table
    holds a default route through `wanb0` and no route to the servers. The route back to
    192.0.2.40 would leave through `wanb0`, and the packet came in on `lan0`.

    At `mangle + 20` the filter sees the mark 0 and judges the source by the main table, which
    routes it through `lan0`.

??? question "The rules refuse a BGP import between a VRF with a conntrack zone and another VRF. Follow a packet that such an import would route, and say where its connection fails."

    A guest's packet arrives on a link of `guest` and is in zone 1. The imported route sends it
    out through a link of the other VRF, and conntrack confirms its connection in zone 1. The
    reply arrives on that other link. `ct-prerouting` picks the zone by the link, so the lookup
    runs in the other VRF's zone and finds nothing. The reply is a packet of no known
    connection, and neither the firewall's accept of established connections nor a translation
    applies to it.

    The rules check imports alone. A `PolicyRoute` that sends the traffic of a VRF with a zone
    out through a link of another zone leads to the same replies.

??? question "A connection of the server has the connection mark 200. A delivery adds a target with a lower table number, so the packet mark of table 200 changes from `0x00020000` to `0x00030000`. Which route does the connection's next packet take?"

    The same one, once the firewall and networkd have both reloaded. The connection's mark holds
    the table, and the new ruleset maps `0x000000c8` to the new packet mark. The kernel's new
    rule at priority 900 sends that mark to table 200.

    Had the connection kept the packet mark instead, the old value would now belong to another
    table, and the connection would move to another next hop.

## Homework

Each exercise stands alone and needs a checkout of chalkos-router and Nix. None needs a virtual
machine. Run the commands from the repository's root, inside `nix develop`.

### Observe: render a ruleset by hand

About 15 minutes. A renderer reads the node's documents as JSON on its standard input and writes
its file to the directory `$OUT`. Save this input as `/tmp/kernel/in.json`. It has a VRF with a
zone, and a rule that sends the guests' HTTPS through a next hop on the VRF's second link:

```json title="/tmp/kernel/in.json"
{
  "documents": {
    "Network": [
      {"metadata": {"name": "10-lan"}, "spec": {"match": {"name": "lan0"}}},
      {"metadata": {"name": "20-guest"}, "spec": {"match": {"name": "guest0"}}},
      {"metadata": {"name": "21-guest-wan"}, "spec": {"match": {"name": "gwan0"}}}
    ],
    "VRF": [
      {"metadata": {"name": "guest"},
       "spec": {"table": 300, "interfaces": ["guest0", "gwan0"], "conntrackZone": 1}}
    ],
    "NextHop": [
      {"metadata": {"name": "gwan"},
       "spec": {"address": "198.51.100.2", "interface": "gwan0", "table": 200}}
    ],
    "PolicyRoute": [
      {"metadata": {"name": "guests"},
       "spec": {"in": {"interfaces": ["guest0"]},
                "rules": [{"match": {"protocol": "tcp", "destinationPorts": [443]},
                           "to": {"nextHop": "gwan"}}]}}
    ]
  }
}
```

Write down the base chains you expect, each with its hook and priority. One line of the
reverse-path filter exists only because the config has both a VRF and a `PolicyRoute`: write
down what it must accept. Then render the ruleset and list its chains:

```sh
OUT=/tmp/kernel go run ./cmd/chalkos-router render router-nftables 50000 < /tmp/kernel/in.json
grep -E 'chain|hook' /tmp/kernel/ruleset.nft
sed -n '/chain prerouting/,/^\t}/p' /tmp/kernel/ruleset.nft
```

??? success "What the renderer writes"

    ```text
        chain ct-prerouting {
            type filter hook prerouting priority raw; policy accept;
        chain ct-output {
            type filter hook output priority raw; policy accept;
        chain prerouting {
            type filter hook prerouting priority mangle + 10; policy drop;
        chain policy-routing {
            type filter hook prerouting priority mangle + 20; policy accept;
        chain output-routing {
            type route hook output priority mangle; policy accept;
        chain input {
            type filter hook input priority filter; policy drop;
        chain forward {
            type filter hook forward priority filter; policy accept;
        chain prerouting {
            type filter hook prerouting priority mangle + 10; policy drop;
            iifname { "guest" } meta mark & 0x00ff0000 != 0 accept
            meta nfproto ipv4 udp sport . udp dport { 67 . 68, 68 . 67 } accept
            fib saddr . mark oif exists accept
        }
    ```

    The first line of the filter is the one. A guest's packet passes prerouting twice. On the
    first pass, with `guest0`, the filter sees the mark 0, and `policy-routing` marks the packet
    afterwards. On the second pass, with the device `guest`, the packet already carries its
    mark. The filter would look its source up in table 200, so it accepts a marked packet on
    the VRF's device without a lookup. The first pass has judged it.

    Now delete `"conntrackZone": 1` and the comma before it, and render again. The two `ct-`
    chains are gone, and nothing else changes: a zone adds two chains and touches no other.

### Read: the marks of connections on a running router

About 10 minutes. The VM check in `nix/checks/dataplane/default.nix` has the subtest "a probed
next hop's new connections take the main table while it does not answer". Its helper `mark`
sends one UDP packet and reads a mark with `conntrack -L`. Read the subtest and answer:

1. Why does the helper read the connection's mark and not the packet's?
2. The subtest expects `mark=200` in some places and `mark=2147483648` in others. Which constant
   of `pkg/render/policy.go` is the second number, and what does it say about the connection?
3. Why does every call of `mark` use a new source port?

??? success "Answers"

    1. A packet mark is gone once the packet has left the router, and nothing lists it. The
       connection's mark stays in conntrack's entry, where `conntrack -L` prints it.
    2. `connChose`, `0x80000000`. The chain has seen the connection, and no rule routes it. A
       rule did match, and it stored table 200. The chain of the table `inet router-probe` runs
       right after, finds table 200 in its set `down`, and replaces the connection's mark. The
       connection's later packets restore no packet mark and take the main table, or the VRF's
       table for a connection from a VRF's link.
    3. A new port makes a new connection. Only the first packet of a connection reaches the
       rules, so a second packet from the same port would show the old decision.

### Change: match the VRF's device instead of its links

About 15 minutes. In `conntrackZones` in `pkg/render/nftables.go`, replace `interfaceSet(z.links)`
with `interfaceSet([]string{z.vrf})`, so that both chains name the VRF's device. With the first
stepper, write down in which zone conntrack now creates a guest's connection. Then run the two
tests that pin the lines:

```sh
go test ./pkg/render -run 'TestNAT64Firewall|TestRulesetVRRP' -count=1 2>&1 | grep -E 'FAIL|lacks|ct zone'
```

??? success "What the tests say"

    ```text
    --- FAIL: TestNAT64Firewall (0.00s)
        nat64_test.go:80: the ruleset lacks
                iifname { "eth3", "eth4", "n64-guest" } ct zone set 1 comment "VRF guest"
                iifname { "guest" } ct zone set 1 comment "VRF guest"
                oifname { "guest" } ct zone set 1 comment "VRF guest"
        nat64_test.go:80: the ruleset lacks
                oifname { "eth3", "eth4", "n64-guest" } ct zone set 1 comment "VRF guest"
                iifname { "guest" } ct zone set 1 comment "VRF guest"
                oifname { "guest" } ct zone set 1 comment "VRF guest"
    --- FAIL: TestRulesetVRRP (0.00s)
        vrrp_test.go:252: the ruleset lacks { "tenant0", "vrrp4-2" } ct zone set 100:
                iifname { "tenant" } ct zone set 100 comment "VRF tenant"
                oifname { "tenant" } ct zone set 100 comment "VRF tenant"
    FAIL
    FAIL github.com/chalkos-dev/chalkos-router/pkg/render 0.003s
    FAIL
    ```

    Under each failure, the first line is what the test wants and the lines after it are what
    the changed renderer wrote. The connection lands in zone 0. On its first pass through
    prerouting a packet carries the name of its link, which the changed chain does not match,
    and conntrack creates the connection on that pass. The chain matches on the second pass,
    when the packet has its connection already. The router's own packets fail the other way
    round: their pass with the VRF's device is untracked, and the pass with the link, which
    conntrack sees, no longer matches.

    The tests compare text and cannot tell that. Undo the change afterwards.

## Next

[Chapter 6, Edge services](edge-services.md), meets the zone again: the link of a VRF's NAT64
joins the VRF's zone, so that a connection and its translation share it.

These pages go deeper:

- [The router's firewall](../firewall.md) has every chain of the table and the limits of the
  zones.
- [Policy routing on a router](../policy-routing.md) has the whole chain `policy-routing`, line
  by line, and the probes that divert a next hop's new connections.
- [VRFs on a router](../vrfs.md) explains the VRFs' tables and the unreachable routes that end
  them.
- [Keep a VRF's connections apart](../../configure/vrfs.md#keep-a-vrfs-connections-apart) gives a
  VRF its zone.
