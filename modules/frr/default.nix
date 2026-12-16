# FRR as a NixOS module of its own, nixosModules.frr, for any chalkos image that runs BGP: the
# router flavor's BGP feature imports it, and so may another flavor, such as chalkos-k8s for Kubernetes
# BGP. It runs mgmtd, zebra, staticd, bfdd and bgpd, with ospf ospfd and ospf6d, and with vrrp
# vrrpd, whose whole config an output of the image renders as frr.conf. frr.service fills the
# peers' passwords and the OSPF keys in from its credentials into
# /run/frr/frr.conf with chalkos-router-frr fill before the daemons start, and again on each reload,
# which applies the changes with chalkos-router-frr reload and keeps the sessions they leave alone.
# Each daemon runs as a unit of its own, frr-<daemon>.service, which loads the daemon's part of the
# config once it runs and which systemd restarts when it fails, as FRR's watchfrr would: a failed
# zebra stops its clients, which frr.service starts again once zebra runs. No unit runs a shell. FRR
# is chalkos-router's build, without Python, SNMP, Lua or watchfrr in its closure. The image turns
# it on and names the rendered config, the config of a node without one and, if FRR runs only on
# nodes whose config holds BGP, the marker that tells them. The peers' passwords reach frr.service
# as the credentials of the kinds the image grants it, through systemd.services.frr.chalkos.kinds.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.chalkos.router.frr;
  # FRR and chalkos-router-frr, built from the image's own nixpkgs, so an image of another
  # architecture gets binaries of its own.
  frr = pkgs.callPackage ../../nix/packages/frr.nix { };
  chalkos-router-frr = pkgs.callPackage ../../nix/packages/chalkos-router-frr.nix { };
  inherit (chalkosLib.sandbox) hardened;
  # vtysh reads vtysh.conf from its config directory; the check's own holds no more, so vtysh
  # checks the rendered file alone.
  checkDir = pkgs.writeTextDir "vtysh.conf" "service integrated-vtysh-config\n";
  # Writes /run/frr/frr.conf, readable by root alone, through a new file that replaces the old: the
  # rendered config, or the fallback, with the placeholder @secret_<secret>.<key>@ of each peer
  # group's password line and OSPF interface's key line replaced by the unit's credential of that
  # name; one elsewhere stays. FRR takes 1 to 80 printable characters without white space, and 1 to
  # 16 for a key; another, or a missing credential, fails the unit and leaves the file as it was.
  # The route-map that sets the source of a VRF's routes applies only while the VRF holds the
  # address, for which a start waits 15 seconds at most and a reload not at all.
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
  # chalkd writes frr.service's credentials once the node has config; in maintenance mode, which
  # loads none, the node runs no FRR. The image may name a marker besides, which its output writes
  # when the node runs BGP.
  condition = {
    ConditionPathIsDirectory = "/run/chalkos/credentials/frr";
  }
  // lib.optionalAttrs (cfg.marker != null) { ConditionPathExists = cfg.marker; };
  # The daemons, with those each starts after, in the order FRR's scripts start them, their
  # options and the capabilities each keeps once it runs as frr, which it asks for by name and
  # without which it does not start: the VTY's TCP port listens on the loopback address alone, as
  # NixOS's FRR module has it, and zebra's netlink socket takes 90 MB, enough for the routes of a
  # full table. Every daemon but mgmtd, which holds the config of staticd and zebra, is a client
  # of zebra. bfdd sends its echo packets through a packet socket.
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
      # vtysh parses the config as the daemons' commands take it, without the daemons.
      default = "${lib.getExe pkgs.chalkos.chalkos-render} check run ${frr}/bin/vtysh --dryrun --config_dir ${checkDir} -f $OUT/frr.conf";
      description = "The check of an output that renders frr.conf.";
    };
  };

  config = lib.mkIf cfg.enable (
    lib.mkMerge [
      {
        # The images allocate unpinned IDs from 999 down, so a feature that adds or drops a user
        # would move the IDs after it; 329 and 330 are free in NixOS's ids.nix. The daemons start
        # as root and run as frr; members of frrvty may use their sockets, as vtysh does.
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

        # vtysh, which loads the config into the daemons, reads the config of all daemons from
        # /etc/frr/frr.conf, a link to the filled config. The daemons find it there and read no
        # config of their own when they start.
        environment.etc = {
          "frr/frr.conf".source = "/run/frr/frr.conf";
          "frr/vtysh.conf".text = "service integrated-vtysh-config\n";
        };
        environment.systemPackages = [ frr ];
        # The daemons' sockets and PID files, and mgmtd's record of the commits of its config.
        systemd.tmpfiles.rules = [
          "d /run/frr 0755 frr frr -"
          "d /var/lib/frr 0750 frr frr -"
        ];

        # frr.service fills the config in, and the daemons start after it: a stop or restart of
        # frr.service stops or restarts them all. It upholds them, so it starts the clients of zebra
        # again once zebra runs after a failure.
        systemd.services.frr = {
          description = "FRR's config and daemons";
          # At boot, networkd reads the links' units before FRR starts.
          after = [
            "chalkos-config.service"
            "systemd-networkd.service"
          ];
          wants = units;
          upholds = units;
          # FRR runs at boot, also on images where nothing wants chalkos-node-addresses.target,
          # and announces the node's addresses.
          before = [ "chalkos-node-addresses.target" ];
          wantedBy = [
            "multi-user.target"
            "chalkos-node-addresses.target"
          ];
          unitConfig = condition;
          # chalkos-router-frr's fill and reload, which runs vtysh, run as root and write the config
          # and vtysh's script into /run/frr, which is frr's, and vtysh talks to the daemons over
          # their sockets, which are frrvty's: both take CAP_DAC_OVERRIDE.
          serviceConfig = hardened // {
            CapabilityBoundingSet = [ "CAP_DAC_OVERRIDE" ];
            ReadWritePaths = [ "/run/frr" ];
            # The fill asks the kernel for the links' addresses, and the tracked links and routes.
            RestrictAddressFamilies = [
              "AF_UNIX"
              "AF_NETLINK"
            ];
            Type = "oneshot";
            RemainAfterExit = true;
            ExecStart = fill "15s";
            # A reload loads the credentials again, so a rotated password reaches FRR without a
            # restart. chalkos-router-frr reload logs the commands it runs, without the passwords,
            # to the journal; a config it cannot apply fails the reload, and a restart loads it
            # whole.
            RefreshOnReload = "credentials";
            ExecReload = [
              (fill "0s")
              "${lib.getExe chalkos-router-frr} reload -vtysh ${frr}/bin/vtysh /run/frr/frr.conf"
            ];
          };
        };
      }
      {
        # Each daemon forks once its VTY listens, as FRR's scripts start it, and vtysh then loads
        # its commands of the config into it: at boot, and after each restart of the daemon alone,
        # which starts without config. A config vtysh cannot load fails the daemon. A daemon that
        # fails is restarted; zebra's clients stop with it and start again after it.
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
            # A daemon starts as root, hands its crash log directory below its private /var/tmp to
            # frr, which takes CAP_CHOWN, switches to frr with the capabilities it names and drops
            # the rest. It writes its socket and PID file to /run/frr and mgmtd its commits to
            # /var/lib/frr. vtysh -b loads the config as root, which reads the filled config as its
            # owner and reaches the daemon's socket as a member of frrvty.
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

        # zebra installs BGP's routes and next hops, which networkd would remove as foreign ones
        # each time it configures a link.
        systemd.network.config.networkConfig = {
          ManageForeignRoutes = false;
          ManageForeignNextHops = false;
        };
      }
    ]
  );
}
