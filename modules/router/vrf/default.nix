# The comments # --8<-- mark the section the docs include.

# VRFs on router images. chalkos-router render networkd renders the VRF documents and passes them to
# chalkos's networkd renderer. The result is a unit per VRF device and VRF= in the Networks of its
# links.
#
# On reload, networkd creates new VRFs but does not change the table of an existing one or remove
# one without a unit. router-vrf therefore removes such VRFs first, and networkd creates changed
# ones anew. networkd also keeps a WireGuard device without a unit, with its keys and peers, so
# router-vrf removes those too.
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
  # The directories from which networkd reads .netdev units, in networkd's order.
  netdevDirs = [
    "/etc/systemd/network"
    config.chalkos.outputs.networkd.dir
    "/usr/local/lib/systemd/network"
    "/usr/lib/systemd/network"
  ];
  # The VRF example with the strict reverse-path filter, for the test router-vrf-strict. The example
  # itself uses the default, loose.
  vrfStrict =
    let
      vrf = builtins.readFile ../../../examples/vrf.yaml;
      management = "  management: {interfaces: [eth0]}\n";
    in
    assert lib.assertMsg (lib.length (lib.splitString management vrf) == 2)
      "the VRF example's Router gives its management interfaces once, on the line `management: {interfaces: [eth0]}`, after which the test router-vrf-strict sets its rpFilter";
    pkgs.writeText "vrf-strict.yaml" (
      lib.replaceStrings [ management ] [ "${management}  rpFilter: strict\n" ] vrf
    );
  # Removes the kernel VRFs that no .netdev declares with their table, and the WireGuard devices,
  # virtual routers' devices and Shapers' IFB devices that no .netdev declares.
  prune = lib.escapeShellArgs (
    [
      (lib.getExe chalkos-router)
      "vrf"
      "prune"
    ]
    ++ netdevDirs
  );
in
{
  chalkos.kinds = kinds;

  # --8<-- [start:inputs]
  # The router flavor renders networkd's output, so that it can include the VRF documents.
  chalkos.outputs.networkd = {
    inputs = lib.attrNames kinds;
    render = "${lib.getExe chalkos-router} render networkd ${config.system.build.chalkosNetworkdSchemas}";
  };
  # The firewall needs the VRFs and their links, and FRR needs the VRFs.
  chalkos.outputs.router-nftables.inputs = [
    "VRF"
    "Network"
  ];
  chalkos.outputs.frr = lib.mkIf config.chalkos.router.bgp.enable { inputs = [ "VRF" ]; };
  # --8<-- [end:inputs]
  chalkos.effects.vrf = chalkosLib.reloadOn { outputs = [ "networkd" ]; } [ "router-vrf.service" ];

  # Both effects run when the networkd output changes. The cleanup must run before networkd reloads,
  # also when a recovery restarts the failed cleanup unit.
  chalkos.effects.networkd.after = [ "vrf" ];

  # Each document in tests/refusals.json is one case. This is an import because the tests below set
  # attributes of chalkos.tests.
  imports = [ { chalkos.tests = refusalTests "vrf" ./tests/refusals.json; } ];

  # With the strict reverse-path filter, the ruleset must accept neighbour discovery from link-local
  # sources on the VRFs' devices before the fib check.
  chalkos.tests.router-vrf-strict = {
    node = "r1";
    config = vrfStrict;
    outputs.router-nftables = ../tests/vrf-strict/router-nftables;
  };

  # Tests the rules of the VRF kinds. vrf-unmatched tests that the model refuses a VRF's interface
  # without a matching Network.
  chalkos.tests.vrf-refused = {
    node = "r1";
    config = ./tests/refused.yaml;
    refusals = [
      {
        kind = "FirewallZone";
        message = "FirewallZone empty: a FirewallZone names an interface or a VRF; give it interfaces, vrfs or both";
      }
      {
        kind = "VRF";
        message = "VRF main uses table 253, 254 or 255, which the kernel keeps for the default VRF; give it another number";
      }
    ];
  };
  # --8<-- [start:unmatched]
  chalkos.tests.vrf-unmatched = {
    node = "r1";
    config = ./tests/unmatched.yaml;
    refusals = [
      {
        kind = "VRF";
        name = "tenant";
        path = "spec.interfaces[0]";
        message = "VRF tenant names the interface eth9, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so give it one";
      }
    ];
  };
  # --8<-- [end:unmatched]

  # At boot, the cleanup must also run before networkd.
  systemd.services.router-vrf = {
    description = "Remove the VRFs, WireGuard devices and virtual routers' devices the config no longer declares";
    after = [ "chalkos-config.service" ];
    before = [ "systemd-networkd.service" ];
    wantedBy = [ "multi-user.target" ];
    unitConfig.DefaultDependencies = false;
    path = [ pkgs.chalkos.iproute2-ip ];
    serviceConfig = chalkosLib.sandbox.hardened // {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = prune;
      ExecReload = prune;
      CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
      RestrictAddressFamilies = [
        "AF_NETLINK"
        "AF_UNIX"
      ];
    };
  };
}
