# The OSPF kind: an OSPF instance per VRF, whose interfaces run OSPFv2 for IPv4 and OSPFv3 for IPv6.
# The output frr renders it into FRR's config (default.nix). Redistributions use the RoutingPolicy
# documents of the BGP kinds.
#
# CEL's cost limit (chalkos's docs/reference/extension-runtime.md) allows two nested loops over a
# config's lists. The rules over redistributions are therefore on spec.families and written out per
# family, so that only a policy's terms need a loop.
{
  chalkosLib,
  lib,
  routerTypes,
}:
let
  inherit (lib) mkOption types;
  inherit (chalkosLib.types) ref secretRef;
  inherit (routerTypes)
    group
    dottedQuad
    interface
    interfaceText
    policyOfFamily
    vrfRef
    ;
  # Whether the delivered document n keeps the router ID of the running document o, if both are for
  # the same VRF. The documents' names do not matter.
  keepsRouterID =
    n: o:
    "documents[${n}].spec.vrf != oldDocuments[${o}].spec.vrf || documents[${n}].spec.routerID == oldDocuments[${o}].spec.routerID";
  # Whether the RoutingPolicy p only uses what ospfd and ospf6d understand in a route-map: a
  # PrefixList and the metric, set by `med` from 1 to 16777214. They do not know matches on
  # communities or AS paths, so such a term would match every route. ospfd ignores a metric of 0,
  # and a metric above 16777214 means unreachable.
  ospfPolicy =
    p:
    ''document("RoutingPolicy", ${p}).spec.terms.all(t, t.match.communityList == null && t.match.asPath == null && t["then"].localPref == null && size(t["then"].addCommunities) == 0 && size(t["then"].removeCommunities) == 0 && t["then"].prepend == null && (t["then"].med == null || t["then"].med >= 1 && t["then"].med <= 16777214))'';
  # eachRedistribution: whether every redistribution policy in the families, self, passes ok, a
  # function of the policy and the family as a CEL string. firstRedistribution: the first that
  # fails, as [policy, family]. Both are written out per family, because a loop would add to the CEL
  # cost.
  eachRedistribution =
    ok:
    lib.concatMapStringsSep " && " (
      f:
      "(self.${f} == null || self.${f}.redistribute.all(r, r.policy == null || ${ok "r.policy" ''"${f}"''}))"
    ) families;
  firstRedistribution =
    ok:
    "[${
      lib.concatMapStringsSep ", " (
        f:
        ''(self.${f} == null ? [] : self.${f}.redistribute.filter(r, r.policy != null && !${ok "r.policy" ''"${f}"''}).map(r, [r.policy, "${f}"]))''
      ) families
    }].flatten()[0]";
  families = [
    "ipv4"
    "ipv6"
  ];
  # What OSPF announces in one address family besides the interfaces' prefixes.
  ospfFamily = types.submodule {
    options = {
      redistribute = chalkosLib.mkOption {
        type = types.listOf (
          types.submodule {
            options = {
              from = mkOption {
                type = types.enum [
                  "connected"
                  "kernel"
                  "bgp"
                ];
                description = "Routes OSPF announces as external ones: `connected` the prefixes of the VRF's links, `kernel` the kernel's routes, such as a `Network`'s `[Route]` or those from DHCP or router advertisements, and `bgp` the paths BGP installs.";
              };
              policy = mkOption {
                type = types.nullOr (ref "RoutingPolicy");
                default = null;
                description = "RoutingPolicy of the family that decides which of the routes OSPF announces, whose `med` sets their metric; null announces each. Its terms match PrefixLists alone and set nothing but `med`, from 1 to 16777214.";
              };
            };
          }
        );
        default = [ ];
        example = [
          {
            from = "kernel";
            policy = "statics";
          }
        ];
        unique = {
          by = [ "from" ];
          hint = "redistribute each source once";
        };
        description = "Routes OSPF announces besides the interfaces' prefixes, as external routes of type 2.";
      };
      defaultOriginate = mkOption {
        type = types.nullOr (
          types.enum [
            "always"
            "present"
          ]
        );
        default = null;
        description = "Whether OSPF announces a default route of the family: `always`, or while the VRF's table holds one, `present`, which the default VRF alone takes, as every other VRF's table ends in an unreachable default route. null announces none.";
      };
    };
  };
