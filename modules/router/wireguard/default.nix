# WireGuard on router images with chalkos.router.wireguard.enable, which is on by default. The
# output networkd renders a .netdev and a .network per WireGuard document, and systemd-networkd
# creates the interfaces. The firewall opens each WireGuard's port.
#
# No rendered file contains a key. chalkd loads the private and preshared keys from the documents'
# Secrets as credentials of networkd, and the .netdev refers to these. The diagnostic wireguard
# prints the output of wg show.
{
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
  wg = pkgs.callPackage ../../../nix/packages/wireguard-wg.nix { };
in
{
  options.chalkos.router.wireguard.enable = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Whether the image runs WireGuard interfaces, which networkd creates, with wg from wireguard-tools for their diagnostic, and accepts the kinds ${lib.concatStringsSep ", " (lib.attrNames kinds)}.";
  };

  config = lib.mkIf config.chalkos.router.wireguard.enable {
    chalkos.kinds = kinds;

    # networkd reloads when this output changes. The firewall opens the interfaces' ports.
    chalkos.outputs.networkd.inputs = lib.attrNames kinds;
    chalkos.outputs.router-nftables.inputs = [ "WireGuard" ];

    # chalkd provides the keys as credentials of systemd-networkd. A .netdev reads them as
    # PrivateKey=@secret_<secret>.<key>.
    systemd.services.systemd-networkd = {
      chalkos.kinds = lib.attrNames kinds;
      # A reload loads the credentials again. networkd then sets the WireGuard keys and peers anew,
      # so a rotated key does not need a restart.
      serviceConfig.RefreshOnReload = "credentials";
    };

    # Tests the WireGuard kinds' rules and the model's refusal of conflicting peers. Each document
    # in tests/refusals.json is one case.
    chalkos.tests = refusalTests "wireguard" ./tests/refusals.json // {
      wireguard-refused = {
        node = "r1";
        config = ./tests/refused.yaml;
        refusals = [
          {
            kind = "WireGuard";
            message = "WireGuard wg-of-the-office has a name of more than 15 characters, which is no interface's name; give it a shorter one";
          }
          {
            kind = "WireGuard";
            message = "WireGuard n64-wg: n64- starts the names of the NAT64s' links; give the WireGuard another name";
          }
          {
            kind = "WireGuard";
            message = "WireGuard wg0 takes the name of a VRF, whose device has it; give the WireGuard another name";
          }
          {
            kind = "WireGuard";
            name = "wg0";
            path = "spec.privateKey";
            message = "the Secret's name and key of privateKey hold letters, digits, '.', '_' and '-' alone, as the names of systemd-networkd's credentials do";
          }
          {
            kind = "WireGuardPeer";
            name = "laptop";
            path = "spec.presharedKey";
            message = "the Secret's name and key of presharedKey hold letters, digits, '.', '_' and '-' alone, as the names of systemd-networkd's credentials do";
          }
        ];
      };
      wireguard-peers = {
        node = "r1";
        config = ./tests/peers.yaml;
        refusals = [
          {
            kind = "WireGuardPeer";
            name = "b";
            path = "spec.publicKey";
            message = "WireGuardPeer b has the public key of WireGuardPeer a on wg0";
          }
          {
            kind = "WireGuardPeer";
            name = "c";
            path = "spec.allowedIPs[0]";
            message = "allowedIPs fd00:f0::2/128 overlaps fd00:f0::/120 of WireGuardPeer a on wg0; a WireGuard sends each address to one peer";
          }
          {
            kind = "WireGuardPeer";
            name = "d";
            path = "spec.allowedIPs[0]";
            message = "allowedIPs ::/0 is a default route, which the router does not send through a peer; name the ranges behind the peer";
          }
        ];
      };
    };

    # wg needs CAP_NET_ADMIN to read an interface's state over netlink. It prints the public keys,
    # but only "(hidden)" for the private and preshared keys.
    chalkos.diagnostics.wireguard = {
      description = "The router's WireGuard interfaces and their peers, as wg show prints them: public keys, endpoints, allowed IPs, the latest handshakes and the bytes sent and received. It shows no private or preshared key.";
      command = [
        (lib.getExe wg)
        "show"
        "{interface}"
      ];
      # The name of a WireGuard document, with the same pattern as in the kinds.
      parameters.interface = {
        type = "pattern";
        regex = "^[a-z0-9]([-a-z0-9.]{0,13}[a-z0-9])?$";
        optional = true;
        description = "Name of a WireGuard document, whose interface alone is shown; every interface when left out.";
      };
      role = "reader";
      timeout = "10s";
      capabilities = [ "CAP_NET_ADMIN" ];
    };
  };
}
