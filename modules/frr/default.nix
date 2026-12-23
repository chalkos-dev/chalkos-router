# The comments # --8<-- mark the section the docs include.

# FRR as a separate NixOS module, nixosModules.frr, for any chalkos image that runs BGP. The router
# flavor imports it, and other flavors can too, such as chalkos-k8s for Kubernetes BGP.
#
# The module runs mgmtd, zebra, staticd, bfdd and bgpd. The option ospf adds ospfd and ospf6d, and
# vrrp adds vrrpd. An output of the image renders the whole config as frr.conf.
#
# Before the daemons start, frr.service runs chalkos-router-frr fill. It fills the peers' passwords
# and the OSPF keys in from the unit's credentials and writes /run/frr/frr.conf. A reload fills the
# config again and applies the changes with chalkos-router-frr reload, which keeps unaffected
# sessions up.
#
# Each daemon has its own unit, frr-<daemon>.service, which loads the daemon's part of the config.
# systemd restarts a failed daemon, like FRR's watchfrr would. If zebra fails, its clients stop too,
# and frr.service starts them again once zebra runs. No unit runs a shell. FRR is built without
# Python, SNMP, Lua and watchfrr.
#
# The image enables the module and sets the path of the rendered config and the fallback config for
# a node without one. If FRR should only run on nodes with BGP, the image also sets a marker file.
# It grants the kinds whose credentials frr.service needs through
# systemd.services.frr.chalkos.kinds.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.chalkos.router.frr;
  # Built from the image's own nixpkgs, so that an image of another architecture gets matching
  # binaries.
  frr = pkgs.callPackage ../../nix/packages/frr.nix { };
  chalkos-router-frr = pkgs.callPackage ../../nix/packages/chalkos-router-frr.nix { };
  inherit (chalkosLib.sandbox) hardened;
  # A config directory with only vtysh.conf, so that vtysh checks nothing but the rendered file.
  checkDir = pkgs.writeTextDir "vtysh.conf" "service integrated-vtysh-config\n";
  # Writes /run/frr/frr.conf from the rendered config or the fallback. Only root can read the file,
  # and it is replaced atomically.
  #
  # In password lines of peer groups and key lines of OSPF interfaces, the placeholder
  # @secret_<secret>.<key>@ is replaced by the unit's credential of that name. Placeholders
  # elsewhere stay. A password must have 1 to 80 printable characters without white space, and a key
  # 1 to 16. An invalid or missing credential fails the unit and leaves the old file in place.
  #
  # The route-map that sets the source of a VRF's routes is left out while the VRF lacks the
  # address. A start waits up to 15 seconds for the address; a reload does not wait.
  fill =
    sourceWait:
    lib.concatStringsSep " " (
      [
        "${lib.getExe chalkos-router-frr}"
        "fill"
        "-source-wait"
        sourceWait
      ]
      ++ lib.optionals (cfg.shutdownMarker != null) [
        "-shutdown-marker"
        cfg.shutdownMarker
      ]
      ++ lib.optionals (cfg.vrrpHold != null) [
        "-vrrp-hold"
        cfg.vrrpHold
      ]
      ++ lib.optionals (cfg.vrrpTrack != null) [
        "-vrrp-track"
        cfg.vrrpTrack
      ]
      ++ [
        cfg.rendered
        "${cfg.fallback}"
      ]
    );
  # chalkd writes frr.service's credentials once the node has config, so FRR does not run in
  # maintenance mode. The image can also set a marker file that its output writes when the node runs
  # BGP.
  condition = {
    ConditionPathIsDirectory = "/run/chalkos/credentials/frr";
  }
  // lib.optionalAttrs (cfg.marker != null) { ConditionPathExists = cfg.marker; };
  # The daemons, in the order FRR's scripts start them. after lists the daemons that must start
  # first. capabilities lists what a daemon keeps after it switches to the user frr; a daemon does
  # not start without them.
  #
  # The VTY's TCP port only listens on the loopback address, as in NixOS's FRR module. zebra's
  # netlink socket gets a buffer of 90 MB, enough for the routes of a full table. All daemons except
  # mgmtd are clients of zebra. mgmtd holds the config of staticd and zebra. bfdd sends its echo
  # packets through a packet socket.
  daemons = {
    mgmtd = {
      after = [ ];
      options = "-A 127.0.0.1";
      capabilities = [
        "CAP_NET_BIND_SERVICE"
        "CAP_NET_RAW"
        "CAP_NET_ADMIN"
        "CAP_SYS_ADMIN"
      ];
    };
    zebra = {
      after = [ "mgmtd" ];
      options = "-A 127.0.0.1 -s 90000000";
      capabilities = [
        "CAP_NET_ADMIN"
        "CAP_SYS_ADMIN"
        "CAP_NET_RAW"
      ];
    };
    bfdd = {
      after = [ "zebra" ];
      options = "-A 127.0.0.1";
      capabilities = [
        "CAP_NET_BIND_SERVICE"
        "CAP_SYS_ADMIN"
        "CAP_NET_RAW"
      ];
      families = [ "AF_PACKET" ];
    };
    bgpd = {
      after = [
        "zebra"
        "bfdd"
      ];
      options = "-A 127.0.0.1";
      capabilities = [
        "CAP_NET_BIND_SERVICE"
        "CAP_NET_RAW"
        "CAP_NET_ADMIN"
        "CAP_SYS_ADMIN"
      ];
    };
    staticd = {
      after = [
        "mgmtd"
        "zebra"
      ];
      options = "-A 127.0.0.1";
      capabilities = [ ];
    };
  }
  // lib.optionalAttrs cfg.ospf {
    ospfd = {
      after = [ "zebra" ];
      options = "-A 127.0.0.1";
      capabilities = [
        "CAP_NET_BIND_SERVICE"
        "CAP_NET_RAW"
        "CAP_NET_ADMIN"
        "CAP_SYS_ADMIN"
      ];
    };
    ospf6d = {
      after = [ "zebra" ];
      options = "-A 127.0.0.1";
      capabilities = [
        "CAP_NET_BIND_SERVICE"
        "CAP_NET_RAW"
        "CAP_SYS_ADMIN"
      ];
    };
  }
  // lib.optionalAttrs cfg.vrrp {
    # vrrpd sends gratuitous ARPs and unsolicited neighbour advertisements through packet sockets.
    vrrpd = {
      after = [ "zebra" ];
      options = "-A 127.0.0.1";
      capabilities = [ "CAP_NET_RAW" ];
      families = [ "AF_PACKET" ];
    };
  };
  unit = name: "frr-${name}.service";
  units = map unit (lib.attrNames daemons);
