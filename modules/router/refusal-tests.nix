# Builds image tests of refused configs from a JSON file. base is a list of documents that every
# case starts from. cases maps a name to the documents it adds and to the expected refusals, in the
# format of chalkos.tests. An added document replaces one in base with the same kind and name.
#
# Each case is a separate test, <prefix>-<case>. Several cases in one config would hide each other:
# the schemas stop at the first refused document, and the rules are skipped if a reference or
# uniqueness check fails.
{ lib, pkgs }:
prefix: file:
let
  inherit (lib.importJSON file) base cases;
  key = d: "${d.kind}/${d.metadata.name}";
  config =
    name: documents:
    let
      kept = lib.filter (b: !lib.any (d: key d == key b) documents) base;
    in
    # JSON is valid YAML, so each document can be one line of JSON.
    pkgs.writeText "${prefix}-${name}.yaml" (
      lib.concatMapStringsSep "---\n" (d: builtins.toJSON d + "\n") (kept ++ documents)
    );
in
lib.mapAttrs' (
  name: c:
  lib.nameValuePair "${prefix}-${name}" {
    node = "r1";
    config = config name c.documents;
    inherit (c) refusals;
  }
) cases
