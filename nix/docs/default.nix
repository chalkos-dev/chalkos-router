# The documentation site, built from zensical.toml and docs/ with chalkos.lib.docs.mkSite of the
# pinned chalkos. The build is strict: it fails on a broken link, on a page missing from the
# navigation, and on a navigation entry without a page. The flake's source only includes tracked
# files, so git add new pages first.
{ pkgs, chalkos }:
let
  inherit (pkgs) lib;
  # The files outside docs/ that the pages include as snippets, by directory.
  snippets = {
    "cmd/chalkos-router" = [ "main.go" ];
    "cmd/chalkos-router-frr" = [ "fill.go" ];
    "examples" = [
      "policy.yaml"
      "time-server.yaml"
    ];
    "modules/frr" = [ "default.nix" ];
    "modules/router" = [
      "default.nix"
      "orchestration.nix"
    ];
    "modules/router/bgp" = [ "default.nix" ];
    "modules/router/container" = [ "default.nix" ];
    "modules/router/firewall" = [ "default.nix" ];
    "modules/router/ntp" = [ "default.nix" ];
    "modules/router/resolver" = [ "default.nix" ];
    "modules/router/tests/vrrp/frr" = [ "frr.conf" ];
    "modules/router/vrf" = [ "default.nix" ];
    "modules/router/vrf/tests" = [ "unmatched.yaml" ];
    "pkg/derive" = [ "vrf_test.go" ];
    "pkg/firewall" = [ "load.go" ];
    "pkg/frr" = [ "diff.go" ];
    "pkg/hooks" = [ "hooks.go" ];
    "pkg/links" = [ "links.go" ];
    "pkg/probe" = [ "probe.go" ];
    "pkg/render" = [
      "nftables.go"
      "policy.go"
    ];
    "sim/scenarios" = [
      "peer-down-waits.golden"
      "upgrade-one-at-a-time.golden"
    ];
    "test/container" = [ "container_test.go" ];
  };
in
chalkos.lib.docs.mkSite {
  inherit pkgs;
  name = "chalkos-router-docs";
  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions (
      [
        ../../zensical.toml
        ../../docs
        # A course page includes a section of the flake.
        ../../flake.nix
      ]
      ++ lib.concatLists (lib.mapAttrsToList (dir: map (path: ../../. + "/${dir}/${path}")) snippets)
    );
  };
}
