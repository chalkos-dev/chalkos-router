# The router's hooks and its part of the orchestration descriptor: the facts the orchestration
# reads, the router's section of chalkctl status and the console, its routes as the operation
# chalkctl router routes, whether its BGP sessions are up, whether it carries the routes while
# another router reboots, and the graceful shutdown of its sessions around its own reboot, which
# orchestration.nix runs. chalkos-router-hooks reads FRR through vtysh, as a member of frrvty, the
# group of FRR's sockets, the kernel through netlink and networkd's LLDP neighbours through
# networkctl, whose varlink socket admits every user. bgp-shutdown and bgp-restore write the
# marker of the shutdown in /run/router and the VRRP hold in /var/lib/router, which
# chalkos-router-frr fill reads, and reload frr.service. release-hold ends the hold as bgp-restore
# does, for an operator whose run was abandoned: chalkctl router release-hold --node r1.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  chalkos-router-hooks = pkgs.callPackage ../../nix/packages/chalkos-router-hooks.nix { };
  frr = config.chalkos.router.frr.enable;
  # The status reports Jool's instances; TAYGA's units report themselves.
  nat64 = config.chalkos.router.nat64.enable && config.chalkos.router.nat64.backend == "jool";
  joolDir = config.chalkos.outputs.jool.dir;
  dhcp = config.chalkos.router.dhcp.enable;
  keaDir = config.chalkos.outputs.kea.dir;
  relay = config.chalkos.router.dhcpRelay.enable;
  relayDir = config.chalkos.outputs.dhcp-relay.dir;
  # The outputs' directories the status reads, below the hidden /run/chalkos.
  outputs = lib.optional nat64 joolDir ++ lib.optional dhcp keaDir ++ lib.optional relay relayDir;
  marker = "/run/router/bgp-shutdown";
  # The file that keeps the virtual routers shut down through the reboot, on /var, which the reboot
  # keeps.
  vrrpHold = config.chalkos.router.frr.vrrpHold;
  program = [
    (lib.getExe chalkos-router-hooks)
    "-systemctl"
    "${config.systemd.package}/bin/systemctl"
    "-marker"
    marker
    "-networkctl"
    "${config.systemd.package}/bin/networkctl"
  ]
  ++ lib.optionals frr [
    "-vtysh"
    "${config.chalkos.router.frr.package}/bin/vtysh"
  ]
  ++ lib.optional config.chalkos.router.frr.ospf "-ospf"
  ++ lib.optional config.chalkos.router.frr.vrrp "-vrrp"
  ++ lib.optionals (vrrpHold != null) [
    "-vrrp-hold"
    vrrpHold
  ]
  ++ lib.optionals nat64 [
    "-jool"
    "${pkgs.jool-cli}/bin/jool"
    "-nsenter"
    "${pkgs.util-linux}/bin/nsenter"
    "-nat64-dir"
    joolDir
  ]
  ++ lib.optionals dhcp [
    "-kea-dir"
    keaDir
  ]
  ++ lib.optionals relay [
    "-relay-dir"
    relayDir
  ];
  # Netlink for the kernel's routes, and FRR's sockets on an image that runs FRR.
  sandbox =
    chalkosLib.sandbox.hardened
    // {
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_NETLINK"
      ];
    }
    // lib.optionalAttrs frr { SupplementaryGroups = [ "frrvty" ]; };
  reader = chalkosLib.hook {
    inherit program sandbox;
    role = "reader";
  };
  # The status asks Jool about each NAT64 instance in the instance's network namespace, which
  # nsenter enters: setns takes CAP_SYS_ADMIN and a namespace of that type, and Jool's statistics
  # CAP_NET_ADMIN. The output jool's files, below the hidden /run/chalkos, tell the instances; the
  # path may be missing, as in maintenance mode. It asks each DHCP server of the output kea's
  # configs for its leases on its control socket in /run/kea, which admits the group kea, and
  # systemd for the state of each DHCP relay of the output dhcp-relay's configs.
  status = chalkosLib.hook {
    inherit program;
    role = "reader";
    sandbox =
      sandbox
      // lib.optionalAttrs nat64 {
        CapabilityBoundingSet = [
          "CAP_SYS_ADMIN"
          "CAP_NET_ADMIN"
        ];
        RestrictNamespaces = "net";
      }
      // lib.optionalAttrs dhcp {
        SupplementaryGroups = sandbox.SupplementaryGroups or [ ] ++ [ "kea" ];
      }
      // lib.optionalAttrs (outputs != [ ]) {
        BindReadOnlyPaths = map (dir: "-${dir}") outputs;
      };
  };
  # The shutdown's hooks write the marker and the VRRP hold and ask systemd to reload frr.service,
  # as root over its private socket; they take the operator role, as every write hook does by
  # default.
  writer = chalkosLib.hook {
    inherit program;
    sandbox = sandbox // {
      ReadWritePaths = [ "/run/router" ] ++ lib.optional (vrrpHold != null) (dirOf vrrpHold);
    };
  };
