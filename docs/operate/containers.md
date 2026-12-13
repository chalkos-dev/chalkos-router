---
title: "Run routers in containers"
description: "Run router images as containers in containerlab or Docker for tests and labs: the image router-container, the host's kernel modules, NAT64 with TAYGA, VRRP without udev, and what the container platform refuses"
---

# Run routers in containers

This page is for an operator who tests router configs in containerlab or Docker. The image
`router-container` runs a router as an unprivileged OCI container on its host's kernel, with its
own systemd, chalkd, FRR and firewall, and chalkctl configures it as any router. Container routers
are for tests and labs only. They share the host's kernel and have none of a node's Secure Boot,
TPM, dm-verity or disk encryption.

The page builds on chalkos's [Run a node in a container](https://chalkos.dev/operate/container/),
which explains the container platform: how `chalkctl node state` writes a container's state, what
each `docker run` option is for, and which operations chalkd refuses. Here, the example lab of
`examples/containerlab` runs two routers, `r1` and `r2`, that share an IPv6-only LAN's gateway over
VRRP and run a NAT64, and a `client` on the LAN that reaches IPv4 hosts through them.

In short, with the image built from the flake:

```sh
nix build .#router-container
./result/stream | docker load
chalkctl node state r1 --out state/r1
sudo containerlab deploy -t lab.clab.yml
chalkctl status r1
chalkctl node diag client ping address=64:ff9b::172.20.20.1
```

## What runs differently in a container

A container router takes the same documents as any router, with four differences:

