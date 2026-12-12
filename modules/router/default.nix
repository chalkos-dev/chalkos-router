# The router flavor: an image that imports this module forwards IPv4 and IPv6 packets between the
# node's interfaces and accepts the kinds of router.chalkos.dev. Each part is a file or directory
# below; sysctl.nix renders the Router's kernel settings, firewall/ the zone firewall, bgp/ BGP
# with FRR of ../frr, ospf/ OSPF and vrrp/ VRRP with the same FRR, vrf/ and policy-routing/ VRFs
# and policy routing, resolver/ the DNS resolvers, nat64/ NAT64, dhcp/ the DHCP servers,
# dhcp-relay/ the DHCP relays, ntp/ the time server, wireguard/ WireGuard, conntrack-sync/ the
# synchronisation of the connection tracking, shaper/ CAKE on uplinks, and diagnostics.nix adds
# the router's diagnostics.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  # chalkos-router's programs, built from the image's own nixpkgs, so an image of another
  # architecture gets binaries of its own.
  chalkos-router = pkgs.callPackage ../../nix/packages/chalkos-router.nix { };
  # The option types and CEL the router kinds share.
  routerTypes = import ./types.nix { inherit chalkosLib lib; };
  # The outputs of the flavor, which the examples' tests compare with golden files.
  outputs = [
    "router-sysctl"
    "router-nftables"
    "networkd"
    "router-probe"
  ]
  ++ lib.optional config.chalkos.router.bgp.enable "frr"
  ++ lib.optional config.chalkos.router.resolver.enable "unbound"
  ++ lib.optional config.chalkos.router.nat64.enable config.chalkos.router.nat64.backend
  ++ lib.optional config.chalkos.router.dhcp.enable "kea"
  ++ lib.optional config.chalkos.router.dhcpRelay.enable "dhcp-relay"
  ++ lib.optional config.chalkos.router.ntp.enable "chrony-server"
  ++ lib.optional config.chalkos.router.conntrackSync.enable "conntrackd";
in
{
  imports = [
    ./sysctl.nix
    ./firewall
    ./bgp
    ./ospf
    ./vrrp
    ./vrf
    ./policy-routing
    ./resolver
    ./nat64
    ./dhcp
    ./dhcp-relay
    ./ntp
    ./wireguard
    ./conntrack-sync
    ./shaper
    ../frr
    ./diagnostics.nix
    ./hooks.nix
    ./orchestration.nix
    ./container
  ];

  _module.args = {
    inherit chalkos-router routerTypes;
    # The image tests of each feature's refusal cases, from its tests/refusals.json.
    refusalTests = import ./refusal-tests.nix { inherit lib pkgs; };
  };

  chalkos.flavor = "router";
  chalkos.forwarding.enable = true;
  chalkos.kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };

  # The examples' tests run as the node r1 and compare each output with the golden files of
  # tests/<example>/<output>, or with no file where that directory is missing, as git keeps no
  # empty one.
  chalkos.tests =
    lib.mapAttrs (
      name: t:
      let
        dir = ./tests + "/${lib.removePrefix "router-" name}";
      in
      t
      // {
        node = "r1";
        outputs = lib.genAttrs outputs (
          output:
          let
            golden = dir + "/${output}";
          in
          if builtins.pathExists golden then golden else pkgs.emptyDirectory
        );
      }
    ) (chalkosLib.exampleTests "router" ../../examples)
    # The configs of the router-lab template's router and client and of the home lab's router,
    # which the image accepts.
    // {
      template-router-lab = {
        node = "router";
        config = ../../templates/router-lab/nodes/router.yaml;
      };
      template-router-lab-client = {
        node = "client";
        config = ../../templates/router-lab/nodes/client.yaml;
      };
      example-homelab = {
        node = "router";
        config = pkgs.writeText "homelab-router.yaml" (
          lib.concatMapStringsSep "---\n" builtins.readFile [
            ../../examples/homelab/router/router.yaml
            ../../examples/homelab/router/nat64.yaml
            ../../examples/homelab/router/secrets.yaml
          ]
        );
      };
    };
}
