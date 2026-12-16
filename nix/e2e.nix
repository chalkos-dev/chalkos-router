# The end-to-end checks, which boot the router image in chalklab VMs with chalkos.lib.e2eCheck: a
# check per test, built from test/e2e with chalkos-router's source and vendored modules. They need
# KVM, so they are no flake checks: CI builds them nightly and on labelled pull requests.
# nix build .#e2e.router-pair runs one by hand.
{
  pkgs,
  chalkos,
  chalkos-router,
  images,
}:
let
  e2e =
    name: run:
    chalkos.lib.e2eCheck {
      inherit pkgs run;
      goPackage = chalkos-router;
      name = "chalkos-router-e2e-${name}";
      images.CHALKOS_ROUTER_ROUTER_IMAGE_DIR = images.router-kvm;
      secrets = ../test/fixtures/secrets/routers.json;
      fixtures = ../test/fixtures/lab;
    };
in
{
  # Two routers: forwarding through the zone firewall and a trial that rolls back.
  router-pair = e2e "router-pair" "^TestRouterPair$";
}
