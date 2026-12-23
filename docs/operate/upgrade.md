---
title: "Upgrade routers"
description: "Upgrade the routers of a cluster one at a time while another router carries the routes, read a run that pauses at a router's ready gate, and upgrade the edge before the fabric"
---

# Upgrade routers

This page is for an operator who rolls a new image through a cluster of routers. `chalkctl
upgrade` changes one router at a time. Before each reboot, another router confirms that its BGP
sessions and OSPF adjacencies are up and its virtual routers run, and the rebooting router
announces a graceful shutdown of its BGP sessions, raises its OSPF links to the highest cost and
shuts its virtual routers down, so its peers move their traffic away while the sessions and
adjacencies stay up, and another router takes the virtual addresses. The run takes the next
router only once the rebooted one has its sessions back. The examples upgrade two routers, `r1`
and `r2`, of the cluster `edge`.

In short:

```sh
chalkctl validate
chalkctl upgrade r1 --secrets=edge.age
chalkctl status r1
chalkctl upgrade --secrets=edge.age
```

[Upgrade nodes](https://chalkos.dev/operate/upgrade/) describes `chalkctl upgrade` for any chalkos
node: naming the new image, signing it for Secure Boot, `--until`, `--resume` and going back with
`--rollback`. This page covers what a router adds to it.

## Before you begin

You need:

- the new router image, built or pulled, and named in the cluster files as
  [Upgrade nodes](https://chalkos.dev/operate/upgrade/#name-the-new-image-in-the-cluster-files)
  describes;
- the secrets file `edge.age`, or an admin client file, so that the run delivers each router's
  config with the image;
- every router's BGP sessions up. `chalkctl status <node>` lists a router's sessions under
  `bgp:`; run it for each router. A session in any state but `Established` marks the block as a
  problem;
- every route that a router carries also carried by another router. The gate before a reboot
  checks the other router's sessions, not its routes, so compare the routers' routes yourself, such
  as with `chalkctl router routes --node r1` and `--node r2`. A route that only the rebooting
  router carries is gone while it reboots.
- every virtual router of a router also run by another router of its link, with the same
  addresses. The gate checks that another router runs each virtual router as `Backup`, with the
  same ID and family and at least one of its addresses, so gateways of different LANs may have the
  same ID. It does not check that all addresses are the same, so compare the routers' virtual
  routers with `chalkctl node diag r1 vrrp` and `chalkctl node diag r2 vrrp`, which print their
  addresses. A virtual address that only the rebooting router holds is gone from the start of the
  hold until the run's `bgp-restore` ends it.

  While a router of the cluster still runs an image whose facts lack the addresses, the gate
  compares the ID and family alone. Until all routers are upgraded, make sure yourself that each
  gateway has a backup on its own LAN if LANs use the same ID.

With BGP turned off in the image, `chalkos.router.bgp.enable = false`, the routers have nothing to
hold, and they upgrade as any chalkos node does.

## What happens to each router

For each router, the run does this:

1. It stages the new image on the router.
2. Another router is ready to carry traffic. Its `peer-carries` hook answers OK while every
   session of its own is established, each OSPF neighbour it has is in state Full or 2-Way, each
   virtual router of its own is `Master` or `Backup`, and it announces no graceful shutdown
   itself, nor ends one whose reload failed. A session of a peer with `shutdown: true` does not
   count, as long as another session of the router is established, and one in the VRF of each
   virtual router it takes from the rebooting router. A VRF without BGP sessions, such as one with
   static routes alone, needs none. It also answers DENIED while the routers' facts show no other
   router that runs as `Backup` a virtual router the rebooting router is master of. The hook does
   not compare routes: it answers OK even when the other router lacks a route that only the
   rebooting router carries. With three or more routers, the run also asks every
   router that backs up a virtual router the rebooting router is master of, since any of them may
   take it over. While a router asked answers DENIED, the run asks again for up to 5 minutes, and
   then pauses.
3. The router shuts down its sessions gracefully. The `bgp-shutdown` hook adds
   `bgp graceful-shutdown` (RFC 8326) to each of its BGP instances. Its peers lower the preference
   of its paths and send their traffic elsewhere, while the sessions stay up. Each OSPF instance
   announces its links at the highest cost: `max-metric router-lsa administrative` (RFC 6987) in
   OSPFv2, and the cost 65535 of each interface in OSPFv3. Its neighbours route through it only while
   no other path is left.
   External routes the router announces, redistributed ones and its default route, keep their
   metric. In OSPFv3 the prefixes of its own interfaces, passive ones included, take the cost 65535.
   Each virtual router shuts down, so a master advertises priority 0 and another router of the
   link takes the virtual addresses at once.
4. The run activates the image and reboots the router. The reboot ends the graceful shutdown of
   BGP and OSPF. The virtual routers stay shut down.
5. The router's sessions come back. The `routing` hook, the ready gate, answers OK once every
   session is established, each OSPF neighbour the router has is in state Full or 2-Way and each
   virtual router that is not shut down is `Master` or `Backup`. A neighbour that OSPF has not met
   again yet does not hold it. A session of a peer with `shutdown: true` does not hold it either,
   as long as another session of the router is established, and one in the VRF of each of its
   virtual routers, as long as that VRF has BGP sessions. A VRF whose sessions are all shut down
   holds the gate, so the router does not take back a gateway without an upstream for its LAN.
6. The `bgp-restore` hook ends a graceful shutdown that the reboot did not clear, as after a run
   that stopped before the reboot, and starts the virtual routers again. A virtual router of a
   higher priority with `preempt` takes its addresses back now that the router routes. Until this
   step, `chalkctl status r1` heads the router's virtual routers with
   `vrrp: held for an upgrade since <time>`.
7. The run waits until the cluster has been healthy for 30 seconds, then takes the next router.

The other routers' sessions with the rebooting router may stay down for up to 15 minutes without
pausing the run, because the descriptor expects that degradation. The descriptor is in
`modules/router/orchestration.nix`, and [BGP on a
router](../how-it-works/bgp.md#routers-hold-bgp-around-a-reboot) explains the mechanism.

## Upgrade one router, then the rest

Check the config against the new image first, then upgrade one router:

```console
$ chalkctl validate
$ chalkctl upgrade r1 --secrets=edge.age
upgrading router-metal on metal to <new>: r1
r1: installing <new>
r1: config unchanged
r1: installed <new>, staged as .staged-chalkos_2.efi
r1: beforeReboot gate peer-carries on r2: OK "r2 carries the routes: 2 BGP sessions established, 14 prefixes received"
r1: beforeReboot action bgp-shutdown on r1: OK "r1 announces a graceful shutdown of its BGP sessions and shuts its virtual routers down"
r1: activated <new>, which boots next as chalkos_2+3.efi
r1: rebooting into <new>
r1: ready gate routing on r1: RETRY 5s "BGP sessions not established: fabric (eth1) Active"
r1: ready gate routing on r1: OK "2 BGP sessions established"
r1: runs <new>, found healthy
r1: afterReboot action bgp-restore on r1: OK "r1 ends its graceful shutdown"
upgraded 1 node to <new>
```

`<new>` stands for the new image's name. Check the router's sessions and routes:

```sh
chalkctl status r1
chalkctl router routes --node r1 --protocol bgp
```

Then run the command without a node for the rest. chalkctl lists the routers and asks before the
first change:

```sh
chalkctl upgrade --secrets=edge.age
```

The routers that already run the new image are skipped.

## Upgrade a lone router

A cluster of one router has no other router to carry the routes, so its `peer-carries` gate is
disruptive and the run refuses to start:

```console
$ chalkctl upgrade --secrets=edge.age
chalkctl: no other router carries the routes and virtual addresses while gw reboots; pass --allow-disruption to go ahead
```

Pass `--allow-disruption` to upgrade it anyway. Its routes are gone while it reboots, so pick a
maintenance window:

```sh
chalkctl upgrade --allow-disruption --secrets=edge.age
```

The router still shuts down its sessions gracefully before the reboot, so its peers move to other
paths where they have any.

## When the run pauses

Two waits pause the run rather than fail it:

- Before the reboot, when the `peer-carries` hook of a router the run asks does not answer OK within
  5 minutes, such as when `r2` has a session down. `r1` keeps its current image and is not shut down.
- At the ready gate, when the rebooted router's sessions stay down for 5 minutes, such as
  with an upstream peer that is down. The router keeps its new image, because its boot is
  healthy, and stays held. The run does not take the next router.

A pause at the ready gate prints the routing hook's answer:

```text
r1: ready gate routing on r1: RETRY 5s "BGP sessions not established: transit (203.0.113.254) Active"
run: paused: GateTimeout at a safe point (at r1's ready gate); resumes 30s after the cluster is healthy
```

Find the session that is down. The `VRF` column of the status's `bgp:` block names the session's
VRF; pass it as `vrf=<name>` to the diagnostics when it is not `default`:

```sh
chalkctl status r1
chalkctl node diag r1 bgp-summary vrf=internet
chalkctl node diag r1 bgp-neighbor peer=203.0.113.254 vrf=internet
```

Fix the cause, such as the upstream link. While the original command still runs, it holds the run
lock and asks the ready gate again on its own once the cluster's health has settled, so leave it
running. A pause longer than `--max-pause`, 30 minutes unless set, stops the command with the run
still paused, and chalkctl prints the command that continues it. Only after the original command
has stopped, continue the run. It asks the ready gate again, without another reboot:

```sh
chalkctl upgrade --resume --secrets=edge.age
```

[Runs and the run lock](https://chalkos.dev/operate/runs/#what-does-a-paused-run-do) describes the
run record of a paused run and what Ctrl-C does.

## Upgrade the edge before the fabric

A router cluster at the edge, such as the [home lab's](../guides/home-lab.md) `edge`, routes for
the machines behind it, such as chalkos-k8s's Kubernetes nodes. Those machines are clusters of
their own, each in its own cluster files. A change that reaches all of them, such as a new chalkos
release, goes to the edge first:

```sh
chalkctl upgrade --cluster edge --secrets=edge.age
```

Then upgrade the clusters behind it, each with its own cluster files and secrets.

## If it fails

### The run refuses to start on a degraded cluster

A session that was established once and is down now degrades the cluster, and a run starts only
on a healthy one. Bring the session up, or pass `--allow-degraded="<reason>"` to start anyway.

### A router rolls back

Its new image did not boot healthy, as can happen on any chalkos node. Its BGP sessions are not
part of its boot's health. [Upgrade nodes](https://chalkos.dev/operate/upgrade/#if-it-fails)
describes what to do.

### A router's virtual routers stay shut down after an abandoned run

The VRRP hold lives in `/var/lib/router/vrrp-hold`, which every reboot keeps, and only the run's
`bgp-restore` removes it. A run that stops after the router's `bgp-shutdown` and is never resumed
leaves the hold behind, so the router's virtual routers stay shut down through every later reboot,
and the other router of the link keeps the virtual addresses.

`bgp-shutdown` records the boot ID and the time in the hold. The status marks the hold as a
problem once the router has booted again since then and its `routing` hook, the ready gate, would
pass. A run that still holds the router ends the hold right after that gate, so by then the hold is
most likely left behind. The router cannot see the run itself, so the line asks the operator to
check that no upgrade run is under way before releasing it:

```console
$ chalkctl status r1
r1: 1 problem: vrrp: held since 2026-12-12T09:30:00Z though r1 rebooted and routes; if no upgrade run is under way release it with chalkctl router release-hold --node r1
...
vrrp: held since 2026-12-12T09:30:00Z though r1 rebooted and routes; if no upgrade run is under way release it with chalkctl router release-hold --node r1
  INTERFACE  VRID  FAMILY  STATE                   PRIORITY
  lan0       1     ipv4    Initialize (shut down)  200
  lan0       1     ipv6    Initialize (shut down)  200
```

Before the reboot, or while the router's sessions are still down, the line reads
`vrrp: held for an upgrade since 2026-12-12T09:30:00Z`, which the status does not count as a
problem, because the run may still be under way.

When a session of the router belongs to a peer with `shutdown: true`, the line names it instead:
`release-hold` counts it as down, so bring the session up with `shutdown: false`, or check the
upstream of the gateway the hold keeps and release the hold with `--force`.

A hold that a chalkos-router 0.13.0 image wrote holds no boot ID or time. The status shows it as
`vrrp: held for an upgrade` and never marks it as a problem. After an upgrade from 0.13.0, check the
line by hand: once the router routes and no run is under way, the hold is left behind. `chalkctl
router release-hold` removes it like any other.

When the run is not coming back, release the hold. Resuming the run with `--resume` also ends
it, at the router's `bgp-restore`.

```console
$ chalkctl router release-hold --node r1
hook    release-hold on r1                                  OK
r1 released its hold: it announces no graceful shutdown, and its virtual routers run again
```

The `release-hold` hook does what `bgp-restore` does: it removes the hold and the marker of a
graceful shutdown, reloads `frr.service` and so starts the virtual routers again. A virtual router
of a higher priority with `preempt` takes its addresses back. On a router with nothing to release,
the hook answers `r1 holds nothing` and reloads nothing.

Like the run, the hook releases the hold only once the router routes, so a router of a higher
priority does not take the virtual addresses back while its sessions are down. Unlike the run,
it counts the session of a peer with `shutdown: true` as down too. Until then it answers DENIED
`PEER_DOWN` and names what is down:

```text
r1 does not route yet, so its virtual routers stay held: BGP sessions not established: transit (203.0.113.254) Active; release it anyway with force
```

Bring the sessions up, or pass `--force` to release the hold anyway, as when an upstream stays
down and the LAN needs this router as its gateway now:

```sh
chalkctl router release-hold --node r1 --force
```

It needs an operator client file or the secrets file. chalkctl takes the cluster's run lock for it,
as for any operation that changes a node, so it does not run while another chalkctl command holds
the lock. Run it only for an abandoned run: before the reboot, it also ends the graceful shutdown
that the run's reboot relies on.

A cluster that the chalkos controller manages takes the same operation as an Operation:

```yaml
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Operation
metadata: {name: r1-release-hold, namespace: chalkos}
spec:
  clusterRef: {name: edge}
  run:
    operation: router/release-hold
    args: {node: r1}   # force: true releases it while the router does not route
    outputs:
      released: {status: {}}
```

The controller writes the hook's message to the Operation's `status.outputs.released.value`.

A failed reload while the hold ends, as when `frr.service` refuses the reload, leaves
`/run/router/bgp-shutdown.restoring` behind, and FRR may still hold the sessions and the virtual
routers. The status shows it as a problem until a reload succeeds:

```text
hold: the reload of frr.service that ends it failed; release it with chalkctl router release-hold --node r1
```

Fix what makes the reload fail, which `chalkctl logs r1 --unit=frr.service` shows, then run
`chalkctl router release-hold --node r1`, which reloads again.

### Peers keep sending traffic to the rebooting router

A peer that does not act on the graceful shutdown community, `GRACEFUL_SHUTDOWN` (65535:0), keeps
preferring the router's paths until the sessions go down. Configure the peer to lower the
preference of paths that carry it, as RFC 8326 recommends.

## Related pages

- [Route with BGP](../configure/bgp.md) configures the sessions the upgrade holds.
- [Operations and diagnostics](../reference/operations.md) lists `chalkctl router routes`,
  `chalkctl router release-hold` and the BGP diagnostics.
- [`chalkctl upgrade`](https://chalkos.dev/reference/cli/chalkctl_upgrade/) lists every flag.
