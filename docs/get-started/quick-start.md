---
title: "Quick start"
description: "Build a chalkos-router router image, run a router and a client on it as QEMU virtual machines with chalklab, and change the router's firewall on trial"
---

# Quick start

This tutorial runs a chalkos-router router and a client machine behind it on your machine. The
router takes its WAN address by DHCP, leases an address to the client, answers its DNS queries and
masquerades its traffic to the internet. You check each of these from the client, then change the
router's firewall on trial and remove the lab again. chalklab runs both machines as QEMU virtual
machines with UEFI firmware, Secure Boot and a TPM. Both machines run the router image, which the
tutorial builds from the template's flake first, so that the image carries the lab's cluster CA as
its Bootstrap CA. Each release also publishes the images `router-kvm`, `router-kvm-disk`,
`router-metal` and `router-container` below `ghcr.io/chalkos-dev/chalkos-router`, signed with
cosign. The node images carry no Bootstrap CA and accept any client until they are installed.

## Before you begin

You need:

- an x86-64 Linux machine with [Nix](https://nixos.org/download/) and flakes enabled;
- read and write access to `/dev/kvm`, which most distributions give to members of the `kvm`
  group;
- about 2 GiB of free memory, 1 GiB for the router and 768 MiB for the client, and about 20 GiB
  of free disk for `/nix/store` and the lab;
- git.

You do not need root. The template's development shell gives you chalklab and chalkctl of the
chalkos version that chalkos-router pins.

## What the lab runs

Each virtual machine has two network cards. One is on QEMU's user-mode network, which reaches
the internet through your machine and carries the port that chalklab forwards to each node's
chalkd. The other is on the lab network, a switch between the two machines. The router's card on
the user-mode network, `enp0s2`, is its WAN, and its card on the lab network, `enp0s3`, is its
LAN:

```mermaid
flowchart LR
    internet["internet, through your machine"]
    chalkctl["chalkctl on your machine"]
    router["router: DHCP server, resolver, firewall, masquerade"]
    client["client"]
    internet ---|"enp0s2, WAN by DHCP"| router
    router ---|"enp0s3, LAN 192.168.50.1/24"| client
    chalkctl -->|"forwarded port to 50000"| router
    chalkctl -->|"forwarded port to 50000"| client
```

The client's card on the user-mode network has an address and no gateway. It carries chalkctl's
connections alone, so the client reaches the internet only through the router.

## Create the lab's files

Create a directory and initialise it from the `router-lab` template:

```sh
mkdir router-lab && cd router-lab
nix flake init -t github:chalkos-dev/chalkos-router#router-lab
```

The files:

| File | Holds |
| --- | --- |
| `flake.nix` | Pins chalkos-router, and through it chalkos. Builds `router-kvm` with the router flavor, and has the development shell. |
| `chalkos.yaml` | The cluster files: the cluster `router-lab` of the router flavor with its image and secrets file, and its nodes `router` and `client` with their files. |
| `nodes/router.yaml` | The router's interfaces, firewall, NAT, DHCP server and resolver. |
| `nodes/client.yaml` | The client's interfaces. |
| `chalklab.yaml` | The lab file: the nodes chalklab runs, with their memory and MAC addresses. |

A lab runs one cluster, and every image of a cluster carries the cluster's flavor, so the client
runs the router image too. Its file configures its interfaces alone, so it leases no addresses and
peers with no one. The router's file holds every document of its role. Its `Router`
document has the firewall accept the node API on the WAN alone, where chalklab forwards its port:

```yaml title="nodes/router.yaml"
apiVersion: router.chalkos.dev/v1alpha1
kind: Router
metadata: {name: router}
spec:
  management: {interfaces: [enp0s2]}
```

Nix evaluates a flake from the files git tracks, so put the files under git:

```sh
git init && git add .
```

## Generate the secrets and build the image

Enter the flake's development shell. Run every later command of this tutorial in it:

```sh
nix develop
```

Generate the cluster's secrets with
[`chalkctl gen secrets`](https://chalkos.dev/reference/cli/chalkctl_gen_secrets/):

```sh
chalkctl gen secrets --cluster router-lab --plaintext
```

!!! info "The secrets file is in plain text"

    This tutorial keeps the secrets file in plain text for simplicity. The file holds the cluster's
    private keys, so a real deployment encrypts it with age or SOPS, as
    [Manage secrets](https://chalkos.dev/operate/secrets/) describes.

It writes `router-lab.json`, which holds the secrets unencrypted and which the template's
`.gitignore` keeps out of git, and `router-lab.pub.json`, their public part. The flake makes the
cluster CA's certificate from `router-lab.pub.json` the image's Bootstrap CA, so in maintenance
mode the image accepts only the cluster's clients. That is the short path for a lab; a real
cluster gives its images a Bootstrap CA of their own, as
[The Bootstrap CA in the images](https://chalkos.dev/get-started/decisions/#the-bootstrap-ca-in-the-images)
explains. Extract the certificate, add both files, and build the image where `chalkos.yaml`
points:

```sh
jq -r '.ca[0]' router-lab.pub.json > bootstrap-ca.pem
git add router-lab.pub.json bootstrap-ca.pem
nix build .#router-kvm -o images/router-kvm
```

The first build takes a while: Nix builds the image or fetches its parts from the binary
cache. Sync the secrets with the materials the image declares:

```sh
chalkctl secrets sync
```

Commit the files with `flake.lock`, so the lab keeps the same versions, and check the nodes'
config against the image with
[`chalkctl validate`](https://chalkos.dev/reference/cli/chalkctl_validate/):

```sh
git add . && git commit -m "A chalkos-router router lab"
chalkctl validate
```

`chalkctl validate` prints a line per node that names its image, or the document and field that
the image refuses.

## Create the lab

[`chalklab create`](https://chalkos.dev/reference/cli/chalklab_create/) starts both virtual
machines and installs each node with the secrets file its Cluster names in `spec.secrets.file`,
`router-lab.json`:

```sh
chalklab create
```

It installs the nodes in the order of their names, so the client comes first. The client takes
its LAN address once the router runs. chalklab registers the
[context](https://chalkos.dev/operate/contexts/) `router-lab`, which names the lab's cluster files
and client file, and makes it current. In this directory, though, `./chalkos.yaml` takes precedence
over the current context, so name the context for this shell; chalkctl then reaches both nodes at
their forwarded ports without further flags:

```sh
export CHALKOSCONTEXT=router-lab
```

## Check the router

[`chalkctl status`](https://chalkos.dev/reference/cli/chalkctl_status/) shows what the router runs,
with the router's own section last, which the router's `status` hook gives:

```sh
chalkctl status router
```

The section lists the router's DHCP subnets, with the addresses each leased out of those it may
lease:

```text
dhcp:
  VRF      FAMILY  SUBNET  RANGE            LEASED  DELEGATED
  default  ipv4    lan     192.168.50.0/24  1/100   -
```

The router runs no BGP and no NAT64, so the section has no `bgp` or `nat64` block. The diagnostic
`dhcp-leases` shows the lease:

```sh
chalkctl node diag router dhcp-leases
```

It prints a line per lease with the VRF, the subnet, the address, the client's MAC address, its
host name and when the lease ends. The client took the first address of the pool,
`192.168.50.100`, and its MAC address is the one `chalklab.yaml` gives its card on the lab
network.

## Check the client

The diagnostic `route-get` shows the route the client takes to an address on the internet. It goes
through the router's LAN address, the gateway the DHCP server gave:

```sh
chalkctl node diag client route-get address=1.1.1.1
```

`tcp-connect` opens a connection through the router's masquerade, and `dns-query` asks the
router's resolver for a name:

```sh
chalkctl node diag client tcp-connect address=1.1.1.1 port=443
chalkctl node diag client dns-query name=example.org type=A server=192.168.50.1
```

## Open the node API to the LAN on trial

The router's firewall drops connections from the LAN to the router, except DHCP, DNS and the traffic
chalkos-router itself accepts. The node API on port 50000 is not among them, so this connection
fails:

```sh
chalkctl node diag client tcp-connect address=192.168.50.1 port=50000
```

Let the LAN reach the node API too. Add the LAN's card to the management interfaces in
`nodes/router.yaml`:

```yaml title="nodes/router.yaml"
apiVersion: router.chalkos.dev/v1alpha1
kind: Router
metadata: {name: router}
spec:
  management: {interfaces: [enp0s2, enp0s3]}
```

Validate the files and preview the change with `--diff`, which changes nothing:

```sh
chalkctl validate
chalkctl config apply router --diff
```

A wrong management interface cuts chalkctl off from the router. Deliver the change with `--try`,
so that the router rolls it back by itself unless chalkctl reaches it again and confirms it:

```sh
chalkctl config apply router --try 2m
```

chalkctl reaches the router over a new connection on its WAN and confirms the trial. The router
keeps the new config, and its firewall now accepts the node API from the LAN:

```sh
chalkctl node diag client tcp-connect address=192.168.50.1 port=50000
```

## Remove the lab

[`chalklab destroy`](https://chalkos.dev/reference/cli/chalklab_destroy/) stops the virtual
machines and removes the lab's state, its disks and keys included, and its context:

```sh
chalklab destroy
unset CHALKOSCONTEXT
```

The files and the image stay, so `chalklab create` makes the same lab again.

## What next

- [Set up a router](../configure/set-up.md) covers the `Router` document and the node API's
  interfaces on a router of real machines, and the [home lab guide](../guides/home-lab.md) runs
  one.
- [Filter and translate traffic](../configure/firewall-and-nat.md) explains zones, policies and
  NAT rules, and [Lease addresses with DHCP](../configure/dhcp.md) the DHCP server.
- [Try a config change](https://chalkos.dev/operate/change-config/#try-a-config-change) explains
  trials and how to confirm one later.
- [The router's firewall](../how-it-works/firewall.md) shows the chains the router loads.
