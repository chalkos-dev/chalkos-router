{
  description = "chalkos-router: the router flavor of chalkos, a network OS built from NixOS modules";

  # chalkos pinned to a release tag, and its nixpkgs, which chalkos-router's images and programs
  # build with. go.mod requires the same release; the two move together.
  inputs.chalkos.url = "github:chalkos-dev/chalkos/v0.38.0";
  inputs.nixpkgs.follows = "chalkos/nixpkgs";

  outputs =
    {
      self,
      chalkos,
      nixpkgs,
    }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system}.extend chalkos.overlays.default;
      chalkos-router = pkgs.callPackage ./nix/packages/chalkos-router.nix { };
      chalkos-router-frr = pkgs.callPackage ./nix/packages/chalkos-router-frr.nix { };
      chalkos-router-hooks = pkgs.callPackage ./nix/packages/chalkos-router-hooks.nix { };
      frr = pkgs.callPackage ./nix/packages/frr.nix { };
      # The documentation site, published at router.chalkos.dev.
      docs = import ./nix/docs { inherit pkgs chalkos; };
      # The router image of each platform the flavor is built for, router-<platform>, as mkImages
      # takes it.
      imageList =
        map
          (platform: {
            name = "router-${platform}";
            inherit platform;
            modules = [ self.nixosModules.router ];
          })
          [
            "kvm"
            "metal"
            "container"
          ];
      images = chalkos.lib.mkImages {
        # The test secrets' cluster CA as the Bootstrap CA, so the e2e tests install the nodes with
        # the secrets' admin certificate.
        bootstrapCA = ./test/fixtures/secrets/bootstrap-ca.pem;
        revision = self.rev or self.dirtyRev or null;
        images = imageList;
      };
    in
    {
      # nix flake init -t github:chalkos-dev/chalkos-router#router-lab: a router and a client that
      # chalklab runs as VMs.
      templates.router-lab = {
        path = ./templates/router-lab;
        description = "A chalkos-router router and a client on its LAN that chalklab runs on this machine";
      };

      nixosModules = {
        router = ./modules/router;
        # FRR without the router flavor, for any chalkos image that runs BGP, such as chalkos-k8s's.
        frr = ./modules/frr;
      };

      packages.${system} = {
        inherit
          chalkos-router
          chalkos-router-frr
          chalkos-router-hooks
          frr
          docs
          ;
        inherit (images)
          router-kvm
          router-metal
          router-container
          installer
          ;
      };

      # The image's evaluated NixOS system, whose parts build on their own, such as its schemas:
      # nix build .#nixosConfigurations.router-kvm.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # The images a release publishes, as nix/release.nix describes them: every image of the
      # flake.
      releaseImages.${system} = import ./nix/release.nix {
        inherit self chalkos;
        inherit (pkgs) lib;
        images = imageList;
      };

      apps.${system} = {
        # nix run .#govulncheck: chalkos's govulncheck, with the Go release chalkos's go.mod names,
        # which go.mod here follows; it checks the Go code of the working directory.
        govulncheck = chalkos.apps.${system}.govulncheck;
        # nix run .#container-test: the containerlab example's routers and client in Docker,
        # nix/container-test.nix.
        container-test = {
          type = "app";
          program = pkgs.lib.getExe (
            import ./nix/container-test.nix {
              inherit pkgs chalkos-router;
              inherit (pkgs) lib;
              inherit (chalkos.packages.${system}) chalkctl;
              image = images.router-container;
            }
          );
          meta.description = "Run the containerlab example's routers and client as containers of router-container in Docker";
        };
      };

      # nix flake check: the image's tests, the Go tests, the lint, the strict docs build and the
      # release images' checks, nix/checks/release.nix.
      checks.${system} =
        chalkos.lib.testsOf images
        // {
          inherit docs;
        }
        // import ./nix/checks {
          inherit pkgs chalkos-router;
          routerChecks = self.legacyPackages.${system};
          inherit (self) outPath;
          orchestration = self.nixosConfigurations.router-kvm.config.system.build.chalkosOrchestration;
        }
        // import ./nix/checks/release.nix {
          inherit pkgs chalkos;
          inherit (pkgs) lib;
          images = self.releaseImages.${system};
        };

      # The checks that boot a VM, which nix flake check leaves out: nix build .#vmChecks.frr,
      # .#vmChecks.dataplane or .#vmChecks.dhcp, and the end-to-end checks of nix/e2e.nix, such as
      # nix build .#e2e.router-pair
      legacyPackages.${system} = {
        vmChecks.frr = import ./nix/checks/frr {
          inherit pkgs;
          inherit (pkgs) lib;
          chalkosLib = chalkos.lib;
        };
        vmChecks.dataplane = import ./nix/checks/dataplane {
          inherit pkgs;
          inherit (pkgs) lib;
          nixos = self.nixosConfigurations.router-kvm;
        };
        vmChecks.dhcp = import ./nix/checks/dhcp {
          inherit pkgs;
          inherit (pkgs) lib;
        };
        e2e = import ./nix/e2e.nix {
          inherit
            pkgs
            chalkos
            chalkos-router
            images
            ;
        };
      };

      devShells.${system}.default = pkgs.mkShell {
        packages = [
          pkgs.chalkos.go
          pkgs.chalkos.go.tools.gopls.latest
          pkgs.nixfmt
          pkgs.deadnix
        ];
      };

      formatter.${system} = pkgs.nixfmt-tree;
    };
}
