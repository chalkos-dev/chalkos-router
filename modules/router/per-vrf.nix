# Units for services that run one instance per VRF: Unbound, Kea's DHCP servers and the DHCP relays.
# A feature imports this file with { chalkos-router, config, lib, chalkosLib }.
{
  chalkos-router,
  chalkosLib,
  config,
  lib,
}:
{
  # The template unit <name>@ of a per-VRF service. systemd binds its sockets to the device of the
  # VRF %I, like ip vrf exec would. The unit does not start without its rendered config conf, as in
  # maintenance mode.
  #
  # If systemd cannot find the interface, it starts a unit without binding its sockets. vrf
  # record-device therefore runs first and fails while the VRF has no device. It also writes the
  # device's index to $RUNTIME_DIRECTORY/<name>-<vrf>.ifindex, which chalkos-router services reads.
  #
  # The unit uses Requires= and not BindsTo=. When a device is replaced, the reconciler restarts the
  # unit on the new one. systemd may notice only later that the old device is gone, and BindsTo=
  # would then stop the restarted unit.
  vrfService =
    {
      name,
      description,
      after,
      conf,
      serviceConfig,
    }:
    {
      inherit description;
      after = [ "sys-subsystem-net-devices-%i.device" ] ++ after;
      unitConfig = {
        Requires = "sys-subsystem-net-devices-%i.device";
        ConditionPathExists = conf;
      };
      serviceConfig = serviceConfig // {
        ExecStartPre = "${lib.getExe chalkos-router} vrf record-device ${name} %I";
        BindNetworkInterface = "%I";
      };
    };

  # The unit that runs `chalkos-router services <service> <dir>`. dir is the output's directory, and
  # service must be in pkg/services.Registry. It runs after router-vrf and networkd, which remove
  # and create the VRFs. It then:
  #
  # - stops the service's units that have no rendered config,
  # - starts units for new configs once their VRF's device exists,
  # - restarts units whose VRF has been removed and created again, since the device has a new index,
  # - reloads the others.
  #
  # `stop` stops all units. Root needs no capability to use systemd's socket through systemctl.
  # groups gives access to the files that vrf record-device writes.
  reconciler =
    {
      service,
      dir,
      description,
      after ? [ ],
      groups ? [ ],
    }:
    let
      reconcile = "${lib.getExe chalkos-router} services ${service} ${dir}";
    in
    {
      inherit description;
      after = [
        "chalkos-config.service"
        "router-vrf.service"
        "systemd-networkd.service"
        "router-firewall.service"
      ]
      ++ after;
      wantedBy = [ "multi-user.target" ];
      path = [ config.systemd.package ];
      serviceConfig =
        chalkosLib.sandbox.hardened
        // {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = reconcile;
          ExecReload = reconcile;
          ExecStop = "${reconcile} stop";
        }
        // lib.optionalAttrs (groups != [ ]) { SupplementaryGroups = groups; };
    };
}
