---
title: "Share a gateway with VRRP"
description: "Share a LAN's gateway addresses between two routers with VRRPv3, with priorities and preemption, in the default VRF or a VRF, serve DHCP from the master alone, keep the connections across a failover, and check which router holds them"
---

# Share a gateway with VRRP

This page shows how two routers share the gateway addresses of a LAN with VRRPv3: the router of
the highest priority holds them, and another takes them over within a few seconds once it fails or
reboots. The hosts keep one gateway address and one MAC address. A router without a `VRRP`
document runs no virtual router.

## Before you begin

You need two routers set up as [Set up a router](set-up.md) describes, on the same LAN, and an
operator client file. FRR runs VRRP, so the image must carry FRR and vrrpd, as router images do
unless their modules set `chalkos.router.bgp.enable` or `chalkos.router.vrrp.enable` to `false`. An
image without them does not accept the kind: `chalkctl validate` reports that it `does not accept
kind "VRRP"`.

Each router's LAN link needs a `Network` document that names it alone, by its name, that networkd
manages, and that gives the link an address of its own in each family the virtual router holds:
VRRP sends its IPv4 advertisements from the link's first IPv4 address, static or taken by DHCP.

## Share the LAN's gateway

Both routers get a `VRRP` document of the same `vrid` and addresses. This one, on r1, wins the
election with the higher priority:

```yaml
apiVersion: router.chalkos.dev/v1alpha1
kind: VRRP
metadata: {name: lan}
spec:
  interface: lan0
  vrid: 1
  priority: 200
  addresses: ["192.0.2.1/24", "2001:db8:1::1/64"]
```

r2's document is the same without `priority`, which is 100 by default.

- `interface` is the link by its name, in the default VRF or a VRF: the virtual router takes the
  link's VRF.
- `vrid`, from 1 to 255, names the virtual router on the link and ends its virtual MAC addresses,
  `00:00:5e:00:01:<vrid>` for IPv4 and `00:00:5e:00:02:<vrid>` for IPv6. A router gives each of its
  virtual routers an ID of its own, whatever its link.
- `priority`, from 1 to 254, decides the election; among equal priorities the router of the higher
  address wins. For IPv6 that address is the device's random link-local address, which changes at
  each boot, so with equal priorities the IPv6 master is a matter of chance and may differ from the
  IPv4 master. Give the routers distinct priorities.
- `preempt`, `true` by default, has a router take the addresses from a master of a lower priority;
  `false` leaves them with the master until it fails.
- `advertisementIntervalMs`, 1000 by default, a multiple of 10, is how often the master advertises
  the virtual router. The others take over about three intervals after the last advertisement.
- `addresses` are the virtual addresses with the prefix length of the link's network. No `Network`
  gives them to a link, and no `WireGuard` has them.

For each family of its addresses, the router creates a device `vrrp4-<vrid>` or `vrrp6-<vrid>` on
the link: a macvlan of the family's virtual MAC address that holds the addresses. A device starts
held down; vrrpd lets a master's up and keeps a backup's down. Besides:

- the link's `Network` names the devices as `MACVLAN=`;
- the firewall accepts VRRP, IP protocol 112, on the link, and takes the devices into the link's
  zone, as the hosts' packets to the virtual MAC address come in through them;
- the strict reverse-path filter judges the devices' packets by the link's routes;
- the link and the devices answer ARP for their own addresses alone, so the hosts learn the virtual
  MAC address of the virtual addresses and the link's own of the link's, and a backup routes
  through the link, not through its devices;
- a `PolicyRoute` or `NATRule` that names the link stands for the devices too.

The devices' names are the router's: a `Network` or `NetDev` that takes the name of a device or of
its units, `00-vrrp4-<vrid>` and `00-vrrp6-<vrid>`, is refused.

## Give IPv6 hosts the virtual router

The master's IPv6 device sends router advertisements of its own, from a random link-local address,
with the prefix of the virtual address, from which the hosts may configure an address too. Hosts
that take their gateway from router advertisements follow the master; each router's device has a
link-local address of its own, so a failover gives them a new one. Hosts with the virtual address
as their gateway follow at once.

The link's own router advertisements, of its `Network`'s `IPv6SendRA=`, make each router a gateway
of the hosts besides the virtual router. Leave them out, or send them with `RouterLifetimeSec=0` in
`[IPv6SendRA]`, so the hosts route through the virtual router alone.

## Serve DHCP from the master alone

Two routers that serve a LAN's subnets would both answer each client. `dhcp` runs the DHCP
servers of the link's VRF on the virtual router's master alone:

