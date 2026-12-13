# NAT64 on router images whose chalkos.router.nat64.enable is true, with the translator of
# chalkos.router.nat64.backend: Jool's kernel module and tool, or TAYGA, which translates in user
# space through a TUN device and so runs on the container platform, where no kernel module loads.
# The output jool or tayga renders an instance of the translator and its link per NAT64 document,
# and router-nat64.service brings the instances, their namespaces and links and the routes to them
# to the rendered files at boot and on each delivery that changes them. With TAYGA, it runs each
# instance as router-tayga@<name>.service in the instance's namespace.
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
  cfg = config.chalkos.router.nat64;
  inherit (chalkosLib.sandbox) hardened;
  tayga = cfg.backend == "tayga";
  kinds = import ./kinds.nix {
    inherit chalkosLib lib routerTypes;
    inherit (cfg) backend;
  };
  jool = pkgs.jool-cli;
  dir = config.chalkos.outputs.${cfg.backend}.dir;
  # chalkos-router nat64 apply brings the instances to the output's files (<name>.json, Jool's
  # file, or <name>.conf and <name>.nft, TAYGA's config and its namespace's source NAT, and
  # <name>.veth, the link's), each in the namespace nat64-<name> joined to its VRF by the veth pair
  # n64-<name>, and routes their prefixes and pools to the links with protocol 64, which BGP
  # announces when a network names it. It checks every file first and changes nothing when one is
  # refused; `stop` removes all, as does a missing output directory (maintenance mode).
  # pkg/nat64/apply.go gives the steps.
  nat64 = "${lib.getExe chalkos-router} nat64 apply ${cfg.backend} ${dir}";
  # router-nat64's runtime directory, where chalkos-router keeps the config each TAYGA instance runs,
  # <name>.conf, as $RUNTIME_DIRECTORY tells it.
  runDir = "router-nat64";
