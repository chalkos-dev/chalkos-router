# chalkos-router-frr, which frr.service runs to fill the peers' passwords into FRR's config and to
# apply a changed config without a restart. It is a separate package, so that an image with FRR but
# without the router flavor does not need the rest of chalkos-router.
{ callPackage }:
(callPackage ./chalkos-router.nix { }).overrideAttrs (old: {
  pname = "chalkos-router-frr";
  subPackages = [ "cmd/chalkos-router-frr" ];
  meta = old.meta // {
    mainProgram = "chalkos-router-frr";
  };
})
