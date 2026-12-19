# Development

## Prerequisites

- Go 1.27 or later
- The `go` toolchain on `PATH` (used by `helm` at runtime for `go env`,
  `go list`, and `go install`; `--help` and `--version` are the only
  invocations that work without it)

## Build

```bash
go build ./...
```

The CI `verify` job runs this same whole-module build plus a `gofmt` gate,
`go vet`, and the race-enabled test suite; replicate all of it before pushing.

## Test

```bash
go test -race -count=1 ./...
```

The plain (non-race) run is optional locally; CI keeps only the race build so
the same tests are not executed twice.

### Output contracts

Terminal install events go to stderr; the outdated matrix redraws stdout only
on a TTY; final reports go to stdout. `cmd/helm` goldens pin stdout, and stderr
expectations stay explicit in tests. Keep that split when adding streaming: a
renderer that writes install progress to stdout breaks redirection even when
its text looks correct.

## Golden files

`cmd/helm` pins exact CLI output in `testdata/golden/*.txt` and
`testdata/json/*.json`. When a deliberate behavior change moves that output,
regenerate the files:

```bash
go test ./cmd/helm -run . -count=1 -update
```

`-update` refuses to run against a dirty worktree, so a regression cannot be
laundered into the expected files next to unrelated local edits: commit or
stash first, regenerate, then review the diff. Always read that diff — the
goldens are the record of user-visible output. The guard is best-effort: if
`git` cannot report a status, the rewrite proceeds with a warning on stderr
rather than blocking, so it is a safety net and not a hard dependency.

## Lint

```bash
gofmt -l .
go vet ./...
golangci-lint run
```

CI pins `golangci-lint` to v2.16 and runs it with `.golangci.yml`, which enables
govet, ineffassign, staticcheck, and unused. Staticcheck's check set lives in
that file too, so one tool reproduces the CI gate; there is no separate
staticcheck step to drift from it.

CI gates a push with two required jobs, and both must pass: `verify`
(formatting, vet, build, and the race-enabled test suite) and `lint`
(golangci-lint).

## Testing the outdated-first update contract

Default update must never install a tool merely because it was discovered.
The hermetic fixture (`internal/testutil`: `hello` current, `world`
outdated) is the primary proof surface:

- `TestDefaultUpdateInstallsOnlyOutdated` asserts `world` lands on its
  resolved version while `hello` keeps its exact installed version.
- `internal/tool/candidates_test.go` uses recording runners to prove exact
  install references (`<package>@<resolved>`, never `@latest`), zero install
  attempts for current/errored/unselected/cancelled tools, and exactly one
  outdated resolution per tool with no re-resolution during install.
- Flag-equivalence tests that exercise update (e.g. `-q` vs `--quiet`) must
  use separate identical fixtures per invocation, because update mutates the
  GOBIN and a shared fixture would observe the first run's completed update.
- There is deliberately no outdated cache: do not add memoization, TTLs, or
  persistent state for outdated results.

## Release

Releases are tag-driven. Push a semver tag of the form `vX.Y.Z`; the release
workflow triggers on the `v*.*.*` glob and builds the artifacts with
GoReleaser, publishes checksums, and creates a GitHub Release. The
first-party installer (`install.sh`) downloads and verifies those artifacts.
Do not create a release by pushing to a branch.

The reported binary version is injected at release time: GoReleaser passes the
tag via `ldflags` into `github.com/divijg19/Helm/internal/cli.version` (see
`.goreleaser.yml`). When no tag is injected, `--version` falls back to the
version the Go toolchain records in build info, so a `go install ...@vX.Y.Z`
build reports `vX.Y.Z` and a plain local build reports `devel`. End-to-end
tests pin their own version through `ldflags` the same way.

### Stay below v1.0.0

Helm is pre-1.0: releases are `v0.y.z`, and minor releases may contain breaking
changes. Do not tag `v1.0.0` or later while the module path has no `/vN`
suffix. If the project ever crosses that line, the module path, every import,
every `-X` ldflag target, and the docs must move to `/v2` (or the matching
major suffix) in lockstep; otherwise the proxy rejects the tag and
`go install ...@latest` silently keeps serving the last v1 version.

The v1+ tags and releases were retired in favour of the v0.3.0 line. The Go
module proxy retains cached versions permanently, so `go list -m -versions`
may still list them. `go.mod` retracts the v1 range; a retraction tombstone at
the top of the v1 line is what makes `@latest` resolve back to v0.x.

Verify before tagging:

```bash
go list -m -versions github.com/divijg19/Helm
go list -m github.com/divijg19/Helm@latest
```
