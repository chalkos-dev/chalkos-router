---
title: "Edge services"
description: "Chapter 6 of the course: how NAT64, DNS64, DHCP and WireGuard each become kinds, an output, a unit and lines of the firewall"
---

# Edge services

Chapter 6 of [the course](../index.md#the-course). It takes about 50 minutes: 15 for this page and
35 for its readings. The homework is optional.

## The problem

A router at the edge of a network does more than forward packets. It translates IPv6 connections
to IPv4, answers DNS queries, leases addresses and ends tunnels. Each of these is a program or a
kernel feature of its own: Jool, Unbound, Kea, dnsmasq and WireGuard. Each has its own config
format, its own way to take a change and its own ports.

Wired one by one, they fail in different ways. A resolver starts before the firewall accepts its
port, or the port stays open after its document is gone. A restart for a small change drops the
DNS cache, the leases or the open connections. A server keeps running on a VRF that a delivery
replaced. A config that the program refuses is found when the program stops.

chalkd runs no router code, as [A router from documents](a-router-from-documents.md) shows, so
chalkd cannot order these steps for one service. The flavor solves the problem once, with one
pattern built from the extension points, and repeats it for every service.

## The picture

Four parts make a service:

- Kinds. An operator describes the service in documents, such as a `NAT64` or a `Resolver`.
- An output. A renderer builds the model of
  [The model and the renderers](the-model-and-the-renderers.md) and writes the program's own
  config. The output's check runs the program's own parser on the result. A config that the
  program refuses fails the delivery before the node stores anything.
- A unit. An effect reloads a unit when the output changed. The unit compares what runs with what
  the files say and changes the difference alone. What a file still names keeps its state: a
  session, a cache or a lease.
- Lines of the firewall. The service's kinds are inputs of the output `router-nftables` too, so
  the ruleset of [The firewall](the-firewall.md) opens what the service needs from the same
  documents. The service's effect runs after the firewall's. A new port is open before the
  service answers on it.

The figure shows the four parts of four services. Choose a column's head to see one part, or a
kind to see its service.

<figure class="course-figure" id="fig-pattern">
--8<-- "docs/how-it-works/course/figures/edge-pattern.svg"
<figcaption>Four services of a router image. Each row is one service, and each column one part of the pattern.</figcaption>
</figure>

<div class="course-explore" data-figure="fig-pattern" markdown>

Kinds { data-part="h-kind" data-lit="k-nat64 k-dns k-dhcp k-wg" }
:   A module below `modules/router` declares the kinds of its service, their rules and the
    service's image option, such as `chalkos.router.nat64.enable`. The option is on by default,
    and an image without it refuses the kinds. A rule checks one document, and may look up
    another document by its kind and name. What the documents mean together to the service that
    reads the files is left to the renderer.

Output { data-part="h-output" data-lit="o-nat64 o-dns o-dhcp o-wg" }
:   `chalkos-router render <output>` reads the node's documents and writes the program's files:
    JSON for Jool and Kea, Unbound's own format, units for networkd. The files name every
    instance of the service, one per `NAT64` or one per VRF. The checks of `jool`, `unbound` and
    `kea` run `jool file check`, `unbound-checkconf`, and `kea-dhcp4 -t` or `kea-dhcp6 -t`.

Unit { data-part="h-unit" data-lit="u-nat64 u-dns u-dhcp u-wg" }
:   `router-nat64`, `router-resolvers` and `router-dhcp` are oneshot units. A start at boot and a
    reload by an effect run the same command. It reads the rendered files, starts what is
    missing, changes what differs and removes what no file names. A node in maintenance mode
    renders no output, so it runs none of the services.

Firewall { data-part="h-fw" data-lit="f-nat64 f-dns f-dhcp f-wg" }
:   The renderer of `router-nftables` writes a line for each port of a service into the input
    chain, with the document's name as the line's comment. The code calls such a line an
    opening. The openings follow chalkd's port and come before the policies, so a
    `FirewallPolicy` cannot close them. A NAT64 gets lines in the forward and NAT chains instead,
    because its packets pass through the router.

NAT64 { data-part="k-nat64" data-lit="o-nat64 u-nat64 f-nat64 a-nat64" }
:   One `NAT64` document is one translator. The output `jool` writes two files for it:
    `<name>.json`, the instance in Jool's format, and `<name>.veth`, the link that joins the
    instance's network namespace to its VRF. `router-nat64.service` creates the namespace, the
    link, the instance and the routes. It replaces a running instance in one step, which keeps
    the instance's sessions. An image for the container platform renders the output `tayga`
    instead, and TAYGA translates in user space.

Resolver { data-part="k-dns" data-lit="o-dns u-dns f-dns a-dns" }
:   One `Resolver` document is the resolver of one VRF. The output `unbound` writes
    `unbound.conf` for the default VRF and `unbound-<vrf>.conf` for another. The effect `unbound`
    reloads `unbound.service` with `unbound-control reload_keep_cache`, so a change keeps the
    cache. `router-resolvers.service` runs `unbound@<vrf>.service` for each other VRF, with its
    sockets bound to the VRF's device.

DHCPSubnet { data-part="k-dhcp" data-lit="o-dhcp u-dhcp f-dhcp a-dhcp" }
:   A `DHCPSubnet` leases the addresses of one range on the links it names. The output `kea`
    writes a config per VRF and family. Kea refuses a config that names a link the system lacks,
    so no server starts by itself. `router-dhcp.service` waits for the links and then starts or
    reloads each server, and a reload keeps the leases. A `DHCPRelay` follows the pattern with
    dnsmasq, the output `dhcp-relay` and `router-dhcp-relays.service`.

WireGuard { data-part="k-wg" data-lit="o-wg u-wg f-wg a-wg" }
:   WireGuard has no output and no unit of its own. The flavor replaces the renderer of chalkos's
    output `networkd`, and its renderer adds `00-wg-<name>.netdev` and `00-wg-<name>.network` for
    each `WireGuard` document. systemd-networkd creates the interface when a delivery reloads it.
    The firewall opens the interface's UDP port from anywhere, and the interface drops what no
    peer's key decrypts.

</div>

### One connection through two services

The second figure follows a client of `r1`, the fabric edge of `examples/edge.yaml`. The client
has an IPv6 address alone and opens an HTTPS connection to a host that has an IPv4 address alone.
Two services take part. The resolver gives the client an address to send to, and the NAT64
translates what the client sends. The panel at the top shows the packet at each step.

<figure class="course-figure" id="fig-nat64">
--8<-- "docs/how-it-works/course/figures/edge-nat64.svg"
<figcaption>The edge router r1 between an IPv6-only client and an IPv4-only host. The dotted frame is the network namespace of the NAT64 edge.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-nat64" markdown>

1. The client asks the resolver at `2001:db8:ffff::1` for the AAAA record of the host's name.
   The input chain accepts the query. The `Resolver` has an opening there for DNS from its
   `allow`, `2001:db8::/32`, to its `listen` address.
   { data-lit="client f-dns unbound fw packet" data-text="pkt-what='DNS query, UDP port 53' pkt-from=2001:db8:1::2 pkt-to=2001:db8:ffff::1 fw-note='input: DNS from 2001:db8::/32, accepted'" }
2. Unbound looks the name up. The name has the A record `198.51.100.2` and no AAAA record. The
   DNS64 module puts the IPv4 address into the last 32 bits of its prefix, `64:ff9b::/96`, and
   answers with the AAAA record `64:ff9b::c633:6402`.
   { data-lit="unbound f-dns client packet" data-text="pkt-what='DNS answer' pkt-from=2001:db8:ffff::1 pkt-to=2001:db8:1::2 dns-note='answers AAAA 64:ff9b::c633:6402' fw-note='the firewall'" }
3. The client opens a TCP connection to that address, and its first packet arrives on `eth1`.
   The main table holds a route to the prefix through the link `n64-edge`, which
   `router-nat64.service` added with the route protocol 64. The forward chain accepts IPv6 to the
   prefix into the link, ahead of every policy.
   { data-lit="client f-c-in table fw link packet" data-text="pkt-what='TCP SYN, IPv6' pkt-from='2001:db8:1::2 port 41784' pkt-to='64:ff9b::c633:6402 port 443' dns-note='listens on 2001:db8:ffff::1' rt-note='64:ff9b::/96 via fe80::2 on n64-edge' fw-note='forward: IPv6 to 64:ff9b::/96, accepted'" }
4. The link is a veth pair, and its other end, `nat64`, is in the namespace `nat64-edge`. Jool
   takes the packet at the namespace's prerouting hook. It picks an address and a port of
   `pool4`, here `192.0.2.253` and 62646, and records a session. Then it writes an IPv4 packet:
   the source from the pool, the destination from the last 32 bits.
   { data-lit="link f-veth-in inner f-jool jool packet" data-set="jool=active" data-text="pkt-what='TCP SYN, IPv4' pkt-from='192.0.2.253 port 62646' pkt-to='198.51.100.2 port 443' jool-note='holds 1 session'" }
5. The namespace forwards nothing, so Jool sends the packet itself. The namespace's default
   route leads back through the link. In the router the forward chain accepts IPv4 from the pool
   out of the link, and the source NAT chain leaves the pool's addresses alone. The packet
   leaves on `eth0` with the pool's address as its source.
   { data-lit="jool f-jool inner f-veth-out link table fw f-h-out host packet" data-text="rt-note='the route to 198.51.100.2, on eth0' fw-note='forward: IPv4 from 192.0.2.252/30, accepted'" }
6. The host answers to `192.0.2.253`. The main table routes the pool to the inner end of the
   link, again with the route protocol 64. Connection tracking in the router knows the
   connection of step 5, so the forward chain accepts the reply as established.
   { data-lit="host f-h-in table fw link f-veth-in inner packet" data-text="pkt-what='TCP SYN-ACK, IPv4' pkt-from='198.51.100.2 port 443' pkt-to='192.0.2.253 port 62646' rt-note='192.0.2.252/30 via 169.254.96.242' fw-note='forward: established, accepted'" }
7. Jool finds the session and translates back. The source is the host's address in the prefix,
   and the destination is the client. The packet returns through the link, and the router
   forwards it to the client as a reply of the connection of step 3.
   { data-lit="inner f-jool jool f-veth-out link table fw f-c-out client packet" data-text="pkt-what='TCP SYN-ACK, IPv6' pkt-from='64:ff9b::c633:6402 port 443' pkt-to='2001:db8:1::2 port 41784' rt-note='the route to 2001:db8:1::2, on eth1'" }

</div>

The client talks to an IPv6 address and the host to an IPv4 address, and neither knows of the
other family. The router tracks the connection twice, once on each side of the link. No policy
decides who uses the NAT64, because its lines come before the policies. Routing to the prefix
decides.

A `NAT64` with an empty `pool4` has no addresses of its own. Jool then translates to the inner
address of the link, and the source NAT chain masquerades that address to the address of the link
a connection leaves through.

### Where the services differ

Four services leave the pattern at one point each, and the code names each exception:

- DHCPv4 passes no firewall. Kea reads and answers DHCPv4 on raw sockets, which take a link's
  frames before nftables sees them. The ruleset has no line for DHCPv4, so the `interfaces` of a
  `DHCPSubnet` alone decide where the router leases. The kind's schema refuses a glob there.
- A delegated prefix needs a route that Kea does not add. Kea runs `chalkos-router-dhcp6-pd`, a
  hook of the flavor, for each lease of a prefix. The hook writes a record below
  `/var/lib/router-dhcp6-pd`, and `router-dhcp6-routes.service` routes each record that a
  rendered config allows, with the route protocol 65.
- dnsmasq reads its relays at its start alone. `router-dhcp-relays.service` therefore restarts a
  relay where the other units reload.
- No rendered file holds a WireGuard key. The `.netdev` names a credential, such as
  `PrivateKey=@secret_wireguard.private`, and chalkd gives systemd-networkd the value of the
  `Secret` as that credential. A reload of networkd reads the credentials again, so a rotated key
  needs no restart.

Three smaller services follow the pattern too. A `TimeServer` adds a fragment to the config of
chronyd, which every chalkos node runs, and opens NTP for its clients. A `Shaper` puts CAKE on an
uplink through networkd, and `router-shaper.service` redirects what arrives there to an IFB
device. A `ConntrackSync` runs conntrackd, which shares the router's connections with another
router.

NAT64 and DHCP add a fifth part for the operator: a block of `chalkctl status`, which the hook
`status` reads from the running programs. Diagnostics such as `nat64-sessions`, `dhcp-leases`
and `wireguard` show more.

## Read

Read these sections in this order. They take about 35 minutes. Each one comes with something to
look for.

1. [The flavor adds kinds, outputs and units](../overview.md#the-flavor-adds-kinds-outputs-and-units),
   3 minutes. Look for the row of each part of the pattern, and find one service in all of them.
2. [Each instance runs in a namespace of its own](../nat64-and-dns.md#each-instance-runs-in-a-namespace-of-its-own),
   4 minutes. Look for what an instance in the router's own namespace would do to the VRFs.
3. [router-nat64 brings the instances to the rendered files](../nat64-and-dns.md#router-nat64-brings-the-instances-to-the-rendered-files),
   6 minutes. Look for the two changes of a `NAT64` that end its sessions, and for the order in
   which the unit removes what no file names.
4. [The firewall around the NAT64 links](../nat64-and-dns.md#the-firewall-around-the-nat64-links),
   5 minutes. Look for the lines that an empty pool adds, and for the chain that gets them.
5. [A delivery reloads Unbound and keeps its cache](../nat64-and-dns.md#a-delivery-reloads-unbound-and-keeps-its-cache),
   5 minutes. Look for what makes `router-resolvers.service` restart a resolver where it would
   reload one.
6. [Kea's raw sockets come before the firewall](../dhcp.md#keas-raw-sockets-come-before-the-firewall)
   and
   [DHCPv6 takes UDP sockets through the firewall](../dhcp.md#dhcpv6-takes-udp-sockets-through-the-firewall),
   3 minutes. Look for why an IPv6 `DHCPSubnet` takes one link.
7. [router-dhcp runs the servers](../dhcp.md#router-dhcp-runs-the-servers), 4 minutes. Look for
   the reason why the unit stops servers before it starts others.
8. [Give the router a WireGuard interface](../../configure/wireguard.md#give-the-router-a-wireguard-interface)
   and [Rotate a key](../../configure/wireguard.md#rotate-a-key), 5 minutes. Look for what
   happens to an interface whose `Secret` holds no valid key.

## In the code

| Part | File |
| --- | --- |
| The kinds, option, output, effects and units of a service | `modules/router/nat64/default.nix`, `modules/router/resolver/default.nix`, `modules/router/dhcp/default.nix`, `modules/router/dhcp-relay/default.nix`, `modules/router/wireguard/default.nix` |
| The unit of a VRF's instance, and the unit that runs the instances | `modules/router/per-vrf.nix` |
| The NAT64s in the model: their links' addresses, their pools and what they refuse | `pkg/derive/nat64.go` |
| The subnets, relays and WireGuards in the model | `pkg/derive/dhcp.go`, `pkg/derive/wireguard.go` |
| The renderers of the services' outputs | `pkg/render/jool.go`, `pkg/render/tayga.go`, `pkg/render/unbound.go`, `pkg/render/kea.go`, `pkg/render/kea6.go`, `pkg/render/relay.go`, `pkg/render/wireguard.go` |
| The openings and the NAT64s' lines of the firewall | `pkg/render/nftables.go` |
| Kea's check on configs without their links | `pkg/render/kea_check.go` |
| Namespaces, links, instances and routes of the NAT64s | `pkg/nat64/apply.go` |
| The instances of a service, one per VRF | `pkg/services/run.go`, `pkg/services/services.go` |
| The hook of delegated prefixes, and their routes | `pkg/dhcp6/pd.go`, `pkg/dhcp6/sync_linux.go` |
| The status blocks of NAT64 and DHCP | `pkg/hooks/nat64.go`, `pkg/hooks/dhcp.go` |

The resolver's module shows three parts of the pattern in a few lines: the output with its
check, the firewall as a second output of the kind, and the effect with its place in the order.

```nix title="modules/router/resolver/default.nix"
--8<-- "modules/router/resolver/default.nix:pattern"
```

The fourth part is a function of the firewall's renderer. A service that listens on a port adds
one like it:

```go title="pkg/render/nftables.go"
--8<-- "pkg/render/nftables.go:wireguard-openings"
```

The opening names no interface, no source and no VRF, and the comment says why. The opening of a
`Resolver` names all three.

## Check yourself

Answer each question before you open it.

??? question "An operator renames the `NAT64` of a router from `edge` to `uplink` and delivers the config. What happens to the connections that clients have open through it?"

    They end. The name is part of everything that carries the connections: the namespace
    `nat64-edge`, the link `n64-edge` and the Jool instance. After the delivery no file names
    `edge`, so `router-nat64.service` removes its routes, its link and its namespace, and the
    instance goes with the namespace. The new instance `uplink` starts without sessions.

    A change of `pool4` is different. `jool file handle` replaces the instance in one step, and
    the instance keeps its sessions. A change of the prefix ends them, because Jool cannot change
    an instance's prefix and the unit removes the instance first.

??? question "A router leases IPv4 addresses on `lan0`. An operator adds a `FirewallPolicy` from the zone of `lan0` to `local` whose default is `drop`. Do the clients still get leases?"

    Yes. Kea reads DHCPv4 requests on a raw socket of `lan0` and answers through it. A raw
    socket takes the frames before the kernel's IP stack and nftables see them, so no chain of
    the table `inet router` filters them. To stop the leases, the operator takes `lan0` out of
    the `interfaces` of the `DHCPSubnet`.

    DHCPv6 is different. Kea's DHCPv6 server uses UDP sockets, and its opening in the input
    chain comes before the policies, so the policy does not close it either.

??? question "A `Resolver` passes `chalkctl validate`, but Unbound refuses the config that the renderer writes from it. When does the operator learn of it, and what has changed on the router by then?"

    At the delivery, and nothing has changed. chalkd renders every output and runs its check
    before it stores the config. The check of the output `unbound` runs `unbound-checkconf` on
    each rendered file in the output's sandbox. Its failure refuses the delivery, and the router
    keeps its config, its ruleset and its running resolver.

??? question "A delivery changes the table of the VRF `guest`, which has a resolver. The resolver's sockets are bound to the VRF's old device. What brings it back?"

    `router-resolvers.service`. `router-vrf.service` deletes the VRF, and networkd creates it
    again with a new index. The effect `resolvers` reloads `router-resolvers.service` when the
    output `unbound` or the output `networkd` changed, and it waits until the VRF has its new
    table. The unit compares the index that `unbound@guest.service` recorded at its start with
    the device's index. They differ, so it restarts the resolver where it would otherwise reload
    it. The cache of that one resolver is lost.

??? question "A router has the NAT64s `a` and `b`, both with an empty `pool4`. A delivery removes `a`. Do the connections through `b` survive?"

    Yes. The addresses of a NAT64's link come from a hash of its name alone, so `b` keeps its
    /30 whatever happens to `a`. An empty pool translates to the link's inner address, and the
    firewall masquerades that address. A changed address would orphan every tracked connection of
    `b`. The unit removes the routes, the link and the namespace of `a` and replaces the instance
    of `b` in place.

## Homework

Each exercise stands alone and needs a checkout of chalkos-router and Nix. None needs a virtual
machine. Run the commands from the repository's root, inside `nix develop`.

### Observe: one document, two outputs

About 10 minutes. A renderer reads the node's documents from standard input, with the defaults of
their schemas filled in, and writes to the directory `$OUT`. Write the input of a router whose
only document is a `NAT64` named `lab` with an empty pool:

```sh
mkdir -p /tmp/edge/jool /tmp/edge/nft
cat > /tmp/edge/lab.json <<'EOF'
{"documents": {"NAT64": [{"apiVersion": "router.chalkos.dev/v1alpha1", "kind": "NAT64",
  "metadata": {"name": "lab"}, "spec": {"prefix": "64:ff9b::/96", "pool4": []}}]}}
EOF
```

Write down which files the output `jool` gets, what `pool4` of the instance holds, and which
chains of the ruleset mention the NAT64. Then render both outputs:

```sh
OUT=/tmp/edge/jool go run ./cmd/chalkos-router render jool < /tmp/edge/lab.json
OUT=/tmp/edge/nft go run ./cmd/chalkos-router render router-nftables 50000 < /tmp/edge/lab.json
cat /tmp/edge/jool/lab.veth
grep -A9 "chain forward" /tmp/edge/nft/ruleset.nft
```

??? success "What the renderers write"

    ```text
    {
      "vrf": null,
      "table": 254,
      "outer": "169.254.75.209/30",
      "inner": "169.254.75.210/30",
      "routes": []
    }
    	chain forward {
    		type filter hook forward priority filter; policy accept;
    	}
    	chain srcnat {
    		type nat hook postrouting priority srcnat; policy accept;
    		oifname "n64-lab" accept comment "NAT64 lab"
    		ip6 saddr 64:ff9b::/96 accept comment "NAT64 lab"
    		ip saddr 169.254.75.210 meta l4proto { tcp, udp } masquerade to :61001-65535 comment "NAT64 lab"
    		ip saddr 169.254.75.210 masquerade comment "NAT64 lab"
    	}
    ```

    The output has `lab.json` and `lab.veth`. The hash of the name `lab` picks the /30
    `169.254.75.208/30`, and `lab.json` names the inner address, `169.254.75.210/32`, as the pool
    of each protocol. The pool is empty, so `routes` is empty too.

    One document changed two outputs. The ruleset has a `srcnat` chain although the router has
    no `NATRule`: the empty pool adds it, to masquerade the inner address. The forward chain
    has no line of the NAT64. This router has no policy between two zones, so the chain accepts
    everything.

### Read: what the unit runs

About 15 minutes. `TestNAT64` in `pkg/nat64/apply_test.go` applies the NAT64 `edge` on a fake
kernel that still has a link and a namespace of a NAT64 `old`. Its list `want` holds every
command of the run, in order. Read the list and answer before you read `apply.go`:

1. Which commands does a second run on the same router leave out?
2. Why does the run delete the address `100.64.0.6/30` from the end `nat64`?
3. The last four commands remove things. In which order, and why does the link `n64-dummy` stay?

Then read `Registry` in `pkg/services/run.go` and say why `kea` stops servers first and why
`relay` restarts.

??? success "Answers"

    1. `ip netns add`, `ip link add` and every deletion. `TestNAT64Again` checks exactly that: a
       run over a namespace and a link that exist creates and deletes nothing. It still sets the
       namespace's forwarding, the addresses and the routes, and hands the file to Jool.
    2. The file names `100.64.0.2/30` as the inner address. The unit removes every other IPv4
       address of the end, so a NAT64 whose file changed does not keep two.
    3. Routes of protocol 64 that no file names go first, then the link `n64-old`, then the
       namespace `nat64-old`. A route is removed by itself before its link goes. `n64-dummy`
       has the prefix of a NAT64's link but is a device of the kind `dummy`. The unit removes
       veth pairs alone.

    A link that moved to another VRF must be free before that VRF's Kea starts on it, so the
    old servers stop first. dnsmasq reads its relays at its start alone, so a reload would change
    nothing.

### Change: open a tunnel's port in its VRF

About 10 minutes. A `Resolver` of a VRF gets its opening in that VRF. Give a `WireGuard` the
same. In `wireGuardOpenings` in `pkg/render/nftables.go`, add this line to the opening, below
`ports`:

```go
vrf:      derive.VRFDevice(derive.VRFOf(w.Spec.VRF)),
```

Write down what the firewall of a router with a `WireGuard` in the VRF `tenant` then does with the
tunnel's packets. Then run the test of the function:

```sh
go test ./pkg/render -run TestWireGuardOpenings -count=1
```

??? success "What the test says"

    ```text
    --- FAIL: TestWireGuardOpenings (0.00s)
        wireguard_test.go:84: wireGuardOpenings =
            [{comment:WireGuard wg0 protocol:udp ports:[51820] interfaces:[] vrf: sources:[] destinations:[] family:} {comment:WireGuard wg1 protocol:udp ports:[51821] interfaces:[] vrf:tenant sources:[] destinations:[] family:}]
            want
            [{comment:WireGuard wg0 protocol:udp ports:[51820] interfaces:[] vrf: sources:[] destinations:[] family:} {comment:WireGuard wg1 protocol:udp ports:[51821] interfaces:[] vrf: sources:[] destinations:[] family:}]
    FAIL
    ```

    The firewall would drop them. With `vrf` set, the opening of `wg1` renders as
    `iifname "tenant" udp dport { 51821 } accept`, which matches packets that arrive on a link of
    the VRF `tenant`. The tunnel's own UDP packets arrive on an uplink in the default VRF, even
    when the interface is in another VRF. Only what comes out of the tunnel is in `tenant`.
    Remove the line, and the test passes again.

## Next

Chapter 7, [Upgrades that hold routing](upgrades-that-hold-routing.md), takes a router with
these services through a reboot without its peers losing traffic.

To go deeper from here:

- [Routers in containers](routers-in-containers.md) is the deep dive on the container platform,
  where TAYGA takes Jool's place.
- [NAT64 and DNS64 on a router](../nat64-and-dns.md) has the rules of a `NAT64` and the whole
  config of Unbound.
- [DHCP on a router](../dhcp.md) has the routes of delegated prefixes and the relays in full.
