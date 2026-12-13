# The router's DNS resolvers: Unbound, whose whole config the output unbound renders from the
# Resolver documents: unbound.conf for the default VRF (unbound.service), unbound-<vrf>.conf for a
# VRF (unbound@<vrf>.service, which router-resolvers runs). A node without a Resolver runs no
# Unbound; adding or removing a resolver starts or stops it, changing one reloads Unbound, which
# keeps its cache.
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
  cfg = config.chalkos.router.resolver;
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  perVRF = import ../per-vrf.nix {
    inherit
      chalkos-router
      chalkosLib
      config
      lib
      ;
  };
  unbound = config.services.unbound.package;
  dir = config.chalkos.outputs.unbound.dir;
  rendered = "${dir}/unbound.conf";
  inherit (chalkosLib) cel;
  # The number of the default VRF's resolvers in the config c.
  defaultResolvers =
    c:
    "cel.bind(r, ${
      cel.documents c "${routerTypes.group.group}/${routerTypes.group.version}" "Resolver"
    }, size(r.filter(n, r[n].spec.vrf == \"default\")))";
  # RFC 8880's answer for ipv4only.arpa, which a DNS64 resolver gives itself; the dns64 module
  # synthesizes its AAAA records from these A records.
  ipv4only = pkgs.writeText "ipv4only.arpa.zone" ''
    ipv4only.arpa. 3600 IN SOA localhost. nobody.invalid. 1 3600 1200 604800 3600
    ipv4only.arpa. 3600 IN NS localhost.
    ipv4only.arpa. 3600 IN A 192.0.0.170
    ipv4only.arpa. 3600 IN A 192.0.0.171
  '';
in
{
  options.chalkos.router.resolver.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image carries Unbound, the DNS resolvers of the router's VRFs, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf cfg.enable {
    chalkos.kinds = kinds;

    # Pinned IDs: the images allocate the IDs of users and groups without one from 999 down, so an
    # unpinned ID would move with the features an image carries. 331 is free in NixOS's ids.nix.
    users.users.unbound.uid = 331;
    users.groups.unbound.gid = 331;

    services.unbound = {
      enable = true;
      # The rendered config holds the trust anchor of the image's root keys, which updates with
      # the image.
      enableRootTrustAnchor = false;
      # The node resolves its own names as before; the resolver serves the Resolver's clients.
      resolveLocalQueries = false;
      # The module's own config goes unused.
      checkconf = false;
      # Without unbound-control-setup, a shell script that makes the keys of a remote control
      # over TLS; unbound-control reaches Unbound through a local socket. It goes after the fixup,
      # whose preFixup runs the install, and with it the script's wrapping, a second time.
      package = pkgs.unbound-with-systemd.overrideAttrs (old: {
        postFixup = (old.postFixup or "") + ''
          rm -f $out/bin/unbound-control-setup $out/bin/.unbound-control-setup-wrapped*
        '';
      });
    };
    environment.etc."unbound/unbound.conf".source = lib.mkForce rendered;

    chalkos.outputs.unbound = {
      # The VRFs and the Networks tell which VRF holds each listen address.
      inputs = lib.attrNames kinds ++ [
        "VRF"
        "Network"
      ];
      render = "${lib.getExe chalkos-router} render unbound ${pkgs.dns-root-data}/root.key ${ipv4only}";
      check = chalkosLib.check.each "*.conf" [
        "${unbound}/bin/unbound-checkconf"
        "$FILE"
      ];
    };
    # The firewall opens each resolver's port.
    chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
    chalkos.effects.unbound = {
      outputs = [ "unbound" ];
      reload = [ "unbound.service" ];
      after = [ "router-nftables" ];
    };
    # The default VRF's resolver added starts Unbound, and one removed stops it: the unit's
    # condition no longer holds once it restarts.
    chalkos.effects.unbound-start = {
      when = "${defaultResolvers "config"} != ${defaultResolvers "oldConfig"}";
      restart = [ "unbound.service" ];
      after = [ "router-nftables" ];
      start = true;
    };
    # A VRF's resolver added, changed or removed, and a VRF networkd creates anew, which stopped the
    # resolver bound to it.
    chalkos.effects.resolvers = {
      outputs = [
        "unbound"
        "networkd"
      ];
      reload = [ "router-resolvers.service" ];
      after = [
        "vrf"
        "networkd"
        "router-nftables"
      ]
      ++ lib.optional config.chalkos.router.nat64.enable "nat64";
      waitFor = {
        description = "VRFs used by the rendered resolvers to exist with their configured routing tables";
        # chalkos-router exits with 75, to wait, while the VRF of a rendered resolver lacks the
        # table its rendered .netdev gives.
        argv = [
          (lib.getExe chalkos-router)
          "resolver"
          "vrfs-ready"
          dir
          config.chalkos.outputs.networkd.dir
        ];
      };
    };

    systemd.services.unbound = {
      # A new resolver's port is open before it answers.
      after = [
        "chalkos-config.service"
        "router-firewall.service"
        "router-nat64.service"
      ];
      # Without a rendered config, as in maintenance mode, the node runs no resolver.
      unitConfig.ConditionPathExists = rendered;
      # nixpkgs's preStart fetches the root trust anchor and makes remote control's keys, which
      # the image does neither of; what is left is a shell script that runs nothing.
      preStart = lib.mkForce "";
      serviceConfig = chalkosLib.sandbox.noExec // {
        # unbound-control reaches Unbound through the socket the rendered config names in
        # /run/unbound, which Unbound makes its user's and group's alone; the directory admits
        # them and root.
        ExecReload = lib.mkForce "${unbound}/bin/unbound-control reload_keep_cache";
        RuntimeDirectoryMode = "0750";
        # Unbound binds port 53 and needs no raw sockets, which only ip-transparent takes.
        AmbientCapabilities = lib.mkForce [ "CAP_NET_BIND_SERVICE" ];
        CapabilityBoundingSet = lib.mkForce [ "CAP_NET_BIND_SERVICE" ];
      };
    };
    # A VRF's resolver: Unbound with the default VRF's sandbox. The default VRF's ExecStartPre
    # prepares nothing a VRF's needs.
    systemd.services."unbound@" = perVRF.vrfService {
      name = "unbound";
      description = "Unbound of the VRF %I";
      after = [
        "chalkos-config.service"
        "router-firewall.service"
        "router-nat64.service"
      ];
      conf = "${dir}/unbound-%I.conf";
      serviceConfig = config.systemd.services.unbound.serviceConfig // {
        ExecStart = "${unbound}/bin/unbound -p -d -c ${dir}/unbound-%I.conf";
        ExecReload = "${unbound}/bin/unbound-control -c ${dir}/unbound-%I.conf reload_keep_cache";
        # unbound-control reaches it through the socket the rendered config names in
        # /run/unbound-<vrf>, which root and the group unbound (router-resolvers, which reads
        # the device's index there) may enter.
        RuntimeDirectory = "unbound-%I";
        RuntimeDirectoryMode = "0750";
      };
    };
    # The Resolver kind's rules, the renderer's refusal of a listen address of another VRF, and a
    # case of the Resolver's schema or rules per document of tests/refusals.json.
    chalkos.tests = refusalTests "resolver" ./tests/refusals.json // {
      resolver-refused = {
        node = "r1";
        config = ./tests/refused.yaml;
        refusals = [
          {
            kind = "Resolver";
            message = "Resolver resolver listens on no address of a family its clients' ranges are of, so it would answer no one; give listen and allow a family in common";
          }
          {
            kind = "Resolver";
            name = "resolver";
            path = "spec.dns64";
            message = "the prefix 64:ff9b::/95 is no NAT64 prefix; give an IPv6 range of 32, 40, 48, 56, 64 or 96 bits, such as 64:ff9b::/96";
          }
        ];
      };
      resolver-other-vrf = {
        node = "r1";
        config = ./tests/other-vrf.yaml;
        refusals = [
          {
            kind = "Resolver";
            name = "guest";
            path = "spec.listen[0]";
            message = "the address 2001:db8:1::1 of listen belongs to links of Network 10-lan in VRF default alone, so the resolver of VRF guest never receives its queries; listen on an address of the VRF's links";
          }
        ];
      };
    };

    systemd.services.router-resolvers = perVRF.reconciler {
      service = "unbound";
      inherit dir;
      description = "Run the resolvers of the router's VRFs";
      # After the NAT64s too, as unbound.service.
      after = [ "router-nat64.service" ];
      groups = [ "unbound" ];
    };
  };
}
