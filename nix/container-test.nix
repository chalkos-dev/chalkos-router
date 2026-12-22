# The container test: nix run .#container-test. It runs the containerlab example with the image
# router-container in Docker, which the Nix sandbox cannot reach. Arguments go to the test program.
{
  pkgs,
  lib,
  chalkctl,
  chalkos-router,
  image,
}:
let
  e2e = pkgs.callPackage ./packages/chalkos-router-container-e2e.nix { inherit chalkos-router; };
in
pkgs.writeShellApplication {
  name = "chalkos-router-container-test";
  text = ''
    export CHALKOS_ROUTER_CONTAINER_IMAGE=${image}
    export CHALKOS_ROUTER_EXAMPLE=${../examples/containerlab}
    export CHALKLAB_CHALKCTL=${lib.getExe chalkctl}
    export CHALKLAB_SECRETS=${../test/fixtures/secrets/routers.json}
    exec ${lib.getExe e2e} -test.v -test.timeout 20m "$@"
  '';
}
