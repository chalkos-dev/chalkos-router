# The comments # --8<-- mark the section the docs include.

# The router's time server. Every chalkos node already runs chronyd, and here it also answers the
# clients of the TimeServer. The output chrony-server renders the allowed ranges, a rate limit and
# the local reference into a config fragment. chronyd only reads it when it starts, so a change
# restarts chronyd. Without a TimeServer there is no fragment, and chrony answers no one.
#
# chrony can only bind one address per family, so it listens on all addresses of the default VRF.
# The firewall limits NTP to clients in allow and addresses in listen, as for a Resolver.
{
  chalkos-router,
  chalkosLib,
  config,
  lib,
  routerTypes,
  ...
}:
let
  cfg = config.chalkos.router.ntp;
  kinds = import ./kinds.nix { inherit chalkosLib lib routerTypes; };
  chrony = config.services.chrony.package;
  dir = config.chalkos.outputs.chrony-server.dir;
in
{
  # --8<-- [start:option]
  options.chalkos.router.ntp.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image carries an NTP server, the node's chrony, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf cfg.enable {
    chalkos.kinds = kinds;
    # --8<-- [end:option]

    services.chrony.extraConfig = ''
      confdir ${dir}
      # The diagnostic ntp-clients runs chronyc in a sandbox with a read-only /run, where chronyc
      # cannot create the socket it needs to talk to chronyd's own. So chronyd also has to answer
      # these commands on 127.0.0.1 and ::1. They are the default ones plus clients and serverstats.
      opencommands activity manual rtcdata smoothing sourcename sources sourcestats tracking clients serverstats
    '';

    # --8<-- [start:points]
    chalkos.outputs.chrony-server = {
      # The VRFs and Networks show whether a listen address is in the default VRF.
      inputs = lib.attrNames kinds ++ [
        "VRF"
        "Network"
      ];
      render = "${lib.getExe chalkos-router} render chrony-server";
      # chronyd -p parses the files in the confdir but accepts any subnet in allow. The check
      # therefore also refuses lines that the renderer would not write.
      check = chalkosLib.check.run [
        (lib.getExe chalkos-router)
        "check"
        "chrony-server"
        "${chrony}/bin/chronyd"
        "$OUT"
      ];
    };
    # The firewall opens the time server's port.
    chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
    # chronyd only reads its config when it starts. A new port must be open before chrony answers on
    # it.
    chalkos.effects.chrony-server = {
      outputs = [ "chrony-server" ];
      restart = [ "chronyd.service" ];
      after = [ "router-nftables" ];
    };
    # --8<-- [end:points]

    # The clients that chrony answered recently, and how many requests it served and dropped.
    chalkos.diagnostics.ntp-clients = {
      description = "The NTP clients the router's time server answered, as chronyc -n clients prints them, and its counts of requests, as chronyc serverstats prints them.";
      # Runs chronyc -h 127.0.0.1,::1 -n clients, prints an empty line and runs chronyc serverstats.
      # A failure of the second command is ignored.
      command = [
        (lib.getExe chalkos-router)
        "diag"
        "ntp-clients"
        "${chrony}/bin/chronyc"
      ];
      role = "reader";
      timeout = "10s";
    };

    # Tests the TimeServer kind's rules and the renderer's refusal of a listen address in another
    # VRF.
    chalkos.tests.time-server-refused = {
      node = "r1";
      config = ./tests/refused.yaml;
      refusals = [
        {
          kind = "TimeServer";
          message = "TimeServer ntp listens on no address of a family its clients' ranges are of, so it would answer no one; give listen and allow a family in common";
        }
        {
          kind = "TimeServer";
          name = "ntp";
          path = "spec.listen";
          message = "the address fe80::1 is no unicast address the time server can listen on";
        }
      ];
    };
    chalkos.tests.time-server-vrf = {
      node = "r1";
      config = ./tests/vrf.yaml;
      refusals = [
        {
          kind = "TimeServer";
          name = "ntp";
          path = "spec.listen[0]";
          message = "the address 2001:db8:3::1 of listen belongs to links of Network 20-guest in VRF guest alone, so the time server of VRF default never receives its queries; listen on an address of the VRF's links";
        }
      ];
    };
  };
}
