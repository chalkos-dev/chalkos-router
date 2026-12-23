---
title: "Upgrades that hold routing"
description: "Chapter 7 of the course: how the descriptor and the hooks take a router out of its peers' paths around the reboot of an upgrade"
---

# Upgrades that hold routing

Chapter 7 of [the course](../index.md#the-course), and the last one. It takes about 45 minutes:
15 for this page and 30 for its readings. The homework is optional.

## The problem

[Upgrades, rollback and runs](https://chalkos.dev/how-it-works/course/upgrades-rollback-and-runs/),
a chapter of the chalkos course, ends with a run that takes a cluster's nodes to a new image, wave
by wave. The trial boot makes each node's step safe. On a router that is not enough, because the
reboot itself costs traffic:

- A BGP peer sends packets to a router that went down until its hold timer or BFD ends the session.
- The hosts of a LAN send to the gateway address of a VRRP master until a backup has missed about
  three advertisements.
- The router that should carry the traffic meanwhile may have a session down itself.

A rollback is the wrong answer to the opposite failure. A router whose upstream is dead after its
reboot runs a good image, and its old image would bring no session back.

chalkd runs no router code, and the engine in chalkctl holds no rule of any flavor. So the flavor
says what must hold around a reboot in its orchestration descriptor, which
[Extension points and flavors](https://chalkos.dev/how-it-works/course/extension-points-and-flavors/)
introduced, and its hooks ask FRR.

## The picture

- Every router has the role `member`, and `order` takes the members one at a time.
- Before a router goes down, a gate asks another router whether it carries the routes.
- The router then asks its peers to move away while its sessions are still up. This is the hold.
  It is two files and a reload of `frr.service`.
- The reboot ends the hold of BGP and OSPF. The hold of the virtual routers outlasts it.
- After the reboot, a gate waits until the router routes again. Sessions that stay down pause the
  run. They never roll the router back.
- An action ends the hold, also when the run stopped early.

<figure class="course-figure" id="fig-upgrade-pair">
--8<-- "docs/how-it-works/course/figures/upgrade-pair.svg"
<figcaption>The routers r1 and r2 of the cluster edge on the image router-1. The steps below
take r1 to router-2.</figcaption>
</figure>

Step through r1's wave. Before each step, say which router the peers and the hosts of the LAN send
their packets to.

<div class="course-steps" data-figure="fig-upgrade-pair" markdown>

1. The operator names the image `router-2` in the cluster files and runs `chalkctl upgrade`. The
   engine reads the descriptor and calls the hook `facts` on each router. Every session that was
   ever established is up, so the cluster is healthy. `order` makes two waves.
   { data-lit="run f-run" data-set="run=written" data-text="run-cmd=upgrade run-wave='waves: r1, then r2' run-phase='health: OK for 30s'" }
2. r1 stages the image. Nothing that runs changes.
   { data-set="r1=written" data-text="run-wave='wave 1: r1' run-phase='stage the image' r1-image='runs router-1, router-2 staged' r1-note='routes'" }
3. The phase `beforeReboot` starts with its gate. The engine runs `peer-carries` on r2 and passes
   it what the facts say: r1 goes away, r1 is master of `1 (ipv4) 192.0.2.1`, and r2 backs it up.
   r2 asks its own FRR. It announces no shutdown, its sessions are established and its virtual
   router runs, so it answers `OK`.
   { data-lit="r2 f-run f-up2" data-text="run-phase='phase: beforeReboot' run-step='gate: peer-carries' r2-note='asked: it carries the routes'" }
4. The action `bgp-shutdown` runs on r1. It writes the VRRP hold and the marker and reloads
   `frr.service`. BGP announces a graceful shutdown, so the peers prefer the paths through r2 while
   every session stays up. r1's virtual router shuts down, and r2 becomes master of the gateway.
   { data-lit="peers lan f-up2 f-lan2 r2" data-set="r1=staged" data-text="run-step='action: bgp-shutdown' r1-bgp='BGP: 2 sessions, graceful shutdown' r1-vrrp='virtual router 1: shut down' r1-marker='bgp-shutdown: written' r1-hold='vrrp-hold: written' r1-note='held: the peers move away' r2-vrrp='virtual router 1: Master' r2-note='carries the routes' peers-pref='prefer the paths through r2' up1-note='sessions up, no traffic' lan1-note='no traffic' lan2-note='traffic of the hosts' lan-gw='the gateway 192.0.2.1 is on r2'" }
5. r1 activates the image and reboots. Its sessions end, and its peers have moved their traffic
   already. The marker is in `/run`, so it is gone. The hold is in `/var/lib/router` and stays.
   { data-lit="f-up2 f-lan2 r2" data-set="r1=trial" data-text="run-step='reboot' r1-image='boots router-2 on trial' r1-bgp='BGP: down' r1-marker='bgp-shutdown: gone with /run' r1-note='reboots' up1-note='sessions down'" }
6. r1 is up on `router-2`. FRR starts without the marker, so BGP announces its routes as the
   config says. The hold keeps the virtual router shut down. The `ready` gate `routing` runs on r1
   and answers `RETRY` every 5 seconds until each session is established. Then r1's boot is
   found healthy.
   { data-lit="peers f-up1 f-up2 f-lan2 r2" data-set="r1=trial" data-text="run-phase='phase: ready' run-step='gate: routing' r1-image='runs router-2' r1-bgp='BGP: 2 sessions established' r1-marker='bgp-shutdown: absent' r1-note='routes, still held' up1-note='routes and traffic' peers-pref='send traffic through r1 and r2'" }
7. The action `bgp-restore` runs on r1. It removes the hold and reloads `frr.service`, so the
   virtual router runs again. r1 has the higher priority and preempts, so it takes the gateway
   back, now that it has an upstream for the LAN.
   { data-lit="lan f-up1 f-lan1" data-set="r1=blessed" data-text="run-phase='phase: afterReboot' run-step='action: bgp-restore' r1-vrrp='virtual router 1: Master' r1-hold='vrrp-hold: removed' r1-note='routes' r2-vrrp='virtual router 1: Backup' r2-note='routes' lan1-note='traffic of the hosts' lan2-note='no traffic' lan-gw='the gateway 192.0.2.1 is on r1'" }
8. The cluster's health must hold for 30 seconds. Then r2 takes the same steps in the second
   wave, and its gate asks r1.
   { data-lit="run f-run r1 f-up1" data-set="r2=written" data-text="run-wave='wave 2: r2' run-phase='phase: beforeReboot' run-step='gate: peer-carries' r1-hold='vrrp-hold: absent' r1-note='asked: it carries the routes' r2-image='runs router-1, router-2 staged'" }

</div>

At no step do the hosts send to a router that is down, and neither do the peers that act on a
graceful shutdown. The chalkos controller runs the same descriptor when it updates a cluster.

### Play a pair's upgrade

The flavor's scenarios run the descriptor of the image on simulated routers. The model in
`sim/model.yaml` gives each router one session, which a boot takes down for 20 seconds. It
answers `peer-carries` with `DENIED` while the router asked is shut down or its session is down.
The model gives no messages, so each answer ends in `""`. `upgrade-one-at-a-time.yaml` upgrades
two routers:

<div class="course-trail" markdown>

```text
--8<-- "sim/scenarios/upgrade-one-at-a-time.golden"
```

</div>

The line `expected degradation` belongs to the phase `beforeReboot`. Its `expectDegraded` lets
the cluster's health fail for 15 minutes from the phase's start, because the sessions of the
rebooting router are down by plan.

### Play a gate that waits

`peer-down-waits.yaml` scripts r2's answers to the gate: `DENIED PEER_DOWN` twice, as while one of
r2's own sessions is down, then `OK`. The trail keeps one line for the repeated answer:

<div class="course-trail" markdown>

```text
--8<-- "sim/scenarios/peer-down-waits.golden"
```

</div>

While r2 denies, r1 has staged an image and done nothing else. It announces no shutdown, because
the action runs only after the gate. A gate that still denies after the phase's 5 minutes pauses
the run before r1's hold.

### The gate asks whoever takes over

```nix title="modules/router/orchestration.nix"
--8<-- "modules/router/orchestration.nix:gate"
```

`on.anyOf` picks one other router. Its arguments come from the routers' facts: `away` is the
target's name, `masters` are the gateways the target is master of, and `backups` are those each
other router runs as backup. A gateway reads `<vrid> (<family>) <address>`, so two LANs may use
one ID. The hook denies with `SHUT_DOWN` while the router it runs on announces a shutdown of its
own. It denies with `PEER_DOWN` while no router backs up one of the target's gateways, or while
one of its own sessions, OSPF adjacencies or virtual routers is down.

One router's answer is enough for a pair. With more than two routers, a second gate asks each
router that backs up one of the target's gateways, since any of them may take it over.

A cluster of one router has nobody to ask. The gate's `disruptive` condition then holds, and
chalkctl refuses the run before it changes anything. With `--allow-disruption` the gate passes
without its hook, and `bgp-shutdown` still runs.

### The hold is two files

`bgp-shutdown` writes `/var/lib/router/vrrp-hold`, on an image that runs VRRP, then
`/run/router/bgp-shutdown`, and reloads `frr.service`, the unit of
[Routing with FRR](routing-with-frr.md). The unit's fill reads both files each time it writes
FRR's config:

```go title="cmd/chalkos-router-frr/fill.go"
--8<-- "cmd/chalkos-router-frr/fill.go:hold"
```

`routing` is true while the marker exists. The first three cases move the traffic away while the
sessions and adjacencies stay up. The last case has no `routing`: it also applies with the hold
alone, which is all a reboot leaves. A router that boots therefore announces its routes at once
and takes no gateway back until `bgp-restore`. Without the hold, a master with a higher priority
would take the address while its sessions are still down.

### Sessions that stay down pause the run

```nix title="modules/router/orchestration.nix"
--8<-- "modules/router/orchestration.nix:ready"
```

No node health hook reads the sessions, so a boot with a dead upstream is found healthy and the
router keeps its new image. The gate `routing` answers `RETRY` instead. After 5 minutes the run
pauses at the gate, with the router still held, and asks again once the cluster's health has
settled. A pause longer than `--max-pause` stops the command, and `chalkctl upgrade --resume`
asks the gate again without another reboot.

The cluster's health is the facts of every router in one list:

```nix title="modules/router/orchestration.nix"
--8<-- "modules/router/orchestration.nix:health"
```

### What a stopped run leaves

`bgp-restore` is a `completion` action. The engine also runs it when the hold failed after
`bgp-shutdown` started, or when the run stops before the reboot is sent. A first Ctrl-C lets the
wave finish, so it leaves no router held.

A run that is never continued leaves the hold behind. That happens when the command is killed, or
when a paused run is not resumed. The virtual routers then stay shut down through every later
reboot. `chalkctl status` shows `vrrp: held for an upgrade since` with the time, and marks the line
as a problem once the router has rebooted and routes. `chalkctl router release-hold --node r1`
runs the hook `release-hold`, which does what `bgp-restore` does. It denies with `PEER_DOWN` while
the router does not route, unless `--force` is set.

## Read

Read these sections in this order. They take about 30 minutes. Each one comes with something to
look for.

1. [What happens to each router](../../operate/upgrade.md#what-happens-to-each-router),
   6 minutes. Look for what the gate does not compare, and what an operator checks instead.
2. [Routers hold BGP around a reboot](../bgp.md#routers-hold-bgp-around-a-reboot) and
   [The hooks read FRR's state](../bgp.md#the-hooks-read-frrs-state), 5 minutes. Look for the
   sessions that the cluster's health does not count.
3. [Upgrades hand the addresses over](../../configure/vrrp.md#upgrades-hand-the-addresses-over)
   and [Upgrades hold OSPF too](../../configure/ospf.md#upgrades-hold-ospf-too), 4 minutes. Look
   for the routes that keep their metric while a router is held.
4. [Upgrade a lone router](../../operate/upgrade.md#upgrade-a-lone-router) and
   [When the run pauses](../../operate/upgrade.md#when-the-run-pauses), 5 minutes. Look for what
   the command does while the run is paused, and when to use `--resume`.
5. [Pause at the ready gate](https://chalkos.dev/reference/orchestration/#pause-at-the-ready-gate),
   on the site of chalkos, 3 minutes. Look for what the run's record says while it is paused.
6. [A router's virtual routers stay shut down after an abandoned run](../../operate/upgrade.md#a-routers-virtual-routers-stay-shut-down-after-an-abandoned-run),
   7 minutes. Look for how the status tells an abandoned hold from one that a run still needs.

## In the code

| Mechanism | Code |
| --- | --- |
| Roles, order, health and phases of the descriptor, and the scenarios' test | `modules/router/orchestration.nix` |
| The hook table with each hook's role and sandbox, and the operation `release-hold` | `modules/router/hooks.nix` |
| The hook program that chalkd starts for each call | `cmd/chalkos-router-hooks/main.go` |
| The facts of a router: its sessions, its virtual routers and its gateways | `pkg/hooks/facts.go` |
| The gate `peer-carries` and the comparison of gateways | `pkg/hooks/peer.go` |
| The gate `routing` and what counts as routing | `pkg/hooks/routing.go`, `pkg/hooks/observe.go` |
| `bgp-shutdown`, `bgp-restore` and `release-hold` | `pkg/hooks/hold.go` |
| The marker, the VRRP hold and the file of an unfinished restore | `pkg/hooks/markers.go` |
| The status lines of a hold | `pkg/hooks/status.go` |
| The vtysh commands and the parsers of their answers | `pkg/frr/status` |
| The fill that changes FRR's config while a file exists | `cmd/chalkos-router-frr/fill.go` |
| The paths of the two files | `modules/router/bgp/default.nix`, `modules/router/vrrp/default.nix` |
| The model of the hooks and the scenarios | `sim/model.yaml`, `sim/scenarios` |
| The descriptor and the hook table as the image carries them | `modules/router/tests/orchestration.json`, `modules/router/tests/hooks.json` |

The hooks ask FRR through vtysh and the kernel through netlink at every call. No program of the
flavor keeps state between two calls, except the two files. A restore whose reload of FRR fails
leaves a third, `/run/router/bgp-shutdown.restoring`. The next `bgp-restore` or `release-hold`
finds it and reloads FRR again.

## Check yourself

Answer each question before you open it.

??? question "r2's session to its upstream is in state Active when r1's wave starts. What has changed on r1 five minutes later?"

    Only the staged image. r2's `peer-carries` answers `DENIED` with `PEER_DOWN`, and the engine
    asks again until the phase's timeout of 5 minutes. Then the run pauses before r1's hold. The
    action `bgp-shutdown` has not run, so r1 announces no shutdown and keeps its gateway. Once
    r2's session is up and the health has settled, the phase runs again.

??? question "r1 comes up on the new image, and its transit peer is dead. Which image does r1 run an hour later, and which router holds the gateway?"

    r1 runs the new image. Its boot is healthy, because no node health hook reads the sessions,
    so nothing rolls it back. The gate `routing` answers `RETRY`, and the run pauses at r1's
    ready gate after 5 minutes. `bgp-restore` has not run, so the VRRP hold keeps r1's virtual
    router shut down and r2 holds the gateway. After `--max-pause`, 30 minutes unless set, the
    command stops with the run still paused.

??? question "Why is the marker in `/run` and the VRRP hold in `/var/lib/router`?"

    The two holds must end at different times. The graceful shutdown of BGP and OSPF is of no
    use after the reboot: the sessions are new, and the peers may use the router as soon as it
    announces routes. So the marker is in a directory that a reboot clears. A virtual router
    must not run before the router has an upstream, or a master of a higher priority takes the
    gateway and has no route for the LAN's packets. So the hold outlasts the reboot, and only
    `bgp-restore` or `release-hold` removes it.

??? question "A cluster has three routers. r1 is master of a gateway, r3 is its backup, and r2 runs no virtual router. The first gate asks r2, which answers `OK`. Does r1 reboot?"

    Only if r3 answers `OK` too. With more than two routers, a second gate runs `peer-carries`
    on each router whose `backupOf` holds a gateway of r1's `masterOf`. That is r3. It denies
    while it has no established session in the VRF of the virtual router it takes over, so the
    LAN does not get a gateway without an upstream.

??? question "An operator runs `chalkctl router release-hold --node r1` while r1's run is paused at its ready gate. What does the hook answer?"

    It denies with `PEER_DOWN` and names what is down, as in
    `r1 does not route yet, so its virtual routers stay held`. The hook applies the test of the
    ready gate, and also counts a session that the config shuts down. `--force` skips the test.
    While the original command still runs, chalkctl does not get that far: the operation needs
    the cluster's run lock, which the run holds.

## Homework

Each exercise stands alone. They need a checkout of chalkos-router and Nix, and no virtual
machine. The first three use chalksim with the flavor's descriptor and hook table. Build it once,
from the root of the checkout. The first build takes a few minutes:

```sh
mkdir /tmp/course
nix build -o /tmp/course/chalksim .#nixosConfigurations.router-kvm.config.system.build.chalksim
/tmp/course/chalksim/bin/chalksim run sim/scenarios
```

The last command runs every scenario of the flavor and prints `PASS`.

### Observe: a gateway that needs an upstream

About 10 minutes. Read `sim/scenarios/gateway-needs-upstream.yaml`. It has four routers: r1 is
master of a gateway, r3 and r4 are backups, and r2 runs none. Write down, before you look: which
routers r1's gates ask, whose answer makes r1 wait, and whether r4 is asked. Then print r1's
hold from the scenario's trail:

```sh
grep '^r1: beforeReboot' sim/scenarios/gateway-needs-upstream.golden
```

??? success "The lines"

    ```text
    r1: beforeReboot gate peer-carries on r2: OK ""
    r1: beforeReboot gate peer-carries on r3: DENIED router/PEER_DOWN ""
    r1: beforeReboot gate peer-carries on r3: OK ""
    r1: beforeReboot action bgp-shutdown on r1: OK ""
    ```

    The first gate asks one other router, here r2. r2 takes over no gateway, so it answers
    `OK`. The second gate asks every router that backs up `10 (ipv4) 192.0.2.1`, which is r3. The
    model gives r3 no upstream for the first 121 seconds, so it denies until then. r4 backs up
    `10 (ipv4) 198.51.100.1`, the gateway of another LAN with the same ID. It is not in r1's
    `masterOf`, so no gate asks r4, although it has no upstream for a day.

### Change: abandon a run, then resume it

About 15 minutes. Kill the run's command at the moment r1's `bgp-shutdown` has answered. Predict
the last line of the trail, and whether r1 still announces a shutdown at the end. The commands
copy a scenario, replace its expectations and add `crash` to its run:

```sh
mkdir -p /tmp/course/abandon/scenarios
cp sim/model.yaml /tmp/course/abandon/
cp sim/scenarios/router.yaml sim/scenarios/upgrade-one-at-a-time.yaml \
  /tmp/course/abandon/scenarios/
sed -i -e '/^expect:/,$d' -e 's/^golden: .*/golden: abandon.golden/' \
  -e 's/image: router-2}/image: router-2, crash: hook bgp-shutdown on r1}/' \
  /tmp/course/abandon/scenarios/upgrade-one-at-a-time.yaml
cat >> /tmp/course/abandon/scenarios/upgrade-one-at-a-time.yaml <<'EOF'
expect:
  - state: {cluster: edge, expr: 'nodes.exists(n, n.name == "r1" && n.shutdown)'}
EOF
/tmp/course/chalksim/bin/chalksim run --update \
  /tmp/course/abandon/scenarios/upgrade-one-at-a-time.yaml
cat /tmp/course/abandon/scenarios/abandon.golden
```

??? success "The trail of the abandoned run"

    ```text
    wave 1: r1
    wave 2: r2
    cluster: health OK
    cluster: settle 30s: OK
    r1: installing router-2, which it pulls from registry.test/router-2
    r1: installed router-2, staged as chalkos_2.efi
    r1: beforeReboot gate peer-carries on r2: OK ""
    ```

    The command died before it wrote the action's answer, so the trail ends at the gate. The
    scenario passes, which means its `state` expectation holds: r1 announces a shutdown at the
    end. No engine is left to run the `completion` action. On a real router both files exist
    now, and the status reads `vrrp: held for an upgrade since` with the time.

Now resume the run ten minutes later. Predict whether `bgp-shutdown` runs a second time:

```sh
sed -i -e '/^expect:/,$d' \
  -e '/crash: hook/a\  - {name: again, cluster: edge, resume: upgrade, at: 10m}' \
  /tmp/course/abandon/scenarios/upgrade-one-at-a-time.yaml
/tmp/course/chalksim/bin/chalksim run --update \
  /tmp/course/abandon/scenarios/upgrade-one-at-a-time.yaml
sed -n '/== run again/,/bgp-restore on r1/p' /tmp/course/abandon/scenarios/abandon.golden
```

??? success "The resumed run, up to r1's release"

    ```text
    == run again
    wave 1: r1
    wave 2: r2
    cluster: health OK
    cluster: settle 30s: OK
    r1: router-2 is installed already
    r1: beforeReboot gate peer-carries on r2: OK ""
    r1: beforeReboot action bgp-shutdown on r1: OK ""
    r1: activated router-2, which boots next as chalkos_2+3.efi
    r1: rebooting into router-2
    r1: ready gate routing on r1: RETRY 5s ""
    r1: routing on r1 answered RETRY 5s:
    r1: expected degradation: facts.peers.all(p, p.established || p.shutdown || !p.everEstablished), 10s of 15m
    r1: ready gate routing on r1: OK ""
    r1: runs router-2, found healthy
    r1: afterReboot action bgp-restore on r1: OK ""
    ```

    The resumed run reads the nodes and takes the phase from its start. The image is staged
    already. The gate asks r2 again, and `bgp-shutdown` runs again, which is harmless: it writes
    the same two files and reloads. The hold ends at `bgp-restore`, as in a run that never
    stopped. That is why resuming a run ends its hold, and `release-hold` is for a run that is
    not coming back.

### Change: two routers in one wave

About 10 minutes. In `modules/router/orchestration.nix`, set `maxParallel = 2;` in the entry of
`order`. Predict whether both routers of a pair reboot at once. Then build chalksim again and run
the pair's scenario:

```sh
nix build -o /tmp/course/chalksim .#nixosConfigurations.router-kvm.config.system.build.chalksim
/tmp/course/chalksim/bin/chalksim run sim/scenarios/upgrade-one-at-a-time.yaml
```

??? success "The failure, without the rest of the golden file's diff"

    ```text
    --- FAIL: TestChalksim (0.04s)
        --- FAIL: TestChalksim/upgrade-one-at-a-time (0.04s)
            chalksim_test.go:66: scenario upgrade-one-at-a-time: invariant one-router-carries of cluster edge broke at +30s, after "hook bgp-shutdown on r2 for r2: OK"
            chalksim_test.go:66: expectation 0, waves of run upgrade : [[r1] [r2]]: stage upgrade planned [[r1 r2]]
            chalksim_test.go:66: expectation 1, called peer-carries on r2 for r1: OK before "reboot r1": "reboot r1" never happened
            …
            chalksim_test.go:66: expectation 5, run upgrade ends Succeeded: it ended Failed ()
            chalksim_test.go:66: golden …/sim/scenarios/upgrade-one-at-a-time.golden differs (-golden +trail):
                -wave 1: r1
                -wave 2: r2
                +wave 1: r1, r2
                …
                 r1: beforeReboot gate peer-carries on r2: OK ""
                 r1: beforeReboot action bgp-shutdown on r1: OK ""
                +r1: beforeReboot gate peer-carries on r2: DENIED router/SHUT_DOWN ""
                 r1: afterReboot action bgp-restore on r1: OK ""
                …
                +run Failed: r2: peer-carries on r2 denied it: router/SHUT_DOWN:
                +r1: peer-carries on r1 denied it: router/SHUT_DOWN:
    ```

    Neither router reboots. Both gates pass while neither router is held, and both routers
    announce a shutdown, which breaks the model's invariant `one-router-carries`. The engine asks
    a phase's gates again once an action ran. Each router now finds the other shut down and
    denies with `SHUT_DOWN`, which fails the hold. `bgp-restore` is a `completion` action, so it
    ends both shutdowns. Until then, every peer was asked to prefer another path and had none.
    Undo the change before you go on.

### Read: one address is enough

About 10 minutes. Read `uncovered` in `pkg/hooks/peer.go`. Answer before you run anything: r2 is
master of `1 (ipv4) 192.0.2.1` and `1 (ipv4) 192.0.2.9`. Another router backs up
`1 (ipv4) 192.0.2.9` and `1 (ipv4) 203.0.113.1`. Does `peer-carries` pass?

Check the answer with a case of your own. `TestVirtualRouters` in `pkg/hooks/hooks_test.go` ends
with a table of backups. Add this line to it, run the test, and read the answer in the failure:

```go
{[]any{"1 (ipv4) 192.0.2.9", "1 (ipv4) 203.0.113.1"}, "?"},
```

```sh
nix develop -c go test ./pkg/hooks -run TestVirtualRouters
```

??? success "The answer"

    ```text
    --- FAIL: TestVirtualRouters (0.01s)
        hooks_test.go:587: peer-carries with the backups [1 (ipv4) 192.0.2.9 1 (ipv4) 203.0.113.1] = result:RESULT_OK  message:"r1 carries the routes: 0 BGP sessions established, 0 prefixes received, 3 virtual routers running"  facts:{}
    ```

    The gate passes. A virtual router is covered once another router backs up one of its
    addresses, because the routers of a cluster get a change of the addresses one at a time. The
    comparison does not show that `192.0.2.1` has a backup. The operator's guide says to compare
    the routers' virtual routers before an upgrade for that reason.

To see a run on real routers, follow [Upgrade routers](../../operate/upgrade.md) on two routers
of one cluster. That needs virtual machines or hardware.

## Next

This chapter ends the course. Two deep dives go one level below a chapter:

- [Conntrack zones and marks in the kernel](conntrack-zones-and-marks-in-the-kernel.md) follows a
  connection's zone and mark through the kernel's hooks.
- [Routers in containers](routers-in-containers.md) covers what a router image runs differently
  as a container.

To go deeper from here:

- [Upgrade routers](../../operate/upgrade.md) is the operator's guide to a run.
- [Orchestration descriptor](https://chalkos.dev/reference/orchestration/) lists every element of
  a descriptor.
- [Upgrades behind quorum](https://k8s.chalkos.dev/how-it-works/course/upgrades-behind-quorum/),
  a chapter of the course on chalkos-k8s, shows the same phases on a flavor that guards a quorum
  where this one guards routes.
