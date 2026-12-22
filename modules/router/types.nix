# Option types and CEL expressions that the router kinds share: interfaces, addresses and address
# ranges, references to other documents, the matches of FirewallPolicy and PolicyRoute rules, and
# NAT64 prefixes.
{ chalkosLib, lib }:
let
  inherit (lib) mkOption types;
  inherit (chalkosLib.types) portRange prefix ref;
  inherit (chalkosLib) cel;
  # The delivered documents of a router kind, by name.
  delivered = kind: cel.documents "config" "router.chalkos.dev/v1alpha1" kind;
  # Matches an IPv4 address in decimal without leading zeros, for router IDs and OSPF areas.
  octet = "25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9]";
  dottedQuad = types.strMatching "(${octet})([.](${octet})){3}";
  family = types.enum [
    "ipv4"
    "ipv6"
  ];
  # A rule's source or destination: either an AddressSet or address ranges, which oneOfSetAndCIDRs
  # checks. null matches every address.
  addresses = types.nullOr (
    types.submodule {
      options = {
        set = mkOption {
          type = types.nullOr (ref "AddressSet");
          default = null;
          example = "servers";
          description = "AddressSet whose ranges match; excludes `cidrs`.";
        };
        cidrs = mkOption {
          type = types.nullOr (types.nonEmptyListOf prefix);
          default = null;
          example = [ "2001:db8:1::/48" ];
          description = "Address ranges that match; excludes `set`. In each family the rule matches the ranges of that family.";
        };
      };
    }
  );
  # Whether the source or destination m can match the family f. This is the case if it is null, its
  # AddressSet is of f, or one of its ranges is of f. If it has neither a set nor ranges, another
  # rule refuses it. The reference check has already found the set, so document() cannot fail.
  leaves =
    m: f:
    ''(${m} == null || (${m}.set != null ? document("AddressSet", ${m}.set).spec.family == "${f}" : ${m}.cidrs == null || ${m}.cidrs.exists(a, cidr(a).ip(0).family() == "${f}")))'';
  # Whether the firewall rule r can match connections of the family f, considering its family,
  # protocol, source and destination.
  matchesFamily =
    f:
    let
      otherICMP = if f == "ipv4" then "icmpv6" else "icmp";
    in
    ''((r.family == null || r.family == "${f}") && r.protocol != "${otherICMP}" && ${leaves "r.source" f} && ${leaves "r.destination" f})'';
  # Whether the source or destination m only has addresses of the rule's family.
  ofFamily =
    m:
    ''(${m} == null || (${m}.set != null ? document("AddressSet", ${m}.set).spec.family == r.family : ${m}.cidrs == null || ${m}.cidrs.all(a, cidr(a).ip(0).family() == r.family)))'';
  # A rule's source and destination must each have either an AddressSet or ranges, not both.
  oneOfSetAndCIDRs = {
    description = "A rule's source and destination each name an AddressSet or address ranges, one of them.";
    ok = "[r.source, r.destination].all(m, m == null || (m.set == null) != (m.cidrs == null))";
    message = "a rule's source or destination names both set and cidrs, or neither; give one, or leave the field out to match every address";
  };
