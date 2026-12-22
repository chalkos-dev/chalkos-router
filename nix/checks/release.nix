# Checks of the images a release publishes (nix/release.nix). release-eval compares their names,
# platforms, repositories, tags and containerDisks with the expected ones, without building an
# image.
#
# For each container image, release-image-<name> builds the OCI layout that a release pushes and
# reads it with chalkbuild inspect. It checks that:
#
# - it is a container layout without Secure Boot,
# - the image's contract is its only referrer,
# - the root manifest has the annotations from the image's metadata.json, its name and its root hash,
# - the SBOM is valid.
#
# The node images' layouts are not checked, because this would build their disks here too. The
# release builds them.
{
  pkgs,
  lib,
  chalkos,
  images,
}:
let
  version = import ../../version.nix;
  registry = "ghcr.io/chalkos-dev/chalkos-router";
  sbom = chalkos.lib.sbom { inherit pkgs; };
  # The expected images by repository name, each with its platform and the repository of its
  # containerDisk, or null.
  expected = {
    router-container = {
      platform = "container";
      disk = null;
    };
    router-kvm = {
      platform = "kvm";
      disk = "${registry}/router-kvm-disk";
    };
    router-metal = {
      platform = "metal";
      disk = null;
    };
  };
  actual = lib.mapAttrs (_: i: {
    inherit (i)
      name
      platform
      repository
      tag
      ;
    disk = i.containerDisk.repository or null;
    diskTag = i.containerDisk.tag or null;
  }) images;
  want = lib.mapAttrs (name: e: {
    inherit name;
    inherit (e) platform disk;
    repository = "${registry}/${name}";
    tag = "v${version}";
    diskTag = if e.disk == null then null else "v${version}";
  }) expected;
in
{
  release-eval =
    pkgs.runCommand "chalkos-router-release-eval"
      {
        nativeBuildInputs = [
          pkgs.jq
          pkgs.diffutils
        ];
        actual = builtins.toJSON actual;
        want = builtins.toJSON want;
      }
      ''
        diff -u <(jq -S . <<<"$want") <(jq -S . <<<"$actual") || {
          echo "error: the release images differ from those nix/checks/release.nix expects" >&2
          exit 1
        }
        touch $out
      '';
}
// lib.mapAttrs' (
  name: image:
  lib.nameValuePair "release-image-${name}" (
    pkgs.runCommand "chalkos-router-release-image-${name}"
      {
        nativeBuildInputs = sbom.validateInputs ++ [ pkgs.chalkos.chalkbuild ];
        expected = builtins.toJSON image.nixos.config.chalkos.imageDirectory.annotations;
        directory = image.nixos.config.system.build.chalkosOCIBuild.directory;
      }
      ''
        l=${image.oci}
        info=$(chalkbuild inspect --json $l)
        jq -e '.format == "container" and .secureBoot == false
          and (.referrers | length == 1)
          and .referrers[0].artifactType == "application/vnd.chalkos.image.contract.v1"' <<<"$info"
        m=$l/blobs/sha256/$(jq -r '.manifest | ltrimstr("sha256:")' <<<"$info")
        # Leaves out the annotations that the format adds.
        own='.annotations | with_entries(select(.key | startswith("dev.chalkos.image.") | not))'
        jq -e --argjson want "$expected" "$own == \$want" $m
        jq -e --slurpfile md $directory/metadata.json "$own == (\$md[0].annotations // {})" $m
        jq -e --slurpfile md $directory/metadata.json '.annotations
          | ."dev.chalkos.image.name" == $md[0].name and ."dev.chalkos.image.root-hash" == $md[0].rootHash' $m
        ${sbom.validate}
        validate-spdx ${image.sbom}
        touch $out
      ''
  )
) (lib.filterAttrs (_: i: i.platform == "container") images)
