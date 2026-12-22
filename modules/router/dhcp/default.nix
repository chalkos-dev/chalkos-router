# DHCP on router images with chalkos.router.dhcp.enable, which is on by default. Kea's DHCPv4 and
# DHCPv6 servers run with the configs that the output kea renders:
#
# - kea-dhcp4.json and kea-dhcp6.json for the default VRF, run by kea-dhcp4.service and
#   kea-dhcp6.service
# - kea-dhcp4-<vrf>.json and kea-dhcp6-<vrf>.json for another VRF, run by kea-dhcp4@<vrf>.service and
#   kea-dhcp6@<vrf>.service (../per-vrf.nix)
#
# Kea refuses a config with a link that does not exist, and stops if that happens on a reload.
# router-dhcp therefore starts and reloads the servers once their links exist. The leases are in
# /var/lib/kea and survive a reload.
#
# Kea does not install routes for the prefixes its DHCPv6 server delegates. Its run_script hook,
# chalkos-router-dhcp6-pd, records each prefix in /var/lib/router-dhcp6-pd/records as the user kea.
# A change there starts router-dhcp6-routes, which routes each prefix to the link-local address that
# asked for it. It runs as root and only reads the records. kea owns the records' directory but not
# its parent, so it cannot replace the directory with another.
{
  chalkos-router,
  chalkosLib,
  config,
  lib,
  pkgs,
  routerTypes,
  ...
}:
let
  inherit (chalkosLib.sandbox) hardened;
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  perVRF = import ../per-vrf.nix {
    inherit
      chalkos-router
      chalkosLib
      config
      lib
      ;
  };
  kea = pkgs.callPackage ../../../nix/packages/kea.nix { };
  dir = config.chalkos.outputs.kea.dir;
  # The parent of the records and their staging directory. Root owns it, so that kea cannot replace
  # either directory.
  #
  # The hook writes each record to pdRecordsNew and then renames it into pdRecords, so that the path
  # unit only sees complete records. A rename needs both on the same mount, so the DHCPv6 server's
  # sandbox binds the whole parent.
  pdState = "/var/lib/router-dhcp6-pd";
  pdRecords = "${pdState}/records";
  pdRecordsNew = "${pdRecords}.new";
  # Kea's run_script hook. Kea passes only the hook point's name and the leases' variables, so the
  # hook is a link to chalkos-router whose name selects the command.
  #
  # Each delegated prefix has a file <link>_<prefix>_<length>, readable by every user. It contains
  # the link-local address that asked for the prefix and the end of the lease. Release, decline or
  # expiry removes it. The hook checks the link, address and length against patterns before it uses
  # them in a file name, and router-dhcp6-routes checks them again.
  pdHook =
    pkgs.runCommand "chalkos-router-dhcp6-pd" { meta.mainProgram = "chalkos-router-dhcp6-pd"; }
      ''
        mkdir -p $out/bin
        ln -s ${lib.getExe chalkos-router} $out/bin/chalkos-router-dhcp6-pd
      '';
  # The service of one server; family is dhcp4 or dhcp6. It runs as the user kea, with port 67 or
  # 547, sockets in /run/kea and leases in /var/lib/kea. The servers share these directories, which
  # stay when a server stops.
  #
  # DHCPv4 uses raw sockets. DHCPv6 uses UDP and runs pdHook; Kea only runs hooks from
  # KEA_HOOK_SCRIPTS_PATH. A server that stops by itself, for example because one of its links goes
  # away, is restarted every 5 seconds. Without a rendered config, as in maintenance mode, it does
  # not run.
  #
  # conf is the config's file name without .json: kea-<family> for the default VRF, kea-<family>-%I
  # for another.
  serviceConfig =
    family: conf:
    let
      v4 = family == "dhcp4";
      capabilities = [ "CAP_NET_BIND_SERVICE" ] ++ lib.optional v4 "CAP_NET_RAW";
    in
    hardened
    // {
      ExecStart = "${kea}/bin/kea-${family} -c ${dir}/${conf}.json";
      ExecReload = "${pkgs.coreutils}/bin/kill -HUP $MAINPID";
      Restart = "on-failure";
      RestartSec = 5;
      User = "kea";
      Group = "kea";
      AmbientCapabilities = capabilities;
      CapabilityBoundingSet = capabilities;
      # Kea logs to the journal, so it needs no lock for a log file.
      Environment = [
        "KEA_LOCKFILE_DIR=none"
      ]
      ++ lib.optional (!v4) "KEA_HOOK_SCRIPTS_PATH=${pdHook}/bin";
      RuntimeDirectory = "kea";
      RuntimeDirectoryMode = "0750";
      RuntimeDirectoryPreserve = true;
      StateDirectory = "kea";
      StateDirectoryMode = "0750";
      ReadWritePaths = lib.optional (!v4) "-${pdState}";
      UMask = "0027";
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_NETLINK"
        "AF_INET"
        "AF_INET6"
      ]
      ++ lib.optional v4 "AF_PACKET";
    };
  after = [
    "chalkos-config.service"
    "router-firewall.service"
    "systemd-networkd.service"
  ];
  # The server of a family for the default VRF, started by router-dhcp, and the template unit for
  # the other VRFs. DHCPv4's raw sockets work on the links themselves. Its UDP sockets need the
  # VRF's device to find the links' addresses.
  servers =
    family:
    let
      name = lib.toUpper (lib.removePrefix "dhcp" family);
    in
    {
      "kea-${family}" = {
        description = "Kea's DHCPv${name} server of the default VRF";
        inherit after;
        unitConfig.ConditionPathExists = "${dir}/kea-${family}.json";
        serviceConfig = serviceConfig family "kea-${family}";
      };
      "kea-${family}@" = perVRF.vrfService {
        name = "kea-${family}";
        description = "Kea's DHCPv${name} server of the VRF %I";
        inherit after;
        conf = "${dir}/kea-${family}-%I.json";
        serviceConfig = serviceConfig family "kea-${family}-%I";
      };
    };
