{
  description = "A chalkos-router router and a client on its LAN that chalklab runs on this machine";

  # chalkos-router pins the chalkos whose tools and lib build and run the lab.
  inputs.chalkos-router.url = "github:chalkos-dev/chalkos-router/v0.17.1"; # x-release-please-version

  outputs =
    { self, chalkos-router, ... }:
    let
      inherit (chalkos-router.inputs) chalkos;
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      # The lab's image, with chalkos-router's router flavor, which the router and the client run.
      # Its Bootstrap CA is the cluster CA of the secrets chalkctl gen secrets writes, so in
      # maintenance mode it accepts only the cluster's clients.
      images = chalkos.lib.mkImages {
        bootstrapCA = ./bootstrap-ca.pem;
        # The commit the image is built from, which chalkctl shows beside its root hash.
        revision = self.rev or self.dirtyRev or null;
        images = [
          {
            name = "router-kvm";
            platform = "kvm";
            modules = [ chalkos-router.nixosModules.router ];
          }
        ];
      };
    in
    {
      # nix build .#router-kvm -o images/router-kvm: the image where the cluster files,
      # chalkos.yaml, point.
      packages.${system}.router-kvm = images.router-kvm;

      # The image's evaluated NixOS system, whose build outputs build on their own, such as its
      # schemas:
      # nix build .#nixosConfigurations.router-kvm.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # nix flake check: the image's tests, chalkos.tests.
      checks.${system} = chalkos.lib.testsOf images;

      # nix develop: chalklab and chalkctl of the chalkos that chalkos-router pins, and jq.
      devShells.${system}.default = pkgs.mkShellNoCC {
        packages = [
          chalkos.packages.${system}.chalklab
          chalkos.packages.${system}.chalkctl
          pkgs.jq
        ];
      };
    };
}
