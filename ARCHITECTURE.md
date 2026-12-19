# Architecture

This document describes Helm's durable structure and current invariants.

## Package Layout

```text
cmd/helm/          Canonical executable entrypoint.
internal/cli/      Flag parsing, operation dispatch, and exit codes.
internal/app/      Application orchestration, reports, and renderers.
internal/tool/     Discovery, inspection, planning, updates, and outdated checks.
internal/testutil/ Hermetic fixture and offline test support.
```

## Execution Flow

```text
invocation (the invoked basename is not inspected; every alias behaves alike)
    ↓
flag parsing → --help / --version answer here, wherever they appear
    ↓
environment resolution (GOBIN/GOPATH/GOVERSION, one query) → App construction
    ↓
discarded-flag warnings (stderr only)
    ↓
tool discovery and loading
    ↓
usage validation (unknown filters, positional scope) → ExitUsage
    ↓
--info target resolution (operational failure) → ExitFailure
    ↓
discovery context (suppressed by --json / --quiet, by --info, and by filtered runs)
    ↓
operation
    ├── list
    ├── plan (--check / --dry-run)
    ├── outdated
    ├── info (one or more targets)
    └── update (selection → outdated resolution → exact-version install)
    ↓
report rendering → operation Err() → exit code
```

`--help` and `--version` are answered before environment resolution on
purpose: they must keep working in exactly the broken-toolchain state a user
would reach for them in. Flag parsing still runs first, so an unknown flag is a
usage error even alongside `--help`. `--` ends flag parsing; later arguments are
always tool names. Validation sits between loading and rendering so a rejected
invocation never produces partial output.

The default update operation is outdated-first: it resolves the selected
updatable tools with the same bounded-concurrency outdated check that backs
`--outdated`, then installs only tools proven outdated, each at the exact
version the check resolved (`go install <package>@<resolved>`). Discovery and
eligibility identify tools Helm can manage; only a successful outdated check
authorizing a newer version permits mutation. There is no outdated cache: each
CLI invocation constructs a fresh `App` and performs one operation.
Installation stays sequential while outdated resolution stays
bounded-concurrent.

The supported invocation names are `helm` and `update-go-tools`. They are
symlinks or copies of the one binary and are not distinguished: the CLI never
reads the invoked basename, so both names must behave identically.
`TestAliasUpdateGoToolsMatchesHelm` in `cmd/helm` guards that. The shell
installer creates the `update-go-tools` symlink; an uppercase `Helm` alias is
no longer installed, though an existing one keeps working because the basename
is ignored.

## Boundaries

The CLI owns process-facing concerns: flags, renderer mode, and exit-code
mapping. The application package sequences operations and builds reports. The
tool package owns domain behavior and does not know about terminal formatting.

`Runner` isolates external `go` commands and carries context cancellation into
subprocesses. `Renderer` isolates terminal, JSON, quiet, and CI presentation
from domain logic. `ProgressSink` and `OutdatedSink` are optional streaming
interfaces: the App wires them only when the renderer implements them, and the
tool layer serializes every event before it reaches a renderer.

`App` memoizes its loaded inventory for the lifetime of one application
instance. The memoization is invocation-local, not a persistent cache.

## Invariants

- There is one executable implementation in `cmd/helm`.
- Discovery scans a single GOBIN level: subdirectories are skipped, file
  symlinks are followed, and a symlink to a directory lands in Invalid rather
  than being traversed. Entry names cannot escape the directory. Results are
  sorted before reports are produced, and entries whose metadata cannot be read
  become invalid entries rather than disappearing.
- `--check` and `--dry-run` share one planning path.
- Filter scope and discarded-flag warnings follow the CLI dispatch contract
  (`internal/cli/cli.go`): `--list` and `--outdated` take no tool names,
  `--info` takes one or more, and update/plan reject unknown names with
  `ExitUsage`. Output precedence is `--json` > `--ci` > `--quiet` > terminal;
  discarded flags warn on stderr without changing the exit status, and
  `--verbose` only affects a plan.