in
{
  OSPF = group // {
    multiple = true;
    description = "An OSPF instance of the router in one VRF: its router ID, the address families it carries with what it announces besides its interfaces' prefixes, its BFD timers, and the interfaces it runs on, each in an area.";
    rules = [
      {
        description = "OSPF keeps the router ID of each VRF's instance, which FRR changes only when the instance restarts.";
        rule = "oldDocuments.all(o, documents.all(n, ${keepsRouterID "n" "o"}))";
        messageExpression = ''cel.bind(o, oldDocuments.filter(o, !documents.all(n, ${keepsRouterID "n" "o"}))[0], "the router ID of the VRF " + oldDocuments[o].spec.vrf + " stays " + oldDocuments[o].spec.routerID + "; to change it, deliver the config without the VRF's OSPF document, which ends its adjacencies, and then with the new router ID")'';
      }
      {
        description = "OSPF announces a default route while the table holds one in the default VRF alone.";
        rule = ''documents.all(n, documents[n].spec.vrf == "default" || [documents[n].spec.families.ipv4, documents[n].spec.families.ipv6].all(f, f == null || f.defaultOriginate != "present"))'';
        messageExpression = ''documents.filter(n, !(documents[n].spec.vrf == "default" || [documents[n].spec.families.ipv4, documents[n].spec.families.ipv6].all(f, f == null || f.defaultOriginate != "present"))).map(n, "OSPF " + n).join(", ") + " announces a default route while the table of a VRF other than the default one holds one, which it always does, as the table ends in an unreachable default route; use defaultOriginate: always"'';
      }
    ];
    spec = {
      vrf = chalkosLib.mkOption {
        type = vrfRef;
        unique.hint = "a VRF has one OSPF instance";
        default = "default";
        example = "tenant";
        description = "VRF document whose instance this is; `default` for the default VRF, which holds every link no VRF holds. The interfaces are links of that VRF. FRR reads a VRF called `all` as every VRF, which OSPF does not run in.";
        rules = [
          {
            description = "OSPF runs in no VRF called all, which FRR reads as every VRF.";
            rule = ''self != "all"'';
            message = "FRR reads the VRF all as every VRF, so OSPF cannot run in it; give the VRF another name";
          }
        ];
      };
      routerID = routerTypes.routerID {
        description = "Router ID, an IPv4 address other than 0.0.0.0, a multicast address and 255.255.255.255, which the router's neighbours know it by in OSPFv2 and OSPFv3; give an IPv6-only router one too. It stays while the VRF's instance runs.";
      };
      families = chalkosLib.mkOption {
        type = types.submodule {
          options = {
            ipv4 = mkOption {
              type = types.nullOr ospfFamily;
              default = null;
              description = "OSPFv2, which carries IPv4 routes; null runs none.";
            };
            ipv6 = mkOption {
              type = types.nullOr ospfFamily;
              default = null;
              description = "OSPFv3, which carries IPv6 routes; null runs none.";
            };
          };
        };
        default = {
          ipv4 = { };
          ipv6 = { };
        };
        description = "The address families OSPF carries on the interfaces, and what it announces in each besides their prefixes; both, announcing nothing more, by default.";
        rules = [
          {
            description = "OSPF carries the routes of one family at least.";
            rule = "self.ipv4 != null || self.ipv6 != null";
            message = "OSPF carries the routes of no family; give families.ipv4 or families.ipv6, an empty one announcing the interfaces' prefixes alone";
          }
          {
            description = "A redistribution's policy matches PrefixLists of its family alone.";
            rule = eachRedistribution policyOfFamily;
            messageExpression = ''cel.bind(u, ${firstRedistribution policyOfFamily}, "the " + u[1] + " family redistributes through the RoutingPolicy " + u[0] + ", which matches a PrefixList of another family")'';
          }
          {
            description = "A redistribution's policy matches PrefixLists and sets the metric alone.";
            rule = eachRedistribution (p: _: ospfPolicy p);
            messageExpression = ''cel.bind(u, ${
              firstRedistribution (p: _: ospfPolicy p)
            }, "the " + u[1] + " family redistributes through the RoutingPolicy " + u[0] + ", whose terms match communities or AS paths, set local preference, communities or a prepend, which OSPF knows nothing of, or set a med outside 1 to 16777214, which OSPF cannot announce; give OSPF a policy of PrefixLists and a med in that range alone")'';
          }
        ];
      };
      maximumPaths = mkOption {
        type = types.ints.between 1 64;
        default = 64;
        description = "Equal-cost paths the router installs for one prefix at most.";
      };
      bfd = {
        receiveMs = mkOption {
          type = types.ints.between 10 60000;
          default = 300;
          description = "Shortest interval in milliseconds at which the router accepts BFD packets of the neighbours on interfaces with `bfd`.";
        };
        transmitMs = mkOption {
          type = types.ints.between 10 60000;
          default = 300;
          description = "Shortest interval in milliseconds at which the router sends BFD packets.";
        };
        multiplier = mkOption {
          type = types.ints.between 2 255;
          default = 3;
          description = "BFD packets in a row a neighbour may miss before the router takes it for down and ends the adjacency.";
        };
      };
      interfaces = chalkosLib.mkOption {
        type = types.nonEmptyListOf (
          types.submodule {
            options = {
              name = mkOption {
                type = interface;
                example = "eth1";
                description = "Interface, ${interfaceText}; a glob stands for the links of the document's VRF that the node's Network documents name in a `[Match]` section's `Name=`. A name stands for the link whether or not a Network names it.";
              };
              area = mkOption {
                type = dottedQuad;
                default = "0.0.0.0";
                example = "0.0.0.1";
                description = "Area of the interface, written as an IPv4 address; `0.0.0.0` is the backbone.";
              };
              cost = mkOption {
                type = types.nullOr (types.ints.between 1 65535);
                default = null;
                description = "Cost of the routes through the interface; null has FRR derive it from the link's bandwidth.";
              };
              passive = mkOption {
                type = types.bool;
                default = false;
                description = "Whether the router announces the interface's prefixes without forming adjacencies on it, as for a LAN of hosts or a loopback; the firewall then accepts no OSPF on it.";
              };
              pointToPoint = mkOption {
                type = types.bool;
                default = false;
                description = "Whether the link joins two routers alone, which then elect no designated router and form their adjacency sooner.";
              };
              bfd = mkOption {
                type = types.bool;
                default = false;
                description = "Whether the router checks its neighbours on the interface with BFD, at the timers of the document, and ends an adjacency when BFD finds it down.";
              };
              authentication = mkOption {
                type = types.nullOr secretRef;
                default = null;
                example = {
                  secretRef = {
                    name = "ospf";
                    key = "core";
                  };
                };
                description = "Key of a Secret that holds the link's key, which every router on the link shares: 1 to 16 printable ASCII characters without white space. OSPFv2 signs its packets with MD5, OSPFv3 with HMAC-SHA-256, each as key ID 1. null signs none. The Secret's name and key hold letters, digits, `.`, `_` and `-` alone.";
              };
            };
          }
        );
        example = [
          {
            name = "swp*";
            pointToPoint = true;
            bfd = true;
          }
          {
            name = "lan0";
            passive = true;
          }
        ];
        description = "Interfaces OSPF runs on. OSPF announces the prefixes of each interface's addresses, of a passive one's too. A link that two entries match is refused.";
        unique = {
          by = [ "name" ];
          hint = "give each interface one entry";
        };
        rules = [
          {
            description = "An OSPF interface's authentication names its Secret and key as credentials' names.";
            rule = ''self.all(i, i.authentication == null || i.authentication.secretRef.name.matches("^[A-Za-z0-9._-]+$") && i.authentication.secretRef.key.matches("^[A-Za-z0-9._-]+$"))'';
            message = "the Secret's name and key hold letters, digits, '.', '_' and '-' alone, as the names of frr.service's credentials do";
          }
        ];
      };
    };
  };
}
