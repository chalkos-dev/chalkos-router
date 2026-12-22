# The Shaper kind: CAKE on an uplink in both directions (default.nix).
{
  chalkosLib,
  lib,
  routerTypes,
}:
let
  inherit (lib) mkOption types;
  inherit (routerTypes) group interfaceName;
  # The device ifb-<name> must fit in the 15 characters of an interface name.
  maxName = 11;
  # A rate in bits per second with the suffix K, M or G, each a factor of 1000, as in networkd's
  # Bandwidth=.
  rate = types.strMatching "[1-9][0-9]{0,6}[KMG]";
in
{
  Shaper = group // {
    multiple = true;
    description = "CAKE on an uplink in both directions: the router sends out of the link at the upload rate and takes what arrives on it at the download rate, through its device ifb-<name>, so the queues build up on the router, where CAKE keeps them short and fair, and not in the modem.";
    rules = [
      {
        description = "A Shaper's name has ${toString maxName} characters at most, as its device ifb-<name> is an interface's name of 15.";
        rule = "documents.all(n, size(n) <= ${toString maxName})";
        messageExpression = ''documents.filter(n, size(n) > ${toString maxName}).map(n, "Shaper " + n).join(", ") + " has a name of more than ${toString maxName} characters, which its device ifb-<name> does not take as an interface's name; give it a shorter one"'';
      }
    ];
    spec = {
      interface = chalkosLib.mkOption {
        type = interfaceName;
        example = "wan0";
        description = "Uplink the Shaper shapes, by name, which a Network document names alone.";
        unique.hint = "give each link one Shaper";
      };
      upload = mkOption {
        type = rate;
        example = "40M";
        description = "Rate at which the router sends out of the link, in bits per second with the suffix K, M or G, of 1000 each: somewhat below the line's, so the queue is the router's.";
      };
      download = mkOption {
        type = rate;
        example = "250M";
        description = "Rate at which the router takes what arrives on the link, as upload: somewhat below the line's, more so than upload, as the line's queue fills before the router drops.";
      };
      overhead = mkOption {
        type = types.nullOr (
          types.enum [
            "ethernet"
            "docsis"
            "pppoe-ptm"
            "bridged-ptm"
            "conservative"
          ]
        );
        default = null;
        example = "docsis";
        description = "The line's framing, whose bytes per packet CAKE adds before it counts the rate, as tc-cake's keywords: ethernet, 38 bytes and packets of 84 at least; docsis, a cable modem, 18 and 64; pppoe-ptm, VDSL2 with PPPoE, 30 and PTM's 64/65 encoding; bridged-ptm, VDSL2 without PPPoE, 22 and PTM; conservative, 48 and ATM's cells, for a line of unknown framing. null counts the packets as the kernel sends them.";
      };
      diffserv = mkOption {
        type = types.enum [
          "besteffort"
          "diffserv3"
          "diffserv4"
          "diffserv8"
          "precedence"
        ];
        default = "diffserv3";
        description = "How CAKE sorts packets by their DSCP marks into tins of their own: besteffort, one tin; diffserv3, bulk, best effort and voice; diffserv4, bulk, best effort, video and voice; diffserv8, eight; precedence, by the IP precedence of the mark's three highest bits.";
      };
    };
  };
}