in
{
  imports = [ ./diagnostics.nix ];

  options.chalkos.router.nat64 = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether the image carries a NAT64 translator, `chalkos.router.nat64.backend`, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
    };
    backend = lib.mkOption {
      type = lib.types.enum [
        "jool"
        "tayga"
      ];
      default = if config.chalkos.platform.name == "container" then "tayga" else "jool";
      defaultText = lib.literalExpression ''if config.chalkos.platform.name == "container" then "tayga" else "jool"'';
      description = "The NAT64 translator: `jool`, Jool's kernel module, stateful by itself, or `tayga`, TAYGA in user space over a TUN device, which the source NAT of each instance's namespace makes stateful. TAYGA takes a `pool4` of one entry, with the default ports and protocols, and is the container platform's only choice, as a container loads no kernel module.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = !(config.chalkos.platform.name == "container" && cfg.backend == "jool");
        message = "chalkos.router.nat64.backend jool needs Jool's kernel module, which a container cannot load; set it to tayga on the container platform";
      }
    ];
    chalkos.kinds = kinds;
    # Loaded at boot, so the image's module check proves the tree holds it and what it depends on.
    boot.extraModulePackages = lib.optional (!tayga) config.boot.kernelPackages.jool;
    boot.kernelModules = lib.optional (!tayga) "jool";

    chalkos.outputs.jool = lib.mkIf (!tayga) {
      # The VRFs' tables and the links' membership, and the Networks' static addresses, which a
      # pool must not hold.
      inputs = lib.attrNames kinds ++ [
        "VRF"
        "Network"
      ];
      render = "${lib.getExe chalkos-router} render jool";
      # jool file check reads a file as file handle does, without the kernel.
      check = chalkosLib.check.each "*.json" [
        "${jool}/bin/jool"
        "file"
        "check"
        "$FILE"
      ];
    };
    chalkos.outputs.tayga = lib.mkIf tayga {
      inputs = lib.attrNames kinds ++ [
        "VRF"
        "Network"
      ];
      render = "${lib.getExe chalkos-router} render tayga";
    };
    chalkos.effects.nat64 = {
      outputs = [ cfg.backend ];
      reload = [ "router-nat64.service" ];
      after = [
        "networkd"
        "router-nftables"
      ];
    };
    # The firewall forwards, translates and tracks the NAT64s' links, and networkd leaves them
    # alone.
    chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
    chalkos.outputs.networkd.inputs = lib.attrNames kinds;

    systemd.services.router-nat64 = {
      description = "Run the router's NAT64 instances";
      # At boot, networkd creates the VRF each instance's link joins, and the firewall loads
      # rules for the NAT64 links before the instances start.
      after = [
        "chalkos-config.service"
        "router-firewall.service"
        "systemd-networkd.service"
      ];
      before = [ "frr.service" ];
      wantedBy = [ "multi-user.target" ];
      # chalkos-router runs jool, ip, nsenter and, in each instance's namespace, sysctl; with TAYGA
      # tayga and nft in the namespace and systemctl, which runs TAYGA's units.
      path = [
        pkgs.chalkos.iproute2-ip
        pkgs.util-linux
        pkgs.procps
      ]
      ++ (
        if tayga then
          [
            pkgs.tayga
            pkgs.nftables
            config.systemd.package
          ]
        else
          [ jool ]
      );
      serviceConfig =
        # ip netns add mounts a namespace on /run/netns, which the host must see, so the unit has no
        # mount namespace of its own: no ProtectSystem, PrivateTmp, PrivateDevices, ProtectHome,
        # ProtectKernelLogs, ProtectKernelModules, ProtectControlGroups, ProtectKernelTunables,
        # NoExecPaths or ExecPaths, each of which gives it one and keeps the namespaces from the
        # host. It thus may run programs from outside the store. Mounting a namespace and entering
        # it take CAP_SYS_ADMIN and the mount system calls, and RestrictNamespaces lets network
        # namespaces alone through; jool, ip and the namespaces' sysctls take CAP_NET_ADMIN.
        removeAttrs hardened [
          "ProtectSystem"
          "PrivateTmp"
          "PrivateDevices"
          "ProtectHome"
          "ProtectKernelLogs"
          "ProtectKernelModules"
          "ProtectControlGroups"
          "ProtectKernelTunables"
          "NoExecPaths"
          "ExecPaths"
        ]
        // {
          Type = "oneshot";
          RemainAfterExit = true;
          # The configs TAYGA's instances run.
          RuntimeDirectory = lib.mkIf tayga runDir;
          ExecStart = nat64;
          ExecReload = nat64;
          ExecStop = "${nat64} stop";
          CapabilityBoundingSet = [
            "CAP_NET_ADMIN"
            "CAP_SYS_ADMIN"
          ];
          RestrictAddressFamilies = [
            "AF_NETLINK"
            "AF_UNIX"
          ];
          RestrictNamespaces = "net";
          SystemCallFilter = [
            "@system-service"
            "@mount"
          ];
        };
    };

    # TAYGA of a NAT64, in its namespace, through the device tayga that router-nat64 made and
    # routes to, with the config router-nat64 keeps in its runtime directory. router-nat64 starts
    # and stops it, and stopping router-nat64 stops it. TAYGA keeps its dynamic map, which IPv4
    # address it gave each IPv6 host, in its state directory.
    systemd.services."router-tayga@" = lib.mkIf tayga {
      description = "TAYGA, the NAT64 %i";
      partOf = [ "router-nat64.service" ];
      serviceConfig = hardened // {
        Type = "notify";
        ExecStart = "${lib.getExe' pkgs.tayga "tayga"} --config /run/${runDir}/%i.conf --journal --nodetach";
        NetworkNamespacePath = "/run/netns/nat64-%i";
        StateDirectory = "router-tayga/%i";
        Restart = "on-failure";
        RestartSec = 5;
        # TAYGA attaches to the persistent TUN device router-nat64 made, which takes CAP_NET_ADMIN.
        CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
        PrivateDevices = false;
        DeviceAllow = [ "/dev/net/tun rw" ];
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
      };
    };

    # A case of the NAT64 rules per document of tests/refusals.json.
    chalkos.tests = refusalTests "nat64" ./tests/refusals.json;
  };
}