```yaml
apiVersion: router.chalkos.dev/v1alpha1
kind: VRRP
metadata: {name: lan}
spec:
  interface: lan0
  vrid: 1
  priority: 200
  dhcp: true
  addresses: ["192.0.2.1/24", "2001:db8:1::1/64"]
```

Both routers serve the link's subnet with a `DHCPSubnet` of their own. A router runs the VRF's
DHCPv4 servers only while it is the virtual router's IPv4 master, and its DHCPv6 servers only
while it is its IPv6 master, as the families elect their masters apart: the backup stops them, and
the master that takes over starts them. A virtual router with addresses of one family runs both
families' servers on that family's master. One virtual router of a VRF at most has `dhcp`, and it
covers each of the VRF's servers, also those of its other links.

Each router keeps the leases it gave. The master that takes over knows none of the other's, so
it may offer an address that a client of the other router still holds: give each router's
`DHCPSubnet` a pool of its own. The pools keep the clients apart also around a takeover, while the
old master serves until it has stopped its servers.

Separate pools renumber the clients after each change of master, a takeover or a preemption back:
the new master cannot extend a lease from the other router's pool, so each client takes a new
address when it rebinds or its lease ends. Delegated prefixes fare worse. A router routes only the
prefixes its own server delegated, so after a takeover the new master has no route to the
prefixes the old one delegated. The downstream routers' networks are unreachable, or their traffic
follows the default route, until each client rebinds, which may take hours, and then gets a prefix
of the new master's pool.

VRRP authenticates no router: a host on the link that advertises the virtual router with a higher
priority becomes its master, and both routers stop the VRF's DHCP servers, also those of its other
links.

## Hand over when the uplink fails

FRR's vrrpd watches neither the router's uplinks nor its routes. `track` lowers a router's
priority while a link or a route it names is down, so a master that lost its uplink or its routes
hands the addresses to the other router:

```yaml
apiVersion: router.chalkos.dev/v1alpha1
kind: VRRP
metadata: {name: lan}
spec:
  interface: lan0
  vrid: 1
  priority: 200
  track:
    links: [wan0]
    routes: ["0.0.0.0/0", "::/0"]
    priority: 50
  addresses: ["192.0.2.1/24", "2001:db8:1::1/64"]
```

- `links` are down while they are down, have no carrier or are missing.
- `routes` are down while the virtual router's VRF holds no route of the prefix, from BGP, OSPF,
  the kernel or a `Network`, through a next hop whose link has a carrier. Blackhole, unreachable
  and prohibit routes do not count. A default route covers a lost uplink and lost BGP or OSPF
  sessions alike.
- `priority`, below the router's own, is its priority while one of them is down. Give it below the
  other router's: the other router takes the addresses over about three advertisement intervals
  later, as long as it has `preempt`, the default. The master keeps the addresses when both
  routers lost their uplinks.

frr.service asks the kernel for the links and routes whenever it starts or reloads, and writes the
lowered priorities into FRR's config: a delivery keeps them, and a router that boots with its uplink
down starts at the lowered priority. `router-vrrp-track.service` follows the links and routes over
netlink and reloads frr.service whenever a link or a tracked route changes. `chalkctl status` shows
the priority vrrpd runs, and frr.service's journal what is down.

## Keep connections across a failover

A router that takes the addresses over knows none of the other's connections, so its firewall
drops their packets as new ones from the wrong side. A `ConntrackSync` on each router synchronises
their connection tracking over a link only the two routers share:

```yaml
apiVersion: router.chalkos.dev/v1alpha1
kind: ConntrackSync
metadata: {name: sync}
spec: {interface: sync0, peer: "2001:db8:ff::2"}
```

- `interface` is a link of the default VRF that carries the synchronisation alone, as conntrackd's
  manual wants, or a `WireGuard` of the default VRF. Its `Network`, or the `WireGuard`, gives it an
  address in the network of `peer`, the other router's address on the link.
- conntrackd sends the other router each connection the router forwards and writes the other's
  into its own table at once. A TCP connection finds its state on whichever router it comes to.
  A UDP flow does too while it is recent: the other router's copy keeps the timeout of the last
  change the kernel reported, about two minutes for a flow it counts as a stream, and the kernel
  reports none of the packets after that. The state of a long UDP flow, such as WireGuard's, QUIC's
  or a call's, is gone from the other router after about two minutes, and after a failover the
  first packet from outside is dropped until the inside sends again.
- It leaves out the connections the router itself opens or accepts on its static and virtual
  addresses, and those of link-local, multicast and broadcast addresses, which each router tracks
  itself. The connections of an address from DHCP or router advertisements go along.
