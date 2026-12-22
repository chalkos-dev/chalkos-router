# FRR's diagnostics on images that run it: BGP sessions, neighbours and paths, OSPF neighbours, BFD
# peers and virtual routers. vtysh asks FRR as a member of frrvty, the group of FRR's sockets.
{
  config,
  lib,
  ...
}:
let
  # vtysh runs one show command, completed by the diagnostic's arguments.
  vtysh = description: show: parameters: {
    inherit description parameters;
    command = [
      "${config.chalkos.router.frr.package}/bin/vtysh"
      "-c"
      show
    ];
    role = "reader";
    timeout = "10s";
    groups = [ "frrvty" ];
  };
  # The VRF to ask about. FRR calls the default VRF "default". The regex matches the names that the
  # router flavor's VRF documents may have.
  vrf = {
    type = "pattern";
    regex = "^[a-z0-9]([-a-z0-9.]{0,13}[a-z0-9])?$";
    default = "default";
    description = "VRF to ask about: default for the default VRF, or a router's VRF by the name of its VRF document.";
  };
in
{
  config = lib.mkIf config.chalkos.router.frr.enable {
    chalkos.diagnostics =
      lib.optionalAttrs config.chalkos.router.frr.ospf {
        ospf-neighbors =
          vtysh "One VRF's OSPFv2 neighbours and their state, as show ip ospf neighbor prints them."
            "show ip ospf vrf {vrf} neighbor"
            { inherit vrf; };
        ospf6-neighbors =
          vtysh "One VRF's OSPFv3 neighbours and their state, as show ipv6 ospf6 neighbor prints them."
            "show ipv6 ospf6 vrf {vrf} neighbor"
            { inherit vrf; };
      }
      // lib.optionalAttrs config.chalkos.router.frr.vrrp {
        vrrp =
          vtysh
            "The virtual routers of every VRF in detail, as show vrrp prints them: each family's state, priorities, timers, addresses and counters."
            "show vrrp"
            { };
      }
      // {
        bgp-summary =
          vtysh "One VRF's BGP sessions of each address family, as show bgp summary prints them."
            "show bgp vrf {vrf} summary"
            { inherit vrf; };
        bgp-neighbor =
          vtysh
            "One BGP session in detail, as show bgp neighbors prints it: its state, timers, capabilities and routes."
            "show bgp vrf {vrf} neighbors {peer}"
            {
              peer = {
                type = "pattern";
                regex = "^([0-9A-Fa-f:.]+|[A-Za-z0-9_.:@-]{1,15})$";
                description = "The neighbour's address or the session's interface, as bgp-summary lists it.";
              };
              inherit vrf;
            };
        bgp-route =
          vtysh
            "One VRF's BGP paths to a prefix, as show bgp prints them: each path's AS path, next hop and attributes, and the best."
            "show bgp vrf {vrf} {family} unicast {prefix}"
            {
              inherit vrf;
              prefix = {
                type = "prefix";
                description = "Address range of the family, such as ::/0.";
              };
              family = {
                type = "enum";
                values = [
                  "ipv4"
                  "ipv6"
                ];
                default = "ipv6";
                description = "Address family of the prefix.";
              };
            };
        bfd-peers =
          vtysh "One VRF's BFD sessions and their state, as show bfd peers prints them."
            "show bfd vrf {vrf} peers"
            { inherit vrf; };
      };
  };
}
