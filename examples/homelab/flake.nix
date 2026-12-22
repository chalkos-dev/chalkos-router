{
  description = "A chalkos-router home lab: a router between the home network and an IPv6 fabric";

  # chalkos-router pins the chalkos version whose tools and lib build the images.
  inputs.chalkos-router.url = "github:chalkos-dev/chalkos-router/v0.17.2"; # x-release-please-version

  outputs =
    { self, chalkos-router, ... }:
    let
      inherit (chalkos-router.inputs) chalkos;
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      images = chalkos.lib.mkImages {
        # The CA certificate of edge's secrets, from edge.pub.json. In maintenance mode, the image
        # and the installer only accept clients with a certificate from this CA.
        bootstrapCA = ./bootstrap-ca.pem;
        # The commit the images are built from. chalkctl shows it beside an image's root hash.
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
      # Build the image to the path that chalkos.yaml expects: nix build .#router-metal -o
      # images/router-metal. nix build .#installer builds the raw image and ISO that install it.
      packages.${system} = {
        inherit (images) router-metal installer;
      };

      # The image's evaluated NixOS system. It lets you build parts of the image, such as its
      # schemas: nix build .#nixosConfigurations.router-metal.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # nix flake check runs the image's tests, chalkos.tests.
      checks.${system} = chalkos.lib.testsOf images;

      # nix develop provides the tools the guide uses, with chalkctl and chalkbuild from the chalkos
      # that chalkos-router pins.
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
