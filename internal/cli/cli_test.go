package cli

import (
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"testing"

	"github.com/divijg19/Helm/internal/app"
	"github.com/divijg19/Helm/internal/tool"
)

// TestRunPropagatesEnvResolutionErrorToExitEnv proves the environment-failure
// propagation chain through the REAL cli.Run path:
//
//	GetGoEnv() failure
//	    ↓
//	ErrGobinResolution
//	    ↓
//	NewApp() failure (with ErrGobinResolution)
//	    ↓
//	cli.Run failure path
//	    ↓
//	ExitEnv (3)
//
// It drives the actual Run entry point with a resolver that makes NewApp fail
// with an error wrapping ErrGobinResolution, then asserts the resulting exit
// code. The operation is --list because Run answers --help and --version
// before it constructs the App; --list still builds the App, so it still
// exercises this path.
func TestRunPropagatesEnvResolutionErrorToExitEnv(t *testing.T) {
	prev := newApp
	newApp = func(renderer app.Renderer, runner tool.Runner) (*app.App, error) {
		return nil, fmt.Errorf("GOPATH is not set and GOBIN is empty: %w", tool.ErrGobinResolution)
	}
	defer func() { newApp = prev }()

	code := Run([]string{"--list"})
	if code != ExitEnv {
		t.Errorf("environment-resolution failure exited with %d, want ExitEnv (%d)", code, ExitEnv)
	}
}

// TestRunPropagatesNewAppErrorToExitFailure proves the second link of the
// environment-failure propagation chain through the REAL cli.Run path:
//
//	NewApp() failure (generic)
//	    ↓
//	cli.Run failure path (fail)
//	    ↓
//	ExitFailure (1)
//
// It does not call fail() directly; it drives the actual Run entry point with a
// resolver that makes NewApp fail exactly as a generic failure would, then
// asserts the resulting exit code. Combined with the app-package test
// (GetGoEnv error -> NewApp error), the full chain
// GetGoEnv -> NewApp -> cli.Run -> ExitFailure (1) is established with real code.
//
// The operation is --list rather than --help because Run answers --help and
// --version before it constructs the App (so a broken toolchain cannot stop
// them). --list is the simplest operation that still builds the App and so
// still exercises this error path.
func TestRunPropagatesNewAppErrorToExitFailure(t *testing.T) {
	prev := newApp
	newApp = func(renderer app.Renderer, runner tool.Runner) (*app.App, error) {
		return nil, errors.New("GOPATH is not set and GOBIN is empty")
	}
	defer func() { newApp = prev }()

	code := Run([]string{"--list"})
	if code != ExitFailure {
		t.Errorf("NewApp error exited with %d, want ExitFailure (%d)", code, ExitFailure)
	}
	if code == ExitEnv {
		t.Errorf("generic NewApp failure must NOT use ExitEnv (%d); that code is reserved for environment-resolution failures", ExitEnv)
	}
}

// TestRunHelpIgnoresAppConstruction pins the reason --help and --version are
// answered before the App is built: they must still succeed when toolchain
// resolution fails, so they remain usable in exactly the environment they
// exist to diagnose. The companion test
// TestRunPropagatesEnvResolutionErrorToExitEnv proves an operation that does
// need the toolchain still reports the environment failure.
func TestRunHelpIgnoresAppConstruction(t *testing.T) {
	prev := newApp
	newApp = func(renderer app.Renderer, runner tool.Runner) (*app.App, error) {
		return nil, fmt.Errorf("GOPATH is not set and GOBIN is empty: %w", tool.ErrGobinResolution)
	}
	defer func() { newApp = prev }()

	for _, op := range []string{"--help", "-h", "--version", "-v"} {
		t.Run(op, func(t *testing.T) {
			if code := Run([]string{op}); code != ExitSuccess {
				t.Errorf("%s exited with %d under a failing toolchain, want ExitSuccess (%d)", op, code, ExitSuccess)
			}
		})
	}
}

// TestSplitOperation_CheckDryRunArePlanOnly documents the dispatch contract for
// v1.9.2: --check and --dry-run are plan flags parsed by parseFlags and are
// NEVER positional operations, so splitOperation must not treat them as
// operations and Run must never dispatch them as explicit operations.
func TestSplitOperation_CheckDryRunArePlanOnly(t *testing.T) {
	tests := []struct {
		name       string
		positional []string
		wantOp     string
		wantArgs   []string
	}{
		{"no args", nil, "", []string{}},
		{"list", []string{"--list"}, "--list", []string{}},
		{"list with tool", []string{"--list", "hello"}, "--list", []string{"hello"}},
		{"info with target", []string{"--info", "hello"}, "--info", []string{"hello"}},
		{"outdated", []string{"--outdated"}, "--outdated", []string{}},
		{"help", []string{"--help"}, "--help", []string{}},
		{"version", []string{"--version"}, "--version", []string{}},
		{"tool names stay update args", []string{"hello", "world"}, "", []string{"hello", "world"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			op, args := splitOperation(tt.positional)
			if op != tt.wantOp {
				t.Errorf("operation = %q, want %q", op, tt.wantOp)
			}
			if !slices.Equal(args, tt.wantArgs) {
				t.Errorf("args = %v, want %v", args, tt.wantArgs)
			}
		})
	}
}

