# chalkos-router-hooks, the router flavor's hook program. chalkd runs it in a transient unit for
# each call.
{ callPackage }:
(callPackage ./chalkos-router.nix { }).overrideAttrs (old: {
  pname = "chalkos-router-hooks";
  subPackages = [ "cmd/chalkos-router-hooks" ];
  meta = old.meta // {
    mainProgram = "chalkos-router-hooks";
  };
})
