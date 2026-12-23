---
title: "Routers in containers"
description: "A deep dive of the course: what a router image takes from its host when it runs as a container, what the flavor changes for that and what the container test proves"
---

# Routers in containers

A deep dive of [the course](../index.md#the-course), to read after
[chapter 1](a-router-from-documents.md). It takes about 35 minutes: 15 for this page and 20 for
its readings. The homework is optional.

## The problem

Chapter 1 showed one router on a machine of its own. A test of a routing change needs more than
one: two routers that share a gateway, their peers and a client behind them. As virtual
machines, each needs firmware, a disk and memory of its own. A container needs none of that,
and containerlab wires containers into a topology from one file.

A container is not a machine. It has no kernel of its own, no firmware, no boot loader, no udev
and no disk. A router lives closer to the kernel than most software. It loads a ruleset, creates
devices and sets kernel parameters, and its NAT64 translator is a kernel module.

This page divides the flavor along that line: what comes with the image, what the host has to
give and the three places where the flavor does something else in a container.

## The picture

Six ideas carry the mechanism:

- One module serves every platform. The flake builds `router-kvm`, `router-metal` and
  `router-container` from the same `nixosModules.router`. The platform is a property of the
  image. The flavor reads it in one module, `modules/router/container`, and in the default of
  one option.
- chalkos leaves out what a container cannot have. Its container platform builds no kernel, no
  initrd, no boot loader and no udev. The build gives two things: `image`, the directory that
  chalkctl checks configs against, and `stream`, a program that writes a runnable OCI image.
- The container's network namespace is the router. The kernel keeps a ruleset, the routes, the
  devices and the `net.*` settings for each network namespace. Everything the flavor sets in the
  kernel goes there, so the firewall, the routing and VRRP run unchanged on the host's kernel.
- Three things are not the namespace's own, and the flavor has one answer to each. A container
  loads no kernel module, so NAT64 runs TAYGA in place of Jool. A container runs no udev, so
  `router-links` prepares each new network device. The size of the connection table is the
  host's, so the `Router` kind refuses `conntrackMax`.
- A container node starts installed and never reboots. `chalkctl node state` writes what an
  install leaves on STATE, and the runtime mounts it. chalkd refuses the install, the upgrade and
  the reboot.
- A container router is for tests and labs. It has none of a node's Secure Boot, TPM, dm-verity
  or disk encryption.

### Layer by layer

The figure sets a virtual machine of `router-kvm` beside a container of `router-container`. The
rows are the same seven layers in both. Choose a layer to read what differs in it and why.

<figure class="course-figure" id="fig-layers">
--8<-- "docs/how-it-works/course/figures/container-layers.svg"
<figcaption>The seven layers of a router as a virtual machine, and where each one is when the router runs as a container. The dotted frame holds what the host gives.</figcaption>
</figure>

<div class="course-explore" data-figure="fig-layers" markdown>

The programs of the flavor { data-part="ct-user" data-lit="vm-user" }
:   Nothing differs here. Both images carry the same renderers, the same hooks, FRR, Kea, Unbound
    and nft, from the same modules. A node of either takes the same documents, apart from the
    refusals of the next entries. The container image has two more units, `router-links` and
    `router-tayga@`. These programs reach the kernel through netlink and sockets, and the kernel
    answers for the network namespace they run in.

NAT64 { data-part="ct-nat64" data-lit="vm-nat64" }
:   Jool is a kernel module, which the image of a machine loads at boot. A container has no
    kernel to load it into, so `chalkos.router.nat64.backend` is `tayga` on this platform, and
    the build refuses `jool`. TAYGA is a program. It translates through a TUN device in the
    NAT64's namespace, `nat64-<name>`. By itself it is stateless: it gives each IPv6 host an IPv4
    address of `198.18.0.0/16`. A source NAT in the same namespace, the table `ip nat64`,
    translates those addresses to the inner address of the NAT64's link or to `pool4`, and tracks
    the connections. Outside the namespace nothing changes: the same link, the same routes and
    the same firewall. The kind's rules follow the translator, so with TAYGA `pool4` holds one
    entry with the default ports and protocols. The diagnostic `nat64-sessions` and the
    instances in `chalkctl status` exist with Jool alone.

udev and router-links { data-part="ct-init" data-lit="vm-init" }
:   On a machine, udev does two things to a new network device before networkd brings it up. A
    rule of the flavor holds a virtual router's device down with `protodown on`, so no router
    answers for the virtual addresses until vrrpd makes one the master. A rule of systemd applies
    the device's keys of sysctl.d, such as `arp_ignore`. A container runs no udev.
    `router-links.service` listens to the kernel's announcements of devices and does both. It
    starts before networkd, and one gap stays: networkd may bring a new device up before
    `router-links` holds it down. Once vrrpd runs, it holds a backup's devices down itself.
    chalkos refuses `Link` documents on this platform, because udev applies those too.

Kernel settings { data-part="ct-sysctl" data-lit="vm-sysctl" }
:   The output `router-sysctl` renders keys below `net.` alone: forwarding, the multipath hash,
    the reverse-path filter and `arp_ignore`. The kernel keeps them for each network namespace,
    so they are the container's own. chalkos guards the rest. container-init leaves
    `/proc/sys/net` writable and makes the rest of `/proc/sys` read-only, and the build of a
    container image fails on a sysctl outside `net.*`. One key of the router is below `net.` and
    still the host's: `net.netfilter.nf_conntrack_max`, which `conntrackMax` sets. A container's
    network namespace cannot set it, so the `Router` kind refuses the field on this platform.

The kernel and its modules { data-part="host-kernel" data-lit="vm-kernel" }
:   The firewall, VRFs, a virtual router's devices, WireGuard and shaping are kernel code in both
    columns. The image of a machine brings that kernel and its modules. It lists the modules its
    rulesets use, so that the image's module check proves they exist. A container image has no
    kernel. Its features use what the host's kernel has, and a missing module is the host's to
    load. `chalkctl status` prints `module policy: not applicable (the node runs on its
    container host's kernel)`. The clock is the host's too: chrony serves time and never sets it.

Storage { data-part="host-storage" data-lit="vm-disk" }
:   A node on a machine has a disk: the store, which dm-verity checks, and the partitions STATE
    and VAR, which an install creates. A container has three mounts. The image is its read-only
    root. A directory of the host is `/state`, and `chalkctl node state` writes there what an
    install leaves on STATE: the node's key and certificate, the cluster's CAs, the config in its
    config slot and the installed marker. A volume is `/var`, where the leases and the journal
    survive a restart. The node's `SystemDisk` names `/dev/null` and encrypts nothing, so STATE
    is a plain directory of the host.

Boot and the runtime { data-part="host-runtime" data-lit="vm-boot" }
:   A machine boots through its firmware, systemd-boot, a signed UKI and the initrd, and chalkd
    changes that chain at an install, an upgrade and a rollback. A container has none of it. The
    runtime starts the image's entry point, and the second figure follows that start. chalkd
    refuses what needs the chain, with the reason `chalkos.dev/UNSUPPORTED_ON_PLATFORM`. A run
    that would reboot a container node stops before its hooks. The hooks that hold routing
    around a reboot, the subject of [chapter 7](upgrades-that-hold-routing.md), therefore never
    run here. What the runtime must grant is short: the capabilities `SYS_ADMIN` and
    `NET_ADMIN`, the device `/dev/net/tun` for TAYGA, and a cgroup namespace of the container's
    own.

</div>

### A container's start

The lab of `examples/containerlab` has two routers, `r1` and `r2`, and a `client`. The routers
share the gateway of an IPv6-only LAN over VRRP and run a NAT64 named `lan`. The figure follows
`r1` from a directory on the host to a healthy node.

<figure class="course-figure" id="fig-start">
--8<-- "docs/how-it-works/course/figures/container-start.svg"
<figcaption>What the host gives the container r1, and the order in which the parts of the container start.</figcaption>
</figure>

<div class="course-steps" data-figure="fig-start" markdown>

1. The node's state exists before any container does. `chalkctl node state r1 --out state/r1`
   reads the cluster files and the secrets file and writes an installed state. It reaches no
   node. Its `SystemDisk` must name no encryption, or the command refuses.
   { data-lit="chalkctl f-state state" data-set="state=written" data-text="state-note='an installed state' chalkctl-note='wrote the state of r1'" }
2. The runtime creates the container. It gets a network namespace with `eth0`, the image as a
   read-only root, `state/r1` at `/state`, a volume at `/var`, and a tmpfs at `/run` and `/tmp`.
   The runtime grants `SYS_ADMIN`, `NET_ADMIN` and `/dev/net/tun`. Then it starts the image's
   entry point, `chalkd container-init`.
   { data-lit="runtime f-run init state" data-set="init=trial state=active" data-text="run-note='started the container' init-note='runs as PID 1' state-note='mounted at /state'" }
3. container-init stops unless it is PID 1, `/state` holds an installed node and the container
   has a cgroup namespace of its own. It writes the node's machine ID to STATE once. It writes a
   new boot ID to `/run/chalkos/boot-id` at every start, because the kernel's boot ID is the
   host's.
   { data-lit="init state" data-text="init-note='checks /state and the cgroup'" }
4. It makes the container fit a node. `/sys` becomes read-only, which tells networkd that no
   udev runs. `/proc/sys` becomes read-only except for `net`. STATE and VAR become `noexec`, so
   programs run from the image alone. Then it replaces itself with the image's systemd. No shell
   runs at any point.
   { data-lit="init systemd" data-set="init=inactive systemd=active" data-text="init-note='replaced itself with systemd' systemd-note='runs as PID 1'" }
5. `chalkos-config.service` renders every output from the config on STATE before the network
   starts, as on a machine. For `r1` the outputs include `router-sysctl`, `router-nftables`,
   `networkd`, `frr` and `tayga`.
   { data-lit="state f-mount config" data-set="config=active" data-text="config-note='rendered tayga, frr and the rest'" }
6. Three units follow. `systemd-sysctl` applies the rendered `90-router.conf`. On this platform
   its condition is a writable `/proc/sys/net`. `router-firewall` loads the ruleset into the
   container's network namespace. `router-links` starts to listen for new devices, before
   networkd.
   { data-lit="sysctl firewall links kernel" data-set="sysctl=active firewall=active links=active" data-text="sysctl-note='applied the net.* keys' firewall-note='loaded the ruleset' links-note='listens for new devices'" }
7. networkd configures `eth1`, which containerlab adds after the start, and creates `vrrp6-1`,
   the device of the virtual router. The kernel announces the new device. `router-links` holds
   it down and applies its keys of sysctl.d.
   { data-lit="networkd links kernel" data-set="networkd=active" data-text="networkd-note='made vrrp6-1' links-note='holds vrrp6-1 down'" }
8. `router-nat64` makes the namespace `nat64-lan`, its link, TAYGA's TUN device and the source
   NAT. It starts `router-tayga@lan.service` in the namespace. A namespace inside the
   container's own takes `SYS_ADMIN`, and the device takes `/dev/net/tun`.
   { data-lit="nat64 kernel runtime" data-set="nat64=active" data-text="nat64-note='runs router-tayga@lan'" }
9. FRR starts after the firewall, networkd and the NAT64. vrrpd runs the virtual router with the
   priority 200, becomes the master and lets `vrrp6-1` up. On `r2`, with the priority 100, the
   device stays held down.
   { data-lit="frr networkd links" data-set="frr=active" data-text="frr-note='the master of the gateway' networkd-note='vrrp6-1 is up' links-note='listens for new devices'" }
10. chalkd starts once the config is rendered and the network target is reached. The runtime
    publishes its port 50000 at the address that the cluster files name. `chalkctl status r1`
    prints `r1: healthy` once every unit has started. From here the node takes a delivery like
    any router.
    { data-lit="chalkd f-api chalkctl" data-set="chalkd=active" data-text="chalkd-note='answers chalkctl' chalkctl-note='reads r1: healthy'" }

</div>

From step 5 on, the order is that of a router on a machine. Only `router-links` in step 6 and
the TAYGA unit in step 8 are the container's own.

## Read

Read these sections in this order. They take about 20 minutes. Each one comes with something to
look for.

1. [What runs differently in a container](../../operate/containers.md#what-runs-differently-in-a-container),
   2 minutes. Look for the difference that is chalkos's and not the flavor's.
2. [Before you begin](../../operate/containers.md#before-you-begin), 2 minutes. Look for the
   modules of each feature, and for why the page loads them by hand.
3. [NAT64 runs TAYGA](../../operate/containers.md#nat64-runs-tayga), 4 minutes. Look for the
   IPv4 addresses that a translated connection cannot reach, and for what a changed prefix does
   to a running translator.
4. [router-nat64 brings the instances to the rendered files](../nat64-and-dns.md#router-nat64-brings-the-instances-to-the-rendered-files),
   5 minutes. Look for the steps that both translators share, and for the one setting of the
   namespace that differs between them.
5. [A router boots with its firewall in place](../overview.md#a-router-boots-with-its-firewall-in-place),
   2 minutes. Look for the order of the units, and compare it with steps 5 to 9.
6. [Share the LAN's gateway](../../configure/vrrp.md#share-the-lans-gateway), 2 minutes. Look
   for the state in which a virtual router's device starts.
7. [Check that it worked](../../operate/containers.md#check-that-it-worked), 3 minutes. Look for
   the lines of `chalkctl status` that a machine's router does not print, and for what a stopped
   router does to the gateway.

## In the code

The flake names the platform, and nothing else differs between the three images:

```nix title="flake.nix"
--8<-- "flake.nix:images"
```

The refusal of `conntrackMax` is a rule that the module adds to the `Router` kind on the
container platform alone. `chalkctl validate` reports it before anything reaches a node:

```nix title="modules/router/container/default.nix"
--8<-- "modules/router/container/default.nix:conntrack"
```

`Prepare` is the whole of what `router-links` does to one device. `new` is false for a device
that existed when the unit started:

```go title="pkg/links/links.go"
--8<-- "pkg/links/links.go:prepare"
```

What a container router needs from its host is the argument list of one call in the container
test:

```go title="test/container/container_test.go"
--8<-- "test/container/container_test.go:create"
```

The test then states what a lab of containers proves. Every check reaches a node through
chalkctl:

```go title="test/container/container_test.go"
--8<-- "test/container/container_test.go:proves"
```

The parts of the mechanism, and the parts of chalkos they stand on:

| Part | Where |
| --- | --- |
| The three images of the flake | `flake.nix` |
| The refusal of `conntrackMax`, `router-links.service`, the image's tests | `modules/router/container/default.nix` |
| The translator's option, both outputs, `router-nat64` and `router-tayga@` | `modules/router/nat64/default.nix` |
| The rules of `pool4` with TAYGA | `modules/router/nat64/kinds.nix` |
| The udev rule that `router-links` stands in for | `modules/router/vrrp/default.nix` |
| `links watch`: `Watch` and `Prepare` | `pkg/links/links.go` |
| TAYGA's config and the source NAT | `pkg/render/tayga.go` |
| TAYGA's device, routes and unit | `pkg/nat64/tayga.go` |
| The refusals of the platform as image tests | `modules/router/container/tests/refusals.json` |
| The lab | `examples/containerlab` |
| The container test and its app | `test/container/container_test.go`, `nix/container-test.nix` |
| The platform's NixOS module and its OCI image | `modules/platforms/container.nix` and `container-image.nix` in chalkos |
| container-init and its mounts | `pkg/containerinit` in chalkos |
| What chalkd refuses on the platform | `pkg/chalkd/container.go` in chalkos |

Three kinds of test cover the container. The image's tests run in the Nix sandbox: four
refusals of the platform and the configs of the lab's three nodes, rendered and checked against
`router-container`. Go tests cover `Watch`, `Prepare` and the output `tayga`. The container test
needs Docker, so it is the flake app `container-test` and a job of its own in CI.

## Check yourself

Answer each question before you open it.

??? question "A config sets conntrackMax to 262144 in the Router of r1. Where does it stop, and how does the lab get a larger connection table?"

    It stops at `chalkctl validate`, on the workstation. The rule is part of the `Router` kind
    in the image `router-container`, and chalkctl checks each node's config against the schemas
    of its image. The message ends `leave it out and set it on the host`. The table belongs to
    the host's kernel, so `net.netfilter.nf_conntrack_max` is set on the host, for every
    container at once.

??? question "A lab host has Jool's module loaded. An image author sets chalkos.router.nat64.backend to jool for router-container, to test the translator of production. What happens?"

    The build fails with `chalkos.router.nat64.backend jool needs Jool's kernel module, which a
    container cannot load; set it to tayga on the container platform`. The translator is a
    choice of the image and not of the node. The option decides the kind's rules, the output,
    the units and the diagnostic at build time, and none of them looks at the host. A lab of
    containers therefore never runs Jool. The NAT64 of a production image is tested on virtual
    machines.

??? question "A NAT64 with two entries in pool4 runs in production on router-metal. An operator copies the config to a lab of router-container. Does it validate?"

    No. `chalkctl validate` prints `the pool has 2 entries, and TAYGA, this image's NAT64
    translator (chalkos.router.nat64.backend), takes one; give one prefix`. The two images
    carry different rules for the same kind, because the source NAT of TAYGA's namespace
    translates to one range of addresses. The same documents can be valid for one image and
    refused for another. A lab config that differs from production in such a field tests the
    rest of the config and not that field.

??? question "An operator wants to see the hooks that hold BGP around a reboot, and runs chalkctl upgrade on a lab of containers. What happens?"

    Nothing reaches a node. The image directory of a container image holds no raw disk image,
    so `chalkctl upgrade` stops first. A run that reboots would stop as well, before any hook:
    `r1 runs on the container platform, which cannot reboot: restart its container instead`.
    chalkd refuses both calls too. The hooks of an upgrade are tested with the simulations of
    [chapter 7](upgrades-that-hold-routing.md) and on virtual machines.

??? question "The container test passes on a contributor's laptop. What does that say about the kernel of router-kvm?"

    Nothing. The containers ran on the laptop's kernel, with its nf_tables, its macvlan and its
    TUN driver. The test proves that the flavor's programs, units and rulesets work on that
    kernel under two capabilities. The kernel of `router-kvm`, its modules and Jool are proved
    by the checks that boot the image: `vmChecks.dataplane` and the end-to-end test.

## Homework

The first three exercises need a checkout of chalkos-router and Nix, and no container. Run the
Go command in the development shell, which `nix develop` opens.

### Observe: one flavor, two images

About 10 minutes. The flake evaluates each image without building it. Before you run the
command, write down the six values you expect for `router-kvm` and for `router-container`: the
translator, the outputs named `jool` or `tayga`, whether the diagnostic `nat64-sessions` exists,
whether udev runs, whether `router-links` exists and whether the image has more or fewer tests.

```sh
nix eval --json .#nixosConfigurations --apply 'c: builtins.mapAttrs (_: i: with i.config; {
  translator = chalkos.router.nat64.backend;
  outputs = builtins.filter (o: builtins.elem o [ "jool" "tayga" ]) (builtins.attrNames chalkos.outputs);
  sessions = chalkos.diagnostics ? nat64-sessions;
  udev = services.udev.enable;
  links = systemd.services ? router-links;
  tests = builtins.length (builtins.attrNames chalkos.tests);
}) { inherit (c) router-kvm router-container; }'
```

Then ask the container image for Jool, and for a kernel setting outside `net.*`:

```sh
nix eval .#nixosConfigurations.router-container --apply 'c: (c.extendModules { modules = [
  { chalkos.router.nat64.backend = "jool"; }
]; }).config.system.build.toplevel.drvPath'
nix eval .#nixosConfigurations.router-container --apply 'c: (c.extendModules { modules = [
  { boot.kernel.sysctl."kernel.sysrq" = 1; }
]; }).config.system.build.toplevel.drvPath'
```

??? success "What the commands print"

    The first prints one line, shown here with line breaks:

    ```json
    {"router-container":{"links":true,"outputs":["tayga"],"sessions":false,"tests":7,
      "translator":"tayga","udev":false},
     "router-kvm":{"links":false,"outputs":["jool"],"sessions":true,"tests":245,
      "translator":"jool","udev":true}}
    ```

    The container image has 7 tests: the four refusals of the platform and the three nodes of
    the lab. Each of the other two commands prints a trace that ends in a failed assertion. The
    first is the flavor's, the second is chalkos's:

    ```text
           error:
           Failed assertions:
           - chalkos.router.nat64.backend jool needs Jool's kernel module, which a container cannot load; set it to tayga on the container platform
    ```

    ```text
           error:
           Failed assertions:
           - the container platform sets net.* sysctls alone, which the container's network namespace owns; the others are its host's kernel's: set kernel.sysrq on the host instead, or set them to null on this platform
    ```

### Read: what the container test proves

About 20 minutes. Read `TestContainerLab` and the functions it calls in
`test/container/container_test.go`, and the files of `examples/containerlab/nodes`. Answer from
the code:

1. The test passes `--device /dev/net/tun` to every container. Which of the three nodes use the
   device, and which document makes them?
2. After `waitVRRP("r2", "Backup", 100)` the test still waits for `protoDown("r2", "vrrp6-1")`.
   Which two cases does its comment name?
3. The client pings `64:ff9b::` followed by an IPv4 address of the host. Name the parts of `r1`
   that one reply proves, from the client's route to the host.
4. The test stops `r1` and pings again through `r2`. The NAT64 of `r2` has never seen the
   client. Why does the ping still pass?
5. The example has a file `lab.clab.yml`. Does the test read it?

??? success "Answers"

    1. `r1` and `r2`, through the `NAT64` named `lan` in `nodes/router.yaml`. `router-nat64`
       makes TAYGA's TUN device from `/dev/net/tun`. The client has no document of the flavor
       and gets the device because `create` builds every container alike.
    2. vrrpd reports `Backup` before zebra has set `protodown`, and `r2` may have been the
       master for a moment.
    3. The client routes `64:ff9b::/96` to the virtual address `2001:db8:1::1`, so the device
       `vrrp6-1` of `r1` is up and answers. The route of the prefix leads to the link of the
       NAT64, and the firewall's lines of the NAT64 accept the packet on its way in. In
       `nat64-lan`, TAYGA translates it and the source NAT gives it the inner address of the
       link. Back in the router, the firewall masquerades that address to the address of
       `eth0`, and the packet leaves. The reply returns as part of the tracked connections.
    4. A ping after the failover is a new connection. TAYGA on `r2` gives the client an address
       of its own pool, and the source NAT of `r2` tracks it from the first packet. The test
       waits with `Eventually`: as its comment says, the client first has to learn the virtual
       MAC address again.
    5. No. The test copies the example's directory, writes its own cluster files and starts the
       containers with `docker create`, on two Docker networks in place of containerlab's
       links. It proves the nodes' files and the image. The topology file is not run.

### Change: hold every virtual router's device down

About 15 minutes. `router-links.service` has `Restart=always`. Suppose `Prepare` held down every
device of a virtual router, and not the new ones alone. In `pkg/links/links.go`, change the
condition `new && derive.IsVRRPDevice(name)` to `derive.IsVRRPDevice(name)`. Predict which call
`TestPrepare` then sees that it does not want, and what that call would do to a master whose
`router-links` restarts. Then run the test:

```sh
go test ./pkg/links -run TestPrepare
```

??? success "The result"

    The failure lists the calls, here without the calls of systemd-sysctl:

    ```text
    --- FAIL: TestPrepare (0.00s)
        links_test.go:71: calls ["ip link set dev vrrp4-1 protodown on" … "ip link set dev vrrp4-3 protodown on" … "ip link set dev vrrp6-2 protodown on" …], want ["ip link set dev vrrp4-1 protodown on" … "ip link set dev vrrp6-2 protodown on" …]
    FAIL
    FAIL	github.com/chalkos-dev/chalkos-router/pkg/links	0.001s
    ```

    The call for `vrrp4-3` is new. The test prepares that device with `new` set to false: it
    existed before the unit started. On a master, the call would take the virtual addresses
    away from the only router that answers for them, at every restart of the unit. `Watch`
    exists to tell the two cases apart: it reports a device as new only when the kernel
    announces it after the listing. Undo the change afterwards.

### Run the lab

About 45 minutes, on a Linux host with Docker.
[Run routers in containers](../../operate/containers.md) builds the image, writes the three
states and starts the lab. `nix run .#container-test` runs the same nodes and checks them.
Before you start `r1`, predict two lines of `chalkctl status r1`: the output that takes the
place of `jool`, and what the status says about the module policy.

## Next

[Chapter 2, The model and the renderers](the-model-and-the-renderers.md), follows the documents
of a router to the files that these units read.

These pages go deeper:

- [Run routers in containers](../../operate/containers.md) is the task page of this mechanism.
- [Run a node in a container](https://chalkos.dev/operate/container/) explains the container
  platform of chalkos: each option of `docker run`, the state directory and what chalkd refuses.
- [NAT64 and DNS64 on a router](../nat64-and-dns.md) explains both translators and the namespace
  they share.
- [How chalkos is tested](https://chalkos.dev/how-it-works/course/how-chalkos-is-tested/), a deep
  dive of the chalkos course, places a container test among the other layers of tests.
