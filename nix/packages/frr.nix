# FRR without Python, SNMP, Lua, watchfrr or shell scripts in its closure:
#
# - modules/frr runs the daemons as separate units that systemd restarts. watchfrr and FRR's start
#   scripts, which need /bin/sh, are removed.
# - The images reload FRR with chalkos-router-frr reload, so frr-reload.py and the other Python
#   scripts are removed.
# - `show version` prints the configure arguments, so libfrr and vtysh would contain the paths of the
#   build's Python, clippy and -dev outputs. These paths are removed. So are the headers and
#   pkg-config files, which contain them too.
# - FRR is built without SNMP and Lua, because net-snmp and Lua run commands through a shell.
{
  frr,
  python3,
  bash,
  net-snmp,
  lua5_3,
  removeReferencesTo,
}:
(frr.override {
  snmpSupport = false;
  scriptingSupport = false;
  watchfrrSupport = false;
}).overrideAttrs
  (old: {
    nativeBuildInputs = old.nativeBuildInputs ++ [ removeReferencesTo ];
    postInstall = (old.postInstall or "") + ''
      rm $out/libexec/frr/{frr-reload,frr-reload.py,generate_support_bundle.py,frr_babeltrace.py,ospfclient.py}
      rm $out/libexec/frr/{frr,frrcommon.sh,frrinit.sh,watchfrr.sh,ssd}
      rm -r $out/include $out/lib/pkgconfig
    '';
    postFixup = (old.postFixup or "") + ''
      for file in $out/lib/libfrr.so.*.*.* $out/bin/vtysh; do
        { grep -aoE "$NIX_STORE/[a-z0-9]{32}-([^/\"' ]*-dev|python3-[0-9.]+|frr-clippy-helper-[0-9.]+)" "$file" || true; } |
          sort -u | while read -r ref; do remove-references-to -t "$ref" "$file"; done
      done
    '';
    # Fail the build if Python, a shell, SNMP or Lua comes back.
    disallowedRequisites = [
      python3
      bash
      net-snmp
      net-snmp.lib
      lua5_3
    ];
  })