in
{
  imports = [ ./diagnostics.nix ];

  options.chalkos.router.dhcp.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image carries Kea's DHCP servers, which chalkos-router builds from source, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf config.chalkos.router.dhcp.enable {
    chalkos.kinds = kinds;

    # Fixed IDs, for the same reason as FRR's (../../frr). 328 is free in NixOS's ids.nix.
    users.users.kea = {
      isSystemUser = true;
      uid = 328;
      group = "kea";
      description = "Kea DHCP servers";
    };
    users.groups.kea.gid = 328;

    chalkos.outputs.kea = {
      # The VRFs and Networks determine each link's VRF, addresses and router advertisements. The
      # NAT64s determine the links that a subnet must not use and the prefixes that must not be
      # delegated.
      inputs =
        lib.attrNames kinds
        ++ [
          "VRF"
          "Network"
        ]
        ++ lib.optional config.chalkos.router.nat64.enable "NAT64";
      render = "${lib.getExe chalkos-router} render kea ${lib.getExe pdHook}";
      # kea-dhcp4 -t and kea-dhcp6 -t refuse links that do not exist in the check's network
      # namespace, so each config is checked without its links.
      check = "${lib.getExe chalkos-router} check kea ${kea}/bin/kea-dhcp4 ${kea}/bin/kea-dhcp6";
    };
    # The firewall opens the DHCPv6 server's port on the links of IPv6 subnets.
    chalkos.outputs.router-nftables.inputs = [ "DHCPSubnet" ];
    # Runs when a subnet changes and when networkd creates a link or VRF anew. router-dhcp then
    # starts, reloads and stops the servers, after networkd has created their links and the firewall
    # has opened their ports.
    chalkos.effects.dhcp = {
      outputs = [
        "kea"
        "networkd"
      ];
      reload = [ "router-dhcp.service" ];
      after = [
        "networkd"
        "router-nftables"
      ];
    };

    systemd.services =
      servers "dhcp4"
      // servers "dhcp6"
      // {
        # Also starts router-dhcp6-routes, which routes the delegated prefixes.
        router-dhcp = perVRF.reconciler {
          service = "kea";
          inherit dir;
          description = "Run the router's DHCP servers";
          groups = [ "kea" ];
        };
        # Runs at boot after router-dhcp, and whenever chalkos-router-dhcp6-pd adds or removes a
        # record. It runs as root with only CAP_NET_ADMIN and only reads the records. The kernel
        # removes a route when its lease ends without a renewal.
        #
        # A run takes at most 30 seconds. A burst of leases can start it many times, so it has no
        # start limit.
        router-dhcp6-routes = {
          description = "Route the prefixes the router's DHCPv6 servers delegate";
          after = [ "router-dhcp.service" ];
          unitConfig.StartLimitIntervalSec = 0;
          wantedBy = [ "multi-user.target" ];
          path = [ pkgs.chalkos.iproute2-ip ];
          serviceConfig = hardened // {
            Type = "oneshot";
            ExecStart = "${lib.getExe chalkos-router} dhcp6 routes ${dir}";
            CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
            RestrictAddressFamilies = [
              "AF_UNIX"
              "AF_NETLINK"
            ];
            TimeoutStartSec = "30s";
          };
        };
      };
    systemd.paths.router-dhcp6-routes = {
      description = "Watch the prefixes the router's DHCPv6 servers delegate";
      wantedBy = [ "multi-user.target" ];
      pathConfig = {
        PathChanged = pdRecords;
        # A burst of leases can trigger it many times.
        TriggerLimitIntervalSec = 0;
      };
    };
    # The kernel drops the routes of a link that goes down. No record changes when the link comes
    # back, so a timer also restores the routes every minute.
    systemd.timers.router-dhcp6-routes = {
      description = "Route the prefixes the router's DHCPv6 servers delegate again";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnBootSec = "1min";
        OnUnitActiveSec = "1min";
      };
    };
    # The records' directory must exist before a server or the path unit uses it.
    systemd.tmpfiles.rules = [
      "d /var/lib/kea 0750 kea kea - -"
      "d ${pdState} 0755 root root - -"
      "d ${pdRecords} 0755 kea kea - -"
      "d ${pdRecordsNew} 0700 kea kea - -"
    ];
  };
}
