---
title: "How a router works"
description: "What the router flavor adds to a chalkos node: its kinds, outputs, effects, units, hooks and diagnostics, the kernel settings of a Router document, the boot order and the management guard"
---

# How a router works

chalkos-router is the router flavor of chalkos. Its NixOS modules,
`chalkos-router.nixosModules.router`, go into an image's modules like any other module and set the
image's flavor to `router`. A node of such an image forwards IPv4 and IPv6 packets between its
interfaces and accepts the kinds of `router.chalkos.dev/v1alpha1`. Its interfaces, addresses and
static routes stay networkd's `Network` and `NetDev` documents, as on every chalkos node.

chalkos-router builds on chalkos's extension points alone: kinds, outputs, effects, units, hooks and
diagnostics. chalkd runs no router code. Every router program belongs to chalkos-router and runs as
a renderer, a systemd unit or a hook.

[A router from documents](course/a-router-from-documents.md), the first chapter of the course,
places what the flavor adds on chalkos's extension points in a figure to explore.
[The model and the renderers](course/the-model-and-the-renderers.md) steps through a delivery,
from the documents to the files.

## The flavor adds kinds, outputs and units

| Part | What chalkos-router adds |
| --- | --- |
| Kinds | `Router`, `FirewallZone`, `FirewallPolicy`, `AddressSet`, `NATRule`, `VRF`, `PolicyRoute` and `NextHop`, always; `BGP`, `BGPPeer`, `PrefixList`, `CommunityList`, `RoutingPolicy`, `OSPF` and `VRRP` with BGP; `NAT64`; `Resolver`; `DHCPSubnet`; `DHCPRelay`; `TimeServer`; `WireGuard` and `WireGuardPeer`; `ConntrackSync`; `Shaper`. |
| Outputs | `router-sysctl`, the kernel settings of the `Router`; `router-nftables`, the firewall; `networkd`, chalkos's own output, whose renderer chalkos-router replaces to add the units of VRFs, NAT64 links, WireGuard interfaces, virtual routers' devices, Shapers' IFB devices and CAKE, and policy routes and probe addresses; `frr`, FRR's config; `jool`, Jool's NAT64 instances; `tayga`, TAYGA's NAT64 instances (with `chalkos.router.nat64.backend = "tayga"`); `unbound`, Unbound's config per VRF; `kea`, Kea's DHCP servers per VRF; `dhcp-relay`, dnsmasq's DHCP relays per VRF; `chrony-server`, chrony's server lines; `conntrackd`, conntrackd's config; `router-shaper`, the shaped links and their IFB devices; `router-probe`, the next hops with a probe and the table of `router-probe`. Each renders with `chalkos-router render <output>`. |
| Effects | `router-sysctl` restarts `systemd-sysctl.service`; `router-nftables` reloads `router-firewall.service`; `vrf` reloads `router-vrf.service` before networkd reloads; `frr` reloads `frr.service`; `nat64` reloads `router-nat64.service`; `unbound` and `unbound-start` reload or start `unbound.service`; `resolvers` reloads `router-resolvers.service`; `dhcp` reloads `router-dhcp.service`; `dhcp-relay` reloads `router-dhcp-relays.service`; `chrony-server` restarts `chronyd.service`; `conntrackd` restarts `conntrackd.service`; `router-shaper` starts or restarts `router-shaper.service`; `router-probe` starts or restarts `router-probe.service`. |
| Units | `router-firewall` loads the ruleset; `router-vrf` removes VRF, WireGuard, virtual router and Shaper IFB devices that no unit declares; FRR's daemons run from `nixosModules.frr`; `router-nat64` runs the NAT64 instances; `router-resolvers` runs `unbound@<vrf>` per VRF; `router-dhcp` runs `kea-dhcp4` and `kea-dhcp6` per VRF, and `router-dhcp6-routes` routes delegated prefixes; `router-dhcp-relays` runs `dnsmasq-relay` per VRF; `router-vrrp-roles` reloads `router-dhcp` whenever vrrpd holds a virtual router's devices down or lets them up; `router-vrrp-track` reloads FRR, whose fill lowers the priority of a virtual router while a link or route it tracks is down, whenever a link or a tracked route changes; `conntrackd` synchronises the connection tracking with another router; `router-shaper` redirects what arrives on the shaped links to their IFB devices; `router-probe` probes the next hops and sends the new connections of one that stops answering to the main table. |
| Hooks | `chalkos-router-hooks` answers `facts`, `status` (the router's section of `chalkctl status`), `routes` (`chalkctl router routes`), `routing`, `peer-carries`, `bgp-shutdown` and `bgp-restore`, which hold BGP, OSPF and VRRP around a reboot, and `release-hold` (`chalkctl router release-hold`), which ends the hold of an abandoned run. |
| Diagnostics | `traceroute`, beside chalkos's own; `bgp-summary`, `bgp-neighbor`, `bgp-route`, `bfd-peers`, `ospf-neighbors`, `ospf6-neighbors` and `vrrp` with BGP; `nat64-sessions`; `dhcp-leases`; `ntp-clients`; `wireguard`; `shaper`. |

Every feature except the firewall, VRFs and policy routing has an image option that is on by
default: `chalkos.router.bgp.enable`, `chalkos.router.nat64.enable`,
`chalkos.router.resolver.enable`, `chalkos.router.dhcp.enable`, `chalkos.router.dhcpRelay.enable`,
`chalkos.router.ntp.enable`, `chalkos.router.vrrp.enable`, `chalkos.router.wireguard.enable`,
`chalkos.router.shaper.enable` and `chalkos.router.conntrackSync.enable`. An image that sets one
to `false` carries none of that feature's packages, kinds, outputs, effects, units or diagnostics,
and refuses documents of its kinds. VRRP runs in BGP's FRR, so it needs both
`chalkos.router.bgp.enable` and its own option:

```nix
images = [
  {
    name = "router-kvm";
    platform = "kvm";
    modules = [
      chalkos-router.nixosModules.router
      { chalkos.router.dhcp.enable = false; }
    ];
  }
];
```

[The router's firewall](firewall.md), [BGP on a router](bgp.md), [VRFs on a router](vrfs.md),
[Policy routing on a router](policy-routing.md), [NAT64 and DNS64 on a router](nat64-and-dns.md)
and [DHCP on a router](dhcp.md) describe the features.

## Renderers check what spans documents

A kind's schema checks one document. Its rules check one document or the documents of one kind, and
a rule may look up a document of another kind by its name. What the documents mean together to the
programs that read the files, such as a VRF's links in the `Network` documents or two peers with one
key, the renderers check in the model of `pkg/derive`, which every renderer builds from its input. A
renderer that refuses prints a refusal report, and chalkd refuses the delivery before it stores
anything:

```text
the config is refused: WireGuardPeer/b: spec.publicKey: WireGuardPeer b has the public key of WireGuardPeer a on wg0
```

## The Router document sets the kernel's forwarding

A node has one `Router` document at most. A node without one takes the kind's defaults: it
forwards both families, filters reverse paths loosely, spreads flows over equal-cost routes by
their addresses, protocol and ports, and answers the node API on every interface. The `Router` of
a LAN router:

```yaml
apiVersion: router.chalkos.dev/v1alpha1
kind: Router
metadata: {name: router}
spec:
  rpFilter: strict
  ecmpHash: l3
  management: {interfaces: [lan0]}
```

The output `router-sysctl` renders its kernel part into `/run/sysctl.d/90-router.conf`:

```text
# The kernel settings of the node's Router, rendered by chalkos-router render router-sysctl.
net.ipv4.ip_forward = 1
net.ipv6.conf.all.forwarding = 1
net.ipv4.fib_multipath_hash_policy = 0
net.ipv6.fib_multipath_hash_policy = 0
net.ipv4.conf.all.rp_filter = 0
net.ipv4.conf.default.rp_filter = 0
net.ipv4.conf.*.rp_filter = 0
net.ipv4.tcp_l3mdev_accept = 0
net.ipv4.udp_l3mdev_accept = 0
net.ipv4.raw_l3mdev_accept = 0
```

systemd-sysctl reads the file after the image's own settings, so these values win. The kernel's
IPv4 reverse-path filter stays off, because the firewall filters reverse paths in both families
as `rpFilter` says. The three l3mdev settings keep the default VRF's sockets, such as chalkd's,
from answering on a VRF's link, as [VRFs on a router](vrfs.md) explains. `rpFilter` and
`management` go to the firewall.

## A router boots with its firewall in place

`chalkos-config.service` renders every output at boot, before the network starts. The units
follow in this order:

```mermaid
flowchart LR
    config["chalkos-config renders the outputs"] --> sysctl["systemd-sysctl applies router-sysctl"]
    config --> firewall["router-firewall loads router-nftables"]
    firewall --> networkd["networkd configures the interfaces"]
    config --> vrf["router-vrf removes stale VRF and WireGuard devices"]
    vrf --> networkd
    networkd --> nat64["router-nat64 runs the NAT64s"]
    firewall --> nat64
    nat64 --> frr["FRR fills in the passwords and starts"]
    networkd --> frr
    nat64 --> resolvers["unbound and router-resolvers"]
    networkd --> dhcp["router-dhcp runs the DHCP servers"]
```

`router-firewall.service` runs `chalkos-router firewall load` with the rendered ruleset. When the
node has none, as in maintenance mode, or nft refuses it, the unit loads the fallback ruleset that
the image carries. The fallback accepts chalkd's port on every interface and forwards nothing. After
a refused ruleset the unit fails, and the next delivery that changes the ruleset restarts it.

## A delivery reloads the firewall first

A delivery renders and checks the outputs before it changes anything. The check of
`router-nftables` runs `nft --check` on the ruleset in a user and network namespace of its own,
so the kernel refuses a ruleset it would not load before the node stores the config.

chalkd then takes the effects in their order. The firewall reloads first, in one nftables
transaction that replaces the table `inet router` and leaves every other table alone.
networkd, NAT64, FRR, the resolvers and the DHCP servers follow, so a new peer's port is open
before FRR reloads and a NAT64 prefix's route exists before FRR announces it.

## The management guard keeps the node API reachable

`Router.spec.management.interfaces` names the interfaces on which the firewall accepts chalkd's
port. A change rule refuses a delivery that keeps the management interfaces but drops the last
`Network` document that matches one of them:

```text
the config is refused: Router/router: spec.management.interfaces: the config leaves the management interfaces lan0 without a Network document that matches them, so the router would no longer configure them; keep a Network that matches each, or change spec.management.interfaces in the same delivery
```

The rule splits the `Name=` of each `[Match]` section at spaces and tabs and compares names and
globs by their prefixes. A `Network` glob such as `lan*` covers the management interface `lan0`.
A delivery that renames the `Network` and keeps its `[Match]` passes, as does one that also
changes `spec.management.interfaces`. A router whose node API answers on every interface has
nothing to guard.

The guard cannot tell which interface chalkctl reaches the router through. A delivery with
`chalkctl config apply --try` covers that case: the router rolls the config back at the trial's
deadline unless chalkctl confirms it over a new connection, which the new ruleset must accept.

## Limits

- An image carries one flavor, so a router image runs no Kubernetes.
- The management guard compares the names in `Name=` with the management interfaces. A `[Match]`
  on anything but `Name=` counts for none.
- No policy filters the router's own outgoing traffic.

## Related pages

- [The router's firewall](firewall.md): the table, its chains and what each default does.
- [Set up a router](../configure/set-up.md): the first config of a router.
- [Extension API](https://chalkos.dev/reference/extension-api/): the chalkos options chalkos-router
  builds on.
