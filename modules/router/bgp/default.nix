# The comments # --8<-- mark the section the docs include.

# BGP on router images with chalkos.router.bgp.enable, which is on by default. FRR
# (nixosModules.frr) runs the BGP instances. The output frr renders their config from the node's BGP
# documents, and the firewall opens each BGPPeer's ports.
{
  chalkos-router,
  chalkosLib,
  config,
  lib,
  pkgs,
  refusalTests,
  routerTypes,
  ...
}:
let
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  render = "${lib.getExe chalkos-router} render";
in
{
  options.chalkos.router.bgp.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image carries FRR, which runs BGP, BFD, OSPF and VRRP, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}, OSPF and VRRP. chalkos.router.vrrp.enable turns VRRP off on its own.";
  };

  config = lib.mkIf config.chalkos.router.bgp.enable {
    chalkos.kinds = kinds;

    chalkos.router.frr = {
      enable = true;
      # Written by bgp-shutdown before a reboot, which clears it (hooks.nix).
      shutdownMarker = "/run/router/bgp-shutdown";
      rendered = "${config.chalkos.outputs.frr.dir}/frr.conf";
      # The config of a node without a rendered one, as in maintenance mode. FRR then runs no BGP.
      fallback = pkgs.runCommand "frr-fallback.conf" { } ''
        mkdir out
        echo '{"node": {"name": ""}, "documents": {}}' | OUT=$PWD/out ${render} frr
        cp out/frr.conf $out
      '';
    };

    # --8<-- [start:output]
    chalkos.outputs.frr = {
      # A peer's interfaces match the links in the Network documents, so the output needs those too.
      inputs = lib.attrNames kinds ++ [ "Network" ];
      render = "${render} frr";
      inherit (config.chalkos.router.frr) check;
    };
    # The firewall opens each peer's ports.
    chalkos.outputs.router-nftables.inputs = [ "BGPPeer" ];
    # --8<-- [end:output]
    # --8<-- [start:effect]
    # Reloading a failed frr.service restarts it, which also fills the config in. A new peer's ports
    # must be open before FRR reloads.
    chalkos.effects.frr = {
      outputs = [ "frr" ];
      reload = [ "frr.service" ];
      after = [
        "networkd"
        "router-nftables"
      ];
      # zebra does not install a route whose source address is on no link, and does not retry when
      # the address appears. networkd configures a new address only after its reload, so wait for
      # it.
      waitFor = {
        description = "the source addresses of BGP's routes to be on links";
        argv = [
          (lib.getExe chalkos-router)
          "frr"
          "sources-ready"
          config.chalkos.outputs.frr.dir
        ];
      };
    };
    # --8<-- [end:effect]

    # Tests the rules of BGP's kinds and a refusal by the output frr's renderer. Each document in
    # tests/refusals.json is one case.
    chalkos.tests = refusalTests "bgp" ./tests/refusals.json // {
      bgp-kept = {
        before = ./tests/base.yaml;
        config = ./tests/base.yaml;
        node = "r1";
      };
      bgp-route-source = {
        config = ./tests/route-source.yaml;
        node = "r1";
      };
      bgp-local-as = {
        config = ./tests/local-as.yaml;
        node = "r1";
      };
      bgp-asn-changed = {
        before = ./tests/base.yaml;
        config = ./tests/asn-changed.yaml;
        node = "r1";
        refusals = [
          {
            kind = "BGP";
            name = "bgp";
            path = "spec.asn";
            message = "the AS number stays 64512; to change it, deliver the config without the BGP document, which ends the router's sessions, and then with the new AS number";
          }
        ];
      };
      bgp-refused = {
        config = ./tests/refused.yaml;
        node = "r1";
        refusals = [
          {
            kind = "BGPPeer";
            message = "BGPPeer both names not exactly one of address, interface, interfaces and listen; a peer is reached at an address, on an interface or on each interface of a list, or accepted from a listen range";
          }
          {
            kind = "BGPPeer";
            message = "BGPPeer both runs in the VRF default, BGPPeer transit runs in the VRF default: a peer's VRF needs a BGP document, which gives the router its AS number there";
          }
          {
            kind = "BGPPeer";
            message = "BGPPeer transit exchanges IPv4 routes at the IPv6 address 2001:db8::10 without extendedNextHop: true; the routes' next hops are IPv6 addresses, which a session carries with extendedNextHop alone";
          }
          {
            kind = "PrefixList";
            message = "PrefixList mixed has an entry of another family, or a ge or le outside its range: both lie from the prefix length to 32 for IPv4 or 128 for IPv6, and ge no higher than le";
          }
        ];
      };
      bgp-as-path = {
        config = ./tests/as-path.yaml;
        node = "r1";
        refusals = [
          {
            kind = "RoutingPolicy";
            name = "transit";
            path = "spec.terms[0].match.asPath";
            message = "asPath \"(1\" is no regular expression bgpd compiles: 1 ( are not closed";
          }
        ];
      };
    };

    systemd.services.frr = {
      # chalkd provides the peers' passwords as credentials of frr.service.
      chalkos.kinds = [ "BGPPeer" ];
      after = [ "router-firewall.service" ];
    };
  };
}
