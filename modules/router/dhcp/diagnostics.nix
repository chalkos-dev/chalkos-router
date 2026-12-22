# DHCP's diagnostics: the DHCP servers' leases. Kea provides them on its control sockets, which the
# group kea can use.
{
  chalkos-router,
  config,
  lib,
  ...
}:
{
  config = lib.mkIf config.chalkos.router.dhcp.enable {
    chalkos.diagnostics = {
      dhcp-leases = {
        description = "The leases of the DHCPv4 and DHCPv6 servers of every VRF, or of one subnet or MAC address: each lease's VRF, subnet, address or delegated prefix, MAC address, host name and end, as Kea's lease commands report them.";
        # Asks each DHCP server for its subnets and leases on its control socket. It prints one line
        # per lease, optionally filtered by subnet and MAC address.
        #
        # A server is reported on standard error if it does not answer a question with JSON within 2
        # seconds, or if its answer has no subnets and leases. The other servers are still listed.
        # After 24 seconds the remaining servers are reported too, so that the listing ends before
        # the timeout.
        command = [
          (lib.getExe chalkos-router)
          "diag"
          "dhcp-leases"
          "--subnet={subnet}"
          "--mac={mac}"
        ];
        parameters = {
          # The name of a DHCPSubnet document, with the same pattern as in the kinds.
          subnet = {
            type = "pattern";
            regex = "^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$";
            optional = true;
            description = "Name of the DHCPSubnet document whose leases to list.";
          };
          mac = {
            type = "pattern";
            regex = "^[0-9a-f]{2}(:[0-9a-f]{2}){5}$";
            optional = true;
            description = "MAC address, in lower case, whose leases to list.";
          };
        };
        # The leases show which machines are on the networks.
        role = "operator";
        timeout = "30s";
        # The group kea can use Kea's control sockets in /run/kea.
        groups = [ "kea" ];
      };
    };
  };
}
