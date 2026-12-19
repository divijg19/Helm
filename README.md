# `Helm`
> alias: update-go-tools

A lightweight utility to discover, inspect, and maintain Go developer tools installed with `go install`.
It reads embedded module metadata through `debug/buildinfo` and can list, inspect, plan, check, or update the tools in your Go binary directory.

## Install

Download and install the latest release (Linux/macOS, amd64/arm64):

```bash
curl -fsSL https://raw.githubusercontent.com/divijg19/Helm/main/install.sh | sh
```

Or install directly with the Go toolchain (Go 1.27 or later):

```bash
go install github.com/divijg19/Helm/cmd/helm@latest
```

The installer verifies the downloaded artifact against published SHA-256 checksums before installing `helm` to `~/.local/bin` (override with `INSTALL_DIR`). It refuses to replace an existing `update-go-tools` that is not a symlink to the installed `helm`.

Windows (amd64) artifacts are published with each release but have no
installer support: download the `helm_<version>_windows_amd64.zip` archive
from the release page, verify it against `checksums.txt`, and place `helm.exe`
on your `PATH` manually.

Build from source:

```bash
go build -o helm ./cmd/helm
```

## Commands

The canonical binary is `helm`. The shell installer also creates
`update-go-tools` as a symlink to it; `go install` creates only `helm`.
Older installs may have an uppercase `Helm` alias. It is no longer installed,
but it keeps working because the CLI ignores its own basename.

To uninstall:

```bash
rm ~/.local/bin/helm ~/.local/bin/update-go-tools
```

## Usage

```text
helm [tool...]              # update specific tools (or all if omitted)
helm --list                 # inventory with health status
helm --check/--dry-run      # plan updates without executing
helm --outdated             # check which tools have newer releases
helm --info <tool...>       # detailed metadata for one or more tools
helm --json                 # machine-readable JSON output (any operation)
helm --ci                   # deterministic, script-friendly output
helm --quiet / -q           # suppress context and progress; emit data
helm --check --verbose / -V # add packages and install commands to a plan
helm --help / --version
```

Use `--json` for machine-readable output, `--ci` for deterministic text, and
`--quiet`/`-q` to suppress the discovery context. A bare modifier with no
operation still runs the default update in that mode. `--help` and `--version`
win wherever they appear among recognized arguments and answer before any
toolchain access. An unrecognized flag is still a usage error, even alongside
`--help`. `--` ends flag parsing; later arguments are tool names.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | Operation failure (failed install, failed check, inventory issue, unknown `--info` target) |
| `2` | Usage error (unknown flag, unknown tool filter, wrong positional scope) |
| `3` | Environment error (GOBIN/GOPATH cannot be resolved) |

## Documentation

See [Architecture](ARCHITECTURE.md) for the output, update, and validation
contracts, and [Development](DEVELOPMENT.md) for build, test, lint, and release
workflow. Release history lives in Git tags and GitHub Releases.

## License

MIT