in
{
  imports = [ ./diagnostics.nix ];

  options.chalkos.router.frr = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether the image runs FRR, as a BGP feature sets it.";
    };
    rendered = lib.mkOption {
      type = lib.types.str;
      description = "Path of the rendered frr.conf, an output's file, whose password lines of peer groups peer-<name> and key lines of OSPF interfaces hold the placeholders @secret_<secret>.<key>@ that frr.service fills in. It holds only the commands chalkos-router-frr reload knows: a reload refuses any other, and the fill then neither waits for the route sources nor leaves out those its VRFs do not hold.";
    };
    fallback = lib.mkOption {
      type = lib.types.path;
      description = "frr.conf of a node without a rendered one, as in maintenance mode, which runs no BGP. It holds only the commands chalkos-router-frr reload knows, as the rendered one does.";
    };
    shutdownMarker = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/router/bgp-shutdown";
      description = "Path of a file while which exists the fill adds `bgp graceful-shutdown` to each BGP instance (RFC 8326), `max-metric router-lsa administrative` to each OSPFv2 instance, the cost 65535 to each OSPFv3 interface and `vrrp <vrid> shutdown` to each virtual router, so the peers and neighbours prefer other paths and another router of each link takes the virtual addresses before the node reboots; a hook writes it and reloads frr.service. A file in /run, which the reboot clears. null announces no shutdown.";
    };
    vrrpHold = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/var/lib/router/vrrp-hold";
      description = "Path of a file on storage that outlives a reboot, while which exists the fill adds `vrrp <vrid> shutdown` to each virtual router: a hook writes it with the shutdown marker before the node reboots and removes it once the node routes again, so the node takes no virtual addresses back before then. null holds no virtual router through a reboot.";
    };
    vrrpTrack = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/var/lib/chalkos/outputs/frr/vrrp-track.json";
      description = "Path of the virtual routers that track links and routes, an output's file: the fill asks the kernel for them over netlink and writes `vrrp <vrid> priority <priority>` of each virtual router one of whose links or routes is down in place of its own, router images run chalkos-router vrrp track, which reloads frr.service whenever a link or a tracked route changes; without it, the priorities follow them at FRR's start and reloads alone. null lowers no priority.";
    };
    ospf = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether FRR runs ospfd and ospf6d besides, for OSPFv2 and OSPFv3.";
    };
    vrrp = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether FRR runs vrrpd besides, for VRRP.";
    };
    marker = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Path of a file, an output's, without which FRR's units do not start, so a node whose config holds no BGP runs no FRR; null to start FRR on every node with config.";
    };
    package = lib.mkOption {
      type = lib.types.package;
      readOnly = true;
      default = frr;
      description = "The FRR the module runs, whose vtysh asks the daemons as a member of frrvty.";
    };
    check = lib.mkOption {
      type = lib.types.str;
      readOnly = true;
      # vtysh parses the config like the daemons do, but does not need them to run.
      default = "${lib.getExe pkgs.chalkos.chalkos-render} check run ${frr}/bin/vtysh --dryrun --config_dir ${checkDir} -f $OUT/frr.conf";
      description = "The check of an output that renders frr.conf.";
    };
  };

  config = lib.mkIf cfg.enable (
    lib.mkMerge [
      {
        # Fixed IDs. The images allocate other IDs from 999 down, so those would move when a feature
        # adds or drops a user. 329 and 330 are free in NixOS's ids.nix.
        #
        # The daemons start as root and then run as frr. Members of frrvty can use their sockets,
        # which vtysh needs.
        users.users.frr = {
          uid = 329;
          group = "frr";
          isSystemUser = true;
          description = "FRR's daemons";
        };
        users.groups.frr.gid = 329;
        users.groups.frrvty = {
          gid = 330;
          members = [ "frr" ];
        };

        # vtysh loads the config of all daemons from /etc/frr/frr.conf. The daemons also look there
        # when they start, so they read no config of their own.
        environment.etc = {
          "frr/frr.conf".source = "/run/frr/frr.conf";
          "frr/vtysh.conf".text = "service integrated-vtysh-config\n";
        };
        environment.systemPackages = [ frr ];
        # /run/frr has the daemons' sockets and PID files. /var/lib/frr has mgmtd's record of config
        # commits.
        systemd.tmpfiles.rules = [
          "d /run/frr 0755 frr frr -"
          "d /var/lib/frr 0750 frr frr -"
        ];

        # frr.service fills the config in, and the daemons start after it. Stopping or restarting it
        # stops or restarts them all. With upholds, it starts zebra's clients again after a failure
        # of zebra.
        systemd.services.frr = {
          description = "FRR's config and daemons";
          # At boot, networkd reads the links' units before FRR starts.
          after = [
            "chalkos-config.service"
            "systemd-networkd.service"
          ];
          wants = units;
          upholds = units;
          # FRR announces the node's addresses. It has to start at boot even on images where nothing
          # wants chalkos-node-addresses.target.
          before = [ "chalkos-node-addresses.target" ];
          wantedBy = [
            "multi-user.target"
            "chalkos-node-addresses.target"
          ];
          unitConfig = condition;
          # fill and reload run as root. They need CAP_DAC_OVERRIDE to write to /run/frr, which
          # belongs to frr, and to use the daemons' sockets, which belong to frrvty.
          serviceConfig = hardened // {
            CapabilityBoundingSet = [ "CAP_DAC_OVERRIDE" ];
            ReadWritePaths = [ "/run/frr" ];
            # fill asks the kernel for the links' addresses and for the tracked links and routes.
            RestrictAddressFamilies = [
              "AF_UNIX"
              "AF_NETLINK"
            ];
            # --8<-- [start:reload]
            Type = "oneshot";
            RemainAfterExit = true;
            ExecStart = fill "15s";
            # A reload loads the credentials again, so a rotated password reaches FRR without a
            # restart. chalkos-router-frr reload logs its commands to the journal without the
            # passwords. A config it cannot apply fails the reload; a restart then loads the config
            # from scratch.
            RefreshOnReload = "credentials";
            ExecReload = [
              (fill "0s")
              "${lib.getExe chalkos-router-frr} reload -vtysh ${frr}/bin/vtysh /run/frr/frr.conf"
            ];
            # --8<-- [end:reload]
          };
        };
      }
      {
        # Each daemon forks once its VTY listens, and vtysh then loads the daemon's part of the
        # config into it. This also happens after a restart of one daemon, because daemons start
        # without config. A daemon fails if vtysh cannot load its config. Failed daemons are
        # restarted. zebra's clients stop with zebra and start again after it.
        systemd.services = lib.mapAttrs' (
          name: daemon:
          lib.nameValuePair "frr-${name}" {
            description = "FRR's ${name}";
            requires = [ "frr.service" ];
            partOf = [ "frr.service" ];
            bindsTo = lib.optional (name != "mgmtd" && name != "zebra") (unit "zebra");
            after = [ "frr.service" ] ++ map unit daemon.after;
            before = [ "chalkos-node-addresses.target" ];
            unitConfig = condition;
            # A daemon starts as root and gives its crash log directory in its private /var/tmp to
            # frr, which needs CAP_CHOWN. It then switches to frr, keeps the listed capabilities and
            # drops the rest. It writes its socket and PID file to /run/frr, and mgmtd writes its
            # commits to /var/lib/frr.
            #
            # vtysh -b runs as root, because it reads the filled config, which only root can read.
            # It reaches the daemon's socket as a member of frrvty.
            serviceConfig = hardened // {
              CapabilityBoundingSet = [
                "CAP_CHOWN"
                "CAP_SETUID"
                "CAP_SETGID"
              ]
              ++ daemon.capabilities;
              RestrictAddressFamilies = [
                "AF_UNIX"
                "AF_NETLINK"
                "AF_INET"
                "AF_INET6"
              ]
              ++ daemon.families or [ ];
              ReadWritePaths = [
                "/run/frr"
                "/var/lib/frr"
              ];
              SupplementaryGroups = [ "frrvty" ];
              Type = "forking";
              PIDFile = "/run/frr/${name}.pid";
              ExecStart = "${frr}/libexec/frr/${name} -d ${daemon.options}";
              ExecStartPost = "${frr}/bin/vtysh -b -d ${name}";
              Restart = "on-failure";
              RestartSec = 1;
              Nice = -5;
            };
          }
        ) daemons;

        # Without this, networkd would remove the routes and next hops that zebra installs each time
        # it configures a link.
        systemd.network.config.networkConfig = {
          ManageForeignRoutes = false;
          ManageForeignNextHops = false;
        };
      }
    ]
  );
}
