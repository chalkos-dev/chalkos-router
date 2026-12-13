---
title: "Operations and diagnostics"
description: "chalkctl router routes and chalkctl router release-hold with their flags, and the 19 diagnostics a router answers with chalkctl node diag: their parameters, roles and features"
---

# Operations and diagnostics

The router flavor declares two operations. `chalkctl router routes` lists the routes of one
router, and `chalkctl router release-hold` ends the hold that an abandoned upgrade left on a
router. Its diagnostics, which `chalkctl node diag` runs, each print one view of the node, such as
FRR's BGP sessions or the DHCP leases.

## chalkctl router routes

```sh
chalkctl router routes --node NODE [--prefix PREFIX] [--protocol PROTOCOL] [--table TABLE] [flags]
```

Lists the kernel's routes of one routing table, the paths BGP selected and the routes OSPF gave
FRR's zebra, as three tables. The flavor declares it in `modules/router/hooks.nix`, so the command
exists with cluster files whose images carry the router flavor, or with `--address` naming a
router. `chalkctl run router routes` runs the same operation.

| Flag | Default | Description |
| --- | --- | --- |
| `--node` | required | The router, by its name. |
| `--prefix` | every route | Only the routes within this address range, such as `2001:db8::/32`. `::/0` lists every IPv6 route, `0.0.0.0/0` every IPv4 route. |
| `--protocol` | every protocol | Only the kernel's routes of this protocol, such as `kernel`, `static`, `ra`, `dhcp`, `bgp` or `ospf`. |
| `--table` | `main` | The kernel's routing table: `main`, `local`, `default`, `all` or a number, such as a VRF's table. It filters the kernel's routes only; the BGP and OSPF tables always list the default VRF's. |
| `--kernel` | standard output | File to write the kernel's routes to. |
| `--bgp` | standard output | File to write BGP's paths to. |
| `--ospf` | standard output | File to write OSPF's routes to. |

The operation also takes the flags of every chalkctl operation, such as `--file`, `--cluster`,
`--client` and `--address`. It runs the `routes` hook on the router three times, once for each
table, and needs a reader client file. A router without FRR prints empty BGP and OSPF tables.

```console
$ chalkctl router routes --node r2 --prefix ::/0
DESTINATION           TYPE       PROTOCOL  TABLE  METRIC  NEXT HOPS
::/0                  unicast    bgp       254    20      fe80::e06b:dcff:fe54:f465 on eth2 (weight 1), fe80::b817:4cff:fe8b:9cf on eth1 (weight 1)
2001:db8:2::/48       blackhole  boot      254    1024    -

BGP PREFIX            BEST  AS PATH  PEER   NEXT HOPS                  LOCAL PREF  MED  COMMUNITIES
::/0                  *     64512    eth2   fe80::e06b:dcff:fe54:f465  200         0    64512:1
::/0                        64512    eth1   fe80::b817:4cff:fe8b:9cf   200         0    -
2001:db8:2::/48       *     -        local  ::                         -           0    -
```

