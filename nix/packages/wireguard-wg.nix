# Only wg from wireguard-tools, for the router's WireGuard diagnostic. The full package has
# wg-quick, a bash script, and wrappers that add iptables and openresolv to wg's PATH. wg does not
# need these on Linux.
{ wireguard-tools }:
wireguard-tools.overrideAttrs (old: {
  pname = "wireguard-wg";
  outputs = [ "out" ];
  buildInputs = [ ];
  makeFlags = [
    "DESTDIR=$(out)"
    "PREFIX=/"
    "WITH_BASHCOMPLETION=no"
    "WITH_SYSTEMDUNITS=no"
    "WITH_WGQUICK=no"
  ];
  postInstall = ''
    rm -rf $out/share
  '';
  postFixup = "";
  meta = old.meta // {
    mainProgram = "wg";
    outputsToInstall = [ "out" ];
  };
})
