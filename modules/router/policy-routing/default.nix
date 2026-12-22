# Policy routing on router images. It has three parts:
#
# - The firewall's chain policy-routing marks the packets that match a PolicyRoute's rules. The
#   output router-nftables renders it.
# - networkd has a kernel rule per mark and the tables of the NextHop documents. The output networkd
#   renders them into the Networks of lo and of the next hops' links. networkd adds a next hop's
#   route again each time its link comes up.
# - router-probe probes the next hops listed in the output router-probe. While one does not answer,
#   its new connections use the main table, through the nftables table inet router-probe.
#
# Both the firewall and networkd need the NextHop documents: the firewall for the address family and
# table of a rule's next hop, networkd for the routes to the next hops and their probe addresses.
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
in
{
  chalkos.kinds = kinds;
  chalkos.outputs.router-nftables.inputs = lib.attrNames kinds;
  chalkos.outputs.networkd.inputs = lib.attrNames kinds;
  chalkos.outputs.router-probe = {
    inputs = [ "NextHop" ];
    render = "${lib.getExe chalkos-router} render router-probe";
  };
  # router-probe exits if no next hop has a probe, so a delivery that adds one has to start it.
  chalkos.effects.router-probe = {
    outputs = [ "router-probe" ];
    restart = [ "router-probe.service" ];
    start = true;
  };
  systemd.services.router-probe = {
    description = "Probe the next hops and send the new connections of one that stops answering to the main table";
    after = [ "systemd-networkd.service" ];
    wantedBy = [ "multi-user.target" ];
    path = [ pkgs.nftables ];
    serviceConfig = chalkosLib.sandbox.hardened // {
      ExecStart = "${lib.getExe chalkos-router} probe watch ${config.chalkos.outputs.router-probe.dir}";
      # When the unit stops or fails, no next hop may stay diverted. After a start, every next hop
      # counts as up.
      ExecStopPost = "${lib.getExe pkgs.nftables} destroy table inet router-probe";
      CapabilityBoundingSet = [
        "CAP_NET_ADMIN"
        "CAP_NET_RAW"
      ];
      RestrictAddressFamilies = [
        "AF_INET"
        "AF_INET6"
        "AF_NETLINK"
      ];
      Restart = "on-failure";
      RestartSec = 5;
    };
  };

  # Each document in tests/refusals.json is one case.
  chalkos.tests = refusalTests "policy-routing" ./tests/refusals.json;
}
