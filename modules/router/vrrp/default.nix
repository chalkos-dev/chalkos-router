# VRRP on router images with chalkos.router.vrrp.enable, which is on by default, and
# chalkos.router.bgp.enable. The FRR of the BGP feature runs vrrpd. Several outputs render parts of
# it:
#
# - frr: each VRRP document's virtual router on its link.
# - networkd: a macvlan device per address family, with the virtual MAC address and the virtual
#   addresses. vrrpd holds the device down on a backup.
# - router-nftables: accepts VRRP on the link and puts the devices in the link's zone.
# - router-sysctl: keeps the link from answering ARP for the virtual addresses, and a backup from
#   routing through its devices.
# - kea, with DHCP: a virtual router with dhcp gates the DHCP servers of its VRF, so that they only
#   run on its master. router-vrrp-roles makes router-dhcp check the gates whenever vrrpd changes the
#   devices.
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
in
{
  options.chalkos.router.vrrp.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image's FRR runs vrrpd and the image accepts the kind VRRP. FRR runs VRRP, so this takes effect only where chalkos.router.bgp.enable is true too.";
  };

  config = lib.mkIf (config.chalkos.router.bgp.enable && config.chalkos.router.vrrp.enable) (
    lib.mkMerge [
      {
        chalkos.kinds = kinds;
        chalkos.router.frr.vrrp = true;
        # Written by bgp-shutdown before a reboot. It survives the reboot, and bgp-restore removes
        # it once the router routes again (hooks.nix).
        chalkos.router.frr.vrrpHold = "/var/lib/router/vrrp-hold";
        chalkos.outputs.frr.inputs = lib.attrNames kinds;
        chalkos.outputs.networkd.inputs = lib.attrNames kinds;
        chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
        chalkos.outputs.router-sysctl.inputs = lib.attrNames kinds;

        # Lists the virtual routers that track links or routes. While one of these is down,
        # frr.service's fill lowers the virtual router's priority. router-vrrp-track reloads
        # frr.service whenever a link or tracked route changes. It only reads the file when it
        # starts, so it restarts when the output changes.
        chalkos.router.frr.vrrpTrack = "${config.chalkos.outputs.frr.dir}/vrrp-track.json";
        # fill needs the next hops' flags to judge a route. zebra's routes use nexthop objects, and
        # the kernel only includes the flags of those in this mode. It is the kernel's default.
        boot.kernel.sysctl."net.ipv4.nexthop_compat_mode" = 1;
        systemd.services.router-vrrp-track = {
          description = "Reload FRR whenever a link or a virtual router's tracked route changes";
          after = [ "frr.service" ];
          wantedBy = [ "multi-user.target" ];
          path = [ config.systemd.package ];
          serviceConfig = chalkosLib.sandbox.hardened // {
            ExecStart = "${lib.getExe chalkos-router} vrrp track ${config.chalkos.router.frr.vrrpTrack}";
            Restart = "on-failure";
            RestartSec = 5;
            RestrictAddressFamilies = [
              "AF_UNIX"
              "AF_NETLINK"
            ];
          };
        };
        # The tracker exits if nothing is tracked, so a delivery that adds tracking has to start it.
        chalkos.effects.router-vrrp-track = {
          outputs = [ "frr" ];
          restart = [ "router-vrrp-track.service" ];
          start = true;
          after = [ "frr" ];
        };

        # networkd brings a device up once udev has initialised it. Holding a virtual router's
        # device down here means that no router has the virtual addresses, and no gated server runs,
        # until vrrpd makes it master.
        services.udev.extraRules = ''
          ACTION=="add", SUBSYSTEM=="net", KERNEL=="vrrp[46]-*", RUN+="${lib.getExe pkgs.chalkos.iproute2-ip} link set %k protodown on"
        '';

        # Tests the kind's rules and refusals by the renderers. Each document in tests/refusals.json
        # is one case.
        chalkos.tests = refusalTests "vrrp" ./tests/refusals.json // {
          vrrp-kept = {
            before = ./tests/base.yaml;
            config = ./tests/base.yaml;
            node = "r1";
          };
          vrrp-interface-changed = {
            before = ./tests/base.yaml;
            config = ./tests/interface-changed.yaml;
            node = "r1";
            refusals = [
              {
                kind = "VRRP";
                message = "the virtual router 1 stays on lan0, as networkd moves its devices to no other link; to move it, deliver the config without it and then with the new interface";
              }
            ];
          };
        };
      }
      (lib.mkIf config.chalkos.router.dhcp.enable {
        chalkos.outputs.kea.inputs = lib.attrNames kinds;
        # router-dhcp only runs a gated server while one of its gate's devices is up, as on the
        # master. This unit makes router-dhcp check again after each change.
        systemd.services.router-vrrp-roles = {
          description = "Run the DHCP servers of the virtual routers with dhcp on their masters";
          after = [ "router-dhcp.service" ];
          wantedBy = [ "multi-user.target" ];
          path = [ config.systemd.package ];
          serviceConfig = chalkosLib.sandbox.hardened // {
            ExecStart = "${lib.getExe chalkos-router} vrrp watch ${config.chalkos.outputs.kea.dir} router-dhcp.service";
            Restart = "always";
            RestartSec = 5;
            RestrictAddressFamilies = [
              "AF_UNIX"
              "AF_NETLINK"
            ];
          };
        };
      })
    ]
  );
}