in
{
  # The API group and version of the router flavor's kinds. The chalkos project reserves the group
  # for chalkos-router.
  group = {
    group = "router.chalkos.dev";
    version = "v1alpha1";
  };
  inherit delivered dottedQuad family;
  inherit (cel) matchNames;
  # Whether the RoutingPolicy p only matches PrefixLists of the family f. Checking the first list is
  # enough, because another rule requires all lists of a policy to have the same family. The
  # reference check has already found the policy and its lists, so document() cannot fail.
  policyOfFamily =
    p: f:
    ''cel.bind(named, document("RoutingPolicy", ${p}).spec.terms.filter(t, t.match.prefixList != null), size(named) == 0 || document("PrefixList", named[0].match.prefixList).spec.family == ${f})'';
  # The router ID of a BGP or OSPF instance, an IPv4 unicast address. rules adds further rules.
  routerID =
    {
      description,
      rules ? [ ],
    }:
    chalkosLib.mkOption {
      type = dottedQuad;
      example = "192.0.2.1";
      inherit description;
      rules = [
        {
          description = "A router ID is an IPv4 unicast address: not 0.0.0.0, multicast or 255.255.255.255.";
          rule = ''cel.bind(a, ip(self), a != ip("0.0.0.0") && !cidr("224.0.0.0/4").contains(a) && a != ip("255.255.255.255"))'';
          messageExpression = ''"the router ID " + self + " is no IPv4 unicast address; give one that is neither 0.0.0.0, multicast nor 255.255.255.255"'';
        }
      ]
      ++ rules;
    };
  # An interface's name or a glob. A glob is a prefix followed by `*`, the only wildcard nftables
  # supports.
  interface = types.strMatching "[A-Za-z0-9_.:@-]{1,15}|[A-Za-z0-9_.:@-]{0,14}[*]";
  interfaceText = "by name or glob, a glob being a prefix followed by `*`";
  # An interface's name; no globs.
  interfaceName = types.strMatching "[A-Za-z0-9_.:@-]{1,15}";
  # An address range, for cidr() in rules, and an address, for ip().
  inherit prefix;
  inherit (chalkosLib.types) address;
  # The name of a VRF document, or default for the default VRF. The default VRF has no document and
  # contains every link that is in no other VRF.
  vrfRef = ref {
    kind = "VRF";
    reserved = [ "default" ];
  };
  # The name of a FirewallZone document.
  zoneRef = ref "FirewallZone";
  # The name of a VRF document. Zones and policy routes cannot use the default VRF, because it has
  # no device and no table of its own.
  vrfDocRef = ref "VRF";
  inherit
    matchesFamily
    ofFamily
    oneOfSetAndCIDRs
    ;
  # The matches of a FirewallPolicy's or PolicyRoute's rule.
  matchOptions = {
    family = mkOption {
      type = types.nullOr family;
      default = null;
      description = "Address family the rule matches; null matches each family its protocol and addresses leave.";
    };
    protocol = mkOption {
      type = types.nullOr (
        types.enum [
          "tcp"
          "udp"
          "sctp"
          "icmp"
          "icmpv6"
          "gre"
          "esp"
          "ah"
        ]
      );
      default = null;
      description = "Protocol the rule matches; null matches every protocol. `icmp` is IPv4's and `icmpv6` IPv6's.";
    };
    sourcePorts = mkOption {
      type = types.listOf portRange;
      default = [ ];
      example = [ "1024-65535" ];
      description = "Source ports, each a port or a range `<first>-<last>`, with the protocol `tcp`, `udp` or `sctp`; empty matches every port.";
    };
    destinationPorts = mkOption {
      type = types.listOf portRange;
      default = [ ];
      example = [
        22
        "8000-8100"
      ];
      description = "Destination ports, each a port or a range `<first>-<last>`, with the protocol `tcp`, `udp` or `sctp`; empty matches every port.";
    };
    source = mkOption {
      type = addresses;
      default = null;
      example.cidrs = [ "2001:db8:1::/48" ];
      description = "Source addresses: the ranges of an AddressSet in `set`, or address ranges in `cidrs`; null matches every source.";
    };
    destination = mkOption {
      type = addresses;
      default = null;
      example.set = "servers";
      description = "Destination addresses: the ranges of an AddressSet in `set`, or address ranges in `cidrs`; null matches every destination.";
    };
  };

  # Whether a service can listen on or send to the address a. Unspecified, link-local, loopback,
  # multicast and IPv4-mapped addresses are refused.
  unicast =
    a:
    ''cel.bind(x, ip(${a}), x != ip("0.0.0.0") && x != ip("::") && !cidr("127.0.0.0/8").contains(x) && x != ip("::1") && !cidr("169.254.0.0/16").contains(x) && !cidr("fe80::/10").contains(x) && !cidr("224.0.0.0/4").contains(x) && !cidr("ff00::/8").contains(x) && !cidr("::ffff:0:0/96").contains(x))'';
  # Requires that each address in a list appears only once, however it is written. With cidr, it
  # compares ranges.
  once = as: hint: {
    across = "list";
    inherit as hint;
  };
  # A rule for services that answer clients in `allow` on the addresses in `listen`. Each document
  # must have at least one address family that appears in both.
  listenFamily =
    kind:
    let
      shared = ''cel.bind(s, documents[n].spec, ["ipv4", "ipv6"].exists(f, s.listen.exists(a, ip(a).family() == f) && s.allow.exists(p, cidr(p).ip(0).family() == f)))'';
    in
    {
      description = "A ${kind} listens on an address of a family its clients' ranges are of.";
      rule = "documents.all(n, ${shared})";
      messageExpression = ''documents.filter(n, !${shared}).map(n, "${kind} " + n).join(", ") + " listens on no address of a family its clients' ranges are of, so it would answer no one; give listen and allow a family in common"'';
    };

  # A rule that the field p is a NAT64 prefix as defined by RFC 6052 and accepted by Jool and
  # Unbound. It is an IPv6 range with one of the allowed lengths and with bits 64 to 71 set to zero.
  # IPv4-mapped, link-local, multicast and unspecified addresses are refused.
  #
  # The rule tests the zero bits by masking the first address to 72 and to 64 bits: both must give
  # the same address.
  nat64Prefix =
    p:
    let
      range = ''cidr(${p}).ip(0).family() == "ipv6" && cidr(${p}).prefix() in [32, 40, 48, 56, 64, 96] && !cidr("::ffff:0:0/96").contains(cidr(${p}).ip(0))'';
      routable = ''cel.bind(x, cidr(${p}).ip(0), x != ip("::") && !cidr("fe80::/10").contains(x) && !cidr("ff00::/8").contains(x))'';
    in
    {
      description = "A NAT64 prefix is an IPv6 range of 32, 40, 48, 56, 64 or 96 bits of no link-local, multicast or unspecified addresses, whose bits 64 to 71 are zero, as RFC 6052 gives them.";
      rule = ''${range} && ${routable} && cel.bind(a, string(cidr(${p}).ip(0)), cidr(a + "/72").ip(0) == cidr(a + "/64").ip(0))'';
      messageExpression = ''!(${range}) ? "the prefix " + ${p} + " is no NAT64 prefix; give an IPv6 range of 32, 40, 48, 56, 64 or 96 bits, such as 64:ff9b::/96" : !${routable} ? "the prefix " + ${p} + " holds link-local, multicast or unspecified addresses" : "the prefix " + ${p} + " sets bits 64 to 71, which RFC 6052 keeps zero"'';
    };
}
