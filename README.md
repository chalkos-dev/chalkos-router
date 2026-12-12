# chalkos-router

chalkos-router is the router flavor of [chalkos](https://chalkos.dev/), which builds API-driven,
immutable Linux distributions from NixOS modules. Its nodes are routers: a zone firewall with NAT,
BGP with BFD, OSPF, VRRP, VRFs and policy routing, NAT64 and DNS64, DHCP servers and relays,
WireGuard and a time server, each configured through chalkd's API as kinds of
`router.chalkos.dev/v1alpha1`. Upgrades hold BGP, OSPF and VRRP around each router's reboot.

Documentation: https://router.chalkos.dev/

## Try it

```sh
mkdir router-lab && cd router-lab
nix flake init -t github:chalkos-dev/chalkos-router#router-lab
```

The template runs a router and a client on its LAN as QEMU virtual machines; its `README.md` lists
the commands that build the image and create the lab. The
[quick start](https://router.chalkos.dev/get-started/quick-start/) walks through it, and the
[home lab guide](https://router.chalkos.dev/guides/home-lab/) runs a router on an amd64 machine,
from `examples/homelab`.

## Releases

release-please cuts the releases from the Conventional Commits on main. Each release pushes the
images `router-kvm`, `router-kvm-disk` (a KubeVirt containerDisk of `router-kvm`),
`router-metal` and `router-container` (a runnable OCI image for containerlab and Docker) to
`ghcr.io/chalkos-dev/chalkos-router`, and lists their digests in the release notes. cosign signs
all four, and `router-container`'s contract, which the image carries as an OCI referrer. Each image
carries a provenance attestation, and all but `router-kvm-disk` an SBOM attestation;
`router-kvm-disk` holds the same image as `router-kvm`, whose SBOM describes it. Verify an image
with:

```sh
cosign verify ghcr.io/chalkos-dev/chalkos-router/router-kvm:<tag> \
  --certificate-identity https://github.com/chalkos-dev/chalkos-router/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/chalkos-dev/chalkos-router/router-kvm:<tag> --repo chalkos-dev/chalkos-router
```

`<tag>` is a release's tag, such as `v0.10.0`. [Image
options](https://router.chalkos.dev/reference/image-options/) describes what the images carry.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) sets up the development shell, runs the tests and says how to
commit a change. Report a vulnerability privately, as [SECURITY.md](SECURITY.md) describes.

## Licence

chalkos-router is licensed under the [Apache License 2.0](LICENSE). Its images also contain
third-party software, each component under its own licence; [NOTICE](NOTICE) says where to get their
source.
