package app

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
	"time"

	"github.com/divijg19/Helm/internal/testutil"
	"github.com/divijg19/Helm/internal/tool"
)

// TestNewAppPropagatesGobinResolutionError proves the first link of the
// environment-failure propagation chain with the real NewApp code:
//
//	GetGoEnv() failure
//	    ↓
//	NewApp() failure
//
// The failing resolver simulates the exact error tool.GetGoEnv returns when
// GOBIN and GOPATH are unset, so this exercises the genuine production path
// rather than mocking NewApp itself.
func TestNewAppPropagatesGobinResolutionError(t *testing.T) {
	prev := goEnvResolver
	goEnvResolver = func() (tool.GoEnv, error) {
		return tool.GoEnv{}, fmt.Errorf("GOPATH is not set and GOBIN is empty: %w", tool.ErrGobinResolution)
	}
	defer func() { goEnvResolver = prev }()

	result, err := NewApp(NewRenderer(ModeTerminal, false), tool.DefaultRunner{})
	if err == nil {
		t.Fatalf("expected NewApp to fail when GOBIN resolution fails, got nil (app=%v)", result)
	}
	if !errors.Is(err, tool.ErrGobinResolution) {
		t.Fatalf("expected ErrGobinResolution, got %v", err)
	}
}

// TestInventoryReport_ConservesTools pins the inventory conservation
// invariant: every loaded tool lands in exactly one of OK, Local, or Broken,
// so those counts reconcile with the tool list. Invalid binaries are entries
// too, but their own bucket, so the issue total counts each exactly once.
func TestInventoryReport_ConservesTools(t *testing.T) {
	dir := t.TempDir()
	writeExec := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("dummy"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	updatable := &buildinfo.BuildInfo{
		Path: "example.com/healthy/cmd/healthy",
		Main: debug.Module{Path: "example.com/healthy", Version: "v1.0.0"},
	}
	local := &buildinfo.BuildInfo{
		Path: "example.com/local",
		Main: debug.Module{Path: "example.com/local", Version: "(devel)"},
	}
	tools := []tool.Tool{
		tool.NewTool("healthy", writeExec("healthy"), updatable),
		tool.NewTool("local", writeExec("local"), local),
		tool.NewTool("missing", filepath.Join(dir, "missing"), updatable),
	}
	invalid := []tool.InvalidBinary{
		{Path: filepath.Join(dir, "notgo"), Error: tool.ErrMissingBuildInfo},
		{Path: filepath.Join(dir, "nopath"), Error: tool.ErrMissingPackagePath},
	}

	report := (&App{}).inventoryReport(tool.LoadResult{Tools: tools, Invalid: invalid})

	if report.Summary.OK != 1 || report.Summary.Local != 1 || report.Summary.Broken != 1 {
		t.Errorf("summary = %+v, want {OK:1 Local:1 Broken:1}", report.Summary)
	}
	if report.Summary.Invalid != len(invalid) {
		t.Errorf("summary.Invalid = %d, want %d", report.Summary.Invalid, len(invalid))
	}
	if total := report.Summary.OK + report.Summary.Local + report.Summary.Broken; total != len(tools) {
		t.Errorf("summary total = %d, want %d (one bucket per loaded tool, invalid binaries excluded)", total, len(tools))
	}
	if got, want := len(report.Entries), len(tools)+len(invalid); got != want {
		t.Errorf("report.Entries = %d entries, want %d (invalid binaries are entries too)", got, want)
	}
	if report.Success {
		t.Error("report.Success = true, want false when broken tools and invalid binaries are present")
	}
	if got, want := report.Summary.Broken+report.Summary.Invalid, 1+len(invalid); got != want {
		t.Errorf("issue total = %d, want %d", got, want)
	}
	got := map[string]string{}
	for _, item := range report.Entries {
		got[item.Name] = item.Status
	}
	want := map[string]string{
		"healthy": StatusOK,
		"local":   StatusLocal,
		"missing": StatusBroken,
		"notgo":   StatusInvalid,
		"nopath":  StatusInvalid,
	}
	for name, status := range want {
		if got[name] != status {
			t.Errorf("tool %s status = %q, want %q", name, got[name], status)
		}
	}
}

// TestUpdateReport_OnlySuccessfulCandidatesUpdated proves that only
// candidates whose install succeeded appear in Updated. A failed install stays
// in Failed, and a candidate without any matching result is not classified as
// installed.
func TestUpdateReport_OnlySuccessfulCandidatesUpdated(t *testing.T) {
	okTool := makeTool("good", "example.com/good", "v1.0.0")
	failTool := makeTool("bad", "example.com/bad", "v1.0.0")
	ghostTool := makeTool("ghost", "example.com/ghost", "v1.0.0")

	set := tool.CandidateSet{
		Candidates: []tool.UpdateCandidate{
			{Tool: okTool, Version: "v1.2.0"},
			{Tool: failTool, Version: "v1.3.0"},
			{Tool: ghostTool, Version: "v1.4.0"},
		},
		UpToDate: []tool.Tool{makeTool("meh", "example.com/meh", "v1.0.0")},
	}

	results := []tool.ToolUpdateResult{
		{Tool: okTool, Success: true},
		{Tool: failTool, Success: false, Error: errors.New("simulated install failure")},
	}

	report := (&App{}).updateReport(results, tool.LoadResult{}, set, 0, nil, false)

	if len(report.Updated) != 1 || report.Updated[0].Name != "good" {
		t.Fatalf("Updated = %+v, want exactly the one successful installation", report.Updated)
	}
	if len(report.Failed) != 1 || report.Failed[0].Name != "bad" {
		t.Errorf("Failed = %+v, want exactly the failed installation", report.Failed)
	}
	d := report.Updated[0]
	if d.Previous != "v1.0.0" || d.Resolved != "v1.2.0" {
		t.Errorf("Updated[0] version transition = %q -> %q, want v1.0.0 -> v1.2.0", d.Previous, d.Resolved)
	}
	if d.PackagePath != "example.com/good/cmd/good" || d.ModulePath != "example.com/good" {
		t.Errorf("Updated[0] paths = %q / %q", d.PackagePath, d.ModulePath)
	}
}

// TestUpdateReport_EmptyResultsLeaveDetailEmpty covers the empty and partial
// result-set edge cases: with no install results, no candidate may appear as
// installed, and no tool may be misclassified as failed.
func TestUpdateReport_EmptyResultsLeaveDetailEmpty(t *testing.T) {
	set := tool.CandidateSet{
		Candidates: []tool.UpdateCandidate{
			{Tool: makeTool("good", "example.com/good", "v1.0.0"), Version: "v1.2.0"},
		},
	}

	report := (&App{}).updateReport(nil, tool.LoadResult{}, set, 0, nil, false)

	if len(report.Updated) != 0 {
		t.Errorf("Updated = %+v, want empty when no results exist", report.Updated)
	}
	if len(report.Failed) != 0 {
		t.Errorf("Failed = %+v, want empty when no results exist", report.Failed)
	}
}

// TestUpdateReport_ResolutionFailuresReported proves resolution-vetoed tools
// remain in the failure path with an Outdated diagnostic, independent of the
// install-result scan.
func TestUpdateReport_ResolutionFailuresReported(t *testing.T) {
	resTool := makeTool("res", "example.com/res", "v1.0.0")
	set := tool.CandidateSet{
		Failed: []tool.OutdatedResult{
			{Tool: resTool, Error: errors.New("resolution vetoed install")},
		},
	}

	report := (&App{}).updateReport(nil, tool.LoadResult{}, set, 0, nil, false)

	if len(report.Failed) != 1 || report.Failed[0].Name != "res" {
		t.Errorf("Failed = %+v, want one entry for res", report.Failed)
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Category != "Outdated" {
		t.Errorf("expected one Outdated diagnostic, got %+v", report.Diagnostics)
	}
	if report.Success {
		t.Error("report must be unsuccessful while any tool failed")
	}
}

// TestUpdateReport_PreservesDuration pins the duration plumbing: the install
// phase wall time measured by UpdateCandidates must reach the report
// unchanged. Duration semantics (total install-phase wall time, resolution
// excluded) are defined on UpdateCandidates; this test guards the handoff.
func TestUpdateReport_PreservesDuration(t *testing.T) {
	report := (&App{}).updateReport(nil, tool.LoadResult{}, tool.CandidateSet{}, 42*time.Millisecond, nil, false)
	if got := report.Duration(); got != 42*time.Millisecond {
		t.Errorf("report Duration = %v, want 42ms (measured install-phase wall time)", got)
	}
	if report.DurationMS != 42 {
		t.Errorf("report DurationMS = %d, want 42", report.DurationMS)
	}
}

// TestReportSuccessMatchesErr pins the one success/failure decision: every
// builder's JSON Success flag must agree with its Err() predicate.
func TestReportSuccessMatchesErr(t *testing.T) {
	a := &App{}
	invClean := a.inventoryReport(tool.LoadResult{})
	invBroken := a.inventoryReport(tool.LoadResult{
		Invalid: []tool.InvalidBinary{{Path: "/gobin/x", Error: tool.ErrMissingBuildInfo}},
	})
	outClean := a.outdatedReport(nil, tool.LoadResult{})
	outFailed := a.outdatedReport([]tool.OutdatedResult{{
		Tool: makeTool("x", "example.com/x", "v1.0.0"), Error: errors.New("boom"),
	}}, tool.LoadResult{})
	upClean := a.updateReport(nil, tool.LoadResult{}, tool.CandidateSet{}, 0, nil, false)
	upFailed := a.updateReport(
		[]tool.ToolUpdateResult{{Tool: makeTool("x", "example.com/x", "v1.0.0"), Error: errors.New("boom")}},
		tool.LoadResult{}, tool.CandidateSet{}, 0, nil, false,
	)
	infoClean := a.infoReport(tool.LoadResult{Tools: []tool.Tool{makeTool("hello", "example.com/hello", "v1.0.0")}}, []string{"hello"})
	infoMissing := a.infoReport(tool.LoadResult{}, []string{"nope"})

	checks := []struct {
		name    string
		success bool
		err     error
	}{
		{"inventory clean", invClean.Success, invClean.Err()},
		{"inventory broken", invBroken.Success, invBroken.Err()},
		{"outdated clean", outClean.Success, outClean.Err()},
		{"outdated failed", outFailed.Success, outFailed.Err()},
		{"update clean", upClean.Success, upClean.Err()},
		{"update failed", upFailed.Success, upFailed.Err()},
		{"info clean", infoClean.Success, infoClean.Err()},
		{"info missing", infoMissing.Success, infoMissing.Err()},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if tc.success != (tc.err == nil) {
				t.Errorf("Success = %v, Err() = %v: the two decisions must agree", tc.success, tc.err)
			}
		})
	}
}

