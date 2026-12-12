# The checks of the images a release publishes, nix/release.nix. release-eval holds them to their
# names, platforms, repositories, tags and containerDisks without building any. Each container
# image's release-image-<name> check builds its OCI layout as a release pushes it and reads it
# through its format with chalkbuild inspect: a container layout that boots under no Secure Boot,
# whose one referrer is the image's contract, whose root manifest carries the image's annotations,
# those its metadata.json names, and its name and root hash, and whose SBOM is valid. The node
# images' layouts are left to the release's own builds, which would build their disks here too.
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
  # Each published image by its repository's name, with its platform and its containerDisk's
  # repository, or null.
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
        # The image's own annotations, without those the format adds.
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
