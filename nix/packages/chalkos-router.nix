# The program `chalkos-router`, which renders the outputs. It uses the Go toolchain of the pinned
# chalkos. The check go-test runs the Go tests with the same source.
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
      # The golden files of the image tests. The renderers' tests compare with them.
      ../../modules/router/tests
      # The end-to-end tests, built by nix/e2e.nix, and the container test, built by
      # chalkos-router-container-e2e.nix. Both use this source and its vendored modules.
      ../../test/e2e
      ../../test/container
    ];
  };
  vendorHash = "sha256-gkVShUMeTOKggSOWD1CXSacz3IXZgo1PWtihFeZMgBA=";
  subPackages = [ "cmd/chalkos-router" ];
  doCheck = false;
  env.CGO_ENABLED = 0;
  ldflags = [ "-s" ];
  meta.mainProgram = "chalkos-router";
}
