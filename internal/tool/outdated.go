package tool

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

type OutdatedResult struct {
	Tool     Tool
	Current  string
	Latest   string
	Outdated bool
	Error    error
}

// OutdatedEvent is one completed outdated check in completion order. Total is
// the number of managed tools checked; Done counts completions.
type OutdatedEvent struct {
	Done   int
	Total  int
	Result OutdatedResult
}

type goListModule struct {
	Path      string   `json:"Path"`
	Version   string   `json:"Version"`
	Retracted []string `json:"Retracted"`
}

func isPseudoVersion(v string) bool {
	return module.IsPseudoVersion(v)
}

func pseudoVersionBase(v string) string {
	base, err := module.PseudoVersionBase(v)
	if err != nil {
		return v
	}
	return base
}

func isRetracted(version string, retracted []string) bool {
	for _, r := range retracted {
		if r == version {
			return true
		}
		if strings.HasPrefix(r, "[") && strings.HasSuffix(r, "]") {
			parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(r, "["), "]"), ",")
			if len(parts) == 2 {
				low := strings.TrimSpace(parts[0])
				high := strings.TrimSpace(parts[1])
				if semver.IsValid(low) && semver.IsValid(high) && semver.IsValid(version) {
					if semver.Compare(version, low) >= 0 && semver.Compare(version, high) <= 0 {
						return true
					}
				}
			}
		}
	}
	return false
}

// defaultOutdatedConcurrency is the bounded worker count used by CheckOutdated.
//
// Controlled local measurements showed that unbounded concurrency
// increases shared module-cache pressure with diminishing returns, while a
// small bound around 4 materially reduced wall time for realistic tool
// counts. This is an internal execution default, not a user-facing contract.
const defaultOutdatedConcurrency = 4

// CheckOutdated reports which installed, updatable tools have newer upstream
// releases. Independent checks execute with bounded concurrency; the returned
// slice preserves the original discovered tool ordering of the input.
//
// Tools that cannot be updated (local/devel) produce no result, exactly as in
// the sequential contract. Per-tool failures remain attached to their tool.
func CheckOutdated(ctx context.Context, tools []Tool, runner Runner) []OutdatedResult {
	return CheckOutdatedStream(ctx, tools, runner, nil)
}

// CheckOutdatedStream is CheckOutdated with a completion callback. Events are
// serialized: onResult is never called concurrently, and the returned slice is
// still in input order. A nil callback preserves CheckOutdated exactly.
func CheckOutdatedStream(ctx context.Context, tools []Tool, runner Runner, onResult func(OutdatedEvent)) []OutdatedResult {
	return checkOutdatedConcurrencyStream(ctx, tools, runner, defaultOutdatedConcurrency, onResult)
}

// checkOutdatedConcurrency is the internal execution primitive behind
// CheckOutdated. It is separated so tests can exercise a specific worker count
// (including 1, the sequential baseline) without changing the public API.
func checkOutdatedConcurrency(ctx context.Context, tools []Tool, runner Runner, concurrency int) []OutdatedResult {
	return checkOutdatedConcurrencyStream(ctx, tools, runner, concurrency, nil)
}

