# NAT64 on router images with chalkos.router.nat64.enable. chalkos.router.nat64.backend selects the
# translator. Jool is a kernel module with a tool. TAYGA translates in user space through a TUN
# device, so it also runs on the container platform, which cannot load kernel modules.
#
# The output jool or tayga renders one instance and its link per NAT64 document.
# router-nat64.service sets up the instances, their namespaces, links and routes from the rendered
# files, at boot and after each change. With TAYGA, each instance runs as
# router-tayga@<name>.service in its namespace.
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
  # Sets up the instances from the output's files:
  #
  # - <name>.json is Jool's config,
  # - <name>.conf is TAYGA's config and <name>.nft the source NAT of its namespace,
  # - <name>.veth is the link's config.
  #
  # Each instance runs in the namespace nat64-<name>, which the veth pair n64-<name> connects to its
  # VRF. The instances' prefixes and pools are routed to the links with protocol 64. BGP announces
  # them if one of its networks lists them.
  #
  # The command checks all files first and changes nothing if one is invalid. With `stop`, or if the
  # output directory is missing (maintenance mode), it removes everything. pkg/nat64/apply.go lists
  # the steps.
  nat64 = "${lib.getExe chalkos-router} nat64 apply ${cfg.backend} ${dir}";
  # router-nat64's runtime directory. chalkos-router keeps the config of each running TAYGA instance
  # there, as <name>.conf, and finds it through $RUNTIME_DIRECTORY.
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
    # Loaded at boot, so that the image's module check proves that the module and its dependencies
    # exist.
    boot.extraModulePackages = lib.optional (!tayga) config.boot.kernelPackages.jool;
    boot.kernelModules = lib.optional (!tayga) "jool";

    chalkos.outputs.jool = lib.mkIf (!tayga) {
      # The VRFs determine the tables and the links' membership. The Networks list the static
      # addresses, which must not be in a pool.
      inputs = lib.attrNames kinds ++ [
        "VRF"
        "Network"
      ];
      render = "${lib.getExe chalkos-router} render jool";
      # jool file check reads a file like file handle does, but does not need the kernel module.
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
    # The firewall forwards, translates and tracks connections on the NAT64s' links. networkd must
    # leave the links unmanaged.
    chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
    chalkos.outputs.networkd.inputs = lib.attrNames kinds;

    systemd.services.router-nat64 = {
      description = "Run the router's NAT64 instances";
      # At boot, networkd first has to create the VRFs that the links join, and the firewall has to
      # load its rules for the links.
      after = [
        "chalkos-config.service"
        "router-firewall.service"
        "systemd-networkd.service"
      ];
      before = [ "frr.service" ];
      wantedBy = [ "multi-user.target" ];
      # chalkos-router runs jool, ip and nsenter, and sysctl in each instance's namespace. With
      # TAYGA it also runs tayga and nft in the namespace, and systemctl to control TAYGA's units.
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
        # ip netns add mounts a namespace on /run/netns, which must be visible on the host. The unit
        # therefore cannot have its own mount namespace, which each of these options would create:
        # ProtectSystem, PrivateTmp, PrivateDevices, ProtectHome, ProtectKernelLogs,
        # ProtectKernelModules, ProtectControlGroups, ProtectKernelTunables, NoExecPaths and
        # ExecPaths. Without them, it may run programs from outside the store.
        #
        # Mounting and entering a namespace needs CAP_SYS_ADMIN and the mount system calls.
        # RestrictNamespaces only allows network namespaces. jool, ip and the namespaces' sysctls
        # need CAP_NET_ADMIN.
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
          # For the configs of the running TAYGA instances.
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

    # One TAYGA instance, in its NAT64's namespace. It uses the device tayga, which router-nat64
    # creates and routes to, and the config in router-nat64's runtime directory. router-nat64 starts
    # and stops it. TAYGA's state directory has its dynamic map of the IPv4 address it gave each
    # IPv6 host.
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
        # Needed to attach to the persistent TUN device that router-nat64 created.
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

    # Each document in tests/refusals.json is one case.
    chalkos.tests = refusalTests "nat64" ./tests/refusals.json;
  };
}
