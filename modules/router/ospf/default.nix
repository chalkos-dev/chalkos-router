# OSPF on router images with chalkos.router.bgp.enable. The FRR of the BGP feature also runs ospfd
# and ospf6d, and the output frr also renders the OSPF documents. The firewall accepts OSPF on the
# interfaces that are not passive, and BFD if bfd is set.
{
  chalkosLib,
  config,
  lib,
  refusalTests,
  routerTypes,
  ...
}:
let
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
in
{
  config = lib.mkIf config.chalkos.router.bgp.enable {
    chalkos.kinds = kinds;
    chalkos.router.frr.ospf = true;
    chalkos.outputs.frr.inputs = lib.attrNames kinds;
    chalkos.outputs.router-nftables.inputs = [ "OSPF" ];
    # chalkd provides the interfaces' authentication keys as credentials of frr.service.
    systemd.services.frr.chalkos.kinds = [ "OSPF" ];

    # Tests the kind's rules and refusals by the output frr's renderer. Each document in
    # tests/refusals.json is one case.
    chalkos.tests = refusalTests "ospf" ./tests/refusals.json // {
      ospf-kept = {
        before = ./tests/base.yaml;
        config = ./tests/base.yaml;
        node = "r1";
      };
      ospf-router-id-changed = {
        before = ./tests/base.yaml;
        config = ./tests/router-id-changed.yaml;
        node = "r1";
        refusals = [
          {
            kind = "OSPF";
            message = "the router ID of the VRF default stays 192.0.2.1; to change it, deliver the config without the VRF's OSPF document, which ends its adjacencies, and then with the new router ID";
          }
        ];
      };
      ospf-refused = {
        config = ./tests/refused.yaml;
        node = "r1";
        refusals = [
          {
            kind = "OSPF";
            name = "ospf";
            path = "spec.interfaces[1].name";
            message = "interface tenant0 is in the VRF tenant, not in the instance's VRF default";
          }
        ];
      };
    };
  };
}
