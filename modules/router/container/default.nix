# The comments # --8<-- mark the section the docs include.

# The router on the container platform. A container runs on its host's kernel and has no udev, so
# three things differ here:
#
# - The router refuses settings that belong to the host's kernel.
# - router-links does for new network devices what udev's rules do on other platforms.
# - The image has its own tests.
#
# The host has to load the kernel modules that the router's features use; docs/operate/containers.md
# lists them. NAT64 uses TAYGA (../nat64).

{
  chalkos-router,
  chalkosLib,
  config,
  lib,
  pkgs,
  refusalTests,
  ...
}:
{
  config = lib.mkIf (config.chalkos.platform.name == "container") {
    # --8<-- [start:conntrack]
    # nf_conntrack_max belongs to the host's kernel and cannot be set from a container's network
    # namespace.
    chalkos.kinds.Router.specRules = [
      {
        description = "On the container platform, the Router leaves conntrackMax unset.";
        rule = "!has(self.conntrackMax) || self.conntrackMax == null";
        message = "conntrackMax sets net.netfilter.nf_conntrack_max, which a container's network namespace cannot set as its host kernel's; leave it out and set it on the host";
      }
    ];
    # --8<-- [end:conntrack]

    # Elsewhere, udev holds a virtual router's device down before networkd brings it up. It also
    # applies the sysctl.d keys of a new device, such as arp_ignore on a virtual router's devices.
    # Without udev, router-links does both for each new device. It starts before networkd.
    #
    # networkd may still bring a device up before router-links holds it down. Once vrrpd runs, it
    # holds a backup's devices down.
    systemd.services.router-links = {
      description = "Prepare the network devices the kernel adds, as udev does outside a container";
      wantedBy = [ "multi-user.target" ];
      before = [
        "systemd-networkd.service"
        "shutdown.target"
      ];
      conflicts = [ "shutdown.target" ];
      unitConfig.DefaultDependencies = false;
      path = [ pkgs.chalkos.iproute2-ip ];
      # Setting protodown and writing the devices' keys in /proc/sys/net both need CAP_NET_ADMIN.
      serviceConfig = chalkosLib.sandbox.hardened // {
        Type = "notify";
        ExecStart = "${lib.getExe chalkos-router} links watch ${config.systemd.package}/lib/systemd/systemd-sysctl";
        Restart = "always";
        RestartSec = 1;
        CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
        ProtectKernelTunables = false;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_NETLINK"
        ];
      };
    };

    # The examples' tests run on the images of the other platforms. The container's tests cover the
    # nodes of the containerlab example and the platform's refusals.
    chalkos.tests =
      let
        lab = ../../../examples/containerlab;
        node = name: files: {
          node = name;
          config = pkgs.writeText "containerlab-${name}.yaml" (
            lib.concatMapStringsSep "---\n" builtins.readFile ([ (lab + "/cluster/system.yaml") ] ++ files)
          );
        };
      in
      lib.mkForce (
        refusalTests "container" ./tests/refusals.json
        // {
          containerlab-r1 = node "r1" [
            (lab + "/nodes/router.yaml")
            (lab + "/nodes/r1.yaml")
          ];
          containerlab-r2 = node "r2" [
            (lab + "/nodes/router.yaml")
            (lab + "/nodes/r2.yaml")
          ];
          containerlab-client = node "client" [ (lab + "/nodes/client.yaml") ];
        }
      );
  };
}