- The firewall accepts conntrackd's UDP port 3780 on the link from `peer` alone.
- conntrackd restarts when its config changes, as when a `Network` gives the router another static
  address. A restarted conntrackd takes the whole kernel table into its cache, the other router's
  connections too, and never learns when those end. When the other router's conntrackd restarts
  later, it asks for the whole table and may get back connections that have ended, as established
  ones, for up to the kernel's TCP timeout. Only their exact addresses and ports pass the firewall.

Nothing authenticates the synchronisation. conntrackd writes what arrives on UDP port 3780 straight
into the kernel's connection table, and the firewall checks only the source address, which any host
on the link can forge, with a raw socket or by spoofing ARP or neighbour discovery. A forged message
can add established connections or NAT bindings that let traffic from the WAN in past the zone
policies. Use a link that only the two routers share, a cable or a VLAN of their own:

```yaml
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 80-sync0}
spec:
  match: {name: sync0}
  network: {address: ["2001:db8:ff::1/64"]}
```

Or synchronise over a `WireGuard` between the routers, which authenticates every packet, so its own
UDP packets may cross a shared link such as the LAN. r1's side, whose private key and r2's public
key [Run WireGuard](wireguard.md) shows how to make:

```yaml
apiVersion: router.chalkos.dev/v1alpha1
kind: WireGuard
metadata: {name: wg-sync}
spec:
  listenPort: 51821
  addresses: ["fd00:ff::1/64"]
  privateKey: {secretRef: {name: wireguard, key: sync}}
---
apiVersion: router.chalkos.dev/v1alpha1
kind: WireGuardPeer
metadata: {name: r2-sync}
spec:
  interface: wg-sync
  publicKey: <contents of r2-sync.pub>
  allowedIPs: ["fd00:ff::2/128"]
  endpoint: "192.0.2.3:51821"
---
apiVersion: router.chalkos.dev/v1alpha1
kind: ConntrackSync
metadata: {name: sync}
spec: {interface: wg-sync, peer: "fd00:ff::2"}
```

A connection that a `masquerade` translated to the old master's own address still ends: give the
uplink a virtual router too and translate to its virtual address with `snat`, which the other
router holds after a failover.

## Deliver and check

```sh
chalkctl validate
chalkctl config apply r1
chalkctl config apply r2
```

`chalkctl status r1` lists the router's virtual routers under `vrrp:`, per family, with their link,
ID, state and priority. It marks the block as a problem while one that is not shut down is neither
`Master` nor `Backup`, as on a link without a carrier, and while one is shut down outside an
upgrade's hold. The status leaves the addresses out. The diagnostic `vrrp` prints FRR's view of
every virtual router, with its timers, addresses and counters:

```sh
chalkctl node diag r1 vrrp
```

## Upgrades hand the addresses over

Before a router reboots in an upgrade, it shuts its virtual routers down, so a master advertises
priority 0 and the other router takes the addresses within a fraction of a second. The run goes
ahead only while another router runs each virtual router the rebooting one is master of as
`Backup`, with the same ID and at least one of its addresses, by the routers' facts, and while each virtual router of the router it asks is `Master` or
`Backup`. The router it asks also needs an established BGP session in the VRF of each virtual
router it takes over, when that VRF has sessions, so the gateway keeps an upstream for its LAN.
[Upgrade routers](../operate/upgrade.md) describes the run.

The hold outlasts the reboot: the virtual routers stay shut down until the router's BGP sessions
and OSPF adjacencies are up again, with a session established in each virtual router's VRF that
has sessions, and the run's `bgp-restore` ends the hold. Only then does a router of a higher
priority with `preempt` take its addresses back. The hold lives in
`/var/lib/router/vrrp-hold`, and while it lasts `chalkctl status r1` heads the virtual routers with
`vrrp: held for an upgrade since <time>`.

A run that is abandoned after the hold began never ends it, so the virtual routers stay shut down
through every later reboot. Once the router has rebooted and routes, the status marks the hold as
a problem:

```text
vrrp: held since 2026-12-12T09:30:00Z though r1 rebooted and routes; if no upgrade run is under way release it with chalkctl router release-hold --node r1
```

