# Jool's NAT64 diagnostic, the sessions of an instance. Jool only shows them in the instance's
# network namespace and with CAP_NET_ADMIN. TAYGA has no such diagnostic, because its sessions are
# in the namespace's conntrack.
{
  chalkos-router,
  config,
  lib,
  pkgs,
  ...
}:
{
  config =
    lib.mkIf (config.chalkos.router.nat64.enable && config.chalkos.router.nat64.backend == "jool")
      {
        chalkos.diagnostics = {
          nat64-sessions = {
            description = "A NAT64 instance's sessions, as jool session display prints them: each translated TCP, UDP and ICMP connection's IPv6 and IPv4 addresses and ports, and when it expires.";
            # Runs jool session display for TCP, UDP and ICMP and stops at the first failure.
            command = [
              (lib.getExe chalkos-router)
              "diag"
              "nat64-sessions"
              "${pkgs.jool-cli}/bin/jool"
              "{instance}"
            ];
            # A NAT64 document's name, at most 11 characters, with the same pattern as in the kinds.
            # The alphabet is that of ShortName in pkg/router.
            parameters.instance = {
              type = "pattern";
              regex = "^[a-z0-9]([-a-z0-9.]{0,9}[a-z0-9])?$";
              description = "Name of the NAT64 document, which names its instance and the instance's network namespace.";
            };
            # Jool only reports the instances of the namespace it runs in.
            networkNamespace = "nat64-{instance}";
            # The sessions show who connects where.
            role = "operator";
            timeout = "30s";
            capabilities = [ "CAP_NET_ADMIN" ];
          };
        };
      };
}
