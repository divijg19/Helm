package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/divijg19/Helm/internal/tool"
)

type App struct {
	Gobin     string
	GoVersion string
	Renderer  Renderer
	Runner    tool.Runner
	loadRes   tool.LoadResult
	loadValid bool
}

// goEnvResolver resolves the startup context. It is a package-private seam so
// tests can exercise resolution failure through the real NewApp path without
// invoking the toolchain.
var goEnvResolver = tool.GetGoEnv

func NewApp(renderer Renderer, runner tool.Runner) (*App, error) {
	env, err := goEnvResolver()
	if err != nil {
		return nil, err
	}
	return &App{
		Gobin:     env.Gobin,
		GoVersion: env.GoVersion,
		Renderer:  renderer,
		Runner:    runner,
	}, nil
}

// Context returns the discovery context embedded in every report.
func (a *App) Context() Context {
	return Context{Gobin: a.Gobin, GoVersion: a.GoVersion}
}

func (a *App) load() (tool.LoadResult, error) {
	if a.loadValid {
		return a.loadRes, nil
	}
	res, err := tool.Load(a.Gobin)
	if err != nil {
		return tool.LoadResult{}, err
	}
	a.loadRes = res
	a.loadValid = true
	return res, nil
}

func (a *App) RunInventory() error {
	loadRes, err := a.load()
	if err != nil {
		return err
	}
	return a.Renderer.Inventory(a.inventoryReport(loadRes))
}

func (a *App) inventoryReport(loadRes tool.LoadResult) InventoryReport {
	// Verify returns exactly one result per input tool, in input order.
	verifyResults := tool.Verify(loadRes.Tools)

	entries := make([]InventoryEntry, 0, len(loadRes.Tools)+len(loadRes.Invalid))
	var summary InventorySummary

	for i, t := range loadRes.Tools {
		status, errStr := toolStatus(t, verifyResults[i])
		switch status {
		case StatusBroken:
			summary.Broken++
		case StatusLocal:
			summary.Local++
		default:
			summary.OK++
		}
		entries = append(entries, InventoryEntry{
			Name:        t.Name(),
			Path:        t.Path(),
			Version:     t.Version(),
			PackagePath: t.PackagePath(),
			ModulePath:  t.ModulePath(),
			GoVersion:   t.GoVersion(),
			Status:      status,
			Managed:     t.CanUpdate(),
			Error:       errStr,
		})
	}

	for _, inv := range loadRes.Invalid {
		entries = append(entries, InventoryEntry{
			Name:   filepath.Base(inv.Path),
			Path:   inv.Path,
			Status: StatusInvalid,
			Error:  inv.Message(),
		})
		summary.Invalid++
	}

	report := InventoryReport{
		Envelope: newEnvelope(OperationList, a.Context()),
		Entries:  entries,
		Summary:  summary,
	}
	report.Success = report.Err() == nil
	return report
}

func (a *App) RunOutdated(ctx context.Context) error {
	loadRes, err := a.load()
	if err != nil {
		return err
	}

	var onOutdated func(tool.OutdatedEvent)
	if sink, ok := a.Renderer.(OutdatedSink); ok {
		sink.StartOutdated(a.outdatedSeeds(loadRes))
		onOutdated = sink.OnOutdated
	}
	results := tool.CheckOutdatedStream(ctx, loadRes.Tools, a.Runner, onOutdated)
	return a.Renderer.Outdated(a.outdatedReport(results, loadRes))
}

// outdatedSeeds is the initial matrix: one row per GOBIN entry, in name order,
// with managed rows awaiting results and local/invalid rows already decided.
func (a *App) outdatedSeeds(loadRes tool.LoadResult) []OutdatedSeed {
	seeds := make([]OutdatedSeed, 0, len(loadRes.Tools)+len(loadRes.Invalid))
	for _, t := range loadRes.Tools {
		status := OutdatedStatusChecking
		if !t.CanUpdate() {
			status = SkipReasonLocal
		}
		seeds = append(seeds, OutdatedSeed{Name: t.Name(), Current: t.Version(), Status: status})
	}
	for _, inv := range loadRes.Invalid {
		seeds = append(seeds, OutdatedSeed{Name: filepath.Base(inv.Path), Current: "-", Status: SkipReasonInvalid})
	}
	slices.SortFunc(seeds, func(a, b OutdatedSeed) int {
		return strings.Compare(a.Name, b.Name)
	})
	return seeds
}

