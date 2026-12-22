# The ConntrackSync kind, which the output conntrackd renders into conntrackd's config
# (default.nix).
{
  chalkosLib,
  lib,
  routerTypes,
}:
let
  inherit (lib) mkOption;
  inherit (routerTypes)
    address
    group
    interfaceName
    unicast
    ;
in
{
  ConntrackSync = group // {
    description = "The synchronisation of the router's connection tracking with another router's over a link of their own: each router sends the other the connections it tracks and writes those the other sends into its own table, so a connection that moves to the other router, as at a failover of a virtual router or a route, finds its state there.";
    spec = {
      interface = mkOption {
        type = interfaceName;
        example = "sync0";
        description = "Link to the other router, by name, in the default VRF, which carries the synchronisation alone, as conntrackd's manual wants, or a WireGuard of the default VRF; a Network document, or the WireGuard, gives it an address in the other router's network. Nothing authenticates the synchronisation: every host that can send on the link from the other router's address can write the router's connection table, NAT bindings included, past the firewall's policies. Give a link only the two routers share, or a WireGuard between them.";
      };
      peer = chalkosLib.mkOption {
        type = address;
        example = "192.0.2.254";
        description = "The other router's address on the link.";
        rules = [
          {
            description = "The other router's address is a unicast address.";
            rule = unicast "self";
            messageExpression = ''"the address " + self + " is no unicast address of another router"'';
          }
        ];
      };
    };
  };
}