If no upgrade run is under way, `chalkctl router release-hold --node r1` ends the hold as the
run's `bgp-restore` would, once the router routes, and the virtual routers start again. `--force`
releases it while the router does not route yet. A hold that a chalkos-router 0.13.0 image
wrote has no time and shows as `vrrp: held for an upgrade` without a problem; the operation
removes it too. [Upgrade routers](../operate/upgrade.md#a-routers-virtual-routers-stay-shut-down-after-an-abandoned-run)
shows the command, its output and the controller's Operation.

## Move a virtual router to another link

The rules refuse a delivery that moves a virtual router ID to another link, under any name of its
`VRRP` document, as networkd moves no device to another link:

```text
chalkctl: r1: the config is refused: VRRP: the virtual router 1 stays on lan0, as networkd moves its devices to no other link; to move it, deliver the config without it and then with the new interface
```

Deliver the config without the virtual router, then with the new `interface`.

## Fix a refused delivery

The renderers check the link and the addresses:

| Message | Fix |
| --- | --- |
| `VRRP/lan: spec.interface: no Network matches lan9, whose Network takes the virtual router's devices; give the link a Network` | Give the link a `Network` document. |
| `VRRP/lan: spec.interface: tenant is the device of VRF tenant, which holds no virtual router; give a link of the VRF` | Name a link of the VRF. |
| `Network/30-lan0: spec.match: Network 30-lan0 may match other links than lan0, the link of VRRP lan, and networkd would put the virtual router's devices on each; give lan0 a Network of its own` | Give the link a `Network` that names it alone. |
| `Network/30-lan0: spec.link.unmanaged: Network 30-lan0 leaves lan0, the link of VRRP lan, unmanaged, so networkd creates none of the virtual router's devices; give the link a Network that networkd manages` | Drop `unmanaged` from the link's `Network`. |
| `VRRP/lan: spec.addresses: Network 30-lan0 gives lan0, the link of VRRP lan, no IPv4 address, which vrrpd sends the virtual router's IPv4 advertisements from; give the link an IPv4 address of its own, or DHCP: ipv4` | Give the link an IPv4 address in its `Network`, or take one by DHCP. |
| `VRRP/lan: spec.addresses[0]: Network 30-lan0 gives a link the address 192.0.2.2, which the virtual router holds; drop it from the Network` | Give the virtual router an address of no link. |
| `VRRP/guest: spec.addresses[0]: VRRP lan holds 192.0.2.1 already; give each virtual address to one virtual router` | Drop the address from one of them. |
| `VRRP/guest: spec.dhcp: VRRP lan runs the DHCP servers of VRF default on its master already; give dhcp to one virtual router of a VRF` | Give `dhcp` to one virtual router of the VRF. |
| `Network/00-all: metadata.name: Network 00-all matches the device vrrp4-1 of a virtual router before 00-vrrp4-1; rename it to sort after 00-vrrp4-1` | Rename the `Network`, or narrow its `Name=`. |
| `ConntrackSync/sync: spec.interface: tenant0 is a link of VRF tenant, while conntrackd synchronises in the default VRF; give a link of the default VRF` | Synchronise over a link of the default VRF. |
| `ConntrackSync/sync: spec.interface: conntrackd reads cafe as another word than a link's name; synchronise over a link whose name starts with a letter, holds letters, digits, '.', '-' and '_' alone, and is no word of conntrackd's config` | Synchronise over a link of another name. |
| `ConntrackSync/sync: spec.peer: Network 80-sync0 gives sync0 no address in the network of 2001:db8:ff::2; give the link one` | Give the link an address in the peer's network. |

## What VRRP does not do here

- Without a `ConntrackSync`, a failover ends the connections the firewall tracked; with one, those
  translated to the old master's own address still end.
- The router's resolvers and DHCP relays run on both routers, whichever holds the addresses, and
  so do its DHCP servers but where a virtual router has `dhcp`.
- A virtual router without `track` keeps its addresses on a master that lost its uplink or its
  routes, and the LAN's traffic to the outside is lost until the router fails or loses its LAN
  link.
- No VRRPv2, and no authentication, which VRRPv3 does not know.
- A backup still takes the frames to the virtual MAC address that a switch floods to it, until the
  switch learns where the master is.
- Removing a virtual router, one of its families, or changing its `vrid` deletes its devices before
  FRR reloads. The master's vrrpd cannot send its last advertisement, of priority 0, through a
  deleted device, so the backup takes over after about three intervals, not at once. To hand over
  at once, lower the master's `priority` below the backup's and deliver that first; the backup,
  with `preempt` on, takes over.
- A link whose last virtual router goes keeps `arp_ignore=1` until the router reboots, as
  systemd-sysctl sets the keys it reads and resets none: the link answers ARP for its own
  addresses alone until then.

## What next

- [`modules/router/vrrp/kinds.nix`](https://github.com/chalkos-dev/chalkos-router/blob/main/modules/router/vrrp/kinds.nix) describes each field.
- [Run a firewall and NAT](firewall-and-nat.md) gives the LAN a zone and its policies.
- [Upgrade routers](../operate/upgrade.md) reboots the routers one at a time.
