---
title: "The firewall"
description: "Chapter 3 of the course: the one nftables table of a router, its zones and policies, how it loads, and what keeps the node API reachable"
---

# The firewall

Chapter 3 of [the course](../index.md#the-course). It takes about 50 minutes: 20 for this page
and 30 for its readings. The homework is optional.

## The problem

A router's firewall decides what the networks behind it reach, and who reaches the router. Four
things go wrong when its rules come from several places and load at any moment:

- Rules from two sources cannot protect each other. nftables runs every base chain of a hook,
  and a packet that one chain drops stays dropped. A feature with a table of its own could not
  open a port that another table closes.
- A router that configures its interfaces before its rules forwards everything for a moment at
  every boot.
- A ruleset that loads rule by rule passes through states that match neither the old config nor
  the new one.
- The node API is the only way to repair a chalkos node. A ruleset that closes chalkd's port
  leaves a router that nobody can fix.

## The picture

Five ideas carry the chapter:

- One table holds every rule. The output `router-nftables` writes the table `inet router` whole,
  and NixOS's firewall is off on a router image. A feature adds no table. It adds its kinds to
  the output's inputs, and the renderer of [chapter 2](the-model-and-the-renderers.md) turns
  them into lines of the same table.
- Protected rules come first in the chains input and forward, and no document changes them. The
  rule of the node API follows them in the input chain.
- A zone is a named set of interfaces. A policy says what happens to new connections from one
  zone to another, or to `local`, the router itself. Each policy becomes a chain
  `policy-<name>`, and a base chain jumps to it.
- The table loads before the network and in one transaction. An image carries a fallback
  ruleset for a node that has none, or whose ruleset nft refuses.
- The management guard, a rule of the `Router` kind, refuses a delivery that would leave the
  node API's interfaces without a config.

The example is `examples/lan.yaml`, a LAN router with the zones `lan` and `wan`. The node API
answers on `lan0`, a resolver serves the LAN, the LAN reaches the WAN with masquerading, and TCP
port 8081 on the WAN leads to a server on the LAN. The golden file
`modules/router/tests/lan/router-nftables/ruleset.nft` is the table that these documents render.

### A connection to the router

The figure shows the table's chains in the order a packet meets them. The panel at the top holds
one packet. Follow five connections to the router itself.

<figure class="course-figure" id="fig-input">
--8<-- "docs/how-it-works/course/figures/fw-table.svg"
<figcaption>The table inet router of the LAN example. A packet enters at the top left. The chain input decides what reaches the router, and the chain forward what passes through it.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-input" markdown>

1. An operator's chalkctl on the LAN connects to chalkd. The first chain is the reverse-path
   filter. The `Router` document sets `rpFilter: strict`, so the chain accepts the packet only
   if the router's route back to `192.0.2.10` leaves through `lan0`, where the packet came in.
   { data-lit="packet rpf" }
2. The chain `dstnat` translates only TCP port 8081 on `wan0`, so it leaves this packet alone.
   The kernel then routes the packet. Its destination is an address of the router, so the input
   hook is next.
   { data-lit="f-pre dstnat f-route route f-in input" }
3. The protected rules match no new TCP connection. The rule of the node API does:
   `Router.spec.management.interfaces` names `lan0`. The packet reaches chalkd.
   { data-lit="in-protected f-local local" data-set="in-api=trusted" data-text="pkt-verdict='accepted by the rule of the node API'" }
4. Every later packet of the connection matches `ct state established,related accept`, the
   second protected rule, and never reaches the rule of the node API. chalkd's answers pass no
   filter: the table has no chain that filters what the router itself sends.
   { data-lit="local" data-set="in-api=none in-protected=trusted" data-text="pkt-ct=established pkt-verdict='accepted by a protected rule'" }
5. The same connection from the WAN arrives on `wan0`. It is new, so no protected rule matches.
   The rule of the node API names `lan0` alone, and no opening matches. `wan0` belongs to the
   zone `wan`, so the chain jumps to `policy-wan-local`. Its one rule matches another port, and
   its last line drops.
   { data-lit="in-api in-jump f-j-wan-local" data-set="in-protected=none p-wan-local=refused" data-text="pkt-in=wan0 pkt-what='TCP from 198.51.100.7 to the router, port 50000' pkt-ct=new pkt-verdict='dropped by policy-wan-local'" }
6. A host of the `AddressSet` named `trusted` connects to TCP port 8080 from the WAN. The same
   jump leads to the same chain, and this time its rule accepts. A policy to `local` opens a
   port that no service's document opens.
   { data-lit="in-jump f-j-wan-local local" data-set="p-wan-local=trusted" data-text="pkt-in=wan0 pkt-what='TCP from 2001:db8:2::2 to the router, port 8080' pkt-ct=new pkt-verdict='accepted by policy-wan-local'" }
7. A host on the LAN tries TCP port 22 on the router. Nothing before the jumps matches. `lan0`
   belongs to the zone `lan`, so the chain jumps to `policy-lan-local` and never asks
   `policy-wan-local`. The policy has no rule, and its default drops.
   { data-lit="in-jump f-j-lan-local" data-set="p-wan-local=none p-lan-local=refused" data-text="pkt-in=lan0 pkt-what='TCP from 192.0.2.10 to 192.0.2.1 port 22' pkt-ct=new pkt-verdict='dropped by policy-lan-local'" }
8. The same host asks the resolver. The `Resolver` document names the ranges it answers and the
   addresses it listens on, and the renderer turns them into an opening: a line that accepts
   port 53 from those ranges to those addresses. The line stands before every jump, so the
   default of `policy-lan-local` never sees this packet.
   { data-lit="f-local local" data-set="p-lan-local=none in-open=trusted" data-text="pkt-in=lan0 pkt-what='UDP from 192.0.2.10 to 192.0.2.1 port 53' pkt-ct=new pkt-verdict='accepted by the opening of the Resolver'" }

</div>

A policy to `local` can accept more than the rules before it. It cannot drop what they accepted.
The other services get their openings as the resolver does: BGP, OSPF, VRRP, DHCP, the time
server, WireGuard and conntrackd.

### A connection through the router

The second view of the same figure follows connections that the router forwards.

<figure class="course-figure" id="fig-forward">
--8<-- "docs/how-it-works/course/figures/fw-table.svg"
<figcaption>The same table. A forwarded packet passes the chains prerouting and dstnat, the chain forward and, as it leaves, the chain srcnat.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-forward" markdown>

1. A host on the LAN opens a connection to a web server. The reverse-path filter accepts the
   packet and `dstnat` leaves it alone. The kernel finds a route through `wan0`, so the forward
   hook is next.
   { data-lit="packet rpf f-pre dstnat f-route route f-fw forward" data-text="pkt-what='TCP from 192.0.2.10 to 203.0.113.80 port 443'" }
2. The protected rules match no new connection, and no rule translated this one. The packet
   came in on an interface of the zone `lan` and leaves on one of the zone `wan`, so the chain
   jumps to `policy-lan-wan`. That chain has no rule, and its default accepts.
   { data-lit="fw-protected fw-dnat fw-jump f-j-lan-wan" data-set="p-lan-wan=trusted" data-text="pkt-verdict='accepted by policy-lan-wan'" }
3. As the packet leaves, the chain `srcnat` matches it: it leaves on `wan0` from
   `192.0.2.0/24`. The rule replaces its source with the address of `wan0`. A `NATRule` applies
   whether or not any policy exists.
   { data-lit="f-p-post srcnat" data-text="pkt-what='TCP from the address of wan0 to 203.0.113.80 port 443' pkt-verdict='accepted, and masqueraded'" }
4. The server's answer arrives on `wan0`. conntrack knows the connection and puts the host's
   address back before the kernel routes the packet. The first protected rule of the forward
   chain accepts it. Answers need no policy from `wan` to `lan`, and `policy-lan-wan` is not
   asked again.
   { data-lit="rpf route f-fw" data-set="p-lan-wan=none fw-protected=trusted" data-text="pkt-in=wan0 pkt-what='TCP from 203.0.113.80 port 443 to 192.0.2.10' pkt-ct=established pkt-verdict='accepted by a protected rule'" }
5. A host on the WAN opens a connection to a host on the LAN. No protected rule matches, and no
   policy goes from `wan` to `lan`, so no jump matches either. The chain's policy drops the
   packet.
   { data-lit="forward fw-jump" data-set="fw-protected=none" data-text="pkt-in=wan0 pkt-what='TCP from 2001:db8:2::9 to 2001:db8:1::10 port 22' pkt-ct=new pkt-verdict='dropped by the policy of the chain forward'" }
6. A host on the WAN connects to TCP port 8081 of the router. The chain `dstnat` rewrites the
   destination to `192.0.2.2`, port 80, before the kernel routes the packet, so the packet goes
   to the forward hook. There `ct status dnat accept` lets it pass. A `dnat` rule opens its own
   forwarding, whatever the policies say.
   { data-lit="f-pre f-route route f-fw" data-set="dstnat=trusted fw-dnat=trusted" data-text="pkt-in=wan0 pkt-what='TCP from 198.51.100.7 to 192.0.2.2 port 80' pkt-ct=new pkt-verdict='accepted as a translated connection'" }

</div>

Forwarding is open until the first policy between two zones exists. Without one, the forward
chain has no rule and the policy `accept`, so a pure routing role needs no firewall documents.
The first such policy closes every pair of zones at once. Traffic between `lan0` and `vlan10`,
two interfaces of the zone `lan`, is then dropped too, until a policy goes from `lan` to `lan`.

Some routers render two more pairs of chains. `ct-prerouting` and `ct-output` put a VRF's
connections into a conntrack zone, and `policy-routing` and `output-routing` mark packets for
policy routes. [Chapter 5](vrfs-and-policy-routing.md) covers both.

### What a zone becomes

A zone has no chain of its own. Its interfaces appear wherever a policy or a NAT rule names the
zone. Choose a document on the left to see the lines it renders.

<figure class="course-figure" id="fig-zone">
--8<-- "docs/how-it-works/course/figures/fw-zone.svg"
<figcaption>Seven documents of the LAN example and the lines of the table that they render.</figcaption>
</figure>

<div class="course-explore" data-figure="fig-zone" markdown>

FirewallZone lan { data-part="d-lan" data-lit="r-in-lan r-fw" }
:   The zone names interfaces by name or by a glob, a prefix followed by `*`, which is the one
    wildcard nftables matches. Both policies that come from the zone match its interfaces as
    `iifname`. A zone that no policy and no NAT rule names renders nothing.

FirewallZone wan { data-part="d-wan" data-lit="r-in-wan r-fw r-dstnat r-srcnat" }
:   One zone renders three kinds of match. A policy from it matches `iifname`. A policy to it
    matches `oifname`, in the forward chain. A NAT rule that names the zone matches its
    interfaces as `iifname` in `dstnat` and as `oifname` in `srcnat`.

The zone local { data-lit="r-in-lan r-in-wan r-p-lan-local r-p-wan-local" }
:   `local` is the router itself and has no document. The kind refuses a `FirewallZone` of that
    name. A policy to `local` gets its jump in the chain input, where a policy between two zones
    gets it in the chain forward. No policy comes from `local`:

    ```text
    FirewallPolicy local-wan comes from local, the router itself, whose own connections the firewall accepts; a policy comes from a FirewallZone
    ```

FirewallPolicy lan-local { data-part="d-lan-local" data-lit="r-p-lan-local r-in-lan" }
:   A policy becomes the chain `policy-<name>`: its rules in order, then its `default`, which is
    `drop` unless the document says otherwise. This policy has no rule, so its chain is one
    line. The chain is a regular chain. It runs only when a base chain jumps to it.

FirewallPolicy wan-local { data-part="d-wan-local" data-lit="r-p-wan-local r-in-wan" }
:   Its one rule names the `AddressSet` called `trusted` as its source. The set renders as the
    named set `addresses-trusted`, and the rule refers to it with `@`. The set holds IPv6
    ranges, so the rule renders for IPv6 alone. A rule whose addresses hold both families
    renders one line for each.

FirewallPolicy lan-wan { data-part="d-lan-wan" data-lit="r-p-lan-wan r-fw" }
:   The only policy between two zones, and so the document that makes the forward chain drop by
    default. Its jump matches both zones at once: where the packet came in and where it
    leaves. A pair of zones takes one policy, and chalkctl refuses a second.

NATRule masquerade { data-part="d-masq" data-lit="r-srcnat" }
:   A `masquerade` or `snat` rule names where connections leave, in `out`, and renders a line
    of the chain `srcnat` on the postrouting hook. A rule translates one family, IPv4 unless its
    `family` says otherwise, so the line starts with `meta nfproto ipv4`.

NATRule web { data-part="d-web" data-lit="r-dstnat" }
:   A `dnat` rule names where connections arrive, in `in`, and renders a line of the chain
    `dstnat` on the prerouting hook. That hook runs before the kernel routes the packet, so the
    route follows the new destination.

</div>

A zone may also hold VRFs, whose packets the hooks see under other interface names.
[Chapter 5](vrfs-and-policy-routing.md) shows what the renderer matches then.

### From the documents to the kernel

The rendered file starts with three statements:

```text
table inet router
delete table inet router
table inet router {
```

The first makes sure the table exists, so the second never fails. nft applies a file as one
transaction, so the kernel swaps the old table for the new one and leaves every other table
alone.

At boot, `router-firewall.service` starts after `chalkos-config.service`, which renders the
outputs, and before `network-pre.target`. The table is in the kernel before networkd configures
an interface. The unit runs `chalkos-router firewall load` with two files: the rendered ruleset
and the fallback, which the image's build renders from no documents. A node without a rendered
ruleset, as in maintenance mode, gets the fallback. So does a node whose ruleset nft refuses,
and its unit then fails. The fallback accepts chalkd's port on every interface and forwards
nothing.

A delivery checks the ruleset before it stores anything. The output's check runs `nft --check`
on the staged file in a user and network namespace of its own, where the kernel parses the
ruleset and changes nothing on the node. Then the effect `router-nftables` reloads the unit,
which runs `nft -f` on the new file. The effects of FRR, NAT64, the resolvers, DHCP, the time
server and conntrackd name that effect in `after`, so a service's port is open before the
service reloads.

### The management guard

`Router.spec.management.interfaces` limits the rule of the node API to some interfaces. A
correct ruleset can then still cut the operator off: a delivery that drops the `Network`
document of `lan0` leaves the interface without an address. A change rule of the `Router` kind
refuses that delivery:

```text
chalkctl: r1: the config is refused: Router/router: spec.management.interfaces: the config leaves the management interfaces lan0 without a Network document that matches them, so the router would no longer configure them; keep a Network that matches each, or change spec.management.interfaces in the same delivery
```

The rule compares the running config with the delivered one, as the change rules of
[A delivery from end to end](https://chalkos.dev/how-it-works/course/a-delivery-from-end-to-end/)
in the chalkos course do. It cannot know which interface chalkctl comes through. A delivery with
`chalkctl config apply --try` covers that case: chalkctl confirms the config over a new
connection, which the new ruleset must accept, or the router rolls back at the deadline.

## Read

Read these sections in this order. They take about 30 minutes. Each one comes with something to
look for.

1. [The firewall drops what it does not accept](https://chalkos.dev/how-it-works/node/networking/#the-firewall-drops-what-it-does-not-accept)
   on the chalkos site, 2 minutes. Look for what a node of another flavor filters with, and
   what a reload of it replaces.
2. [One table holds every rule](../firewall.md#one-table-holds-every-rule), 2 minutes. Look for
   what happens to a NixOS module of the image that opens a port.
3. [The input chain](../firewall.md#the-input-chain), 6 minutes. Look for the DHCP traffic
   that never reaches the chain, and why.
4. [The forward chain](../firewall.md#the-forward-chain) and
   [Zones and policies](../firewall.md#zones-and-policies), 7 minutes. Look for what decides
   when the globs of two zones overlap.
5. [NAT rules](../firewall.md#nat-rules), 3 minutes. Look for the lines that stand ahead of
   the `NATRule` documents' lines.
6. [The reverse-path filter](../firewall.md#the-reverse-path-filter), 4 minutes. Read the first
   paragraph and the last, and look for the chain that follows the filter.
7. [The fallback ruleset](../firewall.md#the-fallback-ruleset), 2 minutes. Look for how a node
   leaves the fallback.
8. [A router boots with its firewall in place](../overview.md#a-router-boots-with-its-firewall-in-place),
   [A delivery reloads the firewall first](../overview.md#a-delivery-reloads-the-firewall-first)
   and
   [The management guard keeps the node API reachable](../overview.md#the-management-guard-keeps-the-node-api-reachable),
   5 minutes. Look for the deliveries that pass the guard although they rename a document.

## In the code

| Part | File |
| --- | --- |
| The kinds `FirewallZone`, `FirewallPolicy`, `AddressSet` and `NATRule`, and their rules | `modules/router/firewall/kinds.nix` |
| The `Router` kind and the management guard | `modules/router/kinds.nix` |
| The output, its check, the effect, the unit and the fallback's build | `modules/router/firewall/default.nix` |
| The table: its chains, the zones' matches, the openings and NAT | `pkg/render/nftables.go` |
| A policy's rules, expanded for each family | `pkg/render/firewall_policy.go` |
| Loading the rendered ruleset or the fallback | `pkg/firewall/load.go` |
| The commands `render router-nftables` and `firewall load` | `cmd/chalkos-router/main.go` |
| The golden ruleset of each example | `modules/router/tests/<example>/router-nftables/ruleset.nft` |
| The fallback's golden file | `pkg/render/testdata/fallback.nft` |
| The refusals of the kinds and of the guard, as image tests | `modules/router/firewall/tests/` |

The order of the input chain is the order of one function. The protected rules are a literal
list, the node API is its last entry, and the openings and the jumps follow:

```go title="pkg/render/nftables.go"
--8<-- "pkg/render/nftables.go:input"
```

The firewall's module declares the output and its effect. A feature that opens ports adds its
kinds to `inputs` from its own module, as `modules/router/bgp/default.nix` adds `BGPPeer`:

```nix title="modules/router/firewall/default.nix"
--8<-- "modules/router/firewall/default.nix:output"
```

The unit's start is one function with three ways out:

```go title="pkg/firewall/load.go"
--8<-- "pkg/firewall/load.go:load"
```

## Check yourself

Answer each question before you open it.

??? question "An image's module runs a metrics exporter and sets `networking.firewall.allowedTCPPorts = [ 9100 ]`. Who reaches the exporter on a router of that image?"

    Nobody outside the router. NixOS's firewall is off on a router image, so the option reaches
    no rule, and the input chain drops what it does not accept. The image's build warns that
    the router flavor ignores `networking.firewall.allowedTCPPorts`.

    A `FirewallPolicy` to `local` with a rule for TCP port 9100 opens the port, from the zone
    the policy comes from.

??? question "A router has the zones `lan`, `dmz` and `wan` and only policies to `local`. It routes between all three. An operator adds a policy from `lan` to `wan`. What happens to a new connection from `lan` to `dmz`?"

    The router drops it. Without a policy between two zones the forward chain has no rule and
    accepts everything. The first such policy turns the chain's policy to `drop` for every pair
    of zones, and no jump matches `lan` to `dmz`.

    Connections that conntrack already tracks keep passing, because the chain accepts
    established connections first. The operator delivers the policies for the other pairs in
    the same delivery.

??? question "A policy from `lan` to `local` has the rule `{protocol: icmp, action: drop}`. Does the router still answer a ping from the LAN?"

    Yes. The protected rules of the input chain accept ICMP echo requests before the chain
    reaches any jump. A policy to `local` decides only what the rules before it left
    undecided. The same order keeps a policy with the default `drop` from closing the node API
    or a service's opening.

??? question "After an upgrade, nft refuses the rendered ruleset at boot. What does the router forward, how does the operator reach it, and what ends this state?"

    It forwards no new connection, because the unit loaded the fallback ruleset. The fallback
    accepts chalkd's port on every interface, so the operator reaches the node API through any
    interface with an address. `router-firewall.service` is failed, and its journal names the
    refused file.

    The next delivery that changes the ruleset ends it. chalkd restarts a failed unit where it
    would reload a running one, and the start loads the new ruleset.

??? question "An operator reaches a router through `lan0`, its only management interface, and delivers `management: {interfaces: [lan1]}` by mistake. Does the management guard refuse the delivery?"

    No. The guard applies to a delivery that keeps the management interfaces. One that changes
    them passes, because moving the node API to another interface is a change an operator may
    want. The new ruleset accepts port 50000 on `lan1` alone, and chalkctl loses the router.

    With `--try`, the router takes the config on trial. chalkctl cannot confirm it over a new
    connection, and the router rolls the config back at the deadline.

## Homework

Each exercise stands alone and needs a checkout of chalkos-router and Nix. None needs a virtual
machine. Run the commands from the repository's root, inside `nix develop`.

### Observe: three rulesets from one renderer

About 15 minutes. A renderer reads the node's documents as JSON on standard input and writes
its files to the directory `OUT`. Render the ruleset of a router without documents, then the
fallback:

```sh
mkdir -p /tmp/fw/open /tmp/fw/closed /tmp/fw/zones
echo '{"node": {"name": "r1"}, "documents": {}}' > /tmp/fw/none.json
OUT=/tmp/fw/open go run ./cmd/chalkos-router render router-nftables 50000 < /tmp/fw/none.json
OUT=/tmp/fw/closed go run ./cmd/chalkos-router render router-nftables-fallback 50000 < /tmp/fw/none.json
```

Write down which lines differ between the two files. Then compare them:

```sh
diff /tmp/fw/open/ruleset.nft /tmp/fw/closed/ruleset.nft
```

??? success "What differs"

    ```text
    22c22,26
    < 		type filter hook forward priority filter; policy accept;
    ---
    > 		type filter hook forward priority filter; policy drop;
    > 		ct state established,related accept
    > 		ct state invalid drop
    > 		icmpv6 type { destination-unreachable, packet-too-big, time-exceeded, parameter-problem } accept
    > 		icmp type { destination-unreachable, time-exceeded, parameter-problem } accept
    ```

    Only the forward chain differs. Both files have the reverse-path filter, `loose` by
    default, and the same input chain with `tcp dport 50000 accept` on every interface. A router
    without documents forwards everything, and the fallback forwards nothing.

Now give the router two zones and one policy between them. The input holds each document with
its kind's defaults filled in, as chalkd passes it:

```sh
cat > /tmp/fw/zones.json <<'EOF'
{"node": {"name": "r1"}, "documents": {
  "FirewallZone": [
    {"metadata": {"name": "lan"}, "spec": {"interfaces": ["lan0"], "vrfs": []}},
    {"metadata": {"name": "wan"}, "spec": {"interfaces": ["wan0"], "vrfs": []}}],
  "FirewallPolicy": [
    {"metadata": {"name": "lan-wan"},
     "spec": {"from": "lan", "to": "wan", "default": "accept", "rules": []}}]
}}
EOF
OUT=/tmp/fw/zones go run ./cmd/chalkos-router render router-nftables 50000 < /tmp/fw/zones.json
diff /tmp/fw/open/ruleset.nft /tmp/fw/zones/ruleset.nft
```

Predict the difference before you run the last line.

??? success "What the policy adds"

    ```text
    5a6,8
    > 	chain policy-lan-wan {
    > 		accept
    > 	}
    22c25,30
    < 		type filter hook forward priority filter; policy accept;
    ---
    > 		type filter hook forward priority filter; policy drop;
    > 		ct state established,related accept
    > 		ct state invalid drop
    > 		icmpv6 type { destination-unreachable, packet-too-big, time-exceeded, parameter-problem } accept
    > 		icmp type { destination-unreachable, time-exceeded, parameter-problem } accept
    > 		iifname { "lan0" } oifname { "wan0" } jump policy-lan-wan
    ```

    The policy adds its chain and one jump. It also turns the forward chain into the fallback's
    forward chain, with the jump as the one way through. The two zones alone would change
    nothing: without a policy that names them, they render no line.

### Read: the table of an edge router

About 15 minutes. `examples/edge.yaml` is a fabric edge with BGP, NAT64, a resolver and
WireGuard, and `modules/router/tests/edge/router-nftables/ruleset.nft` is its table. Read both
and answer:

1. The policy `wan-local` has three rules. Why does its chain have four lines before `drop`?
2. The peer `fabric` gets two lines of the input chain and the peer `transit` one. What makes
   the difference, and why does one match interfaces and the other a source address?
3. The line that accepts UDP port 51820 names no interface and no source. Which document
   renders it, and why does it match so widely?
4. A host of the fabric connects to TCP port 22 on the router. Which line decides?
5. Where do the lines of the NAT64 `edge` stand in the forward chain, and what follows for the
   policies?

??? success "Answers"

    1. The third rule's `cidrs` hold an IPv4 range and an IPv6 range. A rule whose addresses
       hold both families renders one line for each, here two `reject` lines.
    2. `fabric` sets `bfd: true`, so it gets TCP port 179 and BFD's UDP ports 3784 and 3785.
       `transit` has no BFD. `fabric` peers on the interfaces `eth1` and `eth2`, whose
       neighbours' addresses the config does not know, so its lines match `iifname`. `transit`
       names its peer's address, so its line matches that source.
    3. The `WireGuard` document `wg0`, with its `listenPort`. A peer may send from any address,
       such as a laptop behind NAT, so no source could be named. The comment of
       `wireGuardOpenings` in `pkg/render/nftables.go` gives the reason.
    4. The chain's policy, `drop`. No opening matches, and the input chain has a jump only for
       `eth0`, because no policy goes from the zone `fabric` to `local`.
    5. After the protected rules and before `ct status dnat accept` and the jumps. What a NAT64
       translates is accepted before any policy sees it, so the policies do not filter those
       connections. The page on the firewall lists this among its limits.

### Change: a refused ruleset without a fallback

About 10 minutes. In `Load` of `pkg/firewall/load.go`, delete the three lines that call
`loadFallback()` after nft refuses the rendered ruleset, so that the function returns
`ErrRefused` at once. Write down what a router with that change filters with after a refused
ruleset at boot. Then run the package's tests:

```sh
go test ./pkg/firewall -count=1
```

??? success "What the test says"

    ```text
    --- FAIL: TestLoad (0.00s)
        --- FAIL: TestLoad/refused (0.00s)
            load_test.go:55: calls = ["nft -f /tmp/TestLoadrefused854831179/001/ruleset.nft"], want ["nft -f /tmp/TestLoadrefused854831179/001/ruleset.nft" "nft -f /nix/store/x-fallback.nft"]
    FAIL
    ```

    The test wants a second call of nft, with the fallback. Without it the router has no table
    at all after a refused ruleset at boot. Nothing filters, and the kernel forwards between
    every pair of interfaces, because a router's kernel settings turn forwarding on. The unit
    fails in both versions. Only the fallback makes a failed unit mean a closed router. Put the
    lines back, and the test passes again.

## Next

Chapter 4, [Routing with FRR](routing-with-frr.md), fills the routing tables that this chapter
took as given, and uses the openings of the input chain for its peers.

To go deeper from here:

- [The router's firewall](../firewall.md) has what this chapter skipped: zones of VRFs,
  conntrack zones, and the strict filter's rules for VRFs and virtual routers.
- [Filter and translate traffic](../../configure/firewall-and-nat.md) writes this chapter's
  documents step by step and lists the refusals of the firewall's kinds.
- [Conntrack zones and marks in the kernel](conntrack-zones-and-marks-in-the-kernel.md) is the
  deep dive on a connection's zone and mark, to read after chapter 5.