// TestOutdatedReport_ResolutionFailuresAreNotUpToDate pins the H2 invariant:
// a tool whose update state could not be determined is neither outdated nor
// up-to-date. Failures occupy their own counter, flip operation success, and
// never inflate the up-to-date count.
func TestOutdatedReport_ResolutionFailuresAreNotUpToDate(t *testing.T) {
	current := makeTool("hello", "example.com/hello", "v1.0.0")
	outdated := makeTool("world", "example.com/world", "v1.2.0")
	broken := makeTool("broken", "example.com/broken", "v1.0.0")

	results := []tool.OutdatedResult{
		{Tool: current, Current: "v1.0.0", Latest: "v1.0.0", Outdated: false},
		{Tool: outdated, Current: "v1.2.0", Latest: "v1.3.0", Outdated: true},
		{Tool: broken, Current: "v1.0.0", Error: errors.New("simulated resolution failure")},
	}

	report := (&App{}).outdatedReport(results, tool.LoadResult{})

	if report.Summary.Outdated != 1 || report.Summary.UpToDate != 1 || report.Summary.Failed != 1 {
		t.Errorf("summary = %+v, want {Outdated:1 UpToDate:1 Failed:1}", report.Summary)
	}
	if report.Summary.ManagedChecked != len(report.Results) {
		t.Errorf("Summary.ManagedChecked = %d, want len(Results) = %d", report.Summary.ManagedChecked, len(report.Results))
	}
	if sum := report.Summary.Outdated + report.Summary.UpToDate + report.Summary.Failed; sum != report.Summary.ManagedChecked {
		t.Errorf("Outdated+UpToDate+Failed = %d, want Checked = %d", sum, report.Summary.ManagedChecked)
	}
	if report.Success {
		t.Error("report must be unsuccessful while any resolution failed")
	}
	if got := report.Results[2].Error; got == "" {
		t.Error("failed result must carry its error message")
	}

	clean := (&App{}).outdatedReport(results[:2], tool.LoadResult{})
	if clean.Summary.Failed != 0 || !clean.Success {
		t.Errorf("clean report = %+v, want Failed:0 and success", clean.Summary)
	}
	empty := (&App{}).outdatedReport(nil, tool.LoadResult{})
	if empty.Summary != (OutdatedSummary{}) || !empty.Success {
		t.Errorf("empty report = %+v, want zero summary and success", empty)
	}
}

