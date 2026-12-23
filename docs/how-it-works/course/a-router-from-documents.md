---
title: "A router from documents"
description: "Chapter 1 of the course: what the router flavor puts on each extension point of chalkos, and why chalkd runs no router code"
---

# A router from documents

Chapter 1 of [the course](../index.md#the-course). It takes about 40 minutes: 15 for this page
and 25 for its readings. The homework is optional.

## The problem

A Linux router is an assembly of programs, and each one has a config language of its own.
nftables filters, systemd-networkd makes the devices, FRR speaks BGP, OSPF and VRRP, Kea leases
addresses, Unbound resolves names and Jool translates between the address families. A change to
one of them often needs a change to another. A time server that listens on a new address answers
no one until the firewall accepts its port.

The operator of a chalkos router writes none of these configs. The node's config is a list of
documents, and this list makes a LAN router that serves time:

```yaml title="examples/time-server.yaml"
--8<-- "examples/time-server.yaml"
```

The `TimeServer` document becomes four lines of chrony's config and two rules of the firewall,
and chrony restarts once the firewall has reloaded.

chalkos does this, and yet its programs do not change. The chalkd of a router image is the chalkd
of a Kubernetes image, and `go list -deps ./cmd/chalkd` in chalkos names no package of
chalkos-router, of FRR or of nftables. The router therefore has to enter through the extension
points that
[Extension points and flavors](https://chalkos.dev/how-it-works/course/extension-points-and-flavors/),
the last chapter of the chalkos course, lists, and through nothing else.

This chapter takes the same ring of points and fills it in: what chalkos-router puts on each
point, which file puts it there, and which points it leaves empty. The other six chapters each
follow one mechanism through these files.

## The picture

Six ideas carry the chapter.

- The flavor is a directory of NixOS modules and three Go programs. An image lists
  `chalkos-router.nixosModules.router` among its modules, and `modules/router/default.nix` names
  the flavor `router` and imports the other modules. `chalkos-router`, `chalkos-router-frr` and
  `chalkos-router-hooks` are the programs that the modules put into the image.
- The kernel and upstream software do the routing. The flavor's programs translate: a renderer
  writes the config of nftables, networkd, FRR, Kea, Unbound, Jool or chrony from the node's
  documents, and a unit loads it. No program of the flavor forwards a packet or speaks a routing
  protocol.
- The flavor has no agent. A router's state is in the kernel's tables and in FRR, so a hook reads
  FRR through `vtysh` and the kernel through netlink at the moment it is asked. The Kubernetes
  flavor differs here: its hooks ask a service of the flavor, as
  [the course on chalkos-k8s](https://k8s.chalkos.dev/how-it-works/#the-course) shows.
- A feature is a directory. `modules/router/ntp` holds the time server's kind, its output, its
  effect, its diagnostic and its tests. The modules are cut by feature and not by extension
  point. The hooks and the descriptor are the exception, with a file each.
- Features meet in shared outputs. A feature that opens a port adds its kinds to the inputs of
  `router-nftables`, and NixOS merges the lists. On an image with every feature the firewall's
  renderer reads 19 kinds, which the firewall and twelve other features name.
- An image option takes a feature out whole. A feature's module stands inside `lib.mkIf` of its
  option, such as `chalkos.router.ntp.enable`. An image that turns the option off has none of the
  feature's kinds, outputs, effects, units, diagnostics and software.

Choose a point to read what the flavor puts there and in which file. The file names are those of
`modules/router`, and `*` stands for the directory of a feature. A point with a dashed frame is
one that the flavor leaves empty. The bottom row holds the programs that the points name, and
the software they configure.

<figure class="course-figure" id="fig-anatomy">
--8<-- "docs/how-it-works/course/figures/anatomy-ring.svg"
<figcaption>The base of chalkos, its extension points, and what chalkos-router puts on each. A dotted frame groups the points one part of the base calls.</figcaption>
</figure>

<div class="course-explore" data-figure="fig-anatomy" markdown>

Kinds { data-part="kinds" data-lit="pipeline f-pipeline" }
:   `kinds.nix` declares `Router`, and the `kinds.nix` of each feature declares its own, such as
    `FirewallZone`, `BGPPeer` and `VRF`. An image with every feature has 24 kinds of the API
    group `router.chalkos.dev/v1alpha1`. Interfaces, addresses and static routes stay the base's
    `Network` and `NetDev` documents. A password or a private key is a reference to a `Secret`
    document of the base.

Rules and facts { data-part="rules" data-lit="kinds pipeline f-pipeline" }
:   The flavor declares no fact and no validator. `types.nix` holds the option types and CEL
    expressions that the kinds share, such as a list that names each address once. Most rules
    check one document or the documents of one kind. Some look up a document of another kind by
    its name, such as the `PrefixList` that a peer names. Some check a change: `BGP` keeps its
    AS number, and `Router` refuses a delivery that leaves a management interface without a
    `Network` document. What the documents mean together to the programs that read the files is
    left to the renderers, which [chapter 2](the-model-and-the-renderers.md) covers.

Outputs { data-part="outputs" data-lit="kinds prog-router daemons pipeline f-pipeline" }
:   A feature's `default.nix` declares the output of its service: `router-nftables`, `frr`,
    `kea`, `unbound`, `jool`, `chrony-server`, `conntrackd`, `dhcp-relay`, `router-shaper` and
    `router-probe`. `sysctl.nix` declares `router-sysctl`. Every renderer is
    `chalkos-router render <output>`. `networkd` is the base's output. `vrf/default.nix` replaces
    its renderer with `chalkos-router render networkd`, which links the base's renderer as a Go
    package and adds the units of VRFs, WireGuard interfaces and other devices. Seven outputs of
    the flavor have a check, such as `nft --check` for the firewall and chronyd for the time
    server.

Effects { data-part="effects" data-lit="outputs units pipeline f-pipeline" }
:   An effect reloads or restarts the unit that reads an output. `router-nftables` reloads
    `router-firewall.service`, `frr` reloads `frr.service`, and `chrony-server` restarts
    `chronyd.service`. `after` orders them. The firewall's effect waits for no other. The effects
    of FRR, NAT64, DHCP and the resolvers come after it and after networkd, so a port is open and
    an address is set before a service uses it. [Chapter 3](the-firewall.md) covers the order.

Units { data-part="units" data-lit="prog-router prog-frr daemons effects" }
:   `router-firewall.service` loads the ruleset, `router-vrf.service` removes the VRFs and
    other devices that no `.netdev` unit declares, and `frr.service` starts FRR's daemons, each
    a unit of its own from `modules/frr`. `router-nat64`, `router-dhcp`, `router-dhcp-relays` and
    `router-resolvers` bring their services to the rendered files. Four units watch until they
    are stopped, such as `router-probe`, which probes next hops. A unit of the flavor, such as
    `router-firewall`, starts from the sandbox `chalkosLib.sandbox.hardened` and adds the
    capabilities it needs. `systemd.services.<unit>.chalkos.kinds` gives `frr.service` and
    `systemd-networkd.service` the secrets of their kinds as credentials.

Hooks { data-part="hooks" data-lit="prog-hooks daemons chalkd f-hooks descriptor" }
:   `hooks.nix` declares eight hooks, and `chalkos-router-hooks` serves them all. `facts`,
    `status`, `routes`, `routing` and `peer-carries` read, and need the role `reader`.
    `bgp-shutdown`, `bgp-restore` and `release-hold` write, and need `operator`. The program's
    flags tell it what the image carries, such as `-vtysh` on an image with FRR. A hook runs in
    the sandbox `chalkosLib.sandbox.hardened`, with netlink and FRR's group `frrvty` added.
    [Chapter 7](upgrades-that-hold-routing.md) follows the hooks through an upgrade.

Delivery check { data-part="delivery-check" data-lit="rules outputs" }
:   None: `chalkos.nodeHooks.deliveryCheck` stays `null`. The flavor has no materials that a
    check could compare with the node. What a router cannot run, the rules and the renderers
    refuse before chalkd stores a config.

Boot health { data-part="health" data-lit="descriptor hooks" }
:   Nothing: `chalkos.upgrade.healthUnits` is empty, and the descriptor's `health.node` names no
    hook. A boot is healthy when the base's checks pass. A BGP session that stays down, as with a
    dead upstream, must not roll a router back to its old image. It pauses the run at a gate of
    the descriptor instead.

Diagnostics { data-part="diagnostics" data-lit="daemons prog-router chalkd f-hooks" }
:   Thirteen on an image with every feature. `diagnostics.nix` declares `traceroute`, and
    `modules/frr/diagnostics.nix` seven that run `vtysh`, such as `bgp-summary` and
    `ospf-neighbors`. The features add `dhcp-leases`, `nat64-sessions`, `ntp-clients`,
    `wireguard` and `shaper`. Nine run an upstream tool as it is, and four run
    `chalkos-router diag`.

Status { data-part="status" data-lit="hooks prog-hooks descriptor chalkd f-hooks" }
:   The descriptor's `status.hook`, in `hooks.nix`, names the hook `status`. Its facts are the
    router's section of `chalkctl status`, such as the BGP sessions, the virtual routers, the
    NAT64 instances and the DHCP servers. The hook's sandbox is wider than the others', because
    it enters the namespaces of Jool's instances. The flavor declares no certificate and no
    status column.

Orchestration descriptor { data-part="descriptor" data-lit="engine f-read hooks" }
:   `orchestration.nix` sets the upgrade's part of `chalkos.orchestration`: one role, `member`,
    an order of one router at a time, the cluster's health from the routers' facts, and three
    phases. Before a reboot the gate `peer-carries` asks another router, and the action
    `bgp-shutdown` moves the traffic away. The whole module stands inside
    `lib.mkIf config.chalkos.router.bgp.enable`, so an image without FRR has none of it.
    [Chapter 7](upgrades-that-hold-routing.md) reads the descriptor.

Operations and rotations { data-part="operations" data-lit="descriptor hooks engine f-read" }
:   `hooks.nix` declares two operations under the command name `router`.
    `chalkctl router routes` lists a router's routes from the kernel, BGP and OSPF, as three
    calls of the hook `routes`. `chalkctl router release-hold` ends the hold that an abandoned
    upgrade left on a router. The flavor declares no rotation, because it has no material to
    rotate.

Materials { data-part="materials" data-lit="kinds units" }
:   None: `chalkos.secrets` declares no material, no leaf and no grant. A BGP password, an OSPF
    key and a WireGuard key are values of the base's `Secret` documents, which are part of the
    node's config. chalkd hands them to `frr.service` and `systemd-networkd.service` as
    credentials, and no output holds one.

Tests { data-part="tests" data-lit="kinds rules outputs descriptor hooks" }
:   `default.nix` makes a config test of each file in `examples` and compares every output with
    the golden files of `modules/router/tests`. `refusal-tests.nix` turns each case of a
    feature's `tests/refusals.json` into a test of its own. `orchestration.nix` declares the
    simulation `router-holds` over the scenarios of `sim/scenarios`. An image with every feature
    has more than 200 tests, which `nix flake check` runs. `tests/hooks.json` and
    `tests/orchestration.json` are golden files too: the image's hook table and its descriptor.

chalkctl plugin { data-part="plugin" data-lit="engine descriptor operations" }
:   None. chalkctl reads the descriptor from the images that the cluster files name, so
    `chalkctl upgrade` and `chalkctl router` need no code of the flavor.

chalkos-router { data-part="prog-router" data-lit="outputs units diagnostics daemons" }
:   `cmd/chalkos-router` is one program with a subcommand for each job: `render` for every
    output, `check` for two of them, `firewall load`, `vrf prune`, `nat64 apply`, the watchers
    and `diag`. A renderer reads the node's documents on standard input and writes into `$OUT`.
    The program imports chalkos's Go packages, such as `pkg/outputs/render` and `pkg/refusals`.
    chalkos imports none of the router's.

chalkos-router-frr { data-part="prog-frr" data-lit="units daemons materials" }
:   `cmd/chalkos-router-frr` belongs to `modules/frr`. `fill` writes the config that FRR's
    daemons load, from the rendered `frr.conf` and the passwords among the unit's credentials.
    `reload` applies a changed config through `vtysh` without a restart, so the sessions that
    the change leaves alone stay up. [Chapter 4](routing-with-frr.md) covers both.

chalkos-router-hooks { data-part="prog-hooks" data-lit="hooks status daemons chalkd f-hooks" }
:   `cmd/chalkos-router-hooks` serves every hook with chalkos's `pkg/hook`. chalkd starts it in
    a transient unit for one call. It asks FRR through `vtysh`, the kernel through netlink and
    systemd through `systemctl`, and keeps nothing in memory between two calls. What outlives a
    call is two files, the shutdown marker in `/run/router` and the VRRP hold in
    `/var/lib/router`, which `chalkos-router-frr fill` reads.

Upstream software { data-part="daemons" data-lit="outputs units prog-router prog-frr" }
:   nftables, systemd-networkd, FRR, Kea, Unbound, Jool or TAYGA, chrony, conntrackd and
    dnsmasq. Each takes its config from an output and keeps its own state. The flavor builds FRR
    and Kea itself: FRR without Python, SNMP, Lua and watchfrr, and Kea from source.

Engine { data-part="engine" data-lit="f-read descriptor operations" }
:   The engine of chalkos, in chalkctl and the chalkos controller. It reads the descriptor and
    the hook table from the image's files and calls the hooks they name. What it means for a
    peer to carry a router's routes, only the flavor's expressions and hooks say.

chalkd { data-part="chalkd" data-lit="f-hooks hooks diagnostics status" }
:   The same program in every image. It reads the flavor's name, `router`, from a file of the
    image, runs a hook or a diagnostic when a caller with its role asks, and hands a granted unit
    its credentials.

Config pipeline { data-part="pipeline" data-lit="f-pipeline kinds rules outputs effects units" }
:   The part of chalkd that checks a delivery and applies it. It runs the schemas and rules of
    the kinds, then every renderer and check, before anything changes, and the effects after.
    `chalkos-config.service` renders the same outputs at boot, before the network starts.

</div>

### One feature, from its option to a node

The time server is the smallest feature that touches most points. The figure shows what
`modules/router/ntp` adds to an image, and what each addition does on the node `r1` with the
config from the top of this page. Step through it. Before the last step, predict what an image
without the feature still holds.

<figure class="course-figure" id="fig-feature">
--8<-- "docs/how-it-works/course/figures/anatomy-feature.svg"
<figcaption>The time server as one cut through the extension points: the image's side on the left, a node's side on the right.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-feature" markdown>

1. `ntp/default.nix` declares the option `chalkos.router.ntp.enable`, which is on by default,
   and puts everything else inside `lib.mkIf cfg.enable`. The other steps are lines of that one
   file.
   { data-lit="option" }
2. `chalkos.kinds = kinds` adds the kind `TimeServer` from `ntp/kinds.nix`. Its schema travels
   with the image, and chalkctl and chalkd check the document `ntp` against it. A rule of the
   kind refuses a `listen` address that is no unicast address.
   { data-lit="kind f-kind doc" data-set="doc=active" data-text="doc='accepted by the schema and the rules'" }
3. `chalkos.outputs.chrony-server` names the renderer `chalkos-router render chrony-server` and
   a check that lets chronyd parse the result. The renderer reads the `TimeServer`, `VRF` and
   `Network` documents and writes `server.conf`. It refuses a `listen` address that belongs to
   another VRF, which no rule of one kind can see.
   { data-lit="output f-output conf" data-set="conf=active" }
4. One line adds the kind to the inputs of `router-nftables`, an output that
   `firewall/default.nix` declares. The firewall's renderer now receives the `TimeServer`
   documents and writes a rule for each family: UDP port 123, from the ranges of `allow` to the
   addresses of `listen`.
   { data-lit="fw f-fw rules" data-set="rules=active" }
5. `chalkos.effects.chrony-server` restarts `chronyd.service` when the output has changed,
   because chronyd reads its config only when it starts. `after = [ "router-nftables" ]` puts the
   firewall's reload first, so the port is open before chrony answers on it.
   { data-lit="effect f-effect chronyd" data-text="chronyd='restarted, answers the clients of allow'" }
6. `chalkos.diagnostics.ntp-clients` lets `chalkctl node diag r1 ntp-clients` run
   `chalkos-router diag ntp-clients` on the node. A client file with the role `reader` is enough.
   { data-lit="diag f-diag answer" data-set="answer=active" }
7. `chalkos.tests` adds `time-server-refused` and `time-server-vrf`: two configs of `ntp/tests`
   and the refusals that the image must answer them with. They run in the image's checks.
   { data-lit="tests" }
8. An image sets `chalkos.router.ntp.enable = false`. Every line of the module is gone from it:
   the kind, the output, the firewall's input, the effect, the diagnostic and the tests.
   `chalkctl validate` refuses the document, because the image has no kind `TimeServer`. chronyd
   stays. The base runs it on every node, for the node's own clock.
   { data-lit="option" data-set="kind=absent f-kind=absent output=absent f-output=absent conf=absent fw=absent f-fw=absent rules=absent effect=absent f-effect=absent diag=absent f-diag=absent answer=absent tests=absent doc=refused" data-text="option=false doc='refused: the image has no such kind' chronyd='keeps the clock of the node, as on every node'" }

</div>

Not everything of the flavor sits on a point. `firewall/default.nix` turns off the firewall of
NixOS and lists the kernel modules the ruleset needs. `sysctl.nix` loads `nf_conntrack` before
the kernel settings apply. `container/default.nix` adapts the flavor to the container platform,
where no udev prepares a new device. `modules/frr` is a module of its own, `nixosModules.frr`,
which an image of another flavor imports to run FRR. chalkos-k8s does so for its BGP speaker.

## Read

These sections are the mechanism in full. Read them in this order.

1. [What a flavor is made of](https://chalkos.dev/build/write-a-flavor/#what-a-flavor-is-made-of)
   and
   [Extend a core output from a flavor](https://chalkos.dev/build/render-config/#extend-a-core-output-from-a-flavor),
   4 minutes, on the chalkos site. Look for the parts of a flavor that the router does not use,
   and for what a core output keeps when a flavor renders it.
2. The introduction of [How a router works](../overview.md) and
   [The flavor adds kinds, outputs and units](../overview.md#the-flavor-adds-kinds-outputs-and-units),
   7 minutes. Look for the units that run one instance for each VRF, and for the hooks that
   write.
3. [Image options](../../reference/image-options.md), down to the published images, 4 minutes.
   Look for the option that needs another one, and for the features that have none.
4. The introduction of [Operations and diagnostics](../../reference/operations.md) and
   [The router's own](../../reference/operations.md#the-routers-own), 5 minutes. Look for the
   diagnostics that need an operator, and why.
5. The introduction of [FRR for other flavors](../../reference/frr.md) and
   [Use it in an image](../../reference/frr.md#use-it-in-an-image), 3 minutes. Look for what an
   image of another flavor has to bring itself.
6. [Write the Router document](../../configure/set-up.md#write-the-router-document), 2 minutes.
   Look for what a router does without any document of the flavor.

## In the code

The flavor's main module imports one directory for each feature and names the flavor:

```nix title="modules/router/default.nix"
--8<-- "modules/router/default.nix:imports"

--8<-- "modules/router/default.nix:flavor"
```

A feature's module starts with its option. The kind is the first thing that depends on it:

```nix title="modules/router/ntp/default.nix"
--8<-- "modules/router/ntp/default.nix:option"
```

The same module puts the feature on three more points. The line in the middle is the only place
where the time server and the firewall meet in Nix:

```nix title="modules/router/ntp/default.nix"
--8<-- "modules/router/ntp/default.nix:points"
```

The hook program is a list of eight names. Each handler reads the router at the moment of its
call, and `hook.Reasons` names the reasons it may deny with:

```go title="pkg/hooks/hooks.go"
--8<-- "pkg/hooks/hooks.go:handlers"
```

Each point has a module in `modules/router` and Go code that answers for it:

| Extension point | Declared in | Answered by |
| --- | --- | --- |
| Kinds and rules | `kinds.nix`, `types.nix`, each feature's `kinds.nix` | the base, from the schemas and CEL |
| Outputs | each feature's `default.nix`, `sysctl.nix` | `cmd/chalkos-router`, `pkg/render`, `pkg/derive` |
| Effects and units | each feature's `default.nix`, `per-vrf.nix`, `modules/frr` | `cmd/chalkos-router`, `cmd/chalkos-router-frr`, `pkg/firewall`, `pkg/vrf`, `pkg/services`, `pkg/nat64`, `pkg/probe`, `pkg/shaper` |
| Hooks and status | `hooks.nix` | `cmd/chalkos-router-hooks`, `pkg/hooks` |
| The descriptor | `orchestration.nix`, `hooks.nix` | `pkg/hooks`, through the hooks |
| Operations | `hooks.nix` | `pkg/hooks` |
| Diagnostics | `diagnostics.nix`, `modules/frr/diagnostics.nix`, the features' modules | upstream tools, and `chalkos-router diag` |
| Image options | each feature's `default.nix` | NixOS, at the image's evaluation |
| Tests | `default.nix`, `refusal-tests.nix`, `tests`, each feature's `tests`, `sim` | chalkos's test tools |

## Check yourself

Answer each question before you open it.

??? question "A contributor adds a feature: a new kind, and a daemon that listens on a port. Which files does the change touch, and which project needs a release?"

    A new directory in `modules/router` with `kinds.nix`, `default.nix` and `tests`, and one
    more import in `modules/router/default.nix`. The output needs a renderer: a subcommand of
    `cmd/chalkos-router`, its code in `pkg/render` and the kind's part of the model in
    `pkg/derive`. For the port, the feature adds its kind to the inputs of `router-nftables`,
    and the firewall's renderer learns the kind. Only chalkos-router needs a release. chalkd
    runs the renderer because the image's output names it, and chalkctl checks the documents
    against the image's schemas.

??? question "`ntp/default.nix` holds no nftables syntax. Where is the rule written that accepts NTP, and what happens to a router if the line that adds the kind to the inputs of `router-nftables` is removed?"

    In Go, with the time server's renderer: `timeServerOpenings` in `pkg/render/chrony.go`
    turns the model's time servers into openings, and `pkg/render/nftables.go` writes them as
    rules. A renderer receives the documents of its output's `inputs` and no others, so without
    the line the firewall's renderer never sees a `TimeServer`. chrony restarts with the new
    config, and the input chain, whose policy drops what no rule accepts, drops its clients'
    packets. The mistake does not reach a router: the test of `examples/time-server.yaml`
    compares the ruleset with its golden file and fails first.

??? question "After an upgrade, a router's only BGP session stays down because the upstream is dead. Does the router fall back to its old image?"

    No. The flavor adds nothing to the boot's health, neither a unit nor a hook, so the boot is
    healthy by the base's checks and the router keeps the new image. The run pauses at the gate
    `routing` of the phase `ready`, whose timeout is 5 minutes with `onTimeout = "pause"`. The
    comment in `orchestration.nix` gives the reason: a peer that stays down must pause the run
    and not roll the router back.

??? question "The flavor declares no materials. Where does the private key of a WireGuard interface come from, and which program on the node reads it?"

    From a `Secret` document of the node's config, which the `WireGuard` document names
    together with a key of it. `wireguard/default.nix` lists the WireGuard kinds in
    `systemd.services.systemd-networkd.chalkos.kinds`, so chalkd gives networkd the Secrets as
    credentials. The rendered `.netdev` refers to the credential and holds no key. networkd reads
    it, and no program of the flavor does.

## Homework

Each exercise stands alone and needs a checkout of chalkos-router and Nix. The second and third
also use jq. None needs a virtual machine, and none builds anything. The first evaluation of the
image takes a few minutes, because Nix fetches chalkos and nixpkgs.

### Observe: what the image declares

About 10 minutes. `router-kvm` is an image of this repository with the base and every feature of
the flavor. Write down, before you run anything, which names you expect in each list and which
of them the base declares. Then evaluate the options:

```sh
for option in kinds facts outputs effects hooks diagnostics; do
  nix eval --json .#nixosConfigurations.router-kvm.config.chalkos.$option \
    --apply builtins.attrNames
done
```

??? success "What the options hold"

    ```text
    ["AddressSet","BGP","BGPPeer","CommunityList","ConntrackSync","DHCPRelay","DHCPSubnet","Endpoint","FirewallPolicy","FirewallZone","Host","Mirror","NAT64","NATRule","NextHop","OSPF","PolicyRoute","PrefixList","Registry","Resolver","Router","RoutingPolicy","Secret","Shaper","SystemDisk","TimeServer","TimeSync","VRF","VRRP","Volume","WireGuard","WireGuardPeer"]
    ["disks","fallback","materials","recorded"]
    ["chrony","chrony-server","conntrackd","dhcp-relay","frr","jool","kea","networkd","router-nftables","router-probe","router-shaper","router-sysctl","unbound"]
    ["chrony","chrony-dhcp","chrony-server","conntrackd","dhcp","dhcp-relay","frr","links","nat64","networkd","resolvers","router-nftables","router-probe","router-shaper","router-sysctl","router-vrrp-track","unbound","unbound-start","vrf"]
    ["bgp-restore","bgp-shutdown","facts","peer-carries","release-hold","routes","routing","status"]
    ["addresses","bfd-peers","bgp-neighbor","bgp-route","bgp-summary","dhcp-leases","dns-query","ip-rules","links","nat64-sessions","neighbours","nft-ruleset","ntp-clients","ospf-neighbors","ospf6-neighbors","ping","route-get","routes","shaper","tcp-connect","traceroute","vrrp","wireguard"]
    ```

    Of the 32 kinds, 24 are the flavor's, and the other eight are the base's. All four facts are
    the base's. The outputs `chrony` and `networkd` are the base's, and the flavor renders
    `networkd` itself. Four effects are the base's: `chrony`, `chrony-dhcp`, `links` and
    `networkd`. Every hook is the flavor's, because the base has none. Thirteen of the 23
    diagnostics are the flavor's, and the other ten are the base's.

### Read: the hook table as chalkd reads it

About 15 minutes. The image's build writes the hook table as JSON, and the repository keeps a
copy as a golden file, with `<store>` in place of each store path. Read three views of it:

```sh
jq -c '.hooks | map_values(.role)' modules/router/tests/hooks.json
jq -c '.hooks.routing.program' modules/router/tests/hooks.json
jq -c '.hooks | map_values(.sandbox
  | {CapabilityBoundingSet, SupplementaryGroups, RestrictNamespaces, ReadWritePaths}
  | with_entries(select(.value != null)))' modules/router/tests/hooks.json
```

Then open `modules/router/hooks.nix` and the comment at the top of
`cmd/chalkos-router-hooks/main.go`, and answer:

1. Which flags would an image without NAT64 and without DHCP lose, and what would its status
   show less?
2. Which three hooks may write, and where?
3. Which hook has capabilities, and what does it need them for?

??? success "Answers"

    ```text
    {"bgp-restore":"operator","bgp-shutdown":"operator","facts":"reader","peer-carries":"reader","release-hold":"operator","routes":"reader","routing":"reader","status":"reader"}
    ["<store>/bin/chalkos-router-hooks","-systemctl","<store>/bin/systemctl","-marker","/run/router/bgp-shutdown","-networkctl","<store>/bin/networkctl","-vtysh","<store>/bin/vtysh","-ospf","-vrrp","-vrrp-hold","/var/lib/router/vrrp-hold","-jool","<store>/bin/jool","-nsenter","<store>/bin/nsenter","-nat64-dir","/run/chalkos/outputs/jool","-kea-dir","/run/chalkos/outputs/kea","-relay-dir","/run/chalkos/outputs/dhcp-relay"]
    {"bgp-restore":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true,"ReadWritePaths":["/run/router","/var/lib/router"]},"bgp-shutdown":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true,"ReadWritePaths":["/run/router","/var/lib/router"]},"facts":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true},"peer-carries":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true},"release-hold":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true,"ReadWritePaths":["/run/router","/var/lib/router"]},"routes":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true},"routing":{"CapabilityBoundingSet":[""],"SupplementaryGroups":["frrvty"],"RestrictNamespaces":true},"status":{"CapabilityBoundingSet":["CAP_SYS_ADMIN","CAP_NET_ADMIN"],"SupplementaryGroups":["frrvty","kea"],"RestrictNamespaces":"net"}}
    ```

    1. `-jool`, `-nsenter` and `-nat64-dir` come with NAT64, and `-kea-dir` with DHCP. Without
       them the status has no NAT64 block and shows no DHCP servers. `hooks.nix` builds the list
       from the image's options, so the program never looks for software that the image lacks.
    2. `bgp-shutdown`, `bgp-restore` and `release-hold` write, in `/run/router` and
       `/var/lib/router`: the marker of the graceful shutdown and the VRRP hold. No other hook
       has a path to write to.
    3. `status`. It asks Jool about each NAT64 instance inside the instance's network namespace.
       Entering the namespace takes `CAP_SYS_ADMIN`, and reading Jool's statistics takes
       `CAP_NET_ADMIN`. It is also a member of the group `kea`, for the control sockets of the
       DHCP servers.

### Change: an image without FRR

About 15 minutes. `chalkos.router.bgp.enable` is the option with the widest reach. Predict what
an image loses with it at each point, the hooks and the descriptor included. Then let Nix compare
the image with a copy of it that sets the option to `false`. `extendModules` evaluates the copy,
and no file changes:

```sh
nix eval --json .#nixosConfigurations.router-kvm --apply '
  image:
  let
    without = image.extendModules { modules = [ { chalkos.router.bgp.enable = false; } ]; };
    lost =
      of: builtins.filter (name: !(of without.config ? ${name})) (builtins.attrNames (of image.config));
  in
  {
    kinds = lost (c: c.chalkos.kinds);
    outputs = lost (c: c.chalkos.outputs);
    effects = lost (c: c.chalkos.effects);
    hooks = lost (c: c.chalkos.hooks);
    diagnostics = lost (c: c.chalkos.diagnostics);
    units = lost (c: c.systemd.services);
    phases = lost (c: c.chalkos.orchestration.phases);
  }' | jq -c 'to_entries[] | {(.key): .value}'
```

??? success "What the image loses"

    ```text
    {"diagnostics":["bfd-peers","bgp-neighbor","bgp-route","bgp-summary","ospf-neighbors","ospf6-neighbors","vrrp"]}
    {"effects":["frr","router-vrrp-track"]}
    {"hooks":[]}
    {"kinds":["BGP","BGPPeer","CommunityList","OSPF","PrefixList","RoutingPolicy","VRRP"]}
    {"outputs":["frr"]}
    {"phases":["afterReboot","beforeReboot","ready"]}
    {"units":["frr","frr-bfdd","frr-bgpd","frr-mgmtd","frr-ospf6d","frr-ospfd","frr-staticd","frr-vrrpd","frr-zebra","router-vrrp-roles","router-vrrp-track"]}
    ```

    One line takes seven kinds, an output, two effects, seven diagnostics and eleven units out of
    the image. OSPF and VRRP go with BGP, because the same FRR runs all three. The three phases
    go too: `orchestration.nix` stands inside the same `lib.mkIf`, so nothing holds such a router
    around its reboot. The eight hooks stay, because `hooks.nix` declares them without a
    condition. Their program loses the flag `-vtysh`, and without it the hooks ask FRR nothing.

    Change `bgp` to `ntp` and run the command again. The lists then hold what the last step of
    the second figure removed: the kind `TimeServer`, the output and the effect `chrony-server`,
    and the diagnostic `ntp-clients`.

## Next

[Chapter 2](the-model-and-the-renderers.md) takes the left column of the first figure and follows
a node's documents into the model that every renderer builds, and to the report with which a
renderer refuses a delivery.