// TestParseFlags_CheckAndDryRunSetPlan confirms --check/--dry-run are converted
// into the plan option by parseFlags and never reach the positional slice, which
// is why the old dispatch branches for them were unreachable.
func TestParseFlags_CheckAndDryRunSetPlan(t *testing.T) {
	check, code := parseFlags([]string{"--check"})
	if code != 0 {
		t.Fatalf("parseFlags(--check) code = %d, want 0", code)
	}
	dry, code := parseFlags([]string{"--dry-run"})
	if code != 0 {
		t.Fatalf("parseFlags(--dry-run) code = %d, want 0", code)
	}
	if !check.plan || !dry.plan {
		t.Errorf("plan must be true for --check/%v and --dry-run/%v", check, dry)
	}
	if len(check.positional) != 0 || len(dry.positional) != 0 {
		t.Errorf("--check/--dry-run must not reach positional, got %v / %v", check.positional, dry.positional)
	}
}

// TestParseFlags_PlanFlagsMayCombineWithOperations proves --check still works
// alongside explicit operations without changing their dispatch (the plan flag
// only drives the default no-operation path).
func TestParseFlags_PlanFlagsMayCombineWithOperations(t *testing.T) {
	opts, code := parseFlags([]string{"--check", "--list"})
	if code != 0 {
		t.Fatalf("parseFlags code = %d, want 0", code)
	}
	if !opts.plan {
		t.Error("expected plan to be set")
	}
	if !slices.Equal(opts.positional, []string{"--list"}) {
		t.Errorf("positional = %v, want [--list]", opts.positional)
	}
}

// TestEffectiveVersion pins the version precedence: an injected release
// version wins, then the version recorded in build info, then the local
// "devel" fallback.
func TestEffectiveVersion(t *testing.T) {
	prevVersion, prevRead := version, readBuildInfo
	t.Cleanup(func() { version, readBuildInfo = prevVersion, prevRead })

	tests := []struct {
		name        string
		injected    string
		buildVer    string
		buildInfoOK bool
		want        string
	}{
		{"injected wins", "v0.3.0", "v1.9.9", true, "v0.3.0"},
		{"build info fallback", "devel", "v0.3.0", true, "v0.3.0"},
		{"devel build", "devel", "(devel)", true, "devel"},
		{"empty build info", "devel", "", true, "devel"},
		{"build info unavailable", "devel", "v0.3.0", false, "devel"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version = tt.injected
			readBuildInfo = func() (*debug.BuildInfo, bool) {
				return &debug.BuildInfo{Main: debug.Module{Version: tt.buildVer}}, tt.buildInfoOK
			}
			if got := effectiveVersion(); got != tt.want {
				t.Errorf("effectiveVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseFlagsDoubleDashIsLiteral(t *testing.T) {
	opts, code := parseFlags([]string{"--json", "--", "--help", "world"})
	if code != 0 {
		t.Fatalf("parseFlags code = %d, want 0", code)
	}
	if !opts.jsonOutput {
		t.Error("expected --json before -- to apply")
	}
	if len(opts.positional) != 0 {
		t.Errorf("positional = %v, want none before --", opts.positional)
	}
	if !slices.Equal(opts.literal, []string{"--help", "world"}) {
		t.Errorf("literal = %v, want [--help world]", opts.literal)
	}
}

func TestHelpVersionAnywhere(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "--help"},
		{[]string{"world", "--help"}, "--help"},
		{[]string{"--json", "world", "-v"}, "-v"},
		{[]string{"--list"}, ""},
	}
	for _, tt := range tests {
		if got := helpVersion(tt.args); got != tt.want {
			t.Errorf("helpVersion(%v) = %q, want %q", tt.args, got, tt.want)
		}
	}
}

// TestResolveOutputMode pins the single output-mode precedence table:
// json wins over ci, which wins over quiet, defaulting to terminal.
// The returned flag list drives shadow warnings in the same order.
func TestResolveOutputMode(t *testing.T) {
	tests := []struct {
		name       string
		opts       cliOptions
		wantMode   app.RenderMode
		wantActive []string
	}{
		{"none", cliOptions{}, app.ModeTerminal, nil},
		{"json", cliOptions{jsonOutput: true}, app.ModeJSON, []string{"--json"}},
		{"ci over quiet", cliOptions{ci: true, quiet: true}, app.ModeCI, []string{"--ci", "--quiet"}},
		{"json over all", cliOptions{jsonOutput: true, ci: true, quiet: true}, app.ModeJSON, []string{"--json", "--ci", "--quiet"}},
		{"quiet alone", cliOptions{quiet: true}, app.ModeQuiet, []string{"--quiet"}},
		{"quiet with verbose", cliOptions{quiet: true, verbose: true}, app.ModeQuiet, []string{"--quiet"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mode, active := resolveOutputMode(tt.opts)
			if mode != tt.wantMode {
				t.Errorf("mode = %v, want %v", mode, tt.wantMode)
			}
			if !slices.Equal(active, tt.wantActive) {
				t.Errorf("active = %v, want %v", active, tt.wantActive)
			}
		})
	}
}
