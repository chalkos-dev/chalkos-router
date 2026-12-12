# The router on the container platform, which runs on its host's kernel without udev: the router
# refuses settings of its host's kernel, router-links does what udev's rules do for a new network
# device elsewhere, and the image's tests are the container's own. The host loads the kernel
# modules the router's features use (docs/operate/containers.md lists them), and NAT64 translates
# with TAYGA (../nat64).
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
    # nf_conntrack_max is the host kernel's, which a container's network namespace cannot set.
    chalkos.kinds.Router.specRules = [
      {
        description = "On the container platform, the Router leaves conntrackMax unset.";
        rule = "!has(self.conntrackMax) || self.conntrackMax == null";
        message = "conntrackMax sets net.netfilter.nf_conntrack_max, which a container's network namespace cannot set as its host kernel's; leave it out and set it on the host";
      }
    ];

    # udev holds a virtual router's device down before networkd brings it up, and applies a new
    # device's keys of sysctl.d, such as the router's arp_ignore of a virtual router's devices. A
    # container runs no udev, so router-links does both for each device the kernel adds once it
    # started, which is before networkd. networkd may bring a device up before router-links holds it
    # down; vrrpd holds a backup's devices down once it runs.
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
      # It sets protodown and writes the devices' keys in /proc/sys/net, both with CAP_NET_ADMIN.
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

    # The examples' tests run on the router's images of other platforms. The container's are the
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