func (a *App) outdatedReport(results []tool.OutdatedResult, loadRes tool.LoadResult) OutdatedReport {
	items := make([]OutdatedItemReport, 0, len(results))
	var summary OutdatedSummary

	for _, o := range results {
		item := OutdatedItemReport{
			Name:    o.Tool.Name(),
			Current: o.Current,
			Latest:  o.Latest,
			Status:  OutdatedStatusCurrent,
		}
		switch {
		case o.Error != nil:
			item.Status = OutdatedStatusFailed
			item.Error = o.Error.Error()
			summary.Failed++
		case o.Outdated:
			item.Status = OutdatedStatusOutdated
			summary.Outdated++
		default:
			summary.UpToDate++
		}
		items = append(items, item)
	}

	skipped := a.skippedItems(loadRes, nil, true)
	summary.ManagedChecked = len(items)
	summary.Skipped = len(skipped)

	report := OutdatedReport{
		Envelope: newEnvelope(OperationOutdated, a.Context()),
		Results:  items,
		Skipped:  skipped,
		Summary:  summary,
	}
	report.Success = report.Err() == nil
	return report
}

func (a *App) RunInfo(targets []string) error {
	loadRes, err := a.load()
	if err != nil {
		return err
	}
	return a.Renderer.Info(a.infoReport(loadRes, targets))
}

func (a *App) infoReport(loadRes tool.LoadResult, targets []string) InfoReport {
	found := make([]tool.Tool, 0, len(targets))
	missing := make([]ToolFailure, 0)
	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		if seen[target] {
			continue
		}
		seen[target] = true
		t, err := LookupTool(loadRes, target)
		if err != nil {
			missing = append(missing, ToolFailure{Name: target, Error: err.Error()})
			continue
		}
		found = append(found, t)
	}

	verified := tool.Verify(found)
	tools := make([]ToolReport, 0, len(found))
	for i, t := range found {
		tools = append(tools, a.toolReport(t, verified[i]))
	}

	report := InfoReport{
		Envelope: newEnvelope(OperationInfo, a.Context()),
		Tools:    tools,
		Missing:  missing,
	}
	report.Success = report.Err() == nil
	return report
}

// toolStatus is the one mapping from a loaded tool's verification state to the
// status vocabulary shared by inventory and info.
func toolStatus(t tool.Tool, vr tool.VerificationResult) (status, errStr string) {
	switch {
	case !vr.Healthy:
		return StatusBroken, vr.Error
	case !t.CanUpdate():
		return StatusLocal, ""
	default:
		return StatusOK, ""
	}
}

func (a *App) toolReport(t tool.Tool, vr tool.VerificationResult) ToolReport {
	status, errStr := toolStatus(t, vr)

	return ToolReport{
		Name:        t.Name(),
		Path:        t.Path(),
		Version:     t.Version(),
		PackagePath: t.PackagePath(),
		ModulePath:  t.ModulePath(),
		GoVersion:   t.GoVersion(),
		Status:      status,
		Managed:     t.CanUpdate(),
		Error:       errStr,
	}
}

func (a *App) LoadTools() (tool.LoadResult, error) {
	return a.load()
}

func (a *App) RunPlan(ctx context.Context, args []string) error {
	loadRes, err := a.load()
	if err != nil {
		return err
	}
	return a.Renderer.Plan(a.planReport(tool.Plan(loadRes, args), len(args) > 0))
}

func (a *App) planReport(plan tool.PlanResult, filtered bool) PlanReport {
	wouldUpdate := make([]PlanItem, 0, len(plan.ToUpdate))
	for _, t := range plan.ToUpdate {
		wouldUpdate = append(wouldUpdate, PlanItem{
			Name:          t.Name(),
			PackagePath:   t.PackagePath(),
			InstallTarget: t.InstallTarget(),
			Command:       tool.InstallCommand(t.InstallTarget()),
		})
	}

	skipped := make([]SkippedItem, 0, len(plan.Skipped)+len(plan.Invalid))
	for _, t := range plan.Skipped {
		skipped = append(skipped, SkippedItem{Name: t.Name(), Path: t.Path(), Reason: SkipReasonLocal})
	}
	if !filtered {
		for _, inv := range plan.Invalid {
			skipped = append(skipped, SkippedItem{
				Name:   filepath.Base(inv.Path),
				Path:   inv.Path,
				Reason: SkipReasonInvalid,
				Error:  inv.Message(),
			})
		}
	}

	report := PlanReport{
		Envelope:    newEnvelope(OperationCheck, a.Context()),
		WouldUpdate: wouldUpdate,
		Skipped:     skipped,
		Summary:     PlanSummary{WouldUpdate: len(wouldUpdate), Skipped: len(skipped)},
	}
	report.Success = true
	return report
}

