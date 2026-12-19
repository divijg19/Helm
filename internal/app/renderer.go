package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/divijg19/Helm/internal/tool"
)

// RenderMode selects the concrete renderer via NewRenderer.
type RenderMode int

const (
	// ModeTerminal is the default human-oriented renderer (Unicode, progress).
	ModeTerminal RenderMode = iota
	// ModeQuiet suppresses the discovery context, progress, and section chatter.
	ModeQuiet
	// ModeCI produces deterministic, ASCII-only, line-oriented output.
	ModeCI
	// ModeJSON emits machine-readable JSON only.
	ModeJSON
)

// Renderer is the single output abstraction for every operation.
// Business logic never knows how output is formatted.
type Renderer interface {
	// Header renders the discovery context. Renderers that fold it into a
	// machine format (JSON) or hide it (quiet) no-op.
	Header(ctx Context) error
	Inventory(report InventoryReport) error
	Plan(report PlanReport) error
	Outdated(report OutdatedReport) error
	Update(report UpdateReport) error
	Info(report InfoReport) error
}

// ProgressSink is implemented by renderers that stream per-tool install
// progress. The App probes the renderer for this interface and only wires live
// progress when it is present.
type ProgressSink interface {
	OnProgress(p tool.Progress)
}

// OutdatedSeed is one row of the live outdated matrix before results arrive.
type OutdatedSeed struct {
	Name    string
	Current string
	Status  string
}

// OutdatedSink is implemented by renderers that show outdated checks as they
// complete. Events are serialized by the tool layer; implementations do not
// need to be safe for concurrent use.
type OutdatedSink interface {
	StartOutdated(seeds []OutdatedSeed)
	OnOutdated(ev tool.OutdatedEvent)
}

// NewRenderer returns the renderer matching the requested mode. verbose
// selects the detailed planning view for human renderers; it is ignored by
// JSON and quiet modes.
func NewRenderer(mode RenderMode, verbose bool) Renderer {
	switch mode {
	case ModeQuiet:
		return QuietRenderer{}
	case ModeCI:
		return CIRenderer{verbose: verbose}
	case ModeJSON:
		return JSONRenderer{}
	default:
		return &TerminalRenderer{verbose: verbose}
	}
}

// LookupTool returns the loaded tool with the given name, or an error when
// no loaded tool matches.
func LookupTool(loadRes tool.LoadResult, target string) (tool.Tool, error) {
	for _, t := range loadRes.Tools {
		if t.Name() == target {
			return t, nil
		}
	}
	return tool.Tool{}, fmt.Errorf("tool '%s' not found or has no module metadata", target)
}

// Context is the discovery context shared by every report and header.
type Context struct {
	Gobin     string `json:"gobin"`
	GoVersion string `json:"go_version,omitempty"`
}

// Envelope is the machine-readable prefix every operation report carries.
type Envelope struct {
	Operation string  `json:"operation"`
	Success   bool    `json:"success"`
	Context   Context `json:"context"`
}

func newEnvelope(operation string, ctx Context) Envelope {
	return Envelope{Operation: operation, Context: ctx}
}

// Operation identifiers. These values are stable across releases.
const (
	OperationList     = "list"
	OperationCheck    = "check"
	OperationUpdate   = "update"
	OperationOutdated = "outdated"
	OperationInfo     = "info"
)

// Inventory status vocabulary. Invalid binaries are entries too, so every
// GOBIN entry Helm considered carries exactly one status.
const (
	StatusOK      = "OK"
	StatusLocal   = "LOCAL"
	StatusBroken  = "BROKEN"
	StatusInvalid = "INVALID"
)

// Skip reasons shared by plans, updates, and outdated reports.
const (
	SkipReasonLocal   = "LOCAL"
	SkipReasonInvalid = "INVALID"
)

// ToolView is the single projection of one tool used by inventory and info.
type ToolView struct {
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	Version     string `json:"version,omitempty"`
	PackagePath string `json:"package_path,omitempty"`
	ModulePath  string `json:"module_path,omitempty"`
	GoVersion   string `json:"go_version,omitempty"`
	Status      string `json:"status"`
	Managed     bool   `json:"managed"`
	Error       string `json:"error,omitempty"`
}

type InventoryEntry = ToolView

type InventorySummary struct {
	OK      int `json:"ok"`
	Local   int `json:"local"`
	Broken  int `json:"broken"`
	Invalid int `json:"invalid"`
}

type InventoryReport struct {
	Envelope
	Entries []InventoryEntry `json:"entries"`
	Summary InventorySummary `json:"summary"`
}

