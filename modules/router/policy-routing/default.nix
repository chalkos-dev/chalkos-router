# Policy routing on router images: the PolicyRoute documents' rules mark the packets they match in
# the firewall's chain policy-routing, which the output router-nftables renders, and networkd
# keeps a kernel rule per mark and the NextHop documents' tables, which the output networkd renders
# with chalkos-router render networkd into the Network of lo and those of the next hops' links. Both
# outputs read the NextHop documents: the firewall for the family and table of a rule's next hop,
# networkd for every next hop's routes and its probe addresses' routes. The outputs' effects reload
# the firewall and networkd; networkd adds a next hop's route again each time its link comes up.
# router-probe probes the next hops that the output router-probe lists and, by the table inet
# router-probe that output renders, sends the new connections of one that stops answering to the
# main table.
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
  # A node without a probed next hop ends router-probe once it removed its table, so a delivery
  # that brings one starts it.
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
      # A stopped or failed unit leaves no next hop diverted; a start takes every next hop as up.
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

  # A case of the NextHop and PolicyRoute rules per document of tests/refusals.json.
  chalkos.tests = refusalTests "policy-routing" ./tests/refusals.json;
}