in
{
  chalkos.hooks = {
    facts = reader;
    inherit status;
    routes = reader;
    routing = reader;
    peer-carries = reader;
    bgp-shutdown = writer;
    bgp-restore = writer;
    release-hold = writer;
  };
  systemd.tmpfiles.rules = [
    "d /run/router 0755 root root -"
  ]
  ++ lib.optional (vrrpHold != null) "d ${dirOf vrrpHold} 0755 root root -";

  chalkos.orchestration = {
    status.hook = config.chalkos.hooks.status;
    commands.names = [ "router" ];
    # chalkctl router routes --node r1: the kernel's routes of the main table, then the paths BGP
    # selected and the routes OSPF gave zebra, each a table.
    # chalkctl router release-hold --node r1: ends the hold of a run that was abandoned, which
    # keeps the router's virtual routers shut down through every later reboot.
    # chalkctl router release-hold --node r1: ends the hold of a run that was abandoned, which
    # keeps the router's virtual routers shut down through every later reboot, once the router
    # routes, or at once with --force.
    operations.release-hold = chalkosLib.operation {
      help = "End a router's hold of an abandoned upgrade, so its virtual routers run again";
      args = {
        node = lib.mkOption {
          type = lib.types.str;
          description = "The router, by its name.";
        };
        force = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Release the hold while the router does not route yet, as with an upstream that stays down.";
        };
      };
      steps = [
        (config.chalkos.hooks.release-hold.on
          (chalkosLib.on.anyOf (chalkosLib.cel "node.name == args.node"))
          {
            args.force = chalkosLib.cel "args.force";
            output = {
              name = "released";
              type = "text";
            };
          }
        )
      ];
    };
    operations.routes = chalkosLib.operation {
      help = "List a router's routes: the kernel's, the paths BGP selected and OSPF's";
      args = {
        node = lib.mkOption {
          type = lib.types.str;
          description = "The router, by its name.";
        };
        prefix = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = "Only the routes within this address range, such as 2001:db8::/32.";
        };
        protocol = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = "Only the kernel's routes of this protocol, such as kernel, static, ra, dhcp, bgp or ospf.";
        };
        table = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = "The kernel's routing table: main, local, default, all or a number; empty for main.";
        };
      };
      steps =
        map
          (
            source:
            config.chalkos.hooks.routes.on (chalkosLib.on.anyOf (chalkosLib.cel "node.name == args.node")) {
              name = source;
              args = {
                inherit source;
                prefix = chalkosLib.cel "args.prefix";
                protocol = chalkosLib.cel "args.protocol";
                table = chalkosLib.cel "args.table";
              };
              output = {
                name = source;
                type = "table";
              };
            }
          )
          [
            "kernel"
            "bgp"
            "ospf"
          ];
    };
  };
}
