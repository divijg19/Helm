package app

import (
	"bytes"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/divijg19/Helm/internal/tool"
)

func captureOutput(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	return captureStream(t, &os.Stdout, fn)
}

// captureStderr captures os.Stderr, which the failure and diagnostic paths
// write to.
func captureStderr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	return captureStream(t, &os.Stderr, fn)
}

func captureStream(t *testing.T, stream **os.File, fn func() error) (string, error) {
	t.Helper()
	old := *stream
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// The stream is process-global, so the swap must be undone even if fn
	// panics: leaving it bound to a closed pipe would poison every later
	// test in the package.
	*stream = w
	defer func() {
		*stream = old
		w.Close()
		r.Close()
	}()

	runErr := fn()

	w.Close()
	*stream = old
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String(), runErr
}

// TestQuietRenderer_UpdateReportsFailures pins the quiet mode failure
// contract, which is the whole point of the scripting mode: failed tools and
// diagnostics go to stderr, a summary line is still printed, and a non-nil
// error is returned so the process exits non-zero. This path wrote to stderr
// and was previously asserted by no test.
func TestQuietRenderer_UpdateReportsFailures(t *testing.T) {
	report := UpdateReport{
		Updated:     []UpdatedTool{{Name: "hello"}},
		Failed:      []ToolFailure{{Name: "world", Error: "install failed"}, {Name: "broken", Error: "install failed"}},
		Skipped:     []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
		Diagnostics: []Diagnostic{{Tool: "world", Category: "Deprecation", Message: "example.com/world is deprecated"}},
		Summary:     UpdateSummary{Updated: 1, Skipped: 1, Failed: 2},
	}

	var out string
	errText, err := captureStderr(t, func() error {
		var innerErr error
		out, innerErr = captureOutput(t, func() error {
			return QuietRenderer{}.Update(report)
		})
		return innerErr
	})
	if err == nil {
		t.Fatal("expected a non-nil error when tools failed, got nil")
	}
	if want := "2 updates failed"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	for _, want := range []string{"failed: world", "failed: broken"} {
		if !strings.Contains(errText, want) {
			t.Errorf("expected %q on stderr, got:\n%s", want, errText)
		}
	}
	if !strings.Contains(errText, "diagnostic: world: example.com/world is deprecated") {
		t.Errorf("expected the diagnostic on stderr, got:\n%s", errText)
	}
	// Quiet mode keeps the summary on stdout: scripts still need the counts.
	for _, want := range []string{"updated 1", "failed 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in the quiet summary, got:\n%s", want, out)
		}
	}
	// Quiet mode must stay free of chatter and headers.
	if strings.Contains(out, "Discovery") || strings.Contains(out, "Installations") {
		t.Errorf("quiet output must not carry headers, got:\n%s", out)
	}
}

func makeTool(name, pkg, version string) tool.Tool {
	return tool.NewTool(name, "/gobin/"+name, &buildinfo.BuildInfo{
		Path: pkg + "/cmd/" + name,
		Main: debug.Module{Path: pkg, Version: version},
	})
}

func TestPrintTableTrimsTrailingSpaces(t *testing.T) {
	out, err := captureOutput(t, func() error {
		printTable(
			[]string{"A", "B", "NOTE"},
			[]int{1, 1, 4},
			[][]string{{"x", "y", ""}, {"x", "y", "z"}},
		)
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasSuffix(line, " ") {
			t.Errorf("line has trailing spaces: %q", line)
		}
	}
}

func TestInfoReportErrMultipleMissing(t *testing.T) {
	report := InfoReport{Missing: []ToolFailure{
		{Name: "a", Error: "tool 'a' not found"},
		{Name: "b", Error: "tool 'b' not found"},
	}}
	err := report.Err()
	if err == nil || !strings.Contains(err.Error(), "2 tools not found") {
		t.Errorf("Err() = %v, want a two-tool summary", err)
	}
}

func TestOutdatedLinesTruncateToWidth(t *testing.T) {
	t.Setenv("COLUMNS", "60")
	rows := []outdatedRow{{
		name: "hello", current: "v1.0.0", latest: "v1.0.0",
		status: OutdatedStatusCurrent, note: strings.Repeat("x", 200),
	}}
	lines := outdatedLines(rows)
	if got := maxLineWidth(lines); got > 60 {
		t.Errorf("line width = %d, want <= 60:\n%s", got, strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[1], "…") {
		t.Errorf("long note must be truncated with an ellipsis:\n%s", lines[1])
	}
}

func TestTerminalRenderer_InfoMultiple(t *testing.T) {
	report := (&App{}).infoReport(
		tool.LoadResult{Tools: []tool.Tool{
			makeTool("hello", "example.com/hello", "v1.0.0"),
			makeTool("world", "example.com/world", "v1.2.0"),
		}},
		[]string{"hello", "world", "nosuch"},
	)
	out, err := captureOutput(t, func() error {
		return (&TerminalRenderer{}).Info(report)
	})
	if err == nil || !strings.Contains(err.Error(), "nosuch") {
		t.Errorf("Err() = %v, want the missing target", err)
	}
	for _, want := range []string{"hello", "world", "package:", "managed:"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in multi-info output:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "\n\n") {
		t.Errorf("tool blocks must be separated by one blank line:\n%s", out)
	}
}

func TestCenter(t *testing.T) {
	if got := center("✓", 7); got != "   ✓" {
		t.Errorf("center(✓, 7) = %q, want three leading spaces", got)
	}
	if got := center("OUTDATED", 7); got != "OUTDATED" {
		t.Errorf("center must not truncate, got %q", got)
	}
}

func TestProgressCounterWidth(t *testing.T) {
	tests := []struct {
		current, total int
		want           string
	}{
		{1, 1, "[01/01]"},
		{9, 10, "[09/10]"},
		{10, 10, "[10/10]"},
		{99, 100, "[099/100]"},
		{100, 100, "[100/100]"},
	}
	for _, tt := range tests {
		if got := progressCounter(tt.current, tt.total); got != tt.want {
			t.Errorf("progressCounter(%d, %d) = %q, want %q", tt.current, tt.total, got, tt.want)
		}
	}
}

func TestColumnWidths(t *testing.T) {
	if got := columnWidths([]int{4, 7}, []string{"hello", "v1.0.0"}, []string{"worldwide", "v1.2.0"}); !reflect.DeepEqual(got, []int{9, 7}) {
		t.Errorf("columnWidths = %v, want [9 7] (max wins, floor holds)", got)
	}
	if got := columnWidths([]int{16}, []string{"hi"}); !reflect.DeepEqual(got, []int{16}) {
		t.Errorf("columnWidths = %v, want [16] (floor holds for short cells)", got)
	}
	if got := columnWidths([]int{4, 7}); !reflect.DeepEqual(got, []int{4, 7}) {
		t.Errorf("columnWidths with no rows = %v, want minimums", got)
	}
	if got := columnWidths([]int{4}, []string{"hello", "extra"}); !reflect.DeepEqual(got, []int{5}) {
		t.Errorf("columnWidths must ignore cells without a minimum, got %v", got)
	}
}

func TestTerminalUpdate_ClassesStatusCorrectly(t *testing.T) {
	r := TerminalRenderer{}
	report := UpdateReport{
		Updated:  []UpdatedTool{{Name: "good"}},
		UpToDate: []ToolRef{{Name: "current", Version: "v1.0.0"}},
		Failed:   []ToolFailure{{Name: "failed", Error: "boom"}},
		Skipped:  []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
		Summary:  UpdateSummary{Updated: 1, UpToDate: 1, Skipped: 1, Failed: 1},
	}

	out, err := captureOutput(t, func() error {
		return r.Update(report)
	})
	if err == nil {
		t.Error("expected error because one update failed")
	}
	for _, want := range []string{"up-to-date", "skipped", "failed", "updated 1"} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("expected %q in the update report, got:\n%s", want, out)
		}
	}
}

