# The comments # --8<-- mark the section the docs include.

# The router flavor. An image that imports this module forwards IPv4 and IPv6 between the node's
# interfaces and accepts the kinds of router.chalkos.dev. The parts are:
#
# - sysctl.nix: the Router's kernel settings
# - firewall/: the zone firewall
# - bgp/, ospf/ and vrrp/: routing protocols, run by the FRR of ../frr
# - vrf/ and policy-routing/: VRFs and policy routing
# - resolver/, dhcp/, dhcp-relay/ and ntp/: the DNS resolvers, DHCP servers, DHCP relays and time
#   server
# - nat64/ and wireguard/: NAT64 and WireGuard
# - conntrack-sync/: synchronisation of the connection tracking
# - shaper/: CAKE on uplinks
# - diagnostics.nix: the router's diagnostics
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  # Built from the image's own nixpkgs, so that an image of another architecture gets matching
  # binaries.
  chalkos-router = pkgs.callPackage ../../nix/packages/chalkos-router.nix { };
  # The option types and CEL expressions that the router kinds share.
  routerTypes = import ./types.nix { inherit chalkosLib lib; };
  # The flavor's outputs. The examples' tests compare them with golden files.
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
  # --8<-- [start:imports]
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
  # --8<-- [end:imports]

  _module.args = {
    inherit chalkos-router routerTypes;
    # Builds image tests from a feature's tests/refusals.json.
    refusalTests = import ./refusal-tests.nix { inherit lib pkgs; };
  };

  # --8<-- [start:flavor]
  chalkos.flavor = "router";
  chalkos.forwarding.enable = true;
  chalkos.kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  # --8<-- [end:flavor]

  # The examples' tests run as the node r1. They compare each output with the golden files in
  # tests/<example>/<output>. If that directory is missing, the output must be empty, because git
  # does not keep empty directories.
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
    # The image must accept the configs of the router-lab template and of the home lab's router.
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
