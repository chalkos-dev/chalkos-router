# The comments # --8<-- mark the section the docs include.

# The router's firewall, which replaces NixOS's firewall. It is the nftables table inet router,
# which the output router-nftables renders from the node's router documents. router-firewall loads
# it before the network comes up. If nothing is rendered, it loads a fallback ruleset. When the
# output changes, the firewall is reloaded in one transaction.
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
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  render = "${lib.getExe chalkos-router} render";
  nft = "${pkgs.nftables}/bin/nft";
  unshare = "${pkgs.util-linux}/bin/unshare";
  # chalkd's port. On other images, modules/node/chalkd.nix opens it in NixOS's firewall.
  chalkdPort = "50000";
  ruleset = "${config.chalkos.outputs.router-nftables.dir}/ruleset.nft";
  # The ruleset of a node without a rendered one, as in maintenance mode or when rendering failed.
  # It has the protected rules, accepts chalkd's port on every interface and forwards nothing.
  fallback = pkgs.runCommand "router-firewall-fallback.nft" { } ''
    mkdir out
    echo '{"node": {"name": ""}, "documents": {}}' | OUT=$PWD/out ${render} router-nftables-fallback ${chalkdPort}
    ${unshare} --map-root-user --net ${nft} --check --file out/ruleset.nft
    cp out/ruleset.nft $out
  '';
  # If nft refuses the rendered ruleset, the fallback is loaded and the unit fails. chalkos-router
  # finds nft in the unit's path.
  load = "${lib.getExe chalkos-router} firewall load ${ruleset} ${fallback}";
in
{
  config = {
    chalkos.kinds = kinds;

    # router-firewall loads the only table the router filters with, so NixOS's nftables service
    # would have nothing to load.
    networking.firewall.enable = false;
    networking.nftables.enable = lib.mkForce false;
    # Rules that other modules add to NixOS's firewall have no effect here. The exception is
    # chalkd's port, which the table accepts on the management interfaces.
    warnings =
      let
        fw = config.networking.firewall;
        ports =
          p:
          p.allowedTCPPorts != [ ]
          || p.allowedUDPPorts != [ ]
          || p.allowedTCPPortRanges != [ ]
          || p.allowedUDPPortRanges != [ ];
        ignored =
          lib.optional (lib.remove (lib.toInt chalkdPort) fw.allowedTCPPorts != [ ]) "allowedTCPPorts"
          ++ lib.optional (fw.allowedUDPPorts != [ ]) "allowedUDPPorts"
          ++ lib.optional (fw.allowedTCPPortRanges != [ ]) "allowedTCPPortRanges"
          ++ lib.optional (fw.allowedUDPPortRanges != [ ]) "allowedUDPPortRanges"
          ++ lib.optional (fw.extraInputRules != "") "extraInputRules"
          ++ lib.optional (fw.extraForwardRules != "") "extraForwardRules"
          ++ lib.optional (fw.trustedInterfaces != [ ]) "trustedInterfaces"
          ++ lib.mapAttrsToList (name: _: "interfaces.${name}") (lib.filterAttrs (_: ports) fw.interfaces);
      in
      lib.optional (ignored != [ ])
        "the router flavor filters with the table its router documents render and ignores ${
          lib.concatMapStringsSep ", " (o: "networking.firewall.${o}") ignored
        }; accept a port with a FirewallPolicy to local";
    # The modules that the rulesets use: conntrack, fib, NAT, reject and log. The kernel would also
    # load them on demand, but listing them lets the image's module check prove that they exist.
    boot.kernelModules = [
      "nf_tables"
      "nft_chain_nat"
      "nft_ct"
      "nft_fib_inet"
      "nft_fib_ipv4"
      "nft_fib_ipv6"
      "nft_log"
      "nft_masq"
      "nft_nat"
      "nft_reject_inet"
    ];

    # --8<-- [start:output]
    chalkos.outputs.router-nftables = {
      # Features that open ports add their own kinds to this list.
      inputs = [ "Router" ] ++ lib.attrNames kinds;
      render = "${render} router-nftables ${chalkdPort}";
      # nft checks a ruleset with the kernel, which needs CAP_NET_ADMIN. The check has it in its own
      # user and network namespace.
      check = chalkosLib.check.run [
        unshare
        "--map-root-user"
        "--net"
        nft
        "--check"
        "--file"
        "$OUT/ruleset.nft"
      ];
    };
    chalkos.effects.router-nftables = {
      outputs = [ "router-nftables" ];
      reload = [ "router-firewall.service" ];
    };
    # --8<-- [end:output]

    # Ordered like NixOS's nftables service, and after chalkos-config, which renders the ruleset.
    systemd.services.router-firewall = {
      description = "Load the router's firewall";
      after = [
        "sysinit.target"
        "chalkos-config.service"
      ];
      before = [
        "network-pre.target"
        "shutdown.target"
      ];
      conflicts = [ "shutdown.target" ];
      wants = [
        "network-pre.target"
        "sysinit.target"
      ];
      wantedBy = [ "multi-user.target" ];
      path = [ pkgs.nftables ];
      # nft loads the table through netlink, which needs CAP_NET_ADMIN. The unit writes no files.
      serviceConfig = chalkosLib.sandbox.hardened // {
        CapabilityBoundingSet = [ "CAP_NET_ADMIN" ];
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_NETLINK"
        ];
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = load;
        # If nft refuses the new ruleset, the loaded one stays in place.
        ExecReload = "${nft} -f ${ruleset}";
      };
    };

    # Tests the rules of the firewall's kinds and of the Router's management interfaces. Each
    # document in tests/refusals.json is one case.
    chalkos.tests = refusalTests "firewall" ./tests/refusals.json // {
      firewall-management-kept = {
        before = ./tests/managed.yaml;
        config = ./tests/managed.yaml;
        node = "r1";
      };
      firewall-management-lost = {
        before = ./tests/managed.yaml;
        config = ./tests/unmanaged.yaml;
        node = "r1";
        refusals = [
          {
            kind = "Router";
            name = "router";
            path = "spec.management.interfaces";
            message = "the config leaves the management interfaces lan0 without a Network document that matches them, so the router would no longer configure them; keep a Network that matches each, or change spec.management.interfaces in the same delivery";
          }
        ];
      };
      firewall-local-zone = {
        config = ./tests/local-zone.yaml;
        node = "r1";
        refusals = [
          {
            message = "FirewallZone \"local\": - at '/metadata/name': the name \"local\" is reserved: fields that reference a FirewallZone use it for something other than a document";
          }
        ];
      };
      firewall-refused = {
        config = ./tests/refused.yaml;
        node = "r1";
        refusals = [
          {
            kind = "FirewallPolicy";
            message = "FirewallPolicy local-wan comes from local, the router itself, whose own connections the firewall accepts; a policy comes from a FirewallZone";
          }
          {
            kind = "NATRule";
            message = "NATRule masquerade: a masquerade or snat rule names out alone, a dnat rule in alone";
          }
        ];
      };
    };
  };
}
