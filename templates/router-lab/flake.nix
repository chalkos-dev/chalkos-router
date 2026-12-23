{
  description = "A chalkos-router router and a client on its LAN that chalklab runs on this machine";

  # chalkos-router pins the chalkos version whose tools and lib build and run the lab.
  inputs.chalkos-router.url = "github:chalkos-dev/chalkos-router/v0.18.0"; # x-release-please-version

  outputs =
    { self, chalkos-router, ... }:
    let
      inherit (chalkos-router.inputs) chalkos;
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      # The lab's image with chalkos-router's router flavor. Both the router and the client run it.
      # Its Bootstrap CA is the cluster CA from the secrets that chalkctl gen secrets writes, so in
      # maintenance mode it only accepts the cluster's clients.
      images = chalkos.lib.mkImages {
        bootstrapCA = ./bootstrap-ca.pem;
        # The commit from which the image is built. chalkctl shows it next to the image's root hash.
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
      # nix build .#router-kvm -o images/router-kvm builds the image and links it where chalkos.yaml
      # expects it.
      packages.${system}.router-kvm = images.router-kvm;

      # The image's evaluated NixOS system. Its build outputs can be built separately, for example
      # its schemas:
      # nix build .#nixosConfigurations.router-kvm.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # nix flake check runs the image's tests, chalkos.tests.
      checks.${system} = chalkos.lib.testsOf images;

      # nix develop provides jq and the chalklab and chalkctl of the chalkos version that
      # chalkos-router pins.
      devShells.${system}.default = pkgs.mkShellNoCC {
        packages = [
          chalkos.packages.${system}.chalklab
          chalkos.packages.${system}.chalkctl
          pkgs.jq
        ];
      };
    };
}