func TestJSONRenderer_SkippedNotInFailed(t *testing.T) {
	r := JSONRenderer{}
	report := UpdateReport{
		Updated: []UpdatedTool{{Name: "hello"}},
		Skipped: []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
		Failed:  []ToolFailure{},
	}

	out, err := captureOutput(t, func() error {
		return r.Update(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !bytes.Contains([]byte(out), []byte(`"failed": []`)) {
		t.Errorf("local/devel tool must not appear in failed list (regression):\n%s", out)
	}
	if !bytes.Contains([]byte(out), []byte(`"skipped": [`)) {
		t.Errorf("expected skipped list populated:\n%s", out)
	}
}

// TestJSONRenderer_UpdateFailureExitsNonZero pins the H1 invariant: a failed
// update must produce a non-zero process result from every renderer. The JSON
// document on stdout stays complete and valid; only the returned error (which
// the CLI maps to a non-zero exit) signals failure.
func TestJSONRenderer_UpdateFailureExitsNonZero(t *testing.T) {
	r := JSONRenderer{}
	report := UpdateReport{
		Envelope: Envelope{Operation: OperationUpdate, Success: false},
		Updated:  []UpdatedTool{{Name: "hello"}},
		Failed:   []ToolFailure{{Name: "world", Error: "boom"}},
	}

	out, err := captureOutput(t, func() error {
		return r.Update(report)
	})
	if err == nil {
		t.Fatalf("expected error for failed update, got nil with output:\n%s", out)
	}
	for _, want := range []string{`"operation": "update"`, `"success": false`, `"failed": [`, `"world"`, `"updated": [`} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("expected %s in failed-update JSON:\n%s", want, out)
		}
	}
}

func TestJSONRenderer_InventoryReportsIssues(t *testing.T) {
	r := JSONRenderer{}
	report := InventoryReport{
		Entries: []InventoryEntry{
			{Name: "hello", Version: "v1.0.0", PackagePath: "example.com/hello", Status: StatusOK},
			{Name: "notgo", Path: "/gobin/notgo", Status: StatusInvalid, Error: "missing or unreadable build info"},
		},
		Summary: InventorySummary{OK: 1, Invalid: 1},
		Envelope: Envelope{
			Operation: OperationList,
			Success:   false,
		},
	}
	out, err := captureOutput(t, func() error {
		return r.Inventory(report)
	})
	if err == nil {
		t.Error("expected error when inventory has issues")
	}
	for _, want := range []string{`"operation": "list"`, `"success": false`, `"entries": [`, `/gobin/notgo`, `"ok": 1`, `"invalid": 1`, `"broken": 0`} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %s in inventory JSON:\n%s", want, out)
		}
	}
}

