# Traffic shaping on images with chalkos.router.shaper.enable, which is on by default. A Shaper
# document puts CAKE on an uplink in both directions:
#
# - Upload: the output networkd renders CAKE at the upload rate into the link's Network.
# - Download: the output networkd renders an IFB device ifb-<name> with CAKE at the download rate.
#   router-shaper redirects the link's incoming traffic to it, because networkd cannot. It also
#   removes the redirects of links that are no longer shaped.
#
# The output router-shaper lists the links and devices. The diagnostic shaper shows their queueing
# disciplines.
{
  chalkos-router,
  chalkosLib,
  config,
  lib,
  refusalTests,
  routerTypes,
  ...
}:
let
  cfg = config.chalkos.router.shaper;
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  file = "${config.chalkos.outputs.router-shaper.dir}/shaper.json";
in
{
  options.chalkos.router.shaper.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image shapes uplinks with CAKE and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf cfg.enable {
    chalkos.kinds = kinds;
    chalkos.outputs.networkd.inputs = lib.attrNames kinds;
    chalkos.outputs.router-shaper = {
      # The Networks and VRFs determine which Network networkd uses for a shaped link.
      inputs = lib.attrNames kinds ++ [
        "Network"
        "VRF"
      ];
      render = "${lib.getExe chalkos-router} render router-shaper";
    };
    # router-shaper has to restart before router-vrf removes an unused IFB device, because a
    # redirect to a deleted device drops all incoming packets. It redirects to a new device once
    # networkd has created it. Without a Shaper it exits, so a delivery that adds one has to start
    # it.
    chalkos.effects.router-shaper = {
      outputs = [ "router-shaper" ];
      restart = [ "router-shaper.service" ];
      start = true;
    };
    chalkos.effects.vrf.after = [ "router-shaper" ];
    systemd.services.router-shaper = {
      description = "Redirect what arrives on the shaped links to their IFB devices";
      after = [ "systemd-networkd.service" ];
      wantedBy = [ "multi-user.target" ];
      serviceConfig = chalkosLib.sandbox.hardened // {
        # The unit counts as started when the first pass has removed the redirects of links that are
        # no longer shaped.
        Type = "notify";
        ExecStart = "${lib.getExe chalkos-router} shaper watch ${file}";
        CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_NETLINK"
        ];
        Restart = "on-failure";
        RestartSec = 5;
      };
    };
    chalkos.diagnostics.shaper = {
      description = "The queueing disciplines of the shaped links and their IFB devices, CAKE on each, with the bytes and packets each sent, dropped and held back.";
      command = [
        (lib.getExe chalkos-router)
        "diag"
        "shaper"
        file
      ];
      role = "reader";
      timeout = "10s";
    };
    chalkos.tests = refusalTests "shaper" ./tests/refusals.json;
  };
}