`*` marks the best path of a prefix, and `local` a path that no BGP neighbour sent: one of the
router's own networks or one imported from another VRF. The output does not name the VRF an
imported path came from. The hook lists at most
10,000 routes per call and says when it cut the list; a prefix narrows the list on a router that
holds a full table. [BGP on a router](../how-it-works/bgp.md#the-hooks-read-frrs-state)
describes how the hook reads the routes.

## chalkctl router release-hold

```sh
chalkctl router release-hold --node NODE [--force] [--released FILE] [flags]
```

Ends the hold of an upgrade on one router: it removes the VRRP hold, the marker of a graceful
shutdown and what an end whose reload failed left, then reloads `frr.service`, so the virtual
routers run again and the BGP sessions and OSPF links announce no shutdown. It does what a run's
`bgp-restore` does, for a run that was abandoned and never ends the hold.
[Upgrade routers](../operate/upgrade.md#a-routers-virtual-routers-stay-shut-down-after-an-abandoned-run)
describes when the status flags such a hold. `chalkctl run router release-hold` runs the same
operation, and the chalkos controller runs it as an Operation with
`spec.run.operation: router/release-hold`.

| Flag | Default | Description |
| --- | --- | --- |
| `--node` | required | The router, by its name. |
| `--force` | `false` | Release the hold while the router does not route yet, as with an upstream that stays down. |
| `--released` | standard output | File to write the hook's message to. |

It runs the `release-hold` hook on the router, which needs an operator client file or the secrets
file, and chalkctl takes the cluster's run lock for it. A router with nothing held answers
`r1 holds nothing` and reloads nothing, so the operation is safe to repeat. Like a run, which
ends the hold only after its ready gate, the hook releases a hold only while the router routes:
every BGP session established, those of peers with `shutdown: true` too, every OSPF neighbour
Full or 2-Way and every virtual router that is not shut down `Master` or `Backup`. Otherwise it
answers DENIED `PEER_DOWN` with what is down, and `--force` releases the hold anyway. A reload
that fails answers RETRY, and chalkctl asks again until the operation's timeout.

```console
$ chalkctl router release-hold --node r1
hook    release-hold on r1                                  OK
r1 released its hold: it announces no graceful shutdown, and its virtual routers run again
```

## Diagnostics

`chalkctl node diag` runs a diagnostic on one node, with its parameters as `name=value`:

```sh
chalkctl node diag r1 bgp-route family=ipv4 prefix=192.0.2.0/24
```

`chalkctl node diag r1` without a diagnostic lists the ones the node's image declares. A reader
client file runs those marked reader below; the others need an operator, because they send
traffic from the router or show who uses it.

### The router's own

An image declares a feature's diagnostics only while the feature's option is on, as
[Image options](image-options.md) lists.

| Diagnostic | Parameters | Role | Feature | What it prints |
| --- | --- | --- | --- | --- |
| `bgp-summary` | `vrf` (default `default`) | reader | BGP | One VRF's BGP sessions of each address family, as `show bgp summary` prints them. |
| `bgp-neighbor` | `peer`, `vrf` | reader | BGP | One session in detail: its state, timers, capabilities and routes. `peer` is the neighbour's address or the session's interface. |
| `bgp-route` | `prefix`, `family` (`ipv6` or `ipv4`, default `ipv6`), `vrf` | reader | BGP | One VRF's paths to a prefix: each path's AS path, next hop and attributes, and the best. |
| `bfd-peers` | `vrf` | reader | BGP | One VRF's BFD sessions and their state. |
| `ospf-neighbors` | `vrf` | reader | BGP | One VRF's OSPFv2 neighbours: their router IDs, states, interfaces and addresses. |
| `ospf6-neighbors` | `vrf` | reader | BGP | One VRF's OSPFv3 neighbours: their router IDs, states and interfaces. |
| `vrrp` | none | reader | BGP | The virtual routers of every VRF: each family's state, priorities, timers, addresses and counters. |
| `dhcp-leases` | `subnet`, `mac`, both optional | operator | DHCP | The leases of the DHCPv4 and DHCPv6 servers of every VRF, or of one `DHCPSubnet` or MAC address. |
| `nat64-sessions` | `instance` | operator | NAT64 | A NAT64 instance's translated TCP, UDP and ICMP sessions and when each expires. `instance` is the `NAT64` document's name. |
| `ntp-clients` | none | reader | NTP | The clients the time server answered, and its counts of requests. |
| `wireguard` | `interface`, optional | reader | WireGuard | The WireGuard interfaces and their peers: public keys, endpoints, allowed IPs, the latest handshakes and the bytes sent and received. It shows no private or preshared key. |
| `shaper` | none | reader | Shaper | The queueing disciplines of the shaped links and their IFB devices, CAKE on each, with the bytes and packets each sent, dropped and held back. |
| `traceroute` | `address` | operator | every router | The routers on the path to an address, one probe a hop, 30 hops at most. |

`vrf` takes `default` or the name of a `VRF` document. The BGP, OSPF and VRRP diagnostics run
vtysh as a member of FRR's group `frrvty`, and the image runs them only while FRR runs.

### Every node's, used most on a router

chalkos declares these on every image, among others such as `links`, `neighbours` and `ping`.
`chalkctl node diag <node>` lists them all, and the
[`chalkctl node diag` reference](https://chalkos.dev/reference/cli/chalkctl_node_diag/) describes
the command.

| Diagnostic | Parameters | Role | What it prints |
| --- | --- | --- | --- |
| `addresses` | none | reader | The addresses of the node's interfaces. |
| `routes` | `family` (`inet` or `inet6`, default `inet`), `table` (default `main`) | reader | The kernel's routes of one family in one table. |
| `ip-rules` | `family` (`inet` or `inet6`, default `inet`) | reader | The routing policy rules: which table a packet's route is looked up in. VRFs and policy routing add them. |
| `route-get` | `address` | reader | The route the kernel takes to an address. |
| `dns-query` | `name`, `type`, `server`, the last two optional | operator | A DNS lookup through the node's resolver or the server given. |
| `tcp-connect` | `address`, `port` | operator | Whether a TCP connection to the address and port opens. |
| `nft-ruleset` | none | operator | The nftables ruleset: the router's firewall, NAT and NAT64 rules. |

The `routes` diagnostic prints the kernel's JSON for any table, VRFs' included.
`chalkctl router routes` adds BGP's paths and OSPF's routes and prints each as a table.

## Related pages

- [Route with BGP](../configure/bgp.md#deliver-and-check-the-sessions) reads the sessions and
  routes after a delivery.
- [Translate to IPv4 and resolve names](../configure/nat64-and-dns.md#deliver-and-check) checks
  NAT64 and DNS64 with these diagnostics.
- [Upgrade routers](../operate/upgrade.md) uses `bgp-summary` while a router reboots.
