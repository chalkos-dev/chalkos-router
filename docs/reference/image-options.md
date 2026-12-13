---
title: "Image options"
description: "The options of a router image that turn its features off, the software each one carries and the kinds it accepts, and the images that releases publish"
---

# Image options

Each feature of the router flavor, but the firewall, VRFs and policy routing, has an option of
the image, on by default. An image that turns one off carries none of the feature's software and
refuses its kinds.

| Option | What images carry | Kinds an image accepts only with it |
| --- | --- | --- |
| `chalkos.router.bgp.enable` | FRR, which runs BGP, BFD, OSPF and VRRP | `BGP`, `BGPPeer`, `CommunityList`, `OSPF`, `PrefixList`, `RoutingPolicy`, `VRRP` |
| `chalkos.router.conntrackSync.enable` | conntrackd, which synchronises the connection tracking with another router | `ConntrackSync` |
| `chalkos.router.dhcp.enable` | the DHCP server, Kea, which chalkos-router builds from source | `DHCPSubnet` |
| `chalkos.router.dhcpRelay.enable` | the DHCP relay, dnsmasq | `DHCPRelay` |
| `chalkos.router.nat64.enable` | the NAT64 translator of `chalkos.router.nat64.backend`: Jool's kernel module and tool, or TAYGA | `NAT64` |
| `chalkos.router.ntp.enable` | an NTP server, the node's chrony | `TimeServer` |
| `chalkos.router.resolver.enable` | Unbound, the DNS resolvers of the router's VRFs | `Resolver` |
| `chalkos.router.shaper.enable` | CAKE on uplinks, with `router-shaper`, which redirects what arrives on them to their IFB devices | `Shaper` |
| `chalkos.router.vrrp.enable` | vrrpd, which FRR runs only with `chalkos.router.bgp.enable` | `VRRP` |
| `chalkos.router.wireguard.enable` | WireGuard, whose interfaces networkd runs, with wg from wireguard-tools for its diagnostic | `WireGuard`, `WireGuardPeer` |

An image sets them beside its modules. This router runs no DHCP server and no WireGuard:

```nix
images = chalkos.lib.mkImages {
  images = [
    {
      name = "router-kvm";
      platform = "kvm";
      modules = [
        chalkos-router.nixosModules.router
        {
          chalkos.router.dhcp.enable = false;
          chalkos.router.wireguard.enable = false;
        }
      ];
    }
  ];
};
```

`chalkos.router.nat64.backend` picks the NAT64 translator: `jool`, Jool's kernel module, by
default, or `tayga`, TAYGA in user space over a TUN device, which needs no kernel module of its
own. It is `tayga` on the container platform, where a container loads no kernel module, and the
build refuses `jool` there. A NAT64 with TAYGA takes a `pool4` of one entry with the default ports
and protocols; [Run routers in containers](../operate/containers.md#nat64-runs-tayga) describes
the other differences.

A document of a kind the image refuses fails `chalkctl validate`, which names the kind, before
anything reaches the node. The diagnostics of a feature, such as `dhcp-leases` or `wireguard`, go
with it, as [Operations and diagnostics](operations.md) lists.

## Published images

Each release pushes four images to `ghcr.io/chalkos-dev/chalkos-router`:

| Image | What it is |
| --- | --- |
| `router-kvm` | the router image for KVM virtual machines, every feature on |
| `router-kvm-disk` | `router-kvm`'s raw disk as a KubeVirt containerDisk, for a virtual machine's DataVolume |
| `router-metal` | the router image for amd64 machines, every feature on |
| `router-container` | the router image of the container platform, a runnable OCI image for containerlab and Docker, with its contract as an OCI referrer |

cosign signs all four, and `router-container`'s contract too. Each image carries a provenance
attestation. `router-kvm`, `router-metal` and `router-container` carry an SBOM attestation too.
`router-kvm-disk` carries none of its own: it holds the same image as `router-kvm`, whose SBOM
describes it. The release notes list each image's digest and the digest of `router-container`'s
contract, and the release's assets hold the images' SBOMs with their checksums and signatures.
[Run routers in containers](../operate/containers.md#use-a-released-image) runs
`router-container` from its reference.

The published node images carry no Bootstrap CA, so in maintenance mode they accept any client
until they are installed. They are not signed for Secure Boot either: whoever enrols Secure Boot
keys signs them with [`chalkbuild sign`](https://chalkos.dev/build/sign-images/). A site that wants its
own Bootstrap CA in the images builds them from `chalkos-router.nixosModules.router`, as the
[quick start](../get-started/quick-start.md) does.