func checkOutdatedConcurrencyStream(ctx context.Context, tools []Tool, runner Runner, concurrency int, onResult func(OutdatedEvent)) []OutdatedResult {
	if runner == nil {
		runner = DefaultRunner{}
	}

	// Record the positions of updatable tools, preserving input order. Results
	// are written back into these slots so the returned order is identical to
	// the sequential contract regardless of worker completion order.
	work := make([]int, 0, len(tools))
	for i, t := range tools {
		if t.CanUpdate() {
			work = append(work, i)
		}
	}

	results := make([]OutdatedResult, len(work))
	n := len(work)
	if n == 0 {
		return results
	}

	// Serialize the callback: workers finish concurrently, renderers do not.
	var mu sync.Mutex
	done := 0
	emit := func(res OutdatedResult) {
		if onResult == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		done++
		onResult(OutdatedEvent{Done: done, Total: n, Result: res})
	}

	// If the context is already cancelled, do not launch workers. Each updatable
	// tool receives the cancellation error, preserving the per-tool contract and
	// avoiding unnecessary goroutine/process spawning.
	if ctx.Err() != nil {
		for i, toolIdx := range work {
			t := tools[toolIdx]
			res := OutdatedResult{
				Tool:    t,
				Current: t.Version(),
				Error:   ctx.Err(),
			}
			results[i] = res
			emit(res)
		}
		return results
	}

	if concurrency > n {
		concurrency = n
	}
	if concurrency < 1 {
		concurrency = 1
	}

	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for workIdx := range jobs {
				toolIdx := work[workIdx]
				res := checkToolOutdated(ctx, tools[toolIdx], runner)
				results[workIdx] = res
				emit(res)
			}
		}()
	}

	for workIdx := range work {
		jobs <- workIdx
	}
	close(jobs)
	wg.Wait()

	return results
}

// checkToolOutdated performs the outdated check for a single tool. It contains
// the exact sequential logic formerly inline in CheckOutdated so that concurrent
// and sequential execution share identical behavior.
func checkToolOutdated(ctx context.Context, t Tool, runner Runner) OutdatedResult {
	modPath := t.ModulePath()
	if modPath == "" {
		modPath = t.PackagePath()
	}

	output, err := runner.Run(ctx, Command{
		Name: "go",
		Args: []string{"list", "-m", "-json", modPath + "@latest"},
	})
	if err != nil {
		return OutdatedResult{
			Tool:    t,
			Current: t.Version(),
			Error:   err,
		}
	}

	var mod goListModule
	if err := json.Unmarshal([]byte(output), &mod); err != nil {
		return OutdatedResult{
			Tool:    t,
			Current: t.Version(),
			Error:   fmt.Errorf("failed to parse go list output: %w", err),
		}
	}

	latest := mod.Version
	current := t.Version()

	if latest == "" {
		return OutdatedResult{
			Tool:    t,
			Current: current,
			Error:   errors.New("unable to resolve latest version"),
		}
	}

	if isRetracted(latest, mod.Retracted) {
		return OutdatedResult{
			Tool:    t,
			Current: current,
			Latest:  latest,
			Error:   fmt.Errorf("latest version %s is retracted", latest),
		}
	}

	// Normalize versions for semver comparison (ensure leading 'v').
	// Only the current version is stripped of pseudo-version suffixes: an
	// installed pseudo-version newer than the latest tag must compare by
	// its base, or every check would needlessly reinstall it. The latest
	// version is compared as-is; under semver precedence a pseudo-version
	// sorts below its base tag, so a tagless-ahead upstream does not read
	// as outdated here. Whether tagless-ahead modules should update is an
	// open module-ordering question — do not change this asymmetry without
	// deciding that case deliberately.
	normCurrent := current
	if isPseudoVersion(normCurrent) {
		normCurrent = pseudoVersionBase(normCurrent)
	}
	if !strings.HasPrefix(normCurrent, "v") && semver.IsValid("v"+normCurrent) {
		normCurrent = "v" + normCurrent
	}
	normLatest := latest
	if !strings.HasPrefix(normLatest, "v") && semver.IsValid("v"+normLatest) {
		normLatest = "v" + normLatest
	}

	outdated := false
	if current != latest {
		if semver.IsValid(normCurrent) && semver.IsValid(normLatest) {
			outdated = semver.Compare(normLatest, normCurrent) > 0
		} else {
			// latest is known non-empty here: the empty case returned an error
			// above, so only the string inequality can differ.
			outdated = true
		}
	}

	return OutdatedResult{
		Tool:     t,
		Current:  current,
		Latest:   latest,
		Outdated: outdated,
	}
}
