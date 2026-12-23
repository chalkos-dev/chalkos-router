# The comments # --8<-- mark the section the docs include.

# The router's DNS resolvers, run by Unbound. The output unbound renders their whole config from the
# Resolver documents:
#
# - unbound.conf for the default VRF, run by unbound.service
# - unbound-<vrf>.conf for another VRF, run by unbound@<vrf>.service, which router-resolvers controls
#
# Unbound does not run without a Resolver. Adding or removing a resolver starts or stops it.
# Changing one reloads Unbound, which keeps its cache.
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
  # The number of resolvers for the default VRF in the config c.
  defaultResolvers =
    c:
    "cel.bind(r, ${
      cel.documents c "${routerTypes.group.group}/${routerTypes.group.version}" "Resolver"
    }, size(r.filter(n, r[n].spec.vrf == \"default\")))";
  # A DNS64 resolver answers ipv4only.arpa itself (RFC 8880). The dns64 module makes the AAAA
  # records from these A records.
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

    # A fixed ID. The images allocate other IDs from 999 down, so those change with the features of
    # an image. 331 is free in NixOS's ids.nix.
    users.users.unbound.uid = 331;
    users.groups.unbound.gid = 331;

    services.unbound = {
      enable = true;
      # The rendered config uses the trust anchor from the image, which is updated with the image.
      enableRootTrustAnchor = false;
      # The resolver only serves the Resolver's clients. The node's own name resolution does not
      # change.
      resolveLocalQueries = false;
      # The config of the NixOS module is not used.
      checkconf = false;
      # Removes unbound-control-setup, a shell script that creates keys for remote control over TLS.
      # unbound-control uses a local socket here. The script has to go after the fixup phase,
      # because preFixup runs the install a second time and wraps the script.
      #
      # The patch fixes a crash that an authoritative server can cause with one response. Unbound
      # 1.26.3 has the fix, so the patch can go once nixpkgs has that version.
      package = pkgs.unbound-with-systemd.overrideAttrs (old: {
        patches = (old.patches or [ ]) ++ [
          (pkgs.fetchurl {
            name = "CVE-2026-129515.patch";
            url = "https://nlnetlabs.nl/downloads/unbound/patch_CVE-2026-129515.diff";
            hash = "sha256-/WJM4/HN3xZc4E88cJ5ppEKxGhKGmovS0NgNEFpnIcs=";
          })
        ];
        postFixup = (old.postFixup or "") + ''
          rm -f $out/bin/unbound-control-setup $out/bin/.unbound-control-setup-wrapped*
        '';
      });
    };
    environment.etc."unbound/unbound.conf".source = lib.mkForce rendered;

    # --8<-- [start:pattern]
    chalkos.outputs.unbound = {
      # The VRFs and Networks show which VRF each listen address is in.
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
    # --8<-- [end:pattern]
    # Starts Unbound when the default VRF gets a resolver and stops it when the resolver is removed.
    # The restart stops it because the unit's condition is then false.
    chalkos.effects.unbound-start = {
      when = "${defaultResolvers "config"} != ${defaultResolvers "oldConfig"}";
      restart = [ "unbound.service" ];
      after = [ "router-nftables" ];
      start = true;
    };
    # Runs when a VRF's resolver changes. It also runs when networkd creates a VRF anew, because
    # that stopped the resolver bound to the old device.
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
        # Exits with 75, which means "wait", while the VRF of a rendered resolver does not have the
        # table set in its rendered .netdev.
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
      # A new resolver's port must be open before it answers.
      after = [
        "chalkos-config.service"
        "router-firewall.service"
        "router-nat64.service"
      ];
      # Without a rendered config, as in maintenance mode, no resolver runs.
      unitConfig.ConditionPathExists = rendered;
      # nixpkgs's preStart fetches the root trust anchor and creates keys for remote control. The
      # image needs neither.
      preStart = lib.mkForce "";
      serviceConfig = chalkosLib.sandbox.noExec // {
        # unbound-control uses the socket in /run/unbound that the rendered config sets. Only root
        # and Unbound's user and group can access the directory and the socket.
        ExecReload = lib.mkForce "${unbound}/bin/unbound-control reload_keep_cache";
        RuntimeDirectoryMode = "0750";
        # Unbound binds port 53. It does not need raw sockets, which only ip-transparent uses.
        AmbientCapabilities = lib.mkForce [ "CAP_NET_BIND_SERVICE" ];
        CapabilityBoundingSet = lib.mkForce [ "CAP_NET_BIND_SERVICE" ];
      };
    };
    # A VRF's resolver, with the same sandbox as the default VRF's. It does not need that unit's
    # ExecStartPre.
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
        # unbound-control uses the socket in /run/unbound-<vrf> that the rendered config sets. Only
        # root and the group unbound can enter the directory. router-resolvers is in that group,
        # because it reads the device's index there.
        RuntimeDirectory = "unbound-%I";
        RuntimeDirectoryMode = "0750";
      };
    };
    # Tests the Resolver kind's rules and the renderer's refusal of a listen address in another VRF.
    # Each document in tests/refusals.json is one case.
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
      # Like unbound.service, it has to start after the NAT64s.
      after = [ "router-nat64.service" ];
      groups = [ "unbound" ];
    };
  };
}
