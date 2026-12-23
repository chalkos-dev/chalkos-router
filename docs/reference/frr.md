---
title: "FRR for other flavors"
description: "nixosModules.frr runs FRR on any chalkos image without the router flavor: its units, the password fill, reloads, its options and diagnostics, and the public Go packages"
---

# FRR for other flavors

`nixosModules.frr` runs FRR on any chalkos image, without the router flavor. chalkos-k8s uses it
for its BGP speaker. The router flavor turns it on with `chalkos.router.bgp.enable`, and an image
of another flavor imports it and renders `frr.conf` with an output of its own.

The module brings:

- FRR's daemons, each a unit of its own, started by `frr.service`;
- `chalkos-router-frr fill`, which fills the peers' passwords into the config from the unit's
  credentials;
- `chalkos-router-frr reload`, which applies a changed config without a restart;
- the diagnostics `bgp-summary`, `bgp-neighbor`, `bgp-route` and `bfd-peers`. The option `ospf`
  adds `ospf-neighbors` and `ospf6-neighbors`. The option `vrrp` adds the diagnostic `vrrp`.
  [Operations and diagnostics](operations.md#the-routers-own) lists them.

## Use it in an image

```nix
{ chalkos-router, ... }:   # chalkos-router is a flake input
{ config, ... }:
{
  imports = [ chalkos-router.nixosModules.frr ];
  chalkos.router.frr = {
    enable = true;
    rendered = "${config.chalkos.outputs.my-frr.dir}/frr.conf";
    # frr.conf of a node without a rendered one, as in maintenance mode.
    fallback = ./frr-fallback.conf;
  };
  # The output's check: vtysh parses the rendered config as the daemons take it.
  chalkos.outputs.my-frr.check = config.chalkos.router.frr.check;
  # The kinds whose secretRefs hold the peers' passwords, as frr.service's credentials.
  systemd.services.frr.chalkos.kinds = [ "MyPeer" ];
}
```

A peer group `peer-<name>`'s password line holds the placeholder `@secret_<secret>.<key>@`, which
the fill replaces with the credential of that name. The fill matches the line only as the renderers
write it, inside the `router bgp` block with one leading space:

```text
 neighbor peer-upstream password @secret_upstream-bgp.password@
```

It fills the key lines of an OSPF interface the same way, with keys of 16 characters at most:

```text
 ip ospf message-digest-key 1 md5 @secret_ospf.core@
 ipv6 ospf6 authentication key-id 1 hash-algo hmac-sha-256 key @secret_ospf.core@
```

## Options

| Option | Default | Description |
| --- | --- | --- |
| `chalkos.router.frr.enable` | `false` | Whether the image runs FRR. |
| `chalkos.router.frr.rendered` | none | Path of the rendered `frr.conf`, an output's file. |
| `chalkos.router.frr.fallback` | none | `frr.conf` of a node without a rendered one, as in maintenance mode. |
| `chalkos.router.frr.ospf` | `false` | Whether FRR runs ospfd and ospf6d besides, for OSPFv2 and OSPFv3. |
| `chalkos.router.frr.vrrp` | `false` | Whether FRR runs vrrpd besides, for VRRP. |
| `chalkos.router.frr.marker` | `null` | Path of a file, an output's, without which FRR's units do not start, so a node whose config holds no BGP runs no FRR. `null` starts FRR on every node with config. |
| `chalkos.router.frr.vrrpHold` | `null` | Path of a file on storage that outlives a reboot, while which exists the fill adds `vrrp <vrid> shutdown` to each virtual router. A hook writes it with the shutdown marker before a reboot, recording the boot ID and the time, and removes it once the node routes again. |
| `chalkos.router.frr.vrrpTrack` | `null` | Path of the virtual routers that track links and routes, the output frr's `vrrp-track.json`. The fill asks the kernel for them over netlink and writes `vrrp <vrid> priority <priority>` of each virtual router one of whose links or routes is down in place of its own; router images run `router-vrrp-track`, which reloads frr.service whenever a link or a tracked route changes; elsewhere, run `chalkos-router vrrp track` with the file's path and restart it whenever the file changes, as it reads the file once, or the priorities follow the links and routes at FRR's start and reloads alone. |
| `chalkos.router.frr.shutdownMarker` | `null` | Path of a file in `/run` while which exists the fill adds `bgp graceful-shutdown` to each BGP instance (RFC 8326), `max-metric router-lsa administrative` to each OSPFv2 instance, the cost 65535 to each OSPFv3 interface and `vrrp <vrid> shutdown` to each virtual router. A hook writes it before a reboot, which clears it. |
| `chalkos.router.frr.package` | read-only | The FRR the module runs. |
| `chalkos.router.frr.check` | read-only | The check of an output that renders `frr.conf`: vtysh parses it as the daemons would. |

## Go packages

These packages of `github.com/chalkos-dev/chalkos-router` are public:

| Package | What it holds |
| --- | --- |
| `pkg/frr` | FRR's config, its diff and the reload |
| `pkg/frr/credentials` | the fill of the passwords and OSPF keys |
| `pkg/frr/status` | the sessions FRR runs, the routes of BGP and OSPF and the virtual routers, as the hooks and the status read them |
| `pkg/frr/render` | what every `frr.conf` renderer shares: its head, peer groups, password placeholders, BFD profiles and the check of AS path expressions |

`nix build .#vmChecks.frr` runs FRR's units in a VM: fills, reloads between configs in one pass,
and daemons that restart after a crash with their config, forms OSPF adjacencies with keys, and
runs a virtual router, which the hold of a reboot shuts down.
