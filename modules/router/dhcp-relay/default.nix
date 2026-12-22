# DHCP relays on router images with chalkos.router.dhcpRelay.enable, which is on by default. dnsmasq
# runs in relay-only mode with the configs that the output dhcp-relay renders:
#
# - dnsmasq-relay.conf for the default VRF, run by dnsmasq-relay.service
# - dnsmasq-relay-<vrf>.conf for another VRF, run by dnsmasq-relay@<vrf>.service (../per-vrf.nix)
#
# dnsmasq only reads its relays when it starts, so router-dhcp-relays restarts it after a change. A
# relay keeps no state and looks up its links' addresses for each request, so it can start before
# its links exist.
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
  inherit (pkgs) dnsmasq;
  dir = config.chalkos.outputs.dhcp-relay.dir;
  # The sandbox of a relay. dnsmasq runs as the user dnsmasq and needs its capabilities for ports 67
  # and 547, for DHCPv6's ICMPv6 socket and for the ARP entries of DHCPv4 clients without an
  # address. It writes no lease file and no PID file.
  #
  # conf is the config's file name without .conf: dnsmasq-relay for the default VRF,
  # dnsmasq-relay-%I for another.
  serviceConfig =
    conf:
    hardened
    // {
      ExecStart = "${dnsmasq}/bin/dnsmasq --keep-in-foreground --log-facility=- --pid-file= --conf-file=${dir}/${conf}.conf";
      Restart = "on-failure";
      RestartSec = 5;
      User = "dnsmasq";
      Group = "dnsmasq";
      AmbientCapabilities = [
        "CAP_NET_BIND_SERVICE"
        "CAP_NET_RAW"
        "CAP_NET_ADMIN"
      ];
      CapabilityBoundingSet = [
        "CAP_NET_BIND_SERVICE"
        "CAP_NET_RAW"
        "CAP_NET_ADMIN"
      ];
      RuntimeDirectory = "dnsmasq-relay";
      RuntimeDirectoryPreserve = true;
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_NETLINK"
        "AF_INET"
        "AF_INET6"
      ];
    };
  after = [
    "chalkos-config.service"
    "router-firewall.service"
    "systemd-networkd.service"
  ];
in
{
  options.chalkos.router.dhcpRelay.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image carries dnsmasq, which relays DHCP requests, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf config.chalkos.router.dhcpRelay.enable {
    chalkos.kinds = kinds;

    # Fixed IDs, for the same reason as FRR's (../../frr). 332 is free in NixOS's ids.nix.
    users.users.dnsmasq = {
      isSystemUser = true;
      uid = 332;
      group = "dnsmasq";
      description = "dnsmasq DHCP relays";
    };
    users.groups.dnsmasq.gid = 332;

    chalkos.outputs.dhcp-relay = {
      # The VRFs and Networks determine each link's VRF and addresses. The DHCPSubnets show the VRFs
      # and address families that Kea already serves, and the NAT64s the links that a relay must not
      # use.
      inputs =
        lib.attrNames kinds
        ++ [
          "VRF"
          "Network"
        ]
        ++ lib.optional config.chalkos.router.dhcp.enable "DHCPSubnet"
        ++ lib.optional config.chalkos.router.nat64.enable "NAT64";
      render = "${lib.getExe chalkos-router} render dhcp-relay";
      check = chalkosLib.check.each "*.conf" [
        "${dnsmasq}/bin/dnsmasq"
        "--test"
        "--conf-file=$FILE"
      ];
    };
    # The firewall opens each relay's ports.
    chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
    # Runs when a relay changes and when networkd creates a VRF anew.
    chalkos.effects.dhcp-relay = {
      outputs = [
        "dhcp-relay"
        "networkd"
      ];
      reload = [ "router-dhcp-relays.service" ];
      after = [
        "networkd"
        "router-nftables"
      ];
    };

    # Each document in tests/refusals.json is one case.
    chalkos.tests = refusalTests "dhcp-relay" ./tests/refusals.json;

    systemd.services = {
      dnsmasq-relay = {
        description = "dnsmasq's DHCP relay of the default VRF";
        inherit after;
        unitConfig.ConditionPathExists = "${dir}/dnsmasq-relay.conf";
        serviceConfig = serviceConfig "dnsmasq-relay";
      };
      "dnsmasq-relay@" = perVRF.vrfService {
        name = "dnsmasq-relay";
        description = "dnsmasq's DHCP relay of the VRF %I";
        inherit after;
        conf = "${dir}/dnsmasq-relay-%I.conf";
        serviceConfig = serviceConfig "dnsmasq-relay-%I";
      };
      router-dhcp-relays = perVRF.reconciler {
        service = "relay";
        inherit dir;
        description = "Run the router's DHCP relays";
      };
    };
  };
}