// TestUpdateReport_DuplicateResultsStayIndependent proves each install result
// is recorded on its own merits even when a tool name repeats. Production
// cannot produce duplicates (names stay unique from discovery through install),
// so this guards the builder's contract for direct callers.
func TestUpdateReport_DuplicateResultsStayIndependent(t *testing.T) {
	dupTool := makeTool("dup", "example.com/dup", "v1.0.0")
	set := tool.CandidateSet{
		Candidates: []tool.UpdateCandidate{
			{Tool: dupTool, Version: "v1.2.0"},
		},
	}
	results := []tool.ToolUpdateResult{
		{Tool: dupTool, Success: true},
		{Tool: dupTool, Success: false, Error: errors.New("stale duplicate result")},
	}

	report := (&App{}).updateReport(results, tool.LoadResult{}, set, 0, nil, false)

	if len(report.Updated) != 1 {
		t.Fatalf("Updated = %+v, want the one successful result", report.Updated)
	}
	if got := report.Updated[0].Previous; got != "v1.0.0" {
		t.Errorf("Updated[0].Previous = %q, want v1.0.0", got)
	}
	if len(report.Failed) != 1 || report.Failed[0].Name != "dup" {
		t.Errorf("Failed = %+v, want the independent failing result", report.Failed)
	}
}