// Err is the single success/failure decision for an inventory report. It
// counts the detail entries, never the summary, so a drifted summary cannot
// change the exit code.
func (r InventoryReport) Err() error {
	n := 0
	for _, e := range r.Entries {
		if e.Status == StatusBroken || e.Status == StatusInvalid {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	return errors.New(countPhrase(n, "issue", "issues") + " found during inventory check")
}

// SkippedItem records a tool excluded from an operation, why, and any detail.
type SkippedItem struct {
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason"`
	Error  string `json:"error,omitempty"`
}

// ToolRef is a minimal tool identity for collections that need no status.
type ToolRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Outdated result statuses.
const (
	OutdatedStatusChecking = "CHECKING"
	OutdatedStatusCurrent  = "UP-TO-DATE"
	OutdatedStatusOutdated = "OUTDATED"
	OutdatedStatusFailed   = "FAILED"
	OutdatedStatusSkipped  = "SKIPPED"
)

type OutdatedItemReport struct {
	Name    string `json:"name"`
	Current string `json:"current"`
	Latest  string `json:"latest,omitempty"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

type OutdatedSummary struct {
	ManagedChecked int `json:"managed_checked"`
	Outdated       int `json:"outdated"`
	UpToDate       int `json:"up_to_date"`
	Failed         int `json:"failed"`
	Skipped        int `json:"skipped"`
}

type OutdatedReport struct {
	Envelope
	Results []OutdatedItemReport `json:"results"`
	Skipped []SkippedItem        `json:"skipped"`
	Summary OutdatedSummary      `json:"summary"`
}

// Err is the single success/failure decision for an outdated report. An
// available update is a successful check; only resolution failures fail it.
// It counts the result rows, never the summary.
func (r OutdatedReport) Err() error {
	n := 0
	for _, res := range r.Results {
		if res.Status == OutdatedStatusFailed {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	return errors.New(countPhrase(n, "outdated check", "outdated checks") + " failed")
}

type PlanItem struct {
	Name          string `json:"name"`
	PackagePath   string `json:"package_path,omitempty"`
	InstallTarget string `json:"install_target,omitempty"`
	Command       string `json:"command,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

type PlanSummary struct {
	WouldUpdate int `json:"would_update"`
	Skipped     int `json:"skipped"`
}

type PlanReport struct {
	Envelope
	WouldUpdate []PlanItem    `json:"would_update"`
	Skipped     []SkippedItem `json:"skipped"`
	Summary     PlanSummary   `json:"summary"`
}

// UpdatedTool is one successful installation with the versions and paths that
// identify it. Output records whether the install produced toolchain output,
// which the CI renderer surfaces as a note.
type UpdatedTool struct {
	Name        string `json:"name"`
	PackagePath string `json:"package_path,omitempty"`
	ModulePath  string `json:"module_path,omitempty"`
	Previous    string `json:"previous"`
	Resolved    string `json:"resolved"`
	Output      bool   `json:"output,omitzero"`
}

// ToolFailure records one failed install or resolution and its cause.
type ToolFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

// Diagnostic is a categorized toolchain message. Fetch chatter is never
// classified as a diagnostic.
type Diagnostic struct {
	Tool     string `json:"tool"`
	Category string `json:"category"`
	Message  string `json:"message"`
}

type UpdateSummary struct {
	Updated  int `json:"updated"`
	UpToDate int `json:"up_to_date"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

type UpdateReport struct {
	Envelope
	Updated     []UpdatedTool `json:"updated"`
	UpToDate    []ToolRef     `json:"up_to_date"`
	Skipped     []SkippedItem `json:"skipped"`
	Failed      []ToolFailure `json:"failed"`
	Diagnostics []Diagnostic  `json:"diagnostics,omitempty"`
	DurationMS  int64         `json:"duration_ms"`
	Summary     UpdateSummary `json:"summary"`
}

// Duration returns the install-phase wall time.
func (r UpdateReport) Duration() time.Duration {
	return time.Duration(r.DurationMS) * time.Millisecond
}

// Err is the single success/failure decision for an update report.
func (r UpdateReport) Err() error {
	if len(r.Failed) == 0 {
		return nil
	}
	return errors.New(countPhrase(len(r.Failed), "update", "updates") + " failed")
}

// ToolReport is the compact, self-contained view of one tool.
type ToolReport = ToolView

type InfoReport struct {
	Envelope
	Tools   []ToolReport  `json:"tools"`
	Missing []ToolFailure `json:"missing"`
}

// Err is the single success/failure decision for an info report: an unknown
// target is an operational lookup failure.
func (r InfoReport) Err() error {
	if len(r.Missing) == 0 {
		return nil
	}
	if len(r.Missing) == 1 {
		return errors.New(r.Missing[0].Error)
	}
	names := make([]string, 0, len(r.Missing))
	for _, m := range r.Missing {
		names = append(names, m.Name)
	}
	return fmt.Errorf("%d tools not found: %s", len(names), strings.Join(names, ", "))
}

// countPhrase renders "<n> <noun>" with the noun agreeing in number.
func countPhrase(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return strconv.Itoa(n) + " " + plural
}