- `Plan` owns update selection; renderers do not re-derive it.
- `InstallRef` and `InstallCommand` describe the update rule shown by
  `--check`/`--dry-run` for eligible tools (`<package>@latest`); executed
  installs pin the resolved version via `InstallExactRef`
  (`<package>@<resolved>`), so the version evaluated is the version installed.
- A tool is installed only when fresh outdated resolution reports
  `Outdated == true` with no error and a usable resolved version; resolution
  errors, retractions, cancellations, and unselected tools never authorize
  installation.
- Every JSON report carries `operation`, `success`, and `context` (GOBIN and
  best-effort Go version). Arrays are never null. Each tool appears once as an
  object; there are no parallel name/detail arrays. `success` is derived from
  the report's `Err()` predicate.
- Inventory has one entry per GOBIN entry Helm considered, with status `OK`,
  `LOCAL`, `BROKEN`, or `INVALID`. `OK` means inspectable and managed, not
  necessarily current; currency comes from `--outdated`. The summary counts
  each status separately and is derived from the entries. Invalid binaries are
  entries, not a second list.
- The outdated summary separates `managed_checked` from `skipped`, so the two
  reconcile with the entries Helm saw.
- `Skipped` items in plans, updates, and outdated checks carry a reason
  (`LOCAL` or `INVALID`).
- Environment-resolution errors wrap `tool.ErrGobinResolution` and map to
  `ExitEnv`; generic application failures map to `ExitFailure`.
- While the project is pre-1.0 the module path has no `/vN` suffix and releases
  are `v0.y.z`. The reported binary version comes from release `ldflags`, then
  Go build info, then `devel`.

## Rendering

The renderer interface covers discovery context and operation reports for
inventory, planning, outdated checks, updates, and tool information. Terminal,
JSON, quiet, and CI renderers implement presentation without owning business
rules.

Terminal install progress is append-only on stderr; the final report is on
stdout, so redirection keeps a complete document. The outdated live view is a
matrix on stdout that redraws in place only when stdout is a TTY, updating one
row's latest/status cells per serialized event; when stdout is not a TTY it
renders the final table once. Rows are truncated to `COLUMNS` (fallback 100);
if the fixed columns alone exceed that width, live redraw is disabled. Only
`TerminalRenderer` implements the streaming sinks. `--ci`, `--json`, and
`--quiet` never emit live progress. The progress header is held until the first
output line or completion, so a silent install prints one line with its tick;
when output streams, the tick closes the indented block. Captured output is
never repeated in the completion event. Concurrent outdated checks stream in
completion order, while the final report stays in discovery order.

A tool name appears once per rendered view. Names already shown by live
progress are omitted from the terminal's final update sections only when both
stdout and stderr are TTYs; otherwise the final report stays complete for
redirection. A filtered operation reports only its selection: unrelated
invalid binaries and unselected local tools are not listed.

Fetch events are never filtered and never classified as diagnostics.
Diagnostic classification requires an explicit toolchain marker (for example
`go: warning:` or ` is deprecated`), so module paths containing those words do
not create diagnostics.

Updated records carry `output=true` when the install produced toolchain output;
there is no parallel notes array. An available update is a successful outdated
check (exit 0); only resolution failures make the operation fail.

JSON is available for every operation; the stable operation names are `list`,
`check`, `outdated`, `update`, and `info`. Update failures carry their cause in
the same object as the tool name. `--info` accepts one or more targets: resolved
tools are in `tools` with their full metadata (including Go version, path,
status, and managed flag), unresolved names are in `missing`, and any miss makes
the operation fail.

Every fallible operation has exactly one success/failure decision, expressed as
`Err()` on the report type (`InventoryReport`, `OutdatedReport`,
`UpdateReport`). All four renderers return that error, and report builders set
the JSON `success` flag from the same predicate. Planning is the exception: it
executes no subprocess and cannot fail, so `PlanReport` has no `Err()` and its
`success` is unconditionally true.
