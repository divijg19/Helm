package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strings"

	"github.com/divijg19/Helm/internal/app"
	"github.com/divijg19/Helm/internal/tool"
)

var (
	version    = "devel"
	commitHash = ""
	buildDate  = ""
)

// readBuildInfo is a package-private seam so the version fallback is testable
// without controlling the test binary's own build metadata.
var readBuildInfo = debug.ReadBuildInfo

// effectiveVersion returns the version injected at release time, falling back
// to the version the Go toolchain recorded in build info. That fallback is
// what makes `go install ...@vX.Y.Z` report the installed version instead of a
// stale constant baked into the source.
func effectiveVersion() string {
	if version != "devel" {
		return version
	}
	if info, ok := readBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

const (
	ExitSuccess = 0
	ExitFailure = 1
	ExitUsage   = 2
	ExitEnv     = 3
)

type cliOptions struct {
	jsonOutput bool
	quiet      bool
	ci         bool
	verbose    bool
	plan       bool
	positional []string
	// literal holds arguments after "--"; they are tool names, never flags.
	literal []string
}

// newApp constructs the application. It is a package-private seam so tests can
// deterministically exercise environment-resolution failure propagation through
// the real cli.Run failure path without changing production behavior. It
// defaults to app.NewApp.
var newApp = app.NewApp

// Run executes one CLI invocation and returns its process exit code.
//
// Both supported names (`helm`, `update-go-tools`) are the same executable
// copied under different names, so the invoked basename is not inspected:
// there is no per-name dispatch, and both names must behave identically.
// TestAliasUpdateGoToolsMatchesHelm in cmd/helm guards that.
func Run(args []string) int {
	ctx := context.Background()
	opts, code := parseFlags(args)
	if code != 0 {
		return code
	}

	// --help and --version answer before anything touches the toolchain, and
	// they win wherever they appear among recognized arguments. Building the
	// App shells out to `go env` to resolve GOBIN, so deferring these until
	// after that would make the two flags that exist to help a user with a
	// broken environment fail with the same environment error (exit 3) and
	// print nothing at all. Flag parsing still runs first, so an unknown flag
	// is still a usage error regardless of --help.
	if hv := helpVersion(opts.positional); hv != "" {
		if hv == "--version" || hv == "-v" {
			printVersion()
		} else {
			printHelp()
		}
		return ExitSuccess
	}

	operation, toolArgs := splitOperation(opts.positional)
	toolArgs = append(toolArgs, opts.literal...)

	mode, activeModes := resolveOutputMode(opts)

	renderer := app.NewRenderer(mode, opts.verbose)
	application, err := newApp(renderer, tool.DefaultRunner{})
	if err != nil {
		if errors.Is(err, tool.ErrGobinResolution) {
			return ExitEnv
		}
		return fail("Error:", err)
	}

	warnUnusedModifiers(opts, operation, mode, activeModes)

	// Every remaining operation loads the tool set once and renders the
	// discovery header before dispatch. Both the explicit-operation path and
	// the default update/plan path share this setup.
	loadRes, err := application.LoadTools()
	if err != nil {
		return fail("Error loading tools:", err)
	}

	// The default update and plan paths filter by tool name. Reject unknown
	// names before rendering anything: a foreign or misspelled invocation
	// (for example, another program's shell completion calling Helm with
	// unexpected words) must fail with a diagnostic on stderr and no report
	// on stdout, never run as a silently empty successful operation.
	if operation == "" {
		if unknown := tool.UnknownFilterNames(loadRes.Tools, toolArgs); len(unknown) > 0 {
			fmt.Fprintf(os.Stderr, "Error: Unknown tool(s): %s. Run 'helm --list' to see known tools.\n", strings.Join(unknown, ", "))
			return ExitUsage
		}
	}

	// Explicit operations that accept no filters reject any positional
	// outright: silently ignoring them would widen scope beyond what the
	// user expressed (for example, copying a filtered update command onto
	// --outdated or --list). --info consumes one or more targets.
	if operation == "--list" || operation == "--outdated" {
		if len(toolArgs) > 0 {
			fmt.Fprintf(os.Stderr, "Error: Option %s takes no tool names.\n", operation)
			return ExitUsage
		}
	}
	// The missing target is checked here rather than at dispatch so usage
	// errors never render output.
	if operation == "--info" && len(toolArgs) == 0 {
		fmt.Fprintln(os.Stderr, "Error: Option --info requires at least one tool name.")
		return ExitUsage
	}
	// --info is self-contained, and a filtered operation names its own scope:
	// the discovery context would repeat information they already carry.
	if operation != "--info" && len(toolArgs) == 0 {
		_ = renderer.Header(application.Context())
	}

	switch operation {
	case "--list":
		if err := application.RunInventory(); err != nil {
			return fail("Error:", err)
		}
	case "--outdated":
		if err := application.RunOutdated(ctx); err != nil {
			return fail("Error:", err)
		}
	case "--info":
		// An unknown tool name is an operational lookup failure, not a
		// usage error: the invocation syntax is valid but the target does
		// not resolve to a known tool.
		if err := application.RunInfo(toolArgs); err != nil {
			return fail("Error:", err)
		}
	}

	if operation != "" {
		return ExitSuccess
	}

	if opts.plan {
		if err := application.RunPlan(ctx, toolArgs); err != nil {
			return fail("Error:", err)
		}
		return ExitSuccess
	}

	if err := application.RunUpdate(ctx, toolArgs); err != nil {
		return fail("Error:", err)
	}
	return ExitSuccess
}

func parseFlags(args []string) (cliOptions, int) {
	opts := cliOptions{}
	var positional []string
	literal := false
	for _, arg := range args {
		if literal {
			opts.literal = append(opts.literal, arg)
			continue
		}
		if arg == "--" {
			literal = true
			continue
		}
		switch arg {
		case "--json":
			opts.jsonOutput = true
		case "--quiet", "-q":
			opts.quiet = true
		case "--ci":
			opts.ci = true
		case "--verbose", "-V":
			opts.verbose = true
		case "--check", "--dry-run":
			opts.plan = true
		case "--help", "-h", "--version", "-v", "--list", "--outdated", "--info":
			positional = append(positional, arg)
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(os.Stderr, "Error: Unknown option: %s. Run 'helm --help' for usage.\n", arg)
				return cliOptions{}, ExitUsage
			}
			positional = append(positional, arg)
		}
	}
	opts.positional = positional
	return opts, 0
}

