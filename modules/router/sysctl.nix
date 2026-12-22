# The router's kernel settings. The output router-sysctl renders them from the node's Router
# document into /run/sysctl.d. systemd-sysctl applies them at boot, after chalkos-config has
# rendered them, and again when they change.
{ chalkos-router, lib, ... }:
{
  chalkos.outputs.router-sysctl = {
    inputs = [ "Router" ];
    render = "${lib.getExe chalkos-router} render router-sysctl";
    dir = "/run/sysctl.d";
  };
  chalkos.effects.router-sysctl = {
    outputs = [ "router-sysctl" ];
    restart = [ "systemd-sysctl.service" ];
  };
  systemd.services.systemd-sysctl.after = [ "chalkos-config.service" ];
  # net.netfilter.nf_conntrack_max only exists once nf_conntrack is loaded. systemd-modules-load
  # does that before systemd-sysctl runs.
  boot.kernelModules = [ "nf_conntrack" ];
}
