# The VRRP kind: a virtual router per document. The routers on its link share its addresses, and
# vrrpd elects a master (default.nix).
{
  chalkosLib,
  lib,
  routerTypes,
}:
let
  inherit (lib) mkOption types;
  inherit (routerTypes)
    group
    interfaceName
    prefix
    unicast
    ;
  # Whether each delivered virtual router stays on the link it is running on. Virtual routers are
  # compared by ID, so the documents' names do not matter.
  keepsInterface =
    n: o:
    "documents[${n}].spec.vrid != oldDocuments[${o}].spec.vrid || documents[${n}].spec.interface == oldDocuments[${o}].spec.interface";
in
{
  VRRP = group // {
    multiple = true;
    description = "A virtual router of VRRPv3 on one link: addresses that the routers of the link share, which the router of the highest priority holds and another takes over once it fails.";
    rules = [
      {
        description = "VRRP keeps the link of each virtual router ID, as networkd moves no device of a virtual router to another link.";
        rule = "oldDocuments.all(o, documents.all(n, ${keepsInterface "n" "o"}))";
        messageExpression = ''cel.bind(o, oldDocuments.filter(o, !documents.all(n, ${keepsInterface "n" "o"}))[0], "the virtual router " + string(oldDocuments[o].spec.vrid) + " stays on " + oldDocuments[o].spec.interface + ", as networkd moves its devices to no other link; to move it, deliver the config without it and then with the new interface")'';
      }
    ];
    specRules = [
      {
        description = "A tracked failure lowers the router's priority.";
        rule = "self.track == null || self.track.priority < self.priority";
        messageExpression = ''"track's priority " + string(self.track.priority) + " is not below the priority " + string(self.priority) + "; give track a lower one"'';
      }
    ];
    spec = {
      interface = mkOption {
        type = interfaceName;
        example = "lan0";
        description = "Link the virtual router serves, by name, which a Network document names and gives an address of its own: IPv4 VRRP sends its advertisements from the link's first IPv4 address. The virtual router's devices take the link's VRF.";
      };
      vrid = chalkosLib.mkOption {
        type = types.ints.between 1 255;
        example = 1;
        description = "Virtual router ID, which the routers of the link share for this virtual router and which its virtual MAC addresses end in, 00-00-5E-00-01-<vrid> for IPv4 and 00-00-5E-00-02-<vrid> for IPv6. The router's devices of the virtual router are vrrp4-<vrid> and vrrp6-<vrid>, so a router gives each of its virtual routers an ID of its own, whatever its link.";
        unique.hint = "give each virtual router of the router an ID of its own";
      };
      priority = mkOption {
        type = types.ints.between 1 254;
        default = 100;
        description = "Priority of the router in the election: the router of the highest priority holds the addresses, the one of the highest primary address among equals.";
      };
      preempt = mkOption {
        type = types.bool;
        default = true;
        description = "Whether the router takes the addresses over from a master of a lower priority; false leaves them with the master until it fails.";
      };
      track = chalkosLib.mkOption {
        type = types.nullOr (
          types.submodule {
            options = {
              links = chalkosLib.mkOption {
                type = types.listOf interfaceName;
                default = [ ];
                maxItems = 16;
                example = [ "wan0" ];
                description = "Links, by name, whose failure lowers the priority: while one is down, has no carrier or is missing.";
              };
              routes = chalkosLib.mkOption {
                type = types.listOf prefix;
                default = [ ];
                maxItems = 16;
                example = [
                  "0.0.0.0/0"
                  "::/0"
                ];
                description = "Routes whose loss lowers the priority: while the virtual router's VRF holds no route of one of these prefixes, from BGP, OSPF, the kernel or a Network, through a next hop whose link is up. Blackhole, unreachable and prohibit routes do not count.";
              };
              priority = mkOption {
                type = types.ints.between 1 254;
                example = 50;
                description = "Priority of the router while a tracked link or route is down, below the other routers' of the link, which then take the addresses over if they preempt.";
              };
            };
          }
        );
        default = null;
        description = "Links and routes the virtual router follows: while one of them is down, the router takes the lower priority of track, so a router that lost its uplink or its routes hands the addresses to another. null tracks nothing.";
        rules = [
          {
            description = "track names a link or a route.";
            rule = "self == null || self.links.size() + self.routes.size() > 0";
            message = "track names no link and no route; name one, or drop track";
          }
        ];
      };
      dhcp = mkOption {
        type = types.bool;
        default = false;
        description = "Whether the DHCP servers of the link's VRF run on the master alone: on this router only while it holds the virtual addresses, so the routers of the link serve its subnets one at a time, both briefly around a takeover, while the old master stops its servers. Each router keeps the leases it gave; the master that takes over knows none of the other's, and does not route the prefixes the other delegated. One virtual router of a VRF at most has it.";
      };
      advertisementIntervalMs = chalkosLib.mkOption {
        type = types.ints.between 10 40950;
        default = 1000;
        description = "Interval in milliseconds at which the master advertises the virtual router, a multiple of 10. The others take over about three intervals after the last advertisement.";
        rules = [
          {
            description = "VRRP counts the advertisement interval in centiseconds.";
            rule = "self % 10 == 0";
            message = "VRRP counts the advertisement interval in centiseconds; give a multiple of 10";
          }
        ];
      };
      addresses = chalkosLib.mkOption {
        type = types.nonEmptyListOf prefix;
        maxItems = 16;
        example = [
          "192.0.2.1/24"
          "2001:db8:1::1/64"
        ];
        description = "Virtual addresses of IPv4 and IPv6, each with the prefix length of the link's network, which the master holds on vrrp4-<vrid> and vrrp6-<vrid>; no link of the router holds them otherwise.";
        rules = [
          {
            description = "A virtual address is a unicast address.";
            rule = "self.all(a, ${unicast "a.split(\"/\")[0]"})";
            messageExpression = ''"the address " + self.filter(a, !${unicast "a.split(\"/\")[0]"})[0] + " is no unicast address a virtual router can hold"'';
          }
          {
            description = "A virtual router names each address once.";
            rule = "self.all(a, self.filter(b, ip(b.split(\"/\")[0]) == ip(a.split(\"/\")[0])).size() == 1)";
            messageExpression = ''"the virtual router names " + self.filter(a, self.filter(b, ip(b.split("/")[0]) == ip(a.split("/")[0])).size() > 1)[0] + " more than once; name each address once"'';
          }
        ];
      };
    };
  };
}
