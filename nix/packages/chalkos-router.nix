# chalkos-router's programs, built with the Go toolchain of the pinned chalkos, which names the Go
# release of chalkos's go.mod: `chalkos-router`, which renders the outputs. Its Go tests run in the
# check go-test, which builds the same source.
{
  lib,
  buildGoModule,
  chalkos,
}:
(buildGoModule.override { inherit (chalkos) go; }) {
  pname = "chalkos-router";
  version = import ../../version.nix;
  src = lib.fileset.toSource {
    root = ../..;
    fileset = lib.fileset.unions [
      ../../go.mod
      ../../go.sum
      ../../cmd
      ../../pkg
      # The golden files of the image tests, which the renderers' tests compare with.
      ../../modules/router/tests
      # The end-to-end tests, which nix/e2e.nix builds from the same source and vendored modules,
      # and the container test, which chalkos-router-container-e2e.nix builds.
      ../../test/e2e
      ../../test/container
    ];
  };
  vendorHash = "sha256-xcnxJzFkrEVDnALSear4cHP/PBAEbpAVxu5BM05pUEc=";
  subPackages = [ "cmd/chalkos-router" ];
  doCheck = false;
  env.CGO_ENABLED = 0;
  ldflags = [ "-s" ];
  meta.mainProgram = "chalkos-router";
}
