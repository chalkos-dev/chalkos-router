# Contributing to chalkos-router

chalkos-router takes changes as pull requests against `main`. It follows chalkos's conventions,
which [chalkos's contributing
guide](https://github.com/chalkos-dev/chalkos/blob/main/CONTRIBUTING.md) and its
[Contribute](https://chalkos.dev/contribute/) pages describe in more detail.

## Set up

You need an x86-64 Linux machine with Nix and flakes enabled, and `/dev/kvm` for the tests that
boot virtual machines. The development shell has every other tool:

```sh
git clone https://github.com/chalkos-dev/chalkos-router
cd chalkos-router
nix develop
```

## Build and run the tests

```sh
nix build .#router-kvm          # the router image for KVM; .#router-metal for metal
nix flake check                 # the image's tests, the Go tests, the lint and the strict docs build
nix develop -c go test ./...    # the Go tests alone
nix build .#vmChecks.dataplane  # forwarding, VRFs, VRRP's devices, NAT64, WireGuard, the status hook; needs KVM
nix build .#vmChecks.dhcp       # DHCP servers, prefix delegation and relays; needs KVM
nix build .#vmChecks.frr        # FRR's units: fills, reloads and restarts; needs KVM
nix build .#e2e.router-pair     # the end-to-end test, two VMs; needs KVM
nix build .#docs                # the documentation site
```

`flake.nix` pins chalkos to a release, and `go.mod` requires the same release. The `lint` check
fails when they differ, so a change of the chalkos pin updates both files.

## Commit

Format the code with `gofmt -l -w cmd pkg` and `nix fmt` before you commit. Commits follow
[Conventional Commits](https://www.conventionalcommits.org/): a type, an optional scope and a
summary in the imperative, such as `feat(firewall): the zone firewall`. The body, when there is
one, says what changed and why.

Sign off every commit with `git commit -s`. The sign-off adds the trailer
`Signed-off-by: Your Name <you@example.com>`, which must match the commit's author. With it you
certify the [Developer Certificate of Origin](https://developercertificate.org/): you wrote the
change, or have the right to submit it under the project's licence, and you agree that it and
your sign-off are kept in the project's public record. The sign-off is the only trailer a commit
carries, so leave out `Co-Authored-By` and the like. To sign off the commits of a branch after
the fact, run `git rebase --signoff origin/main` and force-push.

Sign every commit too, with a GPG or SSH key that your GitHub account lists as a signing key:
`main` takes a pull request only when GitHub shows each of its commits as verified. For an SSH
key:

```sh
git config --global gpg.format ssh
git config --global user.signingkey ~/.ssh/id_ed25519.pub
git config --global commit.gpgsign true
```

You may write a change with the help of an AI tool. The person who signs it off answers for it:
they have read and understood it, and they certify its origin like that of any other change.

A change carries its tests, golden files and the documentation it affects.

## Open a pull request

Every change reaches `main` through a pull request, which a squash merge puts on `main` as one
commit, with the template's checklist filled in. The pull request's title becomes that commit's
subject, and release-please writes the changelog from it, so the title is a Conventional Commit
too. CI checks the title and every commit's sign-off and runs `nix flake check` on every pull
request. It runs the checks that boot VMs when the pull request's labels name them: `e2e` runs
every end-to-end check of `nix/e2e.nix` and `e2e:<check>` one, such as `e2e:router-pair`; `vm`
runs every VM check of `nix/checks` and `vm:<check>` one, such as `vm:dataplane`.

Every pull request that is not a draft also runs `nix run .#govulncheck`, which checks the Go code
against the Go vulnerability database and fails when the code calls a function with a known
vulnerability. Run it the same way before you push a dependency change. The release pull request
also runs `release-pr`, as [Releases](#releases) describes.

Pushes to `main` and nightly runs include `nix flake check`, govulncheck and the container
test. The nightly workflow runs at 02:41 UTC and can also be started manually. Both variants
discover every check in `legacyPackages.x86_64-linux.vmChecks` and `.e2e`. Up to two matrix
jobs run at a time, each with a 120-minute timeout. A failure leaves the other jobs running.

| Check | Coverage |
| --- | --- |
| `vmChecks.dataplane` | Forwarding, firewall, VRFs, VRRP, NAT64 and WireGuard |
| `vmChecks.dhcp` | DHCP servers, prefix delegation, routes and relays |
| `vmChecks.frr` | BGP and OSPF convergence and route recovery after reload |
| `e2e.router-pair` | Two router images boot, forward traffic and roll back a trial |

The matrix check in `nix flake check` verifies selection without booting VMs. It requires both
groups to be nonempty. A failed push or nightly run opens or updates the `ci-failure` issue
with links to failed jobs. The nightly run also scans the release images' packages
with vulnix and opens an issue labelled `security` for a CVE with a CVSS v3 score of 7 or more.
Matches that do not apply go in `.github/vulnix-whitelist.toml` with their reason, or in chalkos's
whitelist when the package comes from chalkos.

## Releases

release-please cuts the releases from the Conventional Commits on `main`. On each push to `main`,
the `release` workflow opens or updates a draft release pull request with the next version and its
changelog. Once that pull request merges, release-please tags the release, `vX.Y.Z`, and the same
workflow publishes it.

To release:

1. Wait until `main` has settled: nothing more is about to merge, and the `release` workflow's run
   for `main`'s latest commit has completed and rebuilt the release pull request.
2. Tick the box "main has settled" at the end of the pull request's description, and mark the pull
   request ready for review.
3. Merge it once `result` passes.

The CI job `release-pr` fails unless the box is ticked, the pull request holds one commit,
release-please's, on `main`'s latest commit, and the `release` workflow's run for that commit has
completed. Each push to `main` rebuilds the pull request and clears the box, so tick it again once
that run has completed. Do not press Update branch: its merge commit holds none of the release's
changes, and `release-pr` refuses it.

## Dependencies

chalkos-router is pinned to a chalkos release: go.mod requires it and the flake input
`chalkos` names its tag, and the two move together. When chalkos publishes a release, its release
workflow sends the repository dispatch `upstream-release` here. The workflow
`.github/workflows/bump-upstream.yml` then runs `.github/scripts/bump-upstream.sh`, which moves
go.mod, go.sum, the flake input, `flake.lock` and the vendor hash to the release. It opens the
pull request `deps: update chalkos to <tag>` from the branch `deps/chalkos-<tag>`, labelled
`dependencies`, and closes the pull request of an older chalkos release that is still open. A
maintainer reviews and merges it, adding `e2e` when the release warrants the end-to-end checks.
The merge's `deps:` type makes release-please release chalkos-router.

The Go release comes with chalkos. The development shell and the Nix builds use the Go that the
pinned chalkos builds with, and Renovate leaves the `go` directive of go.mod alone.
`bump-upstream.sh` pins the flake input before it runs `go get`, so when a chalkos release
requires a newer Go, `go get` runs with that Go and raises the `go` directive to match. Do not
raise the directive ahead of chalkos: the Nix builds run with `GOTOOLCHAIN=local` and fail with
`go: go.mod requires go >= 1.27.5 (running go 1.27.4; GOTOOLCHAIN=local)`.

When a dispatch was lost, or to make the pull request again, start the workflow by hand. An
empty tag takes chalkos's newest release:

```sh
gh workflow run bump-upstream.yml -f dependency=chalkos -f tag=v0.32.0
```

To move chalkos on a branch of your own, run the script in the repository's root:

```sh
.github/scripts/bump-upstream.sh chalkos v0.32.0
```

Renovate, the Mend app, updates every other dependency each Monday, as chalkos's
[Dependencies](https://chalkos.dev/contribute/dependencies/) page describes. It leaves chalkos
alone, so no second pull request competes with the workflow's. Branch protection does not require
branches to be up to date with `main`, so Renovate rebases its branches only when they conflict with
`main`.

## Licence

chalkos-router is licensed under the [Apache License 2.0](LICENSE). A contribution is licensed under
the same terms.
