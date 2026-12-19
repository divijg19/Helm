package app

import (
	"fmt"
	"os"
)

// QuietRenderer suppresses discovery context, progress, and section headings.
// The operation rows and one summary line remain: they are the requested data,
// not chatter.
type QuietRenderer struct{}

func (QuietRenderer) Header(Context) error { return nil }

func (QuietRenderer) Inventory(report InventoryReport) error {
	return quietTerminal().Inventory(report)
}

func (QuietRenderer) Plan(report PlanReport) error {
	return quietTerminal().Plan(report)
}

func (QuietRenderer) Outdated(report OutdatedReport) error {
	return quietTerminal().Outdated(report)
}

func (QuietRenderer) Update(report UpdateReport) error {
	fmt.Printf("updated %d · up-to-date %d · skipped %d · failed %d · %s\n",
		report.Summary.Updated, report.Summary.UpToDate,
		report.Summary.Skipped, report.Summary.Failed,
		formatDuration(report.Duration()))
	for _, d := range report.Diagnostics {
		fmt.Fprintf(os.Stderr, "diagnostic: %s: %s\n", d.Tool, d.Message)
	}
	for _, f := range report.Failed {
		if f.Error == "" {
			fmt.Fprintf(os.Stderr, "failed: %s\n", f.Name)
			continue
		}
		fmt.Fprintf(os.Stderr, "failed: %s: %s\n", f.Name, f.Error)
	}
	return report.Err()
}

func (QuietRenderer) Info(report InfoReport) error {
	return quietTerminal().Info(report)
}

func quietTerminal() *TerminalRenderer {
	return &TerminalRenderer{}
}