// TestInventoryReport_EmptyToolsSerializeAsArray proves the never-null array
// contract holds for the inventory report built from an empty GOBIN: the
// tools array must serialize as [] and never as null.
func TestInventoryReport_EmptyToolsSerializeAsArray(t *testing.T) {
	report := (&App{}).inventoryReport(tool.LoadResult{})

	if report.Entries == nil {
		t.Error("report.Entries = nil, want a non-nil empty slice")
	}
	out, err := captureOutput(t, func() error {
		return JSONRenderer{}.Inventory(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, `"entries": null`) {
		t.Errorf("entries array serialized as null, violating the never-null contract:\n%s", out)
	}
	if !strings.Contains(out, `"entries": []`) {
		t.Errorf("expected \"entries\": [] for an empty GOBIN, got:\n%s", out)
	}
}

func TestJSONRenderer_OutdatedNilResultsEmitEmptyArray(t *testing.T) {
	r := JSONRenderer{}
	out, err := captureOutput(t, func() error {
		return r.Outdated(OutdatedReport{
			Envelope: Envelope{Operation: OperationOutdated, Success: true},
		})
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, `"results": []`) {
		t.Errorf("nil results must serialize as an empty array, got:\n%s", out)
	}
}

func TestJSONRenderer_PlanSchemaStable(t *testing.T) {
	r := JSONRenderer{}
	report := PlanReport{
		Envelope: Envelope{Operation: OperationCheck, Success: true},
		WouldUpdate: []PlanItem{
			{Name: "hello", PackagePath: "example.com/hello", InstallTarget: "example.com/hello", Command: "go install example.com/hello@latest"},
		},
		Skipped: []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
	}
	out, err := captureOutput(t, func() error {
		return r.Plan(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{`"operation": "check"`, `"success": true`, `"would_update"`, `"skipped"`, `"command"`, `"install_target"`} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("expected %s in plan JSON:\n%s", want, out)
		}
	}
}

func TestJSONEnvelope_OperationAndSuccess(t *testing.T) {
	r := JSONRenderer{}

	plan, _ := captureOutput(t, func() error {
		return r.Plan(PlanReport{Envelope: Envelope{Operation: OperationCheck, Success: true}})
	})
	if !bytes.Contains([]byte(plan), []byte(`"operation": "check"`)) || !bytes.Contains([]byte(plan), []byte(`"success": true`)) {
		t.Errorf("plan envelope mismatch:\n%s", plan)
	}

	update, _ := captureOutput(t, func() error {
		return r.Update(UpdateReport{
			Envelope: Envelope{Operation: OperationUpdate, Success: false},
			Updated:  []UpdatedTool{{Name: "hello"}},
			Skipped:  []SkippedItem{},
			Failed:   []ToolFailure{{Name: "world", Error: "boom"}},
		})
	})
	if !bytes.Contains([]byte(update), []byte(`"operation": "update"`)) || !bytes.Contains([]byte(update), []byte(`"success": false`)) {
		t.Errorf("update envelope mismatch:\n%s", update)
	}
}

func TestJSONRenderer_InfoNotFound(t *testing.T) {
	loadRes := tool.LoadResult{
		Tools: []tool.Tool{makeTool("hello", "example.com/hello", "v1.0.0")},
	}
	if _, err := LookupTool(loadRes, "missing"); err == nil {
		t.Error("expected error for missing tool")
	}
}

func TestJSONRenderer_InfoFound(t *testing.T) {
	r := JSONRenderer{}
	out, err := captureOutput(t, func() error {
		return r.Info((&App{}).infoReport(
			tool.LoadResult{Tools: []tool.Tool{makeTool("hello", "example.com/hello", "v1.0.0")}},
			[]string{"hello"},
		))
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{`"operation": "info"`, `"tools": [`, `"name": "hello"`} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("expected %s in JSON output:\n%s", want, out)
		}
	}
}

func TestTerminalRenderer_InventorySummary(t *testing.T) {
	r := TerminalRenderer{}
	report := InventoryReport{
		Entries: []InventoryEntry{
			{Name: "hello", Version: "v1.0.0", PackagePath: "example.com/hello", Status: StatusOK},
			{Name: "localdev", Version: "(devel)", PackagePath: "example.com/localdev", Status: StatusLocal},
			{Name: "notgo", Path: "/gobin/notgo", Status: StatusInvalid, Error: "missing or unreadable build info"},
		},
		Summary: InventorySummary{OK: 1, Local: 1, Invalid: 1},
	}
	out, err := captureOutput(t, func() error {
		return r.Inventory(report)
	})
	if err == nil {
		t.Error("expected error for unhealthy inventory")
	}
	if !bytes.Contains([]byte(out), []byte("NAME")) {
		t.Errorf("expected table header in output:\n%s", out)
	}
	for _, want := range []string{"OK", "LOCAL", "INVALID", "NOTE"} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("expected %q in output:\n%s", want, out)
		}
	}
	if bytes.Contains([]byte(out), []byte("Summary")) {
		t.Errorf("terminal inventory must not repeat a summary block:\n%s", out)
	}
}

func TestTerminalRenderer_OutdatedMatrix(t *testing.T) {
	prev := stdoutIsTTY
	t.Cleanup(func() { stdoutIsTTY = prev })

	report := OutdatedReport{
		Results: []OutdatedItemReport{
			{Name: "hello", Current: "v1.0.0", Latest: "v1.0.0", Status: OutdatedStatusCurrent},
			{Name: "world", Current: "v1.2.0", Latest: "v1.3.0", Status: OutdatedStatusOutdated},
		},
		Skipped: []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
		Summary: OutdatedSummary{ManagedChecked: 2, Outdated: 1, UpToDate: 1, Skipped: 1},
	}

	t.Run("tty redraws in place", func(t *testing.T) {
		stdoutIsTTY = func() bool { return true }
		r := &TerminalRenderer{}
		out, err := captureOutput(t, func() error {
			r.StartOutdated([]OutdatedSeed{
				{Name: "world", Current: "v1.2.0", Status: OutdatedStatusChecking},
				{Name: "hello", Current: "v1.0.0", Status: OutdatedStatusChecking},
				{Name: "localdev", Current: "(devel)", Status: SkipReasonLocal},
			})
			r.OnOutdated(tool.OutdatedEvent{Done: 1, Total: 2, Result: tool.OutdatedResult{
				Tool:    makeTool("world", "example.com/world", "v1.2.0"),
				Current: "v1.2.0", Latest: "v1.3.0", Outdated: true,
			}})
			return r.Outdated(report)
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(out, "\x1b[") {
			t.Errorf("expected ANSI redraw sequences:\n%q", out)
		}
		// The second event leaves widths unchanged, so it rewrites one row
		// and returns the cursor to the table bottom.
		if !strings.Contains(out, "\x1b[2B") {
			t.Errorf("expected a per-row cursor restore:\n%q", out)
		}
		for _, want := range []string{"CHECKING", "OUTDATED", symCheck, "v1.3.0"} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in matrix frames:\n%s", want, out)
			}
		}
	})

	t.Run("non-tty prints the final table once", func(t *testing.T) {
		stdoutIsTTY = func() bool { return false }
		r := &TerminalRenderer{}
		out, err := captureOutput(t, func() error {
			r.StartOutdated([]OutdatedSeed{{Name: "world", Current: "v1.2.0", Status: OutdatedStatusChecking}})
			r.OnOutdated(tool.OutdatedEvent{Done: 1, Total: 1, Result: tool.OutdatedResult{
				Tool:    makeTool("world", "example.com/world", "v1.2.0"),
				Current: "v1.2.0", Latest: "v1.3.0", Outdated: true,
			}})
			return r.Outdated(report)
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(out, "\x1b[") {
			t.Errorf("non-tty output must not carry ANSI sequences:\n%q", out)
		}
		if n := strings.Count(out, "world"); n != 1 {
			t.Errorf("world rendered %d times, want once:\n%s", n, out)
		}
	})
}

func TestTerminalRenderer_UpdateOmitsLiveNames(t *testing.T) {
	prevOut, prevErr := stdoutIsTTY, stderrIsTTY
	stdoutIsTTY = func() bool { return true }
	stderrIsTTY = func() bool { return true }
	t.Cleanup(func() { stdoutIsTTY, stderrIsTTY = prevOut, prevErr })

	r := &TerminalRenderer{liveNames: map[string]bool{"world": true}}
	out, err := captureOutput(t, func() error {
		return r.Update(UpdateReport{
			Updated: []UpdatedTool{{Name: "world", Previous: "v1.2.0", Resolved: "v1.3.0"}},
			Summary: UpdateSummary{Updated: 1},
		})
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, "world") {
		t.Errorf("a name already streamed live must not be repeated:\n%s", out)
	}
	if !strings.Contains(out, "updated 1") {
		t.Errorf("summary must remain:\n%s", out)
	}
}

// TestTerminalRenderer_InventoryWithoutNotes is the regression test for the
// devel-build panic: rows always carried a note cell while the width list did
// not, so an all-healthy inventory indexed past the end.
func TestTerminalRenderer_InventoryWithoutNotes(t *testing.T) {
	report := InventoryReport{
		Entries: []InventoryEntry{
			{Name: "hello", Version: "v1.0.0", PackagePath: "example.com/hello", ModulePath: "example.com/hello", Status: StatusOK},
		},
		Summary: InventorySummary{OK: 1},
	}
	out, err := captureOutput(t, func() error {
		return (&TerminalRenderer{}).Inventory(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, "NOTE") {
		t.Errorf("no entry has a note, so the NOTE column must be absent:\n%s", out)
	}
}

func TestTerminalRenderer_PlanConciseAndVerbose(t *testing.T) {
	report := PlanReport{
		WouldUpdate: []PlanItem{
			{Name: "hello", PackagePath: "example.com/hello", InstallTarget: "example.com/hello", Command: "go install example.com/hello@latest"},
		},
		Skipped: []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
	}

	concise, err := captureOutput(t, func() error {
		return (&TerminalRenderer{}).Plan(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(concise, "go install") {
		t.Errorf("concise plan must not show commands:\n%s", concise)
	}

	verbose, err := captureOutput(t, func() error {
		return (&TerminalRenderer{verbose: true}).Plan(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(verbose, "go install example.com/hello@latest") {
		t.Errorf("verbose plan must show install commands:\n%s", verbose)
	}
}

func TestQuietRenderer_UpdateSummaryOnly(t *testing.T) {
	r := QuietRenderer{}
	report := UpdateReport{
		Updated: []UpdatedTool{{Name: "hello"}},
		Failed:  []ToolFailure{},
		Skipped: []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
		Summary: UpdateSummary{Updated: 1, Skipped: 1},
	}
	out, err := captureOutput(t, func() error {
		return r.Update(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"updated 1", "skipped 1", "failed 0"} {
		if !bytes.Contains([]byte(out), []byte(want)) {
			t.Errorf("expected %s in quiet summary:\n%s", want, out)
		}
	}
	if bytes.Contains([]byte(out), []byte("hello")) {
		t.Errorf("quiet mode must not print per-tool names:\n%s", out)
	}
}

func TestQuietRenderer_HeaderNoop(t *testing.T) {
	out, err := captureOutput(t, func() error {
		return QuietRenderer{}.Header(Context{Gobin: "/gobin"})
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("quiet header must emit nothing, got:\n%s", out)
	}
}

func TestCIRenderer_ASCIIOnly(t *testing.T) {
	r := CIRenderer{}
	report := InventoryReport{
		Entries: []InventoryEntry{
			{Name: "hello", Version: "v1.0.0", PackagePath: "example.com/hello", Status: StatusOK},
		},
		Summary: InventorySummary{OK: 1},
	}
	out, err := captureOutput(t, func() error {
		return r.Inventory(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, "✓") || strings.Contains(out, "✗") || strings.Contains(out, "•") {
		t.Errorf("CI renderer must not emit Unicode symbols:\n%s", out)
	}
	if !strings.Contains(out, "OK") {
		t.Errorf("expected ASCII status OK in CI output:\n%s", out)
	}
}

// TestStatusVocabularyIsUppercase pins the single human/machine vocabulary.
func TestStatusVocabularyIsUppercase(t *testing.T) {
	for _, status := range []string{StatusOK, StatusLocal, StatusBroken, StatusInvalid} {
		if status != strings.ToUpper(status) {
			t.Errorf("status %q is not uppercase", status)
		}
	}
}

// TestCIRenderer_InventoryUnhealthy pins that a broken tool renders with the
// BROKEN token and its per-tool error, and that the run reports the issue.
func TestCIRenderer_InventoryBroken(t *testing.T) {
	report := InventoryReport{
		Entries: []InventoryEntry{
			{Name: "hello", Version: "v1.0.0", PackagePath: "example.com/hello", Status: StatusOK},
			{Name: "broken", Version: "v1.0.0", PackagePath: "example.com/broken", Status: StatusBroken, Error: "not executable"},
		},
		Summary: InventorySummary{OK: 1, Broken: 1},
	}
	out, err := captureOutput(t, func() error {
		return CIRenderer{}.Inventory(report)
	})
	if err == nil || err.Error() != "1 issue found during inventory check" {
		t.Errorf("error = %v, want 1 issue found during inventory check", err)
	}
	for _, want := range []string{"BROKEN", "broken", "not executable"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in CI inventory output:\n%s", want, out)
		}
	}
}

func TestCIRenderer_DeterministicPlan(t *testing.T) {
	r := CIRenderer{}
	report := PlanReport{
		WouldUpdate: []PlanItem{
			{Name: "world", PackagePath: "example.com/world", InstallTarget: "example.com/world", Command: "go install example.com/world@latest"},
		},
	}
	out, err := captureOutput(t, func() error {
		return r.Plan(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "plan: world") {
		t.Errorf("expected line-oriented plan entry:\n%s", out)
	}
	if strings.Contains(out, "command=") {
		t.Errorf("non-verbose CI plan must not show the command:\n%s", out)
	}
}

func TestTerminalRenderer_UpdateSkippedIndented(t *testing.T) {
	r := TerminalRenderer{}
	report := UpdateReport{
		Updated: []UpdatedTool{{Name: "hello"}},
		Skipped: []SkippedItem{{Name: "notgo", Path: "/gobin/notgo", Reason: "invalid"}},
		Failed:  []ToolFailure{},
	}
	out, err := captureOutput(t, func() error {
		return r.Update(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "  notgo (invalid)") {
		t.Errorf("skipped entries must use the same 2-space indent as other sections (regression):\n%s", out)
	}
}

func TestTerminalRenderer_OutdatedRowsFromReport(t *testing.T) {
	r := TerminalRenderer{}
	report := OutdatedReport{
		Results: []OutdatedItemReport{
			{Name: "hello", Current: "v1.0.0", Latest: "v1.0.0", Status: OutdatedStatusCurrent},
			{Name: "world", Current: "v1.2.0", Latest: "v1.3.0", Status: OutdatedStatusOutdated},
		},
		Skipped: []SkippedItem{{Name: "localdev", Reason: SkipReasonLocal}},
		Summary: OutdatedSummary{ManagedChecked: 2, Outdated: 1, UpToDate: 1, Skipped: 1},
	}
	out, err := captureOutput(t, func() error {
		return r.Outdated(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"world", "v1.3.0", "OUTDATED", "localdev", "SKIPPED"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in outdated table:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Summary") {
		t.Errorf("terminal outdated must not repeat a summary block:\n%s", out)
	}
}

func TestTerminalRenderer_EmptyInventory(t *testing.T) {
	r := TerminalRenderer{}
	out, err := captureOutput(t, func() error {
		return r.Inventory(InventoryReport{})
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(out) != "no tools found" {
		t.Errorf("empty inventory = %q, want one empty-state line", out)
	}
}

func TestCIRenderer_UpdateSummaryKeysUnambiguous(t *testing.T) {
	r := CIRenderer{}
	report := UpdateReport{
		Updated: []UpdatedTool{{Name: "hello", Previous: "v1.0.0", Resolved: "v1.1.0"}},
		Skipped: []SkippedItem{{Name: "notgo", Reason: "invalid"}},
		Failed:  []ToolFailure{},
		Summary: UpdateSummary{Updated: 1, Skipped: 1},
	}
	out, err := captureOutput(t, func() error {
		return r.Update(report)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"updated: hello", "skip: notgo reason=invalid", "summary updated=1", "skipped=1", "failed=0"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in CI update output (regression):\n%s", want, out)
		}
	}
}

func TestJSONRenderer_InfoHasEnvelope(t *testing.T) {
	r := JSONRenderer{}
	out, err := captureOutput(t, func() error {
		return r.Info((&App{}).infoReport(
			tool.LoadResult{Tools: []tool.Tool{makeTool("hello", "example.com/hello", "v1.0.0")}},
			[]string{"hello"},
		))
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{`"operation": "info"`, `"success": true`, `"tools": [`} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in info JSON:\n%s", want, out)
		}
	}
}

// TestTerminalRenderer_ProgressHeaderCarriesTick pins the silent-install
// shape: the header and completion mark share one line, and version
// transitions are never truncated.
func TestTerminalRenderer_ProgressHeaderCarriesTick(t *testing.T) {
	base := makeTool("world", "example.com/world", "v1.0.0")

	for _, resolved := range []string{"v1.3.0", "v0.5", "unknown", "v2024.1.1"} {
		r := &TerminalRenderer{}
		out, err := captureStderr(t, func() error {
			r.OnProgress(tool.Progress{Current: 1, Total: 1, Tool: base, Version: resolved, Action: "Start"})
			r.OnProgress(tool.Progress{Current: 1, Total: 1, Tool: base, Version: resolved, Action: "Complete", Success: true})
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		line := strings.TrimSpace(out)
		if !strings.Contains(line, symCheck) || !strings.Contains(line, "v1.0.0 → "+resolved) {
			t.Errorf("silent install for %q must render one line with transition and tick, got:\n%s", resolved, out)
		}
		if strings.Count(out, "\n") != 1 {
			t.Errorf("silent install for %q must be exactly one line, got:\n%s", resolved, out)
		}
	}
}

// TestFormatDuration pins the duration format across the one-minute
// boundary. Only the sub-minute form ever appeared in a golden, so a
// regression in the minutes computation or the "XmY.Zs" layout was invisible.
func TestFormatDuration(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want string
	}{
		{"zero", 0, "0.0s"},
		{"sub-minute rounds to tenths", 1500 * time.Millisecond, "1.5s"},
		{"just under a minute stays in seconds", 59*time.Second + 900*time.Millisecond, "59.9s"},
		{"rounds across the minute boundary", 59*time.Second + 960*time.Millisecond, "1m0.0s"},
		{"exactly a minute switches form", time.Minute, "1m0.0s"},
		{"past a minute keeps the remainder", 63*time.Second + 200*time.Millisecond, "1m3.2s"},
		{"many minutes", 62 * time.Minute, "62m0.0s"},
		{"hours are reported as minutes", 2 * time.Hour, "120m0.0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatDuration(tt.in); got != tt.want {
				t.Errorf("formatDuration(%v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestUpdateReport_FailedCarriesInstallCauses proves a failed install reaches
// every renderer with its reason, not just its name.
func TestUpdateReport_FailedCarriesInstallCauses(t *testing.T) {
	report := UpdateReport{
		Envelope: Envelope{Operation: OperationUpdate},
		Failed: []ToolFailure{
			{Name: "world", Error: "dial tcp: lookup proxy.example: no such host"},
			{Name: "broken"},
		},
	}

	t.Run("ci reports the cause", func(t *testing.T) {
		out, err := captureOutput(t, func() error { return CIRenderer{}.Update(report) })
		if err == nil || err.Error() != "2 updates failed" {
			t.Errorf("err = %v, want 2 updates failed", err)
		}
		if !strings.Contains(out, "failed: world error=dial tcp: lookup proxy.example: no such host") {
			t.Errorf("expected the install cause, got:\n%s", out)
		}
		if !strings.Contains(out, "failed: broken\n") {
			t.Errorf("a tool without a cause must be listed without a fabricated reason, got:\n%s", out)
		}
	})

	t.Run("quiet reports the cause on stderr once", func(t *testing.T) {
		errText, err := captureStderr(t, func() error {
			_, inner := captureOutput(t, func() error { return QuietRenderer{}.Update(report) })
			return inner
		})
		if err == nil {
			t.Fatal("expected a non-nil error")
		}
		if strings.Count(errText, "failed: world") != 1 {
			t.Errorf("world must be reported exactly once, got:\n%s", errText)
		}
		if !strings.Contains(errText, "failed: world: dial tcp") {
			t.Errorf("expected the cause alongside the name, got:\n%s", errText)
		}
		if !strings.Contains(errText, "failed: broken\n") {
			t.Errorf("a tool without a cause must still be listed, got:\n%s", errText)
		}
	})

	t.Run("terminal keeps the cause in the final report", func(t *testing.T) {
		out, err := captureOutput(t, func() error { return (&TerminalRenderer{}).Update(report) })
		if err == nil {
			t.Fatal("expected a non-nil error")
		}
		if !strings.Contains(out, "world: dial tcp") {
			t.Errorf("the final stdout report must stay self-contained, got:\n%s", out)
		}
	})
}

// TestUpdateReport_NoFailedDetailKey pins that the parallel failed_detail
// array is gone; failures carry their own cause.
func TestUpdateReport_NoFailedDetailKey(t *testing.T) {
	out, err := captureOutput(t, func() error {
		return JSONRenderer{}.Update(UpdateReport{
			Envelope: Envelope{Operation: OperationUpdate, Success: true},
			Updated:  []UpdatedTool{{Name: "world"}},
		})
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(out, "failed_detail") {
		t.Errorf("failed_detail must not be emitted, got:\n%s", out)
	}
	if !strings.Contains(out, `"failed": []`) {
		t.Errorf("failed must stay a never-null array, got:\n%s", out)
	}
}

// TestTerminalRenderer_ProgressFailureRendering pins what a user sees when an
// install fails. This is the only place the error and the toolchain's own
// output are shown together, and no test or golden exercised it: the CLI
// fixture's single failure mode is offline resolution, which happens before any
// install starts, so no progress event is ever emitted for it.
func TestTerminalRenderer_ProgressFailureRendering(t *testing.T) {
	failing := makeTool("world", "example.com/world", "v1.2.0")

	r := &TerminalRenderer{}
	out, err := captureStderr(t, func() error {
		r.OnProgress(tool.Progress{
			Current: 1, Total: 1, Tool: failing, Version: "v1.3.0", Action: "Start",
		})
		r.OnProgress(tool.Progress{
			Current: 1, Total: 1, Tool: failing, Action: "Output",
			Line: "go: build example.com/world: build constraints exclude all Go files",
		})
		r.OnProgress(tool.Progress{
			Current: 1, Total: 1, Tool: failing, Action: "Complete",
			Success: false,
			Error:   errors.New("exit status 1"),
		})
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, want := range []string{
		"[01/01] world",
		"v1.2.0 → v1.3.0",
		"build constraints exclude all Go files",
		symFail,
		"error: exit status 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in failure output:\n%s", want, out)
		}
	}
	if strings.Contains(out, symCheck) {
		t.Errorf("failure output must not contain the success mark:\n%s", out)
	}
	// The captured output streams once; the completion event must not repeat it.
	if n := strings.Count(out, "build constraints exclude all Go files"); n != 1 {
		t.Errorf("captured line appeared %d times, want exactly 1:\n%s", n, out)
	}
}

// TestTerminalRenderer_ProgressSuccessHasNoNotesSection pins that a successful
// completion is just the checkmark; progress events carry no notes to repeat.
func TestTerminalRenderer_ProgressSuccessHasNoNotesSection(t *testing.T) {
	installed := makeTool("world", "example.com/world", "v1.3.0")
	r := &TerminalRenderer{}
	out, err := captureStderr(t, func() error {
		r.OnProgress(tool.Progress{Current: 1, Total: 1, Tool: installed, Version: "v1.3.0", Action: "Start"})
		r.OnProgress(tool.Progress{Current: 1, Total: 1, Tool: installed, Action: "Output", Line: "go: downloading example.com/world v1.3.0"})
		r.OnProgress(tool.Progress{Current: 1, Total: 1, Tool: installed, Action: "Complete", Success: true})
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, symCheck) {
		t.Errorf("expected the success mark:\n%s", out)
	}
	if strings.Contains(out, "Package") {
		t.Errorf("success must not repeat the install target:\n%s", out)
	}
	if n := strings.Count(out, "go: downloading example.com/world v1.3.0"); n != 1 {
		t.Errorf("live line appeared %d times, want exactly 1 (never repeated):\n%s", n, out)
	}
}

// TestNewRenderer_ModeMapping pins the mode-to-renderer selection and the
// verbose pass-through. The mapping was previously asserted nowhere, so a
// swapped case would silently change which output format a user's flag
// produces, and the verbose field only reached terminal and CI.
func TestNewRenderer_ModeMapping(t *testing.T) {
	tests := []struct {
		mode        RenderMode
		wantType    string
		wantVerbose bool
	}{
		{ModeTerminal, "TerminalRenderer", true},
		{ModeQuiet, "QuietRenderer", false},
		{ModeCI, "CIRenderer", true},
		{ModeJSON, "JSONRenderer", false},
	}
	for _, tt := range tests {
		t.Run(tt.wantType, func(t *testing.T) {
			r := NewRenderer(tt.mode, true)
			// %T qualifies with the package name; trim it so the expected
			// names stay readable.
			gotType := strings.TrimPrefix(strings.TrimPrefix(fmt.Sprintf("%T", r), "*"), "app.")
			if gotType != tt.wantType {
				t.Errorf("NewRenderer(%v) = %s, want %s", tt.mode, gotType, tt.wantType)
			}
			// Only the human renderers carry verbose; the others must not be
			// given it, since they ignore it by design.
			var gotVerbose bool
			switch v := r.(type) {
			case *TerminalRenderer:
				gotVerbose = v.verbose
			case CIRenderer:
				gotVerbose = v.verbose
			default:
				gotVerbose = false
			}
			if gotVerbose != tt.wantVerbose {
				t.Errorf("verbose = %v, want %v for %s", gotVerbose, tt.wantVerbose, tt.wantType)
			}
		})
	}
}

// TestCIRenderer_Outdated covers all three mutually exclusive result branches
// of the CI outdated report, which no test exercised.
func TestCIRenderer_Outdated(t *testing.T) {
	report := OutdatedReport{
		Envelope: Envelope{Operation: OperationOutdated},
		Results: []OutdatedItemReport{
			{Name: "world", Current: "v1.2.0", Latest: "v1.3.0", Status: OutdatedStatusOutdated},
			{Name: "hello", Current: "v1.0.0", Latest: "v1.0.0", Status: OutdatedStatusCurrent},
			{Name: "broken", Current: "v1.0.0", Status: OutdatedStatusFailed, Error: "dial tcp: i/o timeout"},
		},
		Summary: OutdatedSummary{ManagedChecked: 3, Outdated: 1, UpToDate: 1, Failed: 1},
	}
	out, err := captureOutput(t, func() error { return CIRenderer{}.Outdated(report) })
	if err == nil || err.Error() != "1 outdated check failed" {
		t.Errorf("err = %v, want 1 outdated check failed", err)
	}
	for _, want := range []string{
		"world", "status=OUTDATED",
		"hello", "status=UP-TO-DATE",
		"error: broken: dial tcp: i/o timeout",
		"summary managed-checked=3", "outdated=1", "up-to-date=1", "failed=1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in CI outdated output:\n%s", want, out)
		}
	}

	clean := OutdatedReport{
		Envelope: Envelope{Operation: OperationOutdated, Success: true},
		Results:  []OutdatedItemReport{{Name: "hello", Current: "v1.0.0", Status: OutdatedStatusCurrent}},
		Summary:  OutdatedSummary{ManagedChecked: 1, UpToDate: 1},
	}
	cleanOut, err := captureOutput(t, func() error { return CIRenderer{}.Outdated(clean) })
	if err != nil {
		t.Errorf("a clean report must not fail, got %v", err)
	}
	if !strings.Contains(cleanOut, "summary managed-checked=1") {
		t.Errorf("expected the checked count from Summary.ManagedChecked:\n%s", cleanOut)
	}
}

// TestCIRenderer_Info covers the CI tool-metadata report, which had no test.
func TestCIRenderer_Info(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hello")
	if err := os.WriteFile(path, []byte("dummy"), 0o755); err != nil {
		t.Fatal(err)
	}
	hello := tool.NewTool("hello", path, &buildinfo.BuildInfo{
		Path: "example.com/hello/cmd/hello",
		Main: debug.Module{Path: "example.com/hello", Version: "v1.0.0"},
	})
	out, err := captureOutput(t, func() error {
		return CIRenderer{}.Info((&App{}).infoReport(
			tool.LoadResult{Tools: []tool.Tool{hello}},
			[]string{"hello"},
		))
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"tool: hello", "package: example.com/hello/cmd/hello",
		"module: example.com/hello", "version: v1.0.0",
		"managed: true", "status: OK",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in CI info output:\n%s", want, out)
		}
	}

	// A missing target must fail identically to the other renderers.
	loadRes := tool.LoadResult{Tools: []tool.Tool{makeTool("hello", "example.com/hello", "v1.0.0")}}
	if _, err := LookupTool(loadRes, "nosuch"); err == nil {
		t.Error("expected an error for an unknown --info target")
	}
}

// TestCIRenderer_PlanVerbose pins the verbose planning view in CI, which
// duplicated the terminal's behavior and was never taken by any test.
func TestCIRenderer_PlanVerbose(t *testing.T) {
	report := PlanReport{
		Envelope: Envelope{Operation: OperationCheck, Success: true},
		WouldUpdate: []PlanItem{
			{Name: "world", PackagePath: "example.com/world", InstallTarget: "example.com/world", Command: "go install example.com/world@latest"},
		},
	}
	concise, err := captureOutput(t, func() error { return CIRenderer{}.Plan(report) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(concise, "go install") {
		t.Errorf("concise CI plan must not show install commands:\n%s", concise)
	}
	verbose, err := captureOutput(t, func() error { return CIRenderer{verbose: true}.Plan(report) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(verbose, "go install example.com/world@latest") {
		t.Errorf("verbose CI plan must show the install command:\n%s", verbose)
	}
}

// TestCountPhrase pins singular/plural agreement for the user-facing failure
// messages. These strings are what a user reads on stderr, and a single problem
// must not be reported as "1 issues found".
func TestCountPhrase(t *testing.T) {
	tests := []struct {
		n        int
		singular string
		plural   string
		want     string
	}{
		{0, "issue", "issues", "0 issues"},
		{1, "issue", "issues", "1 issue"},
		{2, "issue", "issues", "2 issues"},
		{7, "issue", "issues", "7 issues"},
		{1, "outdated check", "outdated checks", "1 outdated check"},
		{3, "update", "updates", "3 updates"},
	}
	for _, tt := range tests {
		if got := countPhrase(tt.n, tt.singular, tt.plural); got != tt.want {
			t.Errorf("countPhrase(%d, %q, %q) = %q, want %q", tt.n, tt.singular, tt.plural, got, tt.want)
		}
	}
}

// TestReportErrUsesDetailArrays proves a drifted summary cannot change the
// operation outcome.
func TestReportErrUsesDetailArrays(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool // true when an error is expected
	}{
		{"inventory summary only", InventoryReport{Summary: InventorySummary{Broken: 1}}.Err(), false},
		{"inventory broken entry", InventoryReport{Entries: []InventoryEntry{{Status: StatusBroken}}}.Err(), true},
		{"inventory invalid entry", InventoryReport{Entries: []InventoryEntry{{Status: StatusInvalid}}}.Err(), true},
		{"outdated summary only", OutdatedReport{Summary: OutdatedSummary{Failed: 1}}.Err(), false},
		{"outdated failed result", OutdatedReport{Results: []OutdatedItemReport{{Status: OutdatedStatusFailed}}}.Err(), true},
		{"outdated current result", OutdatedReport{Results: []OutdatedItemReport{{Status: OutdatedStatusCurrent}}}.Err(), false},
		{"update summary only", UpdateReport{Summary: UpdateSummary{Failed: 1}}.Err(), false},
		{"update failed object", UpdateReport{Failed: []ToolFailure{{Name: "world"}}}.Err(), true},
		{"info missing", InfoReport{Missing: []ToolFailure{{Name: "nope"}}}.Err(), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err != nil; got != tt.want {
				t.Errorf("Err() = %v, want error=%v", tt.err, tt.want)
			}
		})
	}
}

// TestReportErr_MessageWording pins the exact wording of all three operation
// failure messages, including the plural forms. Only the singular form changed
// when pluralization was introduced, so the plural strings are asserted too:
// they are user-visible and were previously unguarded.
func TestReportErr_MessageWording(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"inventory single issue", InventoryReport{Entries: []InventoryEntry{{Status: StatusBroken}}}.Err(), "1 issue found during inventory check"},
		{"inventory two issues", InventoryReport{Entries: []InventoryEntry{{Status: StatusBroken}, {Status: StatusInvalid}}}.Err(), "2 issues found during inventory check"},
		{"inventory clean", InventoryReport{}.Err(), ""},
		{"outdated single", OutdatedReport{Results: []OutdatedItemReport{{Status: OutdatedStatusFailed}}}.Err(), "1 outdated check failed"},
		{"outdated several", OutdatedReport{Results: []OutdatedItemReport{{Status: OutdatedStatusFailed}, {Status: OutdatedStatusFailed}, {Status: OutdatedStatusFailed}}}.Err(), "3 outdated checks failed"},
		{"outdated clean", OutdatedReport{}.Err(), ""},
		{"update single", UpdateReport{Failed: []ToolFailure{{Name: "world"}}}.Err(), "1 update failed"},
		{"update several", UpdateReport{Failed: []ToolFailure{{Name: "a"}, {Name: "b"}}}.Err(), "2 updates failed"},
		{"update clean", UpdateReport{}.Err(), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.want == "" {
				if tt.err != nil {
					t.Fatalf("expected no error, got %q", tt.err)
				}
				return
			}
			if tt.err == nil {
				t.Fatalf("expected %q, got nil", tt.want)
			}
			if tt.err.Error() != tt.want {
				t.Errorf("error = %q, want %q", tt.err, tt.want)
			}
		})
	}
}
