{
  description = "A chalkos-router home lab: a router between the home network and an IPv6 fabric";

  # chalkos-router pins the chalkos whose tools and lib build the images.
  inputs.chalkos-router.url = "github:chalkos-dev/chalkos-router/v0.17.0"; # x-release-please-version

  outputs =
    { self, chalkos-router, ... }:
    let
      inherit (chalkos-router.inputs) chalkos;
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      images = chalkos.lib.mkImages {
        # The cluster CA of edge's secrets, from edge.pub.json: in maintenance mode, the image and
        # the installer accept only the clients it issued.
        bootstrapCA = ./bootstrap-ca.pem;
        # The commit the images are built from, which chalkctl shows beside an image's root hash.
        revision = self.rev or self.dirtyRev or null;
        images = [
          {
            name = "router-metal";
            platform = "metal";
            modules = [ chalkos-router.nixosModules.router ];
          }
        ];
      };
    in
    {
      # nix build .#router-metal -o images/router-metal: the image where the cluster files,
      # chalkos.yaml, point. nix build .#installer builds the raw image and ISO that install it.
      packages.${system} = {
        inherit (images) router-metal installer;
      };

      # The image's evaluated NixOS system, whose build outputs build on their own, such as its
      # schemas: nix build .#nixosConfigurations.router-metal.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # nix flake check: the image's tests, chalkos.tests.
      checks.${system} = chalkos.lib.testsOf images;

      # nix develop: chalkctl and chalkbuild of the chalkos that chalkos-router pins, and the tools
      # the guide runs.
      devShells.${system}.default = pkgs.mkShellNoCC {
        packages = [
          chalkos.packages.${system}.chalkctl
          chalkos.packages.${system}.chalkbuild
          pkgs.jq
          pkgs.wireguard-tools
        ];
      };
    };
}
