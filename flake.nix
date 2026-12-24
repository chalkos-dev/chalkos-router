# The comments # --8<-- mark the section the docs include.

{
  description = "chalkos-router: the router flavor of chalkos, a network OS built from NixOS modules";

  # Pinned to a release tag. chalkos-router's images and programs also use its nixpkgs. go.mod must
  # require the same release.
  inputs.chalkos.url = "github:chalkos-dev/chalkos/v0.40.3";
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
      # --8<-- [start:images]
      # One router image per platform, router-<platform>, in the format mkImages expects.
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
      # --8<-- [end:images]
      images = chalkos.lib.mkImages {
        # The e2e tests install the nodes with the test secrets' admin certificate, so their cluster
        # CA has to be the Bootstrap CA.
        bootstrapCA = ./test/fixtures/secrets/bootstrap-ca.pem;
        revision = self.rev or self.dirtyRev or null;
        images = imageList;
      };
    in
    {
      # nix flake init -t github:chalkos-dev/chalkos-router#router-lab creates a lab with a router
      # and a client, which chalklab runs as VMs.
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

      # Each image's evaluated NixOS system. It lets you build parts of an image, such as its
      # schemas: nix build .#nixosConfigurations.router-kvm.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # The images a release publishes: every image of the flake, described by nix/release.nix.
      releaseImages.${system} = import ./nix/release.nix {
        inherit self chalkos;
        inherit (pkgs) lib;
        images = imageList;
      };

      apps.${system} = {
        # nix run .#govulncheck checks the Go code in the working directory. It is chalkos's
        # govulncheck and uses the Go release that chalkos builds with, which go.mod here follows.
        govulncheck = chalkos.apps.${system}.govulncheck;
        # nix run .#container-test runs the containerlab example's routers and client in Docker.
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

      # nix flake check runs the image's tests, the Go tests, the lint, the strict docs build and
      # the checks of the release images.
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

      # Checks that boot a VM, which nix flake check leaves out. Run them with nix build
      # .#vmChecks.frr, .#vmChecks.dataplane or .#vmChecks.dhcp. The end-to-end checks are in
      # nix/e2e.nix, such as nix build .#e2e.router-pair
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
