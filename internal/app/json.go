package app

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
)

// JSONRenderer emits machine-readable JSON. It is an output renderer, not an
// operation. Arrays are always initialized (never null), ordering is
// deterministic, and human formatting never affects the JSON shape.
type JSONRenderer struct{}

func (JSONRenderer) Header(Context) error { return nil }

func (JSONRenderer) Inventory(report InventoryReport) error {
	if report.Entries == nil {
		report.Entries = []InventoryEntry{}
	}
	if err := emitJSON(report); err != nil {
		return err
	}
	return report.Err()
}

func (JSONRenderer) Plan(report PlanReport) error {
	if report.WouldUpdate == nil {
		report.WouldUpdate = []PlanItem{}
	}
	if report.Skipped == nil {
		report.Skipped = []SkippedItem{}
	}
	return emitJSON(report)
}

func (JSONRenderer) Outdated(report OutdatedReport) error {
	if report.Results == nil {
		report.Results = []OutdatedItemReport{}
	}
	if report.Skipped == nil {
		report.Skipped = []SkippedItem{}
	}
	if err := emitJSON(report); err != nil {
		return err
	}
	return report.Err()
}

func (JSONRenderer) Update(report UpdateReport) error {
	if report.Updated == nil {
		report.Updated = []UpdatedTool{}
	}
	if report.UpToDate == nil {
		report.UpToDate = []ToolRef{}
	}
	if report.Skipped == nil {
		report.Skipped = []SkippedItem{}
	}
	if report.Failed == nil {
		report.Failed = []ToolFailure{}
	}
	if err := emitJSON(report); err != nil {
		return err
	}
	return report.Err()
}

func (JSONRenderer) Info(report InfoReport) error {
	if report.Tools == nil {
		report.Tools = []ToolReport{}
	}
	if report.Missing == nil {
		report.Missing = []ToolFailure{}
	}
	if err := emitJSON(report); err != nil {
		return err
	}
	return report.Err()
}

// emitJSON writes one indented JSON document followed by a newline. The
// jsontext encoder streams directly to stdout, so the document is never
// copied into an intermediate string.
func emitJSON(v any) error {
	enc := jsontext.NewEncoder(os.Stdout, jsontext.WithIndent("  "))
	if err := json.MarshalEncode(enc, v); err != nil {
		return fmt.Errorf("failed to encode JSON output: %w", err)
	}
	if _, err := fmt.Fprintln(os.Stdout); err != nil {
		return fmt.Errorf("failed to write JSON output: %w", err)
	}
	return nil
}
