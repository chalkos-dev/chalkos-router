---
title: "How it works"
description: "How chalkos-router works: a course on the router flavor for new contributors, and the pages that explain each mechanism in full"
---

# How it works

These pages are for operators and contributors who want the mechanism behind a task. They explain
how the flavor turns a chalkos node into a router, how a node's documents become its firewall, its
routing and its services, and how routers are upgraded while they carry traffic.

The section has two kinds of pages. The course teaches the mechanisms in order, one chapter at a
time. The pages under [Mechanisms](#mechanisms) are the full account of each mechanism: the
course assigns them as reading, and each one stands alone.

## The course

The course teaches how the router flavor is built from the extension points of chalkos alone:
kinds, outputs, effects, units, hooks and diagnostics. It builds on
[the chalkos course](https://chalkos.dev/how-it-works/#the-course), which covers chalkos itself,
and assumes a reader who has configured a Linux router with nftables and a routing daemon. The
landing page of the chalkos course describes a chapter's structure and the three kinds of
homework.

The homework needs a checkout of chalkos-router and Nix. Most of it runs the repository's Go
tests, renders a node's documents by hand, evaluates an image or plays a simulated upgrade.
These exercises need no virtual machine. A chapter that ends with a pointer to real routers or
to a lab of containers says what that needs.

The course has seven chapters, to read in this order. Each one builds on the chapters before it.

1. [A router from documents](course/a-router-from-documents.md): what the flavor puts on each
   extension point of chalkos, and why chalkd runs no router code.
2. [The model and the renderers](course/the-model-and-the-renderers.md): how every renderer
   builds one model of the node's documents, checks what spans them and refuses a delivery.
3. [The firewall](course/the-firewall.md): the one table, its chains, zones and policies, how it
   loads and what keeps the node API reachable.
4. [Routing with FRR](course/routing-with-frr.md): how BGP, OSPF and VRRP become one config of
   FRR, and how its daemons take a change while their sessions stay up.
5. [VRFs and policy routing](course/vrfs-and-policy-routing.md): VRFs as tables of their own, and
   the marks that send a connection to a table that its destination would not pick.
6. [Edge services](course/edge-services.md): NAT64 and DNS64, DHCP and WireGuard, each as kinds,
   an output, a unit and lines of the firewall.
7. [Upgrades that hold routing](course/upgrades-that-hold-routing.md): the descriptor and the
   hooks that take a router out of its peers' paths before a reboot and bring it back.

Two deep dives go one level below a chapter. They are optional, and each one stands alone once
its chapter is read:

- [Routers in containers](course/routers-in-containers.md), after chapter 1: what a router takes
  from its host when it runs as a container, and what the flavor does differently there.
- [Conntrack zones and marks in the kernel](course/conntrack-zones-and-marks-in-the-kernel.md),
  after chapter 5: the order of the kernel's hooks on a router, and where a connection's zone and
  its marks are set, kept and read.

## Mechanisms

Each page explains one mechanism in full, and ends with its limits.

- [How a router works](overview.md): the kinds, outputs, effects, units and hooks of the flavor,
  the boot order and the management guard.
- [The router's firewall](firewall.md): the table, its chains, zones, policies and NAT rules.
- [BGP on a router](bgp.md): FRR's config, its check, its passwords, its reload and its daemons.
- [VRFs on a router](vrfs.md): the VRF devices, their members and what each feature does in one.
- [Policy routing on a router](policy-routing.md): the marks, the rules and the probed next hops.
- [NAT64 and DNS64 on a router](nat64-and-dns.md): the NAT64 instances and the resolvers.
- [DHCP on a router](dhcp.md): the servers, the delegated prefixes and the relays.
