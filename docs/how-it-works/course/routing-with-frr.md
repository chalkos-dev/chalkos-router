---
title: "Routing with FRR"
description: "Chapter 4 of the course: how the BGP, OSPF and VRRP documents become one config of FRR, and how its daemons take a change while their sessions stay up"
---

# Routing with FRR

Chapter 4 of [the course](../index.md#the-course). It takes about 55 minutes: 20 for this page and
35 for its readings. The homework is optional.

## The problem

A router's routes live in daemons that run for months. FRR runs BGP, OSPF and VRRP on a router
image, and FRR takes its config as routers always have: a file of commands that the daemons load
when they start, and a shell, vtysh, that changes them while they run.
[The model and the renderers](the-model-and-the-renderers.md) showed how documents become files.
For FRR a file is not enough:

- A restart of bgpd ends every session, and each peer withdraws the router's routes. A delivery
  that adds one peer has to leave the other sessions up.
- A session's password is a secret, and the renderer sees no `Secret`. The file that the output
  stores cannot hold it.
- The daemons judge more than a parser does. At boot, one value that FRR refuses takes every
  prefix list and route-map of the config with it.
- FRR's own scripts start and watch the daemons through `/bin/sh`, which the images lack.

This chapter follows a BGP session from its documents to a route in the kernel. Then it shows
what OSPF and VRRP add to the same file.

## The picture

- One output, `frr`, renders FRR's whole config from the documents of BGP, OSPF and VRRP. No
  document holds a command of FRR.
- The renderer gives every object a name of its own, expands a peer's interfaces against the
  `Network` documents and writes a placeholder where a password goes.
- The firewall renders from the same documents and reloads first, so a peer's ports are open
  before FRR dials it.
- `frr.service` is a oneshot unit. Its fill writes the file that the daemons load, with the
  passwords from the unit's credentials. Its reload applies the difference between the running
  config and that file.
- Each daemon is a unit of its own, and loads its part of the file whenever it starts.
- The hooks ask vtysh what FRR runs. chalkd never does.

<figure class="course-figure" id="fig-frr-session">
--8<-- "docs/how-it-works/course/figures/frr-session.svg"
<figcaption>The edge r1 before a delivery gives it BGP. It peers on eth2 in the same way, with a
second leaf that the figure leaves out.</figcaption>
</figure>

Step through the delivery. Before each step, name the program that acts next, and say whether it
belongs to chalkos, to chalkos-router or to FRR.

<div class="course-steps" data-figure="fig-frr-session" markdown>

1. r1 runs, and its config holds no BGP yet. The operator adds the documents and runs
   `chalkctl config apply r1`. chalkd runs `chalkos-router render frr` on the documents of the
   output's kinds. The renderer expands the peer's `interfaces` against the names in the `Network`
   documents, which gives the sessions `eth1` and `eth2`. It writes the peer group `peer-fabric`,
   a `neighbor` line for each link, and the password as the placeholder `@secret_bgp.fabric@`.
   { data-lit="docs f-render" data-set="output=written" data-text="conf-what='frr.conf: peer-fabric with eth1 and eth2' conf-check='rendered, not yet checked'" }
2. The output's check runs `vtysh --dryrun` on the file. vtysh parses each line with the daemons'
   commands and needs no daemon. The output `router-nftables` renders from the `BGPPeer` too, and
   `nft --check` judges its ruleset. Every output passes, so chalkd stores the delivery.
   { data-lit="firewall" data-set="output=staged" data-text="conf-check='parsed by vtysh --dryrun, stored'" }
3. chalkd takes the effects in their order. The effect `router-nftables` comes before `frr` and
   reloads `router-firewall.service`. The input chain of `inet router` now accepts TCP port 179, and
   BFD's UDP ports 3784 and 3785, on `eth1` and `eth2`.
   { data-set="firewall=active" data-text="fw-ports='tcp 179, udp 3784 and 3785' fw-links='accepted on eth1 and eth2'" }
4. The effect `frr` is ordered after `networkd` and `router-nftables`, and reloads `frr.service`.
   systemd loads the unit's credentials again. `chalkos-router-frr fill` writes
   `/run/frr/frr.conf`: the rendered file, with the placeholder replaced by the credential
   `secret_bgp.fabric`. Only root reads that file.
   { data-lit="secret output f-fill" data-set="fill=active" data-text="fill-note='the password comes from a credential'" }
5. `chalkos-router-frr reload` asks vtysh for the running config, plans the difference to the new
   file and applies it with `vtysh -f`. Nothing has to go. The plan adds the prefix lists and the
   route-maps, then the instance `router bgp 64512` with its peer group and its neighbours, in
   the file's order. A second reading finds no difference, and the journal says
   `FRR runs frr.conf`.
   { data-lit="f-apply" data-set="reload=active output=active bgpd=trial" data-text="reload-note='adds the lists, then the instance' bgpd-inst='router bgp 64512' bgpd-nbr='no session up yet' conf-check='FRR runs it'" }
6. bgpd finds its neighbour on `eth1` by the router advertisements that FRR sends and reads
   there, and opens the session to r2's link-local address. Both ends sign the TCP segments with
   the password. bfdd starts a BFD session on the link. With the default timers it ends the BGP
   session about 900 ms after the link fails. The session reaches `Established`.
   { data-lit="r2-bgpd r2-link" data-set="bgpd=active bfdd=active eth1=active s-eth1=active" data-text="bgpd-nbr='eth1: Established' s-state='BGP: Established' s-bfd='BFD: up'" }
7. r1 sends r2 the networks of its `BGP` document that pass `rp-to-fabric`, each while r1's own
   table holds a route to it. It also sends a default route: the peer has
   `defaultOriginateWhen: wan-default`, and r1's table holds the WAN's default route. bgpd checks
   that condition every 5 seconds.
   { data-lit="bgpd s-eth1" data-set="r2-routes=active r2-default=active r2-lo=active r2-nat=active" data-text="r2-count='three routes'" }
8. r2 announces its network `2001:db8:2::/48`. On r1 the route passes `rp-from-fabric`, whose
   prefix list permits `2001:db8::/32` and longer. bgpd selects the path and hands it to zebra.
   zebra installs it in the kernel's main table, with the protocol `bgp` and r2's link-local
   address on `eth1` as its next hop. networkd leaves the route alone, because the image turns
   `ManageForeignRoutes=` off.
   { data-lit="r2-net s-eth1 bgpd f-install" data-set="zebra=active kernel=active" data-text="k-route='2001:db8:2::/48, protocol bgp' k-via='next hop: r2 on eth1'" }
9. `chalkctl status r1` calls the hook `status`. `chalkos-router-hooks` asks vtysh for
   `show bgp vrf all neighbors json` and finds each session's `BGPPeer` by the name of its peer
   group. The `bgp:` block lists the session on `eth1` as `Established`, with the routes received
   and sent.
   { data-lit="bgpd" data-set="hook=active" data-text="hook-note='bgp: default  fabric  eth1  Established'" }

</div>

For FRR, chalkd ran a renderer and a check and reloaded one unit. Everything after step 4 begins
is the work of that unit and of FRR.

### Three protocols share one output

The BGP feature declares the output, its check and the firewall's second input:

```nix title="modules/router/bgp/default.nix"
--8<-- "modules/router/bgp/default.nix:output"
```

The modules of OSPF, VRRP and VRFs add their kinds to `chalkos.outputs.frr.inputs`, and one
renderer writes them all. A node without a document of any of them renders the head of the file
and `end`, and FRR runs no protocol.

An `OSPF` document renders an `interface` block for each of its links and the instances
`router ospf` and `router ospf6`. A glob among its interfaces expands as a peer's does. An
interface's key is a placeholder too, and the fill replaces it as it replaces a password. The
firewall accepts OSPF, IP protocol 89, on the interfaces that are not passive.

The check parses, and a parser accepts what a daemon refuses, such as a route-map that names a
missing list. The schemas, the rules and the renderer therefore refuse those values first. The
renderer checks what needs the model: two peers that name one session, a link of another VRF, an
AS path that bgpd cannot compile.

### The unit fills, reloads and upholds

`nixosModules.frr` brings the units, and other flavors can import it without the router.
`frr.service` runs the two halves of `chalkos-router-frr`:

```nix title="modules/frr/default.nix"
--8<-- "modules/frr/default.nix:reload"
```

A start fills and then lets the daemons load the file. A reload fills, and then changes the
daemons that run. The reload reads both configs into contexts and commands, and its plan has
three parts:

```go title="pkg/frr/diff.go"
--8<-- "pkg/frr/diff.go:plan"
```

A command whose value changes, such as a password or a peer's route-map, gets its new value without
a deletion, so the old value stays in effect until the new one replaces it. The reload knows the
commands that the renderer writes. It fails on a line it does not know, and when the running config
still differs after two passes or after 90 seconds. The delivery then fails with the config stored,
and a restart of `frr.service` loads the file whole.

Each daemon runs in a unit `frr-<daemon>.service`. A daemon starts without config, forks once its
VTY socket listens, and `vtysh -b -d <daemon>` then loads its part of the file. systemd restarts
a daemon that fails. The clients of zebra are bound to its unit and stop with it, and
`frr.service` upholds them, so they start again once zebra runs.

The effect `frr` waits before it reloads, too:

```nix title="modules/router/bgp/default.nix"
--8<-- "modules/router/bgp/default.nix:effect"
```

### A virtual router is a block of the same file

A `VRRP` document renders as lines under its link. These are the two virtual routers of
`examples/vrrp.yaml`, as the image's tests expect them:

```text title="modules/router/tests/vrrp/frr/frr.conf"
--8<-- "modules/router/tests/vrrp/frr/frr.conf"
```

vrrpd needs more than its lines. The output `networkd` adds a macvlan device for each family,
`vrrp4-<vrid>` and `vrrp6-<vrid>`, with the virtual MAC address and the virtual addresses. A udev
rule holds a new device down, vrrpd lets a master's up, and it keeps a backup's down.

vrrpd watches neither the router's uplinks nor its routes. A document's `track` therefore becomes
a second file of the output, `vrrp-track.json`, and the fill and a small unit do the watching.

<figure class="course-figure" id="fig-frr-vrrp">
--8<-- "docs/how-it-works/course/figures/frr-vrrp.svg"
<figcaption>Two routers share the virtual router 1. r1 tracks its uplink wan0.</figcaption>
</figure>

Step through a failure of r1's uplink. Before step 3, say which program learns of it first.

<div class="course-steps" data-figure="fig-frr-vrrp" markdown>

1. Both routers run the virtual router 1 on `lan0`. Nothing that r1 tracks is down, so the fill
   left the document's `vrrp 1 priority 200` as rendered. r1's vrrpd is the master: it let its
   devices up, and they answer for the virtual addresses. r2's vrrpd is the backup.
   { data-lit="r1-doc r2-doc r1-vrrpd r1-dev r2-vrrpd r2-dev f-r1" }
2. `wan0` loses its carrier. The kernel announces the change over netlink.
   `router-vrrp-track.service` waits 500 ms for more announcements and then reloads `frr.service`.
   { data-lit="r1-track f-track" data-set="r1-wan=bad" data-text="r1-wan-state='carrier: lost' track-note='reloads frr.service'" }
3. The reload's fill asks the kernel for the tracked links and routes. `wan0` is down, so the
   fill writes `vrrp 1 priority 50` in place of the rendered line. The journal of `frr.service`
   says `virtual router 1 at priority 50: link wan0 is down`. The reload applies the one line
   that differs, and r1 advertises the new priority.
   { data-lit="r1-vrrpd" data-set="r1-fill=trial" data-text="r1-line='the fill writes vrrp 1 priority 50' r1-why='the link wan0 is down' r1-prio='advertises the priority 50'" }
4. r2 runs the priority 100 and has `preempt`, so it takes the virtual router over about three
   advertisement intervals later. Its vrrpd lets its devices up, and r1's holds its own down.
   The hosts keep their gateway's address and its MAC address, and their packets reach r2.
   { data-set="r2-vrrpd=active r2-dev=active r1-vrrpd=inactive r1-dev=inactive f-r1=absent f-r2=active" data-text="r1-role='Backup of the virtual router 1' r2-role='Master' r1-dev-state='held down by vrrpd' r2-dev-state='up, with the addresses' lan-gw='send to the gateway 192.0.2.1 at the MAC address 00:00:5e:00:01:01, which r2 answers'" }
5. The carrier of `wan0` returns. The tracker reloads `frr.service` again, and the fill leaves
   the rendered priority in place. r1 has `preempt` too and takes the virtual router back.
   { data-lit="r1-track f-track" data-set="r1-wan=active r1-fill=active r1-vrrpd=active r1-dev=active r2-vrrpd=inactive r2-dev=inactive f-r1=active f-r2=absent" data-text="r1-wan-state='carrier: up' track-note='reloads frr.service again' r1-line='the fill writes vrrp 1 priority 200' r1-why='nothing that r1 tracks is down' r1-prio='advertises the priority 200' r1-role='Master of the virtual router 1' r2-role='Backup' r1-dev-state='up, with the virtual addresses' r2-dev-state='held down by vrrpd' lan-gw='send to the gateway 192.0.2.1 at the MAC address 00:00:5e:00:01:01, which r1 answers'" }

</div>

The priority that vrrpd runs is in no stored file. The fill computes it at every start and
reload, so a router that boots with its uplink down starts at the lowered priority. A second
watcher, `router-vrrp-roles.service`, follows the devices and reloads `router-dhcp.service`, so
the DHCP servers of a virtual router with `dhcp` run on its master alone.

### What two later chapters add

A `BGP` or `OSPF` document with `vrf` renders an instance of its own, in a table of its own.
[VRFs and policy routing](vrfs-and-policy-routing.md) covers it. The fill has one more job: while
a marker file exists, it adds a graceful shutdown to each instance and shuts the virtual routers
down. [Upgrades that hold routing](upgrades-that-hold-routing.md) shows the hooks that write the
marker.

## Read

Read these sections in this order. They take about 35 minutes. Each one comes with something to
look for.

1. [The output frr renders FRR's whole config](../bgp.md#the-output-frr-renders-frrs-whole-config)
   and
   [A peer's interfaces expand against the Network documents](../bgp.md#a-peers-interfaces-expand-against-the-network-documents),
   6 minutes. Look for what the prefixes of the names keep apart.
2. [The check parses the config, and the renderer checks the rest](../bgp.md#the-check-parses-the-config-and-the-renderer-checks-the-rest),
   4 minutes. Look for the three places that refuse a value, and for what only the renderer sees.
3. [Passwords reach FRR as credentials](../bgp.md#passwords-reach-frr-as-credentials) and
   [A delivery reloads FRR](../bgp.md#a-delivery-reloads-frr), 6 minutes. Look for what fires the
   effect when a password rotates, and for the order in which a reload deletes.
4. [FRR starts after the config and the firewall](../bgp.md#frr-starts-after-the-config-and-the-firewall)
   and [systemd runs FRR's daemons](../bgp.md#systemd-runs-frrs-daemons), 4 minutes. Look for the
   condition that keeps FRR off a node in maintenance mode.
5. [A default route while a route exists](../bgp.md#a-default-route-while-a-route-exists),
   6 minutes. Look for why the redistributed routes get the distance 255 and the weight 0.
6. [The firewall accepts each peer's ports](../bgp.md#the-firewall-accepts-each-peers-ports) and
   [The hooks read FRR's state](../bgp.md#the-hooks-read-frrs-state), 4 minutes. Look for the
   group that lets a hook use vtysh.
7. [Share the LAN's gateway](../../configure/vrrp.md#share-the-lans-gateway), from the devices
   on, and [Hand over when the uplink fails](../../configure/vrrp.md#hand-over-when-the-uplink-fails),
   4 minutes. Look for the routes that do not count as a tracked route.
8. [Run OSPF on the router's links](../../configure/ospf.md#run-ospf-on-the-routers-links),
   2 minutes. Look for the difference between a name and a glob among the interfaces.

## In the code

| Mechanism | Code |
| --- | --- |
| The output `frr`, its check, its effect and the kinds of BGP | `modules/router/bgp` |
| The kinds of OSPF and VRRP, the units that watch | `modules/router/ospf`, `modules/router/vrrp` |
| `frr.service`, the daemons' units, the options of `nixosModules.frr` | `modules/frr/default.nix` |
| The renderer of `frr.conf` and of `vrrp-track.json` | `pkg/render` |
| A peer's sessions, an instance's links, a virtual router's devices | `pkg/derive` |
| The head of the file, the placeholders, the check of an AS path | `pkg/frr/render` |
| The fill's steps, and the commands `fill` and `reload` | `cmd/chalkos-router-frr` |
| The lines the fill replaces and the limits of a password | `pkg/frr/credentials` |
| The parser of a config, the plan and the reload | `pkg/frr` |
| The priorities a tracked link or route lowers | `pkg/vrrp/track` |
| The loop of both watchers | `pkg/vrrp/watch.go` |
| The sessions, routes and virtual routers that the hooks read | `pkg/frr/status`, `pkg/hooks` |

The image's tests render each example and compare the result with the files in
`modules/router/tests/<example>/frr`. `nix build .#vmChecks.frr` runs the units in a virtual
machine: fills, reloads in one pass and daemons that restart with their config.

## Check yourself

Answer each question before you open it.

??? question "A peer has the interfaces `swp*`. Does a session come up on a new link `swp3`?"

    Not while no `Network` document names `swp3`. The glob expands when the config renders, against
    the names in the `Name=` of the `Network` documents, and not against the links that exist. A
    `Network` that matches `swp*` names no link of its own either. A delivery with a `Network` that
    names `swp3` adds the neighbour, and the reload leaves the sessions on `swp1` and `swp2` alone.
    A peer with `interface: swp3` would run its session whether or not a `Network` names the link.

??? question "Only the password in the `Secret` changes. Does FRR get the new one?"

    Yes, although no rendered file differs. The effect `frr` fires because the value of a `Secret`
    that its documents reference changed. The reload of `frr.service` loads the credentials again,
    the fill writes `/run/frr/frr.conf` with the new value, and the reload finds one line that
    differs. It gives the peer group the new password without deleting the old one first, so the
    sessions are at no time without a password.

??? question "bgpd crashes. What starts it again, and where does its config come from?"

    systemd restarts `frr-bgpd.service` one second later. The daemon starts without config, and
    the unit's `vtysh -b -d bgpd` loads bgpd's part of `/etc/frr/frr.conf`, a link to the file
    that the last fill wrote. No renderer and no fill runs. Had zebra crashed, bgpd and the other
    clients would have stopped with it, and `frr.service` would have started them again.

??? question "Why does the effect `frr` run after `router-nftables`?"

    A new peer's ports have to be open before bgpd dials it and before the neighbour dials back.
    In the other order the first packets of the session meet a firewall that drops them, and the
    session comes up only when bgpd tries again. The same order holds at boot: `frr.service` starts
    after `router-firewall.service`.

??? question "A delivery changes a prefix list while a tracked link is down. Who is master then?"

    The other router still is. The delivery reloads `frr.service`, and every reload runs the fill
    first. The fill asks the kernel again, finds the link down and writes the lowered priority into
    the file once more. The reload sees no difference in the virtual router's lines.

## Homework

Each exercise stands alone. They need a checkout of chalkos-router and Nix, and no virtual
machine. Run the commands from the root of the checkout. The first `nix develop` takes a few
minutes.

### Observe: the sessions of a glob

About 10 minutes. A renderer reads its input as JSON on standard input and writes into `$OUT`.
A document reaches it with the defaults of its schema filled in, so this hand-written input
spells `multipath` out. Before you run it, write down the `neighbor` lines that name an
interface, and the line that holds the password.

```sh
mkdir -p /tmp/course/frr
cat > /tmp/course/leaf.json <<'EOF'
{"node": {"name": "leaf1"}, "documents": {
  "Network": [
    {"metadata": {"name": "20-swp1"}, "spec": {"match": {"name": "swp1"}}},
    {"metadata": {"name": "20-swp2"}, "spec": {"match": {"name": "swp2"}}},
    {"metadata": {"name": "30-swp"}, "spec": {"match": {"name": "swp*"}}}
  ],
  "BGP": [
    {"metadata": {"name": "bgp"}, "spec": {"asn": 65101, "routerID": "192.0.2.11",
      "multipath": {"ebgp": 2, "ibgp": 1}}}
  ],
  "BGPPeer": [
    {"metadata": {"name": "spines"}, "spec": {"interfaces": ["swp*"], "remoteAS": "external",
      "password": {"secretRef": {"name": "bgp", "key": "spines"}}, "families": {"ipv6": {}}}}
  ]
}}
EOF
OUT=/tmp/course/frr nix develop -c go run ./cmd/chalkos-router render frr < /tmp/course/leaf.json
cat /tmp/course/frr/frr.conf
```

??? success "The config"

    ```text
    ! FRR's config, rendered by chalkos-router render frr. frr.service fills in the passwords, and
    ! chalkos-router-frr reload applies the changes.
    frr defaults traditional
    hostname leaf1
    log syslog informational
    service integrated-vtysh-config
    !
    route-map accept-all permit 10
    exit
    !
    router bgp 65101
     bgp router-id 192.0.2.11
     no bgp default ipv4-unicast
     neighbor peer-spines peer-group
     neighbor peer-spines remote-as external
     neighbor peer-spines password @secret_bgp.spines@
     neighbor swp1 interface peer-group peer-spines
     neighbor swp2 interface peer-group peer-spines
     !
     address-family ipv4 unicast
      maximum-paths 2
      maximum-paths ibgp 1
     exit-address-family
     !
     address-family ipv6 unicast
      maximum-paths 2
      maximum-paths ibgp 1
      neighbor peer-spines activate
      neighbor peer-spines route-map accept-all in
      neighbor peer-spines route-map accept-all out
     exit-address-family
    exit
    !
    end
    ```

    Two links get a session. `30-swp` matches by a glob and names no link. The password is on the
    peer group's line, as a placeholder, and the family without a policy gets `accept-all` in
    both directions.

Now give a second peer the link `swp1`. Copy the input to `/tmp/course/two.json`, and add this
document to its list of `BGPPeer` documents, after a comma:

```json
    {"metadata": {"name": "spare"}, "spec": {"interface": "swp1", "remoteAS": 65001,
      "families": {"ipv6": {}}}}
```

Predict who refuses the input, and with which words:

```sh
OUT=/tmp/course/frr nix develop -c go run ./cmd/chalkos-router render frr < /tmp/course/two.json
```

??? success "The refusal"

    ```text
    {"refusals":[{"kind":"BGPPeer","name":"spare","path":"spec.interface","message":"BGPPeer spines and BGPPeer spare both name swp1 in the VRF default; give each session one peer"}]}
    chalkos-router: BGPPeer/spare: spec.interface: BGPPeer spines and BGPPeer spare both name swp1 in the VRF default; give each session one peer
    exit status 1
    ```

    The renderer refuses it, in the model. No rule of the kind `BGPPeer` could: the rule sees
    `swp*` and `swp1` and not the links that the glob expands to. The first line is the refusal
    report for chalkd, on standard output. The second goes to the journal.

### Read: what the fill changes

About 10 minutes. Read `fill` in `cmd/chalkos-router-frr/fill.go`, and `secretLines` and
`FillText` in `pkg/frr/credentials/credentials.go`. Answer before you run anything:

- A password of 81 characters reaches the unit. What does `/run/frr/frr.conf` hold afterwards?
- The fill changes the text in four ways. Which one runs last, and why that one?
- A virtual router has no `priority` line, and its tracked link is down. Where does the fill put
  the lowered priority?

Then run the tests of the fill, which print what it logs:

```sh
nix develop -c go test ./cmd/chalkos-router-frr -run 'TestFill' -v
```

??? success "The answers"

    ```text
    === RUN   TestFill
    2026/12/23 16:37:46 the VRFs do not hold the route sources [192.0.2.10] yet: leaving out the lines of their source-only route-maps, which a reload applies once they do
    --- PASS: TestFill (0.00s)
    === RUN   TestFillLowersPriorities
    2026/12/23 16:37:46 virtual router 1 at priority 50: link wan0 is down
    2026/12/23 16:37:46 virtual router 2 at priority 20: link wan1 is down
    2026/12/23 16:37:46 lowering no priority of a virtual router: /tmp/TestFillLowersPriorities1506343598/001/vrrp-track.json: unexpected end of JSON input
    --- PASS: TestFillLowersPriorities (0.00s)
    PASS
    ```

    The file holds what it held before. `FillText` builds the whole text first and replaces the
    file atomically, and a credential that FRR would not take fails it before it writes. The
    fill fails, the start or the reload fails with it, and the daemons keep the old file.

    The credentials go in last. The steps before work on the rendered text: they leave out the
    lines of a route source that its VRF lacks, add the shutdown lines while a marker exists, and
    lower the priorities. `FillText` then replaces the placeholders and writes, so it is the only
    step that holds a secret and the only one that touches the file.

    `lowerPriorities` writes the new line after the virtual router's `version` line, and drops a
    `priority` line of the document. A virtual router at vrrpd's default priority has no such line,
    as virtual router 2 of the test shows. A track file that cannot be read lowers nothing and fails
    nothing: tracking must not keep FRR from starting.

### Change: move a link to another peer

About 10 minutes. `TestPlans` in `pkg/frr/diff_test.go` turns one config into another and
compares the script that the reload would give vtysh. One of its cases changes a password, and
its script deletes nothing. Predict the script for a link that moves from one `BGPPeer` to
another. Add this case after the case `a removed member goes alone`:

```go
	}, {
		name:   "a link moves to another peer",
		target: edit(t, " neighbor eth1 interface peer-group peer-b", " neighbor eth1 interface peer-group peer-a"),
		want:   "?",
```

```sh
nix develop -c go test ./pkg/frr -run 'TestPlans/a_link_moves'
```

??? success "The failure, which holds the plan"

    ```text
    --- FAIL: TestPlans (0.00s)
        --- FAIL: TestPlans/a_link_moves_to_another_peer (0.00s)
            diff_test.go:425: got
                router bgp 64512
                 no neighbor eth1 interface peer-group peer-b
                exit
                hostname r1
                router bgp 64512
                 neighbor eth1 interface peer-group peer-a
                exit

                want
                ?
    FAIL
    ```

    The plan removes the neighbour and adds it again, so the session on `eth1` ends and comes up
    under the other peer group. A delivery that moves a link between two `BGPPeer` documents costs
    that session, and the sessions of the other links stay up. The removal comes first, then the
    hostname that every plan sets, then the additions. Put the script into `want` to see the test
    pass, and remove the case again.

## Next

[VRFs and policy routing](vrfs-and-policy-routing.md) gives a router more than one table, with
an instance of FRR's protocols in each.

To go deeper from here:

- [Routes while a route exists](../bgp.md#routes-while-a-route-exists) explains the
  advertise-maps of a `conditional`, and why a reload refreshes a session after it removes one.
- [Secrets reach only the units granted their kind](https://chalkos.dev/how-it-works/node/config/#secrets-reach-only-the-units-granted-their-kind),
  on the site of chalkos, explains how a `Secret` becomes a unit's credential.
- [FRR for other flavors](../../reference/frr.md) lists the options of `nixosModules.frr`, which
  chalkos-k8s uses for its BGP speaker.
