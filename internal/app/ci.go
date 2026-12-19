package app

import "fmt"

// CIRenderer produces deterministic, machine-oriented terminal output: no ANSI,
// no Unicode, no progress renderer, no cursor movement. Output is stable,
// line-oriented, and reproducible across environments.
type CIRenderer struct {
	verbose bool
}

func (r CIRenderer) Header(ctx Context) error {
	fmt.Printf("gobin: %s\n", ctx.Gobin)
	if ctx.GoVersion != "" {
		fmt.Printf("go: %s\n", ctx.GoVersion)
	}
	fmt.Println()
	return nil
}

func (r CIRenderer) Inventory(report InventoryReport) error {
	for _, e := range report.Entries {
		note := e.Error
		if e.Path != "" && note != "" {
			note = e.Path + ": " + note
		}
		fmt.Printf("%-20s  %-16s  %-9s  %-24s  %-24s  %s\n",
			e.Name, display(e.Version), e.Status,
			display(e.PackagePath), display(e.ModulePath), note)
	}
	return report.Err()
}

func (r CIRenderer) Outdated(report OutdatedReport) error {
	for _, o := range report.Results {
		fmt.Printf("%-20s  current=%s latest=%s status=%s\n",
			o.Name, o.Current, display(o.Latest), o.Status)
		if o.Error != "" {
			fmt.Printf("error: %s: %s\n", o.Name, o.Error)
		}
	}
	for _, s := range report.Skipped {
		fmt.Printf("skip: %s reason=%s\n", s.Name, s.Reason)
	}
	fmt.Printf("summary managed-checked=%d outdated=%d up-to-date=%d failed=%d skipped=%d\n",
		report.Summary.ManagedChecked, report.Summary.Outdated, report.Summary.UpToDate,
		report.Summary.Failed, report.Summary.Skipped)
	return report.Err()
}

func (r CIRenderer) Plan(report PlanReport) error {
	for _, item := range report.WouldUpdate {
		if r.verbose {
			fmt.Printf("plan: %s package=%s target=%s command=%s\n",
				item.Name, item.PackagePath, item.InstallTarget, item.Command)
		} else {
			fmt.Printf("plan: %s\n", item.Name)
		}
	}
	for _, item := range report.Skipped {
		fmt.Printf("skip: %s reason=%s\n", item.Name, item.Reason)
	}
	return nil
}

func (r CIRenderer) Update(report UpdateReport) error {
	for _, u := range report.Updated {
		output := ""
		if u.Output {
			output = " output=true"
		}
		fmt.Printf("updated: %s previous=%s resolved=%s package=%s%s\n",
			u.Name, u.Previous, u.Resolved, u.PackagePath, output)
	}
	for _, ref := range report.UpToDate {
		fmt.Printf("up-to-date: %s version=%s\n", ref.Name, ref.Version)
	}
	for _, s := range report.Skipped {
		fmt.Printf("skip: %s reason=%s\n", s.Name, s.Reason)
	}
	for _, f := range report.Failed {
		if f.Error == "" {
			fmt.Printf("failed: %s\n", f.Name)
			continue
		}
		fmt.Printf("failed: %s error=%s\n", f.Name, f.Error)
	}
	for _, d := range report.Diagnostics {
		fmt.Printf("diagnostic: %s category=%s message=%s\n", d.Tool, d.Category, d.Message)
	}
	fmt.Printf("summary updated=%d up-to-date=%d skipped=%d failed=%d duration=%s\n",
		report.Summary.Updated, report.Summary.UpToDate, report.Summary.Skipped,
		report.Summary.Failed, formatDuration(report.Duration()))
	return report.Err()
}

func (r CIRenderer) Info(report InfoReport) error {
	for i, t := range report.Tools {
		if i > 0 {
			fmt.Println()
		}
		fmt.Printf("tool: %s\n", t.Name)
		fmt.Printf("package: %s\n", t.PackagePath)
		fmt.Printf("module: %s\n", t.ModulePath)
		fmt.Printf("version: %s\n", t.Version)
		fmt.Printf("go: %s\n", t.GoVersion)
		fmt.Printf("path: %s\n", t.Path)
		fmt.Printf("status: %s\n", t.Status)
		fmt.Printf("managed: %t\n", t.Managed)
		if t.Error != "" {
			fmt.Printf("error: %s\n", t.Error)
		}
	}
	return report.Err()
}
