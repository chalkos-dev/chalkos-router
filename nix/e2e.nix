# The end-to-end checks boot the router image in chalklab VMs with chalkos.lib.e2eCheck. Each check
# runs one test of test/e2e, built with chalkos-router's source and vendored modules. They need KVM,
# so they are not flake checks. CI runs them nightly and on labelled pull requests. To run one by
# hand: nix build .#e2e.router-pair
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