- NAT64 translates with TAYGA, a translator in user space. Jool is a kernel module, and a container
  loads none. [NAT64 runs TAYGA](#nat64-runs-tayga) below covers what changes.
- The router refuses `conntrackMax` in its `Router` document, as `net.netfilter.nf_conntrack_max`
  belongs to the host's kernel. Set it on the host.
- `router-links.service` does what udev does for a new network device on a machine: it holds a
  virtual router's device down and applies the device's keys of sysctl.d. VRRP therefore runs as
  on a machine, with one gap: networkd may bring a new device up for a few milliseconds before
  `router-links` holds it down, until vrrpd runs.
- chalkos refuses `Link` documents and the operations that need a disk, firmware or a reboot,
  such as `chalkctl install`, `upgrade` and `node reboot`, as on every container node.

`chalkctl validate` reports a refused `conntrackMax`:

```console
$ chalkctl validate
client: valid for the image router-container (router-container on container, root hash d09089e1d842), config df8f0c64cfc1f2ed3fae0604363bdb284d467dd7f82e87eb27c5dfb3b3e63069
r2: valid for the image router-container (router-container on container, root hash d09089e1d842), config c58a50027f01bb7ae2b7fa49e9512ae54cf3b56a1ffb71c00c187420b704ddb7
chalkctl: the config of 1 node is invalid:
node r1: the config is refused: Router/router: spec: conntrackMax sets net.netfilter.nf_conntrack_max, which a container's network namespace cannot set as its host kernel's; leave it out and set it on the host
```

## Before you begin

You need:

- the workstation, the cluster files and the secrets file that chalkos's
  [Run a node in a container](https://chalkos.dev/operate/container/#before-you-begin) lists, and
  a Linux host with Docker on cgroup v2;
- [containerlab](https://containerlab.dev/install/) for the containerlab lab, or Docker alone for
  the lab of [Run the lab with Docker alone](#run-the-lab-with-docker-alone);
- the host's kernel modules of the features the routers use, loaded on the host, as a container
  loads none.

The modules each feature needs:

| Feature | Modules |
| --- | --- |
| Firewall and NAT | `nf_tables`, `nf_nat`, `nf_conntrack` |
| VRRP | `macvlan` |
| NAT64 with TAYGA | `tun` |
| VRFs | `vrf` |
| WireGuard | `wireguard` |
| Shaping | `sch_cake`, `ifb`, `act_mirred`, `cls_matchall` |
| Connection synchronisation | `nf_conntrack_netlink` |

The kernel loads some of them on demand, also for a container. Load them beforehand so the lab
does not depend on that:

```sh
sudo modprobe -a nf_tables nf_nat macvlan tun vrf
```

## Get the image

Each release publishes `router-container` to `ghcr.io/chalkos-dev/chalkos-router/router-container`,
and the flake of chalkos-router builds it beside `router-kvm` and `router-metal`. The lab below
builds it, so that it runs the image of your checkout. A released image needs no Nix: Docker and
containerlab pull it, and chalkctl reads its contract from the registry.

### Use a released image

The release notes list the image's reference with its tag and digest:

```text
ghcr.io/chalkos-dev/chalkos-router/router-container:<tag>@sha256:<digest>
```

In the registry, the image carries its contract as an OCI referrer of the runnable image. The
contract holds the image's metadata and schemas, which chalkctl checks the nodes' configs against.
The runnable image pins the contract by digest, so one reference serves both chalkctl and the
container runtime. Name it as the image's `oci` source in the cluster files:

```yaml title="chalkos.yaml"
spec:
  images:
    router-container:
      source: {oci: "ghcr.io/chalkos-dev/chalkos-router/router-container:<tag>@sha256:<digest>"}
```

`chalkctl validate` and `chalkctl node state` then read the contract from the registry. Name the
same reference as the image that runs: `image` in `lab.clab.yml`, or the last argument of
`docker run`. A router needs `SYS_ADMIN`, `NET_ADMIN` and `/dev/net/tun`, for TAYGA. With r1's
state from [Write the nodes' state](#write-the-nodes-state):

```sh
IMAGE=ghcr.io/chalkos-dev/chalkos-router/router-container:<tag>@sha256:<digest>
docker run -d --name r1 --hostname r1 --cgroupns=private --tty --read-only \
  --cap-add SYS_ADMIN --cap-add NET_ADMIN --device /dev/net/tun \
  --tmpfs /run:nosuid,nodev,noexec --tmpfs /tmp:nosuid,nodev,noexec \
  -v "$PWD/state/r1:/state" -v r1-var:/var \
  -p 127.0.0.1:50101:50000 "$IMAGE"
```

Pin the image by digest in both places. chalkctl resolves a tag once per command and Docker at
each pull, so a tag that moved in between gives the container another image than the one
`chalkctl node state` wrote the config for.

The release signs both the runnable image and its contract with cosign. The release notes list the
contract's digest below the images. Verify each:

```sh
for digest in <digest> <contract digest>; do
  cosign verify ghcr.io/chalkos-dev/chalkos-router/router-container@sha256:$digest \
    --certificate-identity https://github.com/chalkos-dev/chalkos-router/.github/workflows/release.yml@refs/heads/main \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
done
```

### Build the image yourself

Build the image from the flake, at a release's tag `<tag>` or from your checkout:

```sh
nix build github:chalkos-dev/chalkos-router/<tag>#router-container -o images/router-container
```

The build gives both parts of the image: `stream`, a program that writes the runnable OCI image
for `docker load`, and `image`, the image directory that chalkctl reads. To run routers of your
own image, add an entry of the `container` platform to your flake's `mkImages`:

```nix
images = chalkos.lib.mkImages {
  images = [
    {
      name = "router-container";
      platform = "container";
      modules = [ chalkos-router.nixosModules.router ];
    }
  ];
};
```

Build it, or the flake's own as above, and load its OCI image into Docker:

```sh
nix build .#router-container -o images/router-container
./images/router-container/stream | docker load
```

```text
Loaded image: chalkos/router-container:d09089e1d842
```

`images/router-container/image` is the image directory that the cluster files name. The tag is
the first 12 characters of the image's root hash.

To run your build from a registry instead, as a release does, push its OCI layout, which holds the
runnable image and its contract. The image's `oci` attribute builds it, and
[`chalkbuild push`](https://chalkos.dev/build/publish-images/#container-images) attaches the
contract as the runnable image's referrer:

```sh
nix build .#router-container.oci -o oci/router-container
chalkbuild push oci/router-container localhost:5000/router-container:dev
```

The push prints the reference by digest, which the cluster files' `oci` source and Docker then
name.

## Write the nodes' config

The lab's cluster files name the three nodes and the address where each container publishes
chalkd's port on the host. They take the image built above from its directory; for a released
image, name its reference as the `oci` source instead, as in
[Use a released image](#use-a-released-image):

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec:
  flavor: router
  images:
    router-container: {source: {directory: images/router-container/image}}
  secrets: {file: {path: lab.json}}
  files: [cluster/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: routers}
spec:
  clusterRef: {name: lab}
  imageName: router-container
  machines:
    r1: {address: "127.0.0.1:50101", files: [nodes/router.yaml, nodes/r1.yaml]}
    r2: {address: "127.0.0.1:50102", files: [nodes/router.yaml, nodes/r2.yaml]}
    client: {address: "127.0.0.1:50103", files: [nodes/client.yaml]}
```

Every node's `SystemDisk` names `/dev/null` and encrypts nothing, as `chalkctl node state`
requires of a container node:

```yaml title="cluster/system.yaml"
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/null}
  encryption: {mode: none, fallback: none}
```

`eth0` is the container's management network, which the container runtime configures and the node
leaves unmanaged. The routers reach IPv4 hosts through it, so it is their WAN. `eth1` is the LAN.
Both routers get the firewall's zones and policy and the NAT64:

```yaml title="nodes/router.yaml"
apiVersion: router.chalkos.dev/v1alpha1
kind: FirewallZone
metadata: {name: wan}
spec: {interfaces: [eth0]}
---
apiVersion: router.chalkos.dev/v1alpha1
kind: FirewallZone
metadata: {name: lan}
spec: {interfaces: [eth1]}
---
apiVersion: router.chalkos.dev/v1alpha1
kind: FirewallPolicy
metadata: {name: lan-wan}
spec: {from: lan, to: wan, default: accept}
---
apiVersion: router.chalkos.dev/v1alpha1
kind: NAT64
metadata: {name: lan}
spec: {}
```

Each router gets its LAN address and the virtual router of the gateway `2001:db8:1::1`. r1 holds
it at the higher priority:

```yaml title="nodes/r1.yaml"
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 20-lan}
spec:
  match: {name: eth1}
  network: {address: ["2001:db8:1::2/64"], ipv6AcceptRA: false}
---
apiVersion: router.chalkos.dev/v1alpha1
kind: VRRP
metadata: {name: lan}
spec:
  interface: eth1
  vrid: 1
  priority: 200
  addresses: ["2001:db8:1::1/64"]
```

r2's file is the same with the address `2001:db8:1::3/64` and without `priority`, which is 100 by
default. The client runs the router image too, with no document of the router flavor. Its LAN
address and a route of the NAT64 prefix through the gateway make it an IPv6-only host:

```yaml title="nodes/client.yaml"
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 20-lan}
spec:
  match: {name: eth1}
  network: {address: ["2001:db8:1::10/64"], ipv6AcceptRA: false}
  route: [{destination: "64:ff9b::/96", gateway: "2001:db8:1::1"}]
```

Generate the secrets and check the config against the image:

```console
$ chalkctl gen secrets --cluster lab --plaintext
wrote lab.json: cluster lab, cluster CA chalkos cluster CA lab 2026-12 (sha256:10ae4bf2…)
wrote lab.pub.json
$ chalkctl validate
client: valid for the image router-container (router-container on container, root hash d09089e1d842), config df8f0c64cfc1f2ed3fae0604363bdb284d467dd7f82e87eb27c5dfb3b3e63069
r1: valid for the image router-container (router-container on container, root hash d09089e1d842), config 78c32d8be215b923e6c2ae1e7f2218d65bfc0fdf5fd35465c1aef7dcc14d7ac8
r2: valid for the image router-container (router-container on container, root hash d09089e1d842), config c58a50027f01bb7ae2b7fa49e9512ae54cf3b56a1ffb71c00c187420b704ddb7
```

`validate` also warns, for each node, that its STATE is not encrypted, which holds for every
container node.

## Write the nodes' state

A container node starts installed, from the state `chalkctl node state` writes:

```console
$ chalkctl node state r1 --out state/r1
r1: wrote an installed state for image router-container (container, root hash d09089e1d842), config 78c32d8be215b923e6c2ae1e7f2218d65bfc0fdf5fd35465c1aef7dcc14d7ac8 to state/r1
$ chalkctl node state r2 --out state/r2
r2: wrote an installed state for image router-container (container, root hash d09089e1d842), config c58a50027f01bb7ae2b7fa49e9512ae54cf3b56a1ffb71c00c187420b704ddb7 to state/r2
$ chalkctl node state client --out state/client
client: wrote an installed state for image router-container (container, root hash d09089e1d842), config df8f0c64cfc1f2ed3fae0604363bdb284d467dd7f82e87eb27c5dfb3b3e63069 to state/client
```

## Deploy the lab with containerlab

`lab.clab.yml` runs the three nodes unprivileged and joins their `eth1` on the bridge `lab-lan`.
Its `image` is the tag `docker load` printed, or a released image's reference:

```yaml title="lab.clab.yml"
name: router-lab
topology:
  defaults:
    kind: linux
    image: chalkos/router-container:d09089e1d842
    privileged: false
    cap-add: [SYS_ADMIN, NET_ADMIN]
    devices: [/dev/net/tun]
  nodes:
    r1:
      binds: [state/r1:/state, var/r1:/var]
      ports: ["127.0.0.1:50101:50000"]
    r2:
      binds: [state/r2:/state, var/r2:/var]
      ports: ["127.0.0.1:50102:50000"]
    client:
      binds: [state/client:/state, var/client:/var]
      ports: ["127.0.0.1:50103:50000"]
    lab-lan:
      kind: bridge
  links:
    - endpoints: ["r1:eth1", "lab-lan:r1-lan"]
    - endpoints: ["r2:eth1", "lab-lan:r2-lan"]
    - endpoints: ["client:eth1", "lab-lan:client-lan"]
```

`devices` passes `/dev/net/tun`, which TAYGA translates through. The `var/<node>` binds are the
nodes' VAR. They must exist and belong to root before the deploy, as systemd in the container
refuses a `/var` that another user owns. containerlab's `bridge` kind joins a bridge of the host,
which you create:

```sh
sudo mkdir -p var/r1 var/r2 var/client
sudo ip link add lab-lan type bridge
sudo ip link set lab-lan up
sudo containerlab deploy -t lab.clab.yml
```

containerlab adds `eth1` after the container starts. The nodes' `Network` documents match it by
name, and networkd configures it once it appears. A restarted node loses `eth1`; redeploy the lab
to get it back.

## Run the lab with Docker alone

Docker networks stand in for containerlab's links: `lab-mgmt` for the management network and
`lab-lan`, an internal IPv6 network, for the LAN bridge. Docker gives each container an address on
each network, so the LAN gets a gateway address no node holds, and each container its address of
the nodes' `Network` documents. The endpoint option `ifname` names the LAN link `eth1`:

```sh
docker network create lab-mgmt
docker network create --ipv6 --internal --subnet 2001:db8:1::/64 --gateway 2001:db8:1::ffff lab-lan
docker run -d --name r1 --hostname r1 --cgroupns=private --tty --read-only \
  --cap-add SYS_ADMIN --cap-add NET_ADMIN --device /dev/net/tun \
  --tmpfs /run:nosuid,nodev,noexec --tmpfs /tmp:nosuid,nodev,noexec \
  -v "$PWD/state/r1:/state" -v r1-var:/var \
  --network name=lab-mgmt \
  --network name=lab-lan,ip6=2001:db8:1::2,driver-opt=com.docker.network.endpoint.ifname=eth1 \
  -p 127.0.0.1:50101:50000 chalkos/router-container:d09089e1d842
```

Run r2 and the client the same way, with their names, `2001:db8:1::3` and `2001:db8:1::10` on
`lab-lan`, and the ports 50102 and 50103. chalkos's
[Start the container](https://chalkos.dev/operate/container/#start-the-container) explains each
option; `--device /dev/net/tun` is the router's own, for TAYGA. On hosts with AppArmor, such as
Ubuntu and Debian, add `--security-opt apparmor=unconfined`, as Docker's default profile refuses
the mounts the container makes at its start; the container test does. The repository's container test,
`nix run .#container-test`, runs this lab and checks it.

## Check that it worked

Each node reports `healthy` once every unit started and it runs its config. r1 is the virtual
router's master:

```console
$ chalkctl status r1
r1: healthy
config 78c32d8be215b923e6c2ae1e7f2218d65bfc0fdf5fd35465c1aef7dcc14d7ac8 (the cluster files')
activated config unrecorded
platform container (the cluster files')
image d09089e1d842
module policy: not applicable (the node runs on its container host's kernel)
OUTPUT           HASH          STATE
chrony           0af9b0bd41ca  rendered
chrony-server    e3b0c44298fc  rendered
conntrackd       e3b0c44298fc  rendered
dhcp-relay       e3b0c44298fc  rendered
frr              92864092e9ff  rendered
kea              e3b0c44298fc  rendered
networkd         f4b265924634  rendered
router-nftables  fe16151a8cb0  rendered
router-shaper    e3b0c44298fc  rendered
router-sysctl    50a2b1a4a6de  rendered
tayga            7c87b1c88a0d  rendered
unbound          e3b0c44298fc  rendered
vrrp:
  INTERFACE  VRID  FAMILY  STATE   PRIORITY
  eth1       1     ipv6    Master  200
certificates:
  node        expires 2027-12-12
  cluster CA  expires 2036-12-09
trust:
  cluster CA   10ae4bf223931734
  node issuer  bc0b85cbe16c110e (issues)
time: the host's clock
```

The output `tayga` takes the place of `jool`. r2 runs the virtual router as `Backup  100`, and its
device `vrrp6-1` is held down, which `chalkctl node diag r2 links` shows as `"proto_down":true`.

The client reaches an IPv4 host at its address in `64:ff9b::/96`. Here the host is the management
network's gateway, `172.19.0.1` in this lab; containerlab's is `172.20.20.1` by default:

```console
$ chalkctl node diag client ping address=64:ff9b::172.19.0.1 count=3
PING 64:ff9b::ac13:1 (64:ff9b::ac13:1) 56 data bytes
64 bytes from 64:ff9b::ac13:1: icmp_seq=1 ttl=59 time=0.291 ms
64 bytes from 64:ff9b::ac13:1: icmp_seq=2 ttl=59 time=0.183 ms
64 bytes from 64:ff9b::ac13:1: icmp_seq=3 ttl=59 time=0.244 ms

--- 64:ff9b::ac13:1 ping statistics ---
3 packets transmitted, 3 received, 0% packet loss, time 2070ms
rtt min/avg/max/mdev = 0.183/0.239/0.291/0.044 ms
```

A stopped router hands the gateway to the other. Stopping r1's container shuts its systemd down,
so vrrpd advertises priority 0 and r2 takes the address at once:

```console
$ docker stop r1
r1
$ chalkctl status r2
r2: healthy
...
vrrp:
  INTERFACE  VRID  FAMILY  STATE   PRIORITY
  eth1       1     ipv6    Master  100
```

The client's ping then goes through r2's NAT64. Started again, r1 takes the gateway back, as its
priority is higher and `preempt` is on.

## NAT64 runs TAYGA

On the container platform the image option `chalkos.router.nat64.backend` is `tayga`, and the
build refuses `jool` there. TAYGA translates in user space through a TUN device. It is stateless
by itself: it gives each IPv6 host an IPv4 address of its dynamic pool, `198.18.0.0/16`. The
router runs it in the NAT64's own network namespace, as it runs Jool, and the namespace's source
NAT translates the pool's addresses to the NAT64's link address, or to the `pool4` addresses. That
source NAT tracks the connections and makes the NAT64 stateful. Outside the namespace the router
sees the same traffic as with Jool, so the prefix's routes, the firewall and BGP's announcements
stay as [NAT64 and DNS64](../configure/nat64-and-dns.md) describes them.

`router-tayga@<name>.service` runs TAYGA for each `NAT64` document, and its journal shows the
translator's addresses:

```console
$ chalkctl logs r1 --unit router-tayga@lan.service
2026-12-12T15:05:24+00:00 r1 systemd[1]: Starting TAYGA, the NAT64 lan...
2026-12-12T15:05:24+00:00 r1 tayga[365]: Using tun device tayga with MTU 1500
2026-12-12T15:05:24+00:00 r1 tayga[365]: TAYGA's IPv4 address: 198.18.0.1
2026-12-12T15:05:24+00:00 r1 tayga[365]: TAYGA's IPv6 address: 64:ff9b::c612:1
2026-12-12T15:05:24+00:00 r1 tayga[365]: NAT64 prefix: 64:ff9b::/96
2026-12-12T15:05:24+00:00 r1 tayga[365]: Dynamic pool: 198.18.0.0/16
...
2026-12-12T15:05:24+00:00 r1 systemd[1]: Started TAYGA, the NAT64 lan.
```

With TAYGA, a `NAT64` differs from one with Jool in four ways:

- `pool4` holds one entry at most, with the default ports and protocols. The source NAT takes the
  entry's addresses whole for every protocol, so `chalkctl validate` refuses an entry that sets
  `ports` or `protocols`, here `ports: "1-1000"` in both routers' NAT64:

  ```text
  nodes r1, r2: the config is refused: NAT64/lan: spec.pool4: the pool entry 192.0.2.8/30 sets ports or protocols, which TAYGA, this image's NAT64 translator (chalkos.router.nat64.backend), does not take: it translates every port and protocol to the pool's addresses; leave ports and protocols out
  ```

- The translated connections cannot reach IPv4 hosts in `198.18.0.0/16`, which the namespace
  routes to TAYGA.
- The status lists no NAT64 instances, and the diagnostic `nat64-sessions` is missing. TAYGA's
  units report in the status like any other unit.
- A delivery that changes a NAT64's prefix restarts its TAYGA unit. The unit keeps its address
  map in its state directory, so the IPv6 hosts keep their pool addresses across the restart. A
  changed `pool4` reloads the namespace's source NAT alone.

An image of another platform may set `chalkos.router.nat64.backend = "tayga"` as well, as
[Image options](../reference/image-options.md) describes.

## Remove the lab

```sh
sudo containerlab destroy -t lab.clab.yml
sudo ip link del lab-lan
```

With Docker alone, remove the containers, their `/var` volumes and the networks:

```sh
docker rm -f r1 r2 client
docker volume rm r1-var r2-var client-var
docker network rm lab-mgmt lab-lan
```

The state directories hold files that the containers' root wrote. Remove them with root's rights.

## What next

- [Share a gateway with VRRP](../configure/vrrp.md)
- [NAT64 and DNS64](../configure/nat64-and-dns.md)
- chalkos's [Run a node in a container](https://chalkos.dev/operate/container/)
