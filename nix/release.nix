# The images a chalkos-router release publishes: router-<platform> for metal, KVM and the container
# platform. The attribute name is the repository below ghcr.io/chalkos-dev/chalkos-router.
#
# Each is mkImage's image with its repository and tag. The tag is v<version> of version.nix. The
# manifests contain chalkos-router's source and revision, the licence Apache-2.0 and the commit's
# time as the creation time.
#
# The node images have no Bootstrap CA, so they accept any client in maintenance mode until they are
# installed. They are not signed for Secure Boot; whoever enrols Secure Boot keys has to sign them.
#
# A KVM image also has a containerDisk, which a release pushes to <name>-disk with the same tag,
# such as router-kvm-disk. The container image's layout contains the runnable image and its
# contract. The push attaches the contract to the runnable image as an OCI referrer.
{
  self,
  lib,
  chalkos,
  # The flake's images, in the format mkImages expects.
  images,
}:
let
  version = import ../version.nix;
  tag = "v${version}";
  registry = "ghcr.io/chalkos-dev/chalkos-router";
  # The commit's time in RFC 3339. lastModifiedDate is YYYYMMDDHHMMSS in UTC.
  created =
    let
      d = builtins.substring;
      date = self.lastModifiedDate;
    in
    "${d 0 4 date}-${d 4 2 date}-${d 6 2 date}T${d 8 2 date}:${d 10 2 date}:${d 12 2 date}Z";
  annotations = {
    "org.opencontainers.image.source" = "https://github.com/chalkos-dev/chalkos-router";
    "org.opencontainers.image.licenses" = "Apache-2.0";
  }
  // lib.optionalAttrs (self ? lastModifiedDate) {
    "org.opencontainers.image.created" = created;
  };
  built = chalkos.lib.mkImages {
    bootstrapCA = null;
    inherit tag images;
    revision = self.rev or self.dirtyRev or null;
    modules = [ { chalkos.imageDirectory.annotations = annotations; } ];
  };
in
lib.listToAttrs (
  map (
    { name, ... }:
    let
      image = built.${name};
    in
    lib.nameValuePair name (
      image
      // {
        repository = "${registry}/${name}";
        inherit tag;
        # The image's SPDX SBOM, which a release publishes as <name>.spdx.json. It is named after
        # the repository and has the commit's time as its creation time.
        sbom = image.sbom.override (
          { inherit name; } // lib.optionalAttrs (self ? lastModifiedDate) { inherit created; }
        );
      }
      # A KVM image's containerDisk goes to <name>-disk with the same tag. It contains the same
      # image, so it has the same SBOM.
      // lib.optionalAttrs (image ? containerDisk) {
        containerDisk = image.containerDisk // {
          repository = "${registry}/${name}-disk";
          inherit tag;
        };
      }
    )
  ) images
)