func splitOperation(positional []string) (string, []string) {
	if len(positional) == 0 {
		return "", nil
	}
	switch positional[0] {
	case "--list", "--outdated", "--help", "-h", "--version", "-v", "--info":
		return positional[0], positional[1:]
	}
	return "", positional
}

// helpVersion returns the first help or version flag anywhere in the
// positional arguments, or "" when neither was requested.
func helpVersion(positional []string) string {
	for _, arg := range positional {
		switch arg {
		case "--help", "-h", "--version", "-v":
			return arg
		}
	}
	return ""
}

// resolveOutputMode selects the effective output mode by precedence
// (json > ci > quiet > terminal) and returns the requested mode flags in
// that same order, so warnings name the shadowed flags without re-deriving
// the precedence rule.
func resolveOutputMode(opts cliOptions) (app.RenderMode, []string) {
	type modeFlag struct {
		set  bool
		flag string
		mode app.RenderMode
	}
	var active []string
	mode := app.ModeTerminal
	for _, mf := range []modeFlag{
		{opts.jsonOutput, "--json", app.ModeJSON},
		{opts.ci, "--ci", app.ModeCI},
		{opts.quiet, "--quiet", app.ModeQuiet},
	} {
		if !mf.set {
			continue
		}
		if active == nil {
			mode = mf.mode
		}
		active = append(active, mf.flag)
	}
	return mode, active
}

// warnUnusedModifiers tells the user about flags the requested invocation
// silently discards, instead of pretending they applied. Warnings never
// change the exit status; the operation proceeds as documented.
func warnUnusedModifiers(opts cliOptions, operation string, mode app.RenderMode, activeModes []string) {
	if opts.plan && operation != "" {
		fmt.Fprintf(os.Stderr, "Warning: --check/--dry-run has no effect with %s.\n", operation)
	}
	if opts.verbose && mode == app.ModeJSON {
		fmt.Fprintln(os.Stderr, "Warning: --verbose has no effect with --json.")
	}
	if opts.verbose && mode == app.ModeQuiet {
		fmt.Fprintln(os.Stderr, "Warning: --verbose has no effect with --quiet.")
	}
	if opts.verbose && !opts.plan {
		fmt.Fprintln(os.Stderr, "Warning: --verbose has no effect without --check/--dry-run.")
	}
	// The first active mode wins; the rest are reported as shadowed.
	if len(activeModes) > 1 {
		fmt.Fprintf(os.Stderr, "Warning: %s ignored; %s takes precedence.\n", strings.Join(activeModes[1:], " and "), activeModes[0])
	}
}

func fail(prefix string, err error) int {
	fmt.Fprintln(os.Stderr, prefix, err)
	return ExitFailure
}

func printVersion() {
	fmt.Printf("Helm %s\n", effectiveVersion())
	if commitHash != "" {
		fmt.Printf("  %-7s %s\n", "commit:", commitHash)
	}
	if buildDate != "" {
		fmt.Printf("  %-7s %s\n", "built:", buildDate)
	}
}

func printHelp() {
	fmt.Printf(`Helm %s
Inspect, inventory, and update Go tools installed with go install.

USAGE
  helm [tool...]           update all or the named tools
  helm --list              inventory with status and packages
  helm --check|--dry-run   plan without executing
  helm --outdated          check upstream releases
  helm --info <tool...>    metadata for one or more tools

MODIFIERS
  --json                   machine-readable JSON
  --ci                     deterministic ASCII output
  --quiet, -q              suppress context and progress
  --verbose, -V            add package detail to a plan

OTHER
  --help, -h               show this help
  --version, -v            show version

NOTES
  A bare modifier runs the default update in that mode.
  -- ends flag parsing; later arguments are tool names.
  --json wins over --ci, which wins over --quiet.
  Flags with no effect print a Warning to stderr.
  --list and --outdated take no tool names; --info takes one or more.

EXIT CODES
  0  success
  1  operation failure
  2  usage error
  3  environment error
`, effectiveVersion())
}
