# Checks besides the image's tests: the Go tests and vet, the format of the Go and Nix code, and
# that go.mod and flake.lock pin the same chalkos.
{
  pkgs,
  chalkos-router,
  outPath,
  orchestration,
  routerChecks,
}:
let
  # Replaces the store paths in a hook table or descriptor by <store>, because they change with
  # every build.
  normalize = ''walk(if type == "string" then gsub("/nix/store/[a-z0-9]{32}-[^/]*"; "<store>") else . end)'';
in
{
  # Compares the router image's hook table and orchestration descriptor with their golden files. To
  # regenerate these, use the diff that nix build .#checks.x86_64-linux.hooks prints, or run the
  # check's jq command.
  hooks =
    pkgs.runCommand "chalkos-router-hooks-golden"
      {
        nativeBuildInputs = [
          pkgs.jq
          pkgs.diffutils
        ];
      }
      ''
        for f in hooks orchestration; do
          jq -S '${normalize}' ${orchestration}/$f.json >$f.json
          diff -u ${outPath}/modules/router/tests/$f.json $f.json || {
            echo "error: the image's $f.json differs from modules/router/tests/$f.json" >&2
            exit 1
          }
        done
        touch $out
      '';

  go-test = chalkos-router.overrideAttrs {
    pname = "chalkos-router-go-test";
    buildPhase = ''
      runHook preBuild
      go vet ./...
      go test ./...
      runHook postBuild
    '';
    installPhase = "touch $out";
    doCheck = false;
  };

  # Tests the selector with the flake's real exports, without building the VMs.
  ci-matrix =
    let
      e2e = builtins.attrNames routerChecks.e2e;
      vmChecks = builtins.attrNames routerChecks.vmChecks;
      expected = map (name: "e2e.${name}") e2e ++ map (name: "vmChecks.${name}") vmChecks;
    in
    pkgs.runCommand "chalkos-router-ci-matrix"
      {
        nativeBuildInputs = [
          pkgs.jq
          pkgs.actionlint
          pkgs.shellcheck
        ];
        exports = builtins.toJSON { inherit e2e vmChecks; };
        expected = builtins.toJSON expected;
      }
      ''
        cd ${outPath}
        actionlint -shellcheck shellcheck .github/workflows/{ci,nightly}.yml
        selectChecks() {
          jq -ce --arg event "$1" --argjson labels "$2" -f .github/scripts/router-checks.jq
        }
        test "$(selectChecks schedule null <<<"$exports")" = "$expected"
        test "$(selectChecks workflow_dispatch null <<<"$exports")" = "$expected"
        test "$(selectChecks pull_request '["vm","e2e","vm:dhcp"]' <<<"$exports")" = "$expected"
        test "$(selectChecks pull_request '["e2e:container"]' <<<"$exports")" = '[]'
        test "$(selectChecks pull_request '[]' <<<"$exports")" = '[]'
        test "$(selectChecks pull_request '["vm:dhcp","e2e:router-pair"]' <<<"$exports")" = '["e2e.router-pair","vmChecks.dhcp"]'
        for group in vmChecks e2e; do
          if jq --arg group "$group" '.[$group] = []' <<<"$exports" | selectChecks schedule null; then
            echo "accepted an empty $group" >&2
            exit 1
          fi
        done
        touch "$out"
      '';

  lint =
    pkgs.runCommand "chalkos-router-lint"
      {
        nativeBuildInputs = [
          pkgs.chalkos.go
          pkgs.nixfmt
          pkgs.deadnix
          pkgs.jq
        ];
      }
      ''
        cd ${outPath}
        unformatted=$(gofmt -l cmd pkg test)
        if [ -n "$unformatted" ]; then
          echo "error: gofmt would change these files:" >&2
          echo "$unformatted" >&2
          exit 1
        fi
        # go.mod must require the chalkos that flake.lock pins: the commit of a pseudo-version, or
        # the tag in the flake's input.
        want=$(grep -oP 'github.com/chalkos-dev/chalkos \Kv\S+' go.mod)
        rev=$(jq -r .nodes.chalkos.locked.rev flake.lock)
        ref=$(jq -r '.nodes.chalkos.original.ref // .nodes.chalkos.original.rev' flake.lock)
        case $want in
          *-*-*) [ "''${rev:0:12}" = "''${want##*-}" ] ;;
          *) [ "$ref" = "$want" ] ;;
        esac || {
          echo "error: go.mod requires chalkos $want, but flake.lock pins $rev ($ref); move both together" >&2
          exit 1
        }
        nix=$(find . -name '*.nix')
        nixfmt --check $nix
        deadnix --fail $nix
        touch $out
      '';
}