func (a *App) RunUpdate(ctx context.Context, args []string) error {
	loadRes, err := a.load()
	if err != nil {
		return err
	}

	var onOutdated func(tool.OutdatedEvent)
	if sink, ok := a.Renderer.(OutdatedSink); ok {
		onOutdated = sink.OnOutdated
	}
	var onProgress func(tool.Progress)
	if sink, ok := a.Renderer.(ProgressSink); ok {
		onProgress = sink.OnProgress
	}

	set := tool.ResolveUpdateCandidatesStream(ctx, loadRes.Tools, args, a.Runner, onOutdated)
	results, duration, diagnostics := tool.UpdateCandidates(ctx, set.Candidates, a.Runner, onProgress)
	return a.Renderer.Update(a.updateReport(results, loadRes, set, duration, diagnostics, len(args) > 0))
}

func (a *App) updateReport(results []tool.ToolUpdateResult, loadRes tool.LoadResult, set tool.CandidateSet, duration time.Duration, diagnostics []tool.Diagnostic, filtered bool) UpdateReport {
	resolved := make(map[string]string, len(set.Candidates))
	for _, c := range set.Candidates {
		resolved[c.Tool.Name()] = c.Version
	}

	updated := make([]UpdatedTool, 0, len(results))
	failed := make([]ToolFailure, 0, len(results)+len(set.Failed))
	for _, res := range results {
		if res.Success {
			updated = append(updated, UpdatedTool{
				Name:        res.Tool.Name(),
				PackagePath: res.Tool.PackagePath(),
				ModulePath:  res.Tool.ModulePath(),
				Previous:    res.Tool.Version(),
				Resolved:    resolved[res.Tool.Name()],
				Output:      len(res.Notes) > 0,
			})
			continue
		}
		errStr := "install failed"
		if res.Error != nil {
			errStr = res.Error.Error()
		}
		failed = append(failed, ToolFailure{Name: res.Tool.Name(), Error: errStr})
	}

	upToDate := make([]ToolRef, 0, len(set.UpToDate))
	for _, t := range set.UpToDate {
		upToDate = append(upToDate, ToolRef{Name: t.Name(), Version: t.Version()})
	}

	skipped := a.skippedItems(loadRes, set.Skipped, !filtered)

	for _, r := range set.Failed {
		failed = append(failed, ToolFailure{Name: r.Tool.Name(), Error: r.Error.Error()})
		diagnostics = append(diagnostics, tool.Diagnostic{
			ToolName: r.Tool.Name(),
			Category: "Outdated",
			Message:  r.Error.Error(),
		})
	}

	diags := make([]Diagnostic, 0, len(diagnostics))
	for _, d := range diagnostics {
		diags = append(diags, Diagnostic{Tool: d.ToolName, Category: d.Category, Message: d.Message})
	}

	report := UpdateReport{
		Envelope:    newEnvelope(OperationUpdate, a.Context()),
		Updated:     updated,
		UpToDate:    upToDate,
		Skipped:     skipped,
		Failed:      failed,
		Diagnostics: diags,
		DurationMS:  duration.Milliseconds(),
		Summary: UpdateSummary{
			Updated:  len(updated),
			UpToDate: len(upToDate),
			Skipped:  len(skipped),
			Failed:   len(failed),
		},
	}
	report.Success = report.Err() == nil
	return report
}

// skippedItems composes the shared skipped list: selected but ineligible tools
// first (local development builds), then invalid binaries by filesystem path.
func (a *App) skippedItems(loadRes tool.LoadResult, selected []tool.Tool, includeInvalid bool) []SkippedItem {
	items := make([]SkippedItem, 0, len(selected)+len(loadRes.Invalid))
	for _, t := range selected {
		items = append(items, SkippedItem{Name: t.Name(), Path: t.Path(), Reason: SkipReasonLocal})
	}
	if includeInvalid {
		for _, inv := range loadRes.Invalid {
			items = append(items, SkippedItem{
				Name:   filepath.Base(inv.Path),
				Path:   inv.Path,
				Reason: SkipReasonInvalid,
				Error:  inv.Message(),
			})
		}
	}
	return items
}
