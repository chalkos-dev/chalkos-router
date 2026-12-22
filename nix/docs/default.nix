# The documentation site, built from zensical.toml and docs/ with chalkos.lib.docs.mkSite of the
# pinned chalkos. The build is strict: it fails on a broken link, on a page missing from the
# navigation, and on a navigation entry without a page. The flake's source only includes tracked
# files, so git add new pages first.
{ pkgs, chalkos }:
chalkos.lib.docs.mkSite {
  inherit pkgs;
  name = "chalkos-router-docs";
  src = pkgs.lib.fileset.toSource {
    root = ../../.;
    fileset = pkgs.lib.fileset.unions [
      ../../zensical.toml
      ../../docs
    ];
  };
}
