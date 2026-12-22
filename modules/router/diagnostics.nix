# Diagnostics that every router image adds: the path to an address. The router's features add their
# own.
{ pkgs, ... }:
{
  # traceroute's default UDP probes need no privileges. One probe per hop with a wait of two seconds
  # keeps a path of 30 hops within the timeout.
  chalkos.diagnostics.traceroute = {
    description = "The routers on the path to an address, as traceroute -n prints them: one probe a hop, 30 hops at most.";
    command = [
      "${pkgs.traceroute}/bin/traceroute"
      "-n"
      "-m"
      "30"
      "-q"
      "1"
      "-w"
      "2"
      "{address}"
    ];
    parameters.address = {
      type = "address";
      description = "IPv4 or IPv6 address.";
    };
    # It sends traffic.
    role = "operator";
    timeout = "90s";
  };
}
