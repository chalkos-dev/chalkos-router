# Connection tracking synchronisation on images with chalkos.router.conntrackSync.enable, which is
# on by default. conntrackd synchronises the router's connections with another router over the link
# in the ConntrackSync document. The output conntrackd renders its config, and a change restarts it.
# Without a ConntrackSync, conntrackd does not run. The firewall accepts conntrackd's port on that
# link from the other router.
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
  cfg = config.chalkos.router.conntrackSync;
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  dir = config.chalkos.outputs.conntrackd.dir;
in
{
  options.chalkos.router.conntrackSync.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image carries conntrackd, which synchronises the router's connection tracking with another router's, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf cfg.enable {
    chalkos.kinds = kinds;

    chalkos.outputs.conntrackd = {
      # The VRFs, Networks and WireGuards determine the link's VRF and address. Together with the
      # virtual routers they also determine the router's own addresses, whose connections are not
      # synchronised.
      inputs =
        lib.attrNames kinds
        ++ [
          "VRF"
          "Network"
        ]
        ++ lib.optional (config.chalkos.router.bgp.enable && config.chalkos.router.vrrp.enable) "VRRP"
        ++ lib.optional config.chalkos.router.wireguard.enable "WireGuard";
      render = "${lib.getExe chalkos-router} render conntrackd";
    };
    # The firewall opens conntrackd's port.
    chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
    # conntrackd only reads its config when it starts. The port must be open before it sends.
    chalkos.effects.conntrackd = {
      outputs = [ "conntrackd" ];
      restart = [ "conntrackd.service" ];
      after = [ "router-nftables" ];
    };

    # conntrackd uses ctnetlink to follow the kernel's connections and to add the other router's.
    boot.kernelModules = [ "nf_conntrack_netlink" ];
    systemd.services.conntrackd = {
      description = "Synchronise the router's connection tracking with another router's";
      after = [
        "systemd-networkd.service"
        "router-firewall.service"
      ];
      wantedBy = [ "multi-user.target" ];
      unitConfig.ConditionPathExists = "${dir}/conntrackd.conf";
      serviceConfig = chalkosLib.sandbox.hardened // {
        Type = "notify";
        ExecStart = "${pkgs.conntrack-tools}/bin/conntrackd -C ${dir}/conntrackd.conf";
        Restart = "always";
        RestartSec = 5;
        RuntimeDirectory = "conntrackd";
        # Needed to use ctnetlink and to bind the sync socket to the link.
        CapabilityBoundingSet = [
          "CAP_NET_ADMIN"
          "CAP_NET_RAW"
        ];
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_NETLINK"
          "AF_INET"
          "AF_INET6"
        ];
      };
    };

    # Each document in tests/refusals.json is one case.
    chalkos.tests = refusalTests "conntrack-sync" ./tests/refusals.json;
  };
}