// TestUpdateReport_FailedDetailFromRealInstallFailure proves the report
// builder carries an install failure's cause through from the tool layer,
// which is the only place the reason exists for non-terminal renderers.
func TestUpdateReport_FailedDetailFromRealInstallFailure(t *testing.T) {
	failing := makeTool("world", "example.com/world", "v1.2.0")
	set := tool.CandidateSet{
		Candidates: []tool.UpdateCandidate{{Tool: failing, Version: "v1.3.0"}},
	}
	results := []tool.ToolUpdateResult{
		{Tool: failing, Success: false, Error: errors.New("go: module lookup disabled")},
	}

	report := (&App{}).updateReport(results, tool.LoadResult{}, set, 0, nil, false)

	if len(report.Failed) != 1 {
		t.Fatalf("Failed = %+v, want exactly 1 entry", report.Failed)
	}
	if report.Failed[0].Name != "world" || report.Failed[0].Error != "go: module lookup disabled" {
		t.Errorf("Failed[0] = %+v, want the tool name and install error", report.Failed[0])
	}
	if report.Success {
		t.Error("a failed install must make the report unsuccessful")
	}
	if err := report.Err(); err == nil || err.Error() != "1 update failed" {
		t.Errorf("Err() = %v, want 1 update failed", err)
	}

	// A result with no error still appears in Failed with a generic cause.
	bare := (&App{}).updateReport([]tool.ToolUpdateResult{{Tool: failing}}, tool.LoadResult{}, set, 0, nil, false)
	if len(bare.Failed) != 1 || bare.Failed[0].Error != "install failed" {
		t.Errorf("a failure without an error must carry the generic cause, got %+v", bare.Failed)
	}
}

// TestAppLoadIsMemoized proves a second load() returns the identical result
// without re-reading the directory. App.load backs every operation, so a
// regression that dropped the cache would re-run `go env` and a full GOBIN
// read per call, doubling startup work with no visible symptom. It also
// proves a failed load is never memoized, which would otherwise make a later
// retry silently succeed with an empty result set.
func TestAppLoadIsMemoized(t *testing.T) {
	f := testutil.NewFixture(t)
	a := &App{Gobin: f.GobinDir}

	first, err := a.load()
	if err != nil {
		t.Fatalf("first load failed: %v", err)
	}
	if len(first.Tools) == 0 {
		t.Fatal("fixture must yield at least one loadable tool")
	}
	if !a.loadValid {
		t.Error("a successful load must be memoized")
	}

	second, err := a.load()
	if err != nil {
		t.Fatalf("second load failed: %v", err)
	}
	if len(second.Tools) != len(first.Tools) {
		t.Errorf("memoized load returned %d tools, want the first load's %d", len(second.Tools), len(first.Tools))
	}
	for i := range first.Tools {
		if second.Tools[i].Name() != first.Tools[i].Name() {
			t.Errorf("tool %d = %q on reload, want %q (order and identity must be stable)", i, second.Tools[i].Name(), first.Tools[i].Name())
		}
	}

	missing := &App{Gobin: filepath.Join(f.GobinDir, "nope")}
	if _, err := missing.load(); err == nil {
		t.Error("expected an error for a non-existent GOBIN")
	}
	if missing.loadValid {
		t.Error("a failed load must not be memoized")
	}
}
