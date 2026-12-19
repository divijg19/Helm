package app

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/divijg19/Helm/internal/tool"
)

const (
	symCheck    = "✓"
	symFail     = "✗"
	symOutdated = "↑"
)

// stdoutIsTTY and stderrIsTTY are seams so live rendering can be tested
// without a terminal.
var (
	stdoutIsTTY = func() bool {
		info, err := os.Stdout.Stat()
		return err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	stderrIsTTY = func() bool {
		info, err := os.Stderr.Stat()
		return err == nil && info.Mode()&os.ModeCharDevice != 0
	}
)

// TerminalRenderer is the interactive view. Reports are written to stdout so
// redirection keeps a complete final document; install output streams on
// stderr. The outdated matrix redraws in place only when stdout is a TTY.
type TerminalRenderer struct {
	verbose bool
	// pending holds the progress header until its first output line or its
	// completion, so a silent install prints one line with the tick on it.
	pending string
	// liveNames records tools already shown by live progress, so a TTY final
	// report does not repeat them.
	liveNames map[string]bool
	// Outdated matrix state.
	outdatedActive   bool
	outdatedLive     bool
	outdatedRows     []outdatedRow
	outdatedIndex    map[string]int
	outdatedRendered int
	outdatedWidths   []int
}

type outdatedRow struct {
	name    string
	current string
	latest  string
	status  string
	note    string
}

func (r outdatedRow) cells(includeNote bool) []string {
	status := r.status
	if status == OutdatedStatusCurrent {
		status = symCheck
	}
	cells := []string{r.name, display(r.current), display(r.latest), status}
	if includeNote {
		cells = append(cells, r.note)
	}
	return cells
}

func (r *TerminalRenderer) Header(ctx Context) error {
	fmt.Printf("%-6s %s\n", "gobin:", ctx.Gobin)
	if ctx.GoVersion != "" {
		fmt.Printf("%-6s %s\n", "go:", ctx.GoVersion)
	}
	fmt.Println()
	return nil
}

func (r *TerminalRenderer) Inventory(report InventoryReport) error {
	if len(report.Entries) == 0 {
		fmt.Println("no tools found")
		return report.Err()
	}

	hasNote := false
	for _, e := range report.Entries {
		if e.Error != "" {
			hasNote = true
			break
		}
	}

	rows := make([][]string, 0, len(report.Entries))
	for _, e := range report.Entries {
		row := []string{
			display(e.Name), display(e.Version), e.Status,
			display(e.PackagePath), display(e.ModulePath),
		}
		if hasNote {
			row = append(row, e.Error)
		}
		rows = append(rows, row)
	}

	headers := []string{"NAME", "VERSION", "STATUS", "PACKAGE", "MODULE"}
	minimums := []int{4, 7, 6, 7, 6}
	if hasNote {
		headers = append(headers, "NOTE")
		minimums = append(minimums, 4)
	}
	printTable(headers, minimums, rows)
	return report.Err()
}

func (r *TerminalRenderer) Outdated(report OutdatedReport) error {
	if r.outdatedActive {
		// Reconcile the visible matrix with the authoritative report before
		// releasing it; the table on screen is then the final output.
		if r.outdatedLive {
			r.outdatedRows = r.reconcileOutdated(report)
			r.redrawOutdated()
			r.outdatedActive = false
			r.outdatedLive = false
			return report.Err()
		}
		r.outdatedActive = false
	}

	rows := outdatedRowsFromReport(report)
	if len(rows) == 0 {
		fmt.Println("no managed tools to check")
		return report.Err()
	}
	for _, line := range outdatedLines(rows) {
		fmt.Println(line)
	}
	return report.Err()
}

// StartOutdated seeds the live matrix. It is called before any check runs, so
// every tool is visible once with cells awaiting results.
func (r *TerminalRenderer) StartOutdated(seeds []OutdatedSeed) {
	r.outdatedActive = true
	r.outdatedLive = len(seeds) > 0 && stdoutIsTTY()
	r.outdatedRendered = 0
	r.outdatedRows = make([]outdatedRow, 0, len(seeds))
	r.outdatedIndex = make(map[string]int, len(seeds))
	for _, s := range seeds {
		latest, note := "…", ""
		if s.Status != OutdatedStatusChecking {
			latest, note = "-", s.Status
		}
		r.outdatedIndex[s.Name] = len(r.outdatedRows)
		r.outdatedRows = append(r.outdatedRows, outdatedRow{
			name:    s.Name,
			current: s.Current,
			latest:  latest,
			status:  s.Status,
			note:    note,
		})
	}
	if r.outdatedLive && maxLineWidth(outdatedLines(r.outdatedRows)) > liveWidth() {
		r.outdatedLive = false
	}
	if r.outdatedLive {
		r.redrawOutdated()
	}
}

func (r *TerminalRenderer) redrawOutdated() {
	headers, widths, cells := outdatedLayout(r.outdatedRows)
	lines := tableLinesWithWidths(headers, widths, cells)

	var b strings.Builder
	if r.outdatedRendered > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", r.outdatedRendered)
	}
	for _, line := range lines {
		b.WriteString("\x1b[2K")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if len(lines) < r.outdatedRendered {
		b.WriteString("\x1b[J")
	}
	fmt.Print(b.String())
	r.outdatedRendered = len(lines)
	r.outdatedWidths = widths
}

// redrawOutdatedRow rewrites one row in place. It is only used while the
// column widths are unchanged, so every other row keeps its alignment.
func (r *TerminalRenderer) redrawOutdatedRow(idx int) {
	headers, widths, cells := outdatedLayout(r.outdatedRows)
	if idx < 0 || idx >= len(cells) {
		r.redrawOutdated()
		return
	}
	line := tableLinesWithWidths(headers, widths, [][]string{cells[idx]})[1]

	up := r.outdatedRendered - (idx + 1)
	if up <= 0 {
		fmt.Printf("\x1b[2K%s\n", line)
		return
	}
	fmt.Printf("\x1b[%dA", up)
	fmt.Printf("\x1b[2K%s\n", line)
	if up > 1 {
		fmt.Printf("\x1b[%dB", up-1)
	}
}

// reconcileOutdated keeps the already-sorted live row order and only sorts
// names that were not present when the matrix started.
func (r *TerminalRenderer) reconcileOutdated(report OutdatedReport) []outdatedRow {
	fresh := outdatedRowsUnsorted(report)
	byName := make(map[string]outdatedRow, len(fresh))
	for _, row := range fresh {
		byName[row.name] = row
	}

	rows := make([]outdatedRow, 0, len(fresh))
	for _, seed := range r.outdatedRows {
		if row, ok := byName[seed.name]; ok {
			rows = append(rows, row)
			delete(byName, seed.name)
		}
	}
	if len(byName) > 0 {
		extras := make([]outdatedRow, 0, len(byName))
		for _, row := range byName {
			extras = append(extras, row)
		}
		slices.SortFunc(extras, func(a, b outdatedRow) int {
			return strings.Compare(a.name, b.name)
		})
		rows = append(rows, extras...)
	}
	return rows
}

func outdatedRowsFromReport(report OutdatedReport) []outdatedRow {
	rows := outdatedRowsUnsorted(report)
	slices.SortFunc(rows, func(a, b outdatedRow) int {
		return strings.Compare(a.name, b.name)
	})
	return rows
}

func outdatedRowsUnsorted(report OutdatedReport) []outdatedRow {
	rows := make([]outdatedRow, 0, len(report.Results)+len(report.Skipped))
	for _, o := range report.Results {
		rows = append(rows, outdatedRow{
			name:    o.Name,
			current: o.Current,
			latest:  o.Latest,
			status:  o.Status,
			note:    o.Error,
		})
	}
	for _, s := range report.Skipped {
		rows = append(rows, outdatedRow{
			name:   s.Name,
			latest: "-",
			status: OutdatedStatusSkipped,
			note:   s.Reason,
		})
	}
	return rows
}

func outdatedLines(rows []outdatedRow) []string {
	headers, widths, cells := outdatedLayout(rows)
	return tableLinesWithWidths(headers, widths, cells)
}

func outdatedLayout(rows []outdatedRow) (headers []string, widths []int, cells [][]string) {
	hasNote := false
	for _, row := range rows {
		if row.note != "" {
			hasNote = true
			break
		}
	}

	cells = make([][]string, 0, len(rows))
	for _, row := range rows {
		cells = append(cells, row.cells(hasNote))
	}
	headers = []string{"NAME", "CURRENT", "LATEST", "STATUS"}
	minimums := []int{4, 7, 6, 7}
	if hasNote {
		headers = append(headers, "NOTE")
		minimums = append(minimums, 4)
	}

	// Center the lone tick under the STATUS header; longer tokens stay left
	// aligned like every other column.
	widths = columnWidths(minimums, cells...)
	for i := range cells {
		if cells[i][3] == symCheck {
			cells[i][3] = center(cells[i][3], widths[3])
		}
	}

	// Keep the live matrix within one terminal line. The NOTE column is the
	// only unbounded one, so it absorbs the truncation.
	if hasNote {
		fixed := 2 * (len(widths) - 1)
		for _, w := range widths[:len(widths)-1] {
			fixed += w
		}
		if avail := liveWidth() - fixed; avail < widths[len(widths)-1] {
			if avail < 4 {
				avail = 4
			}
			widths[len(widths)-1] = avail
			for i := range cells {
				cells[i][len(cells[i])-1] = truncate(cells[i][len(cells[i])-1], avail)
			}
		}
	}

	return headers, widths, cells
}

const defaultLiveWidth = 100

func liveWidth() int {
	if v := os.Getenv("COLUMNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 40 {
			return n
		}
	}
	return defaultLiveWidth
}

func truncate(s string, width int) string {
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	if width <= 1 {
		return "…"
	}
	return string(runes[:width-1]) + "…"
}

func maxLineWidth(lines []string) int {
	max := 0
	for _, line := range lines {
		if n := utf8.RuneCountInString(line); n > max {
			max = n
		}
	}
	return max
}

func center(s string, width int) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	return strings.Repeat(" ", (width-n)/2) + s
}

func (r *TerminalRenderer) Info(report InfoReport) error {
	for i, t := range report.Tools {
		if i > 0 {
			fmt.Println()
		}
		fmt.Println(t.Name)
		infoRow("package", display(t.PackagePath))
		infoRow("module", display(t.ModulePath))
		infoRow("version", display(t.Version))
		infoRow("go", display(t.GoVersion))
		infoRow("location", display(t.Path))
		infoRow("status", t.Status)
		infoRow("managed", yesNo(t.Managed))
		if t.Error != "" {
			infoRow("error", t.Error)
		}
	}
	return report.Err()
}

func (r *TerminalRenderer) Plan(report PlanReport) error {
	if len(report.WouldUpdate) == 0 && len(report.Skipped) == 0 {
		fmt.Println("nothing to plan")
		return nil
	}

	// A single selected tool is its own report: no section headings or counts.
	if len(report.WouldUpdate) == 1 && len(report.Skipped) == 0 {
		item := report.WouldUpdate[0]
		fmt.Println(item.Name)
		if r.verbose {
			fmt.Printf("  package: %s\n", display(item.PackagePath))
		}
		fmt.Printf("  would update: %s\n", item.Command)
		return nil
	}
	if len(report.WouldUpdate) == 0 && len(report.Skipped) == 1 {
		item := report.Skipped[0]
		fmt.Println(item.Name)
		fmt.Printf("  %s\n", skipDescription(item.Reason))
		return nil
	}

	if len(report.WouldUpdate) > 0 {
		fmt.Println("UPDATE")
		for _, item := range report.WouldUpdate {
			if r.verbose {
				fmt.Printf("  %s  %s  %s\n", item.Name, display(item.PackagePath), item.Command)
			} else {
				fmt.Printf("  %s\n", item.Name)
			}
		}
	}
	if len(report.WouldUpdate) > 0 && len(report.Skipped) > 0 {
		fmt.Println()
	}
	if len(report.Skipped) > 0 {
		fmt.Println("SKIP")
		for _, item := range report.Skipped {
			fmt.Printf("  %s  %s\n", item.Name, item.Reason)
		}
	}
	return nil
}

func (r *TerminalRenderer) Update(report UpdateReport) error {
	// On a TTY, names already streamed live are not repeated in the final
	// report. Piped output keeps the complete report.
	live := stdoutIsTTY() && stderrIsTTY() && len(r.liveNames) > 0
	seen := func(name string) bool { return live && r.liveNames[name] }

	updated := make([]UpdatedTool, 0, len(report.Updated))
	for _, u := range report.Updated {
		if !seen(u.Name) {
			updated = append(updated, u)
		}
	}
	upToDate := make([]ToolRef, 0, len(report.UpToDate))
	for _, ref := range report.UpToDate {
		if !seen(ref.Name) {
			upToDate = append(upToDate, ref)
		}
	}
	failed := make([]ToolFailure, 0, len(report.Failed))
	for _, f := range report.Failed {
		if !seen(f.Name) {
			failed = append(failed, f)
		}
	}
	skipped := report.Skipped

	if !live && len(updated)+len(upToDate)+len(failed)+len(skipped) == 1 {
		switch {
		case len(updated) == 1:
			u := updated[0]
			fmt.Println(u.Name)
			if u.Previous != "" && u.Resolved != "" {
				fmt.Printf("  %s → %s\n", u.Previous, u.Resolved)
			}
		case len(upToDate) == 1:
			fmt.Printf("%s\n  up-to-date\n", upToDate[0].Name)
		case len(failed) == 1:
			fmt.Println(failed[0].Name)
			if failed[0].Error != "" {
				fmt.Printf("  failed: %s\n", failed[0].Error)
			}
		case len(skipped) == 1:
			fmt.Println(skipped[0].Name)
			fmt.Printf("  %s\n", skipDescription(skipped[0].Reason))
		}
		return report.Err()
	}

	printed := false
	if len(updated) > 0 {
		fmt.Println("UPDATED")
		for _, u := range updated {
			if u.Previous != "" && u.Resolved != "" {
				fmt.Printf("  %s (%s → %s)\n", u.Name, u.Previous, u.Resolved)
				continue
			}
			fmt.Printf("  %s\n", u.Name)
		}
		printed = true
	}
	if len(upToDate) > 0 {
		fmt.Println("UP-TO-DATE")
		for _, ref := range upToDate {
			fmt.Printf("  %s\n", ref.Name)
		}
		printed = true
	}
	if len(skipped) > 0 {
		fmt.Println("SKIPPED")
		for _, item := range skipped {
			fmt.Printf("  %s (%s)\n", item.Name, item.Reason)
		}
		printed = true
	}
	if len(failed) > 0 {
		fmt.Println("FAILED")
		for _, f := range failed {
			if f.Error == "" {
				fmt.Printf("  %s\n", f.Name)
				continue
			}
			fmt.Printf("  %s: %s\n", f.Name, f.Error)
		}
		printed = true
	}
	if printed {
		fmt.Println()
	}
	fmt.Printf(
		"updated %d · up-to-date %d · skipped %d · failed %d · %s\n",
		report.Summary.Updated, report.Summary.UpToDate,
		report.Summary.Skipped, report.Summary.Failed,
		formatDuration(report.Duration()),
	)
	return report.Err()
}

func skipDescription(reason string) string {
	switch reason {
	case SkipReasonLocal:
		return "local development binary; nothing to update"
	case SkipReasonInvalid:
		return "invalid binary; nothing to update"
	default:
		return reason
	}
}

// OnProgress streams install progress to stderr. The header is held until the
// first output line or completion, so a silent tool still prints one line:
//
//	[01/02] world  v1.2.0 → v1.3.0  ✓
func (r *TerminalRenderer) OnProgress(p tool.Progress) {
	switch p.Action {
	case "Start":
		r.markLive(p.Tool.Name())
		r.pending = progressHeader(p)
	case "Output":
		r.flushPending()
		fmt.Fprintf(os.Stderr, "  %s\n", p.Line)
	case "Complete":
		mark := symCheck
		if !p.Success {
			mark = symFail
		}
		if r.pending != "" {
			fmt.Fprintf(os.Stderr, "%s  %s\n", r.pending, mark)
			r.pending = ""
		} else {
			fmt.Fprintf(os.Stderr, "  %s\n", mark)
		}
		if !p.Success && p.Error != nil {
			fmt.Fprintf(os.Stderr, "  error: %v\n", p.Error)
		}
	}
}

func (r *TerminalRenderer) flushPending() {
	if r.pending == "" {
		return
	}
	fmt.Fprintln(os.Stderr, r.pending)
	r.pending = ""
}

// OnOutdated streams one completed outdated check to stderr in completion
// order. The final report remains in discovery order.
func (r *TerminalRenderer) OnOutdated(ev tool.OutdatedEvent) {
	res := ev.Result

	if r.outdatedActive {
		if !r.outdatedLive {
			return
		}
		idx, ok := r.outdatedIndex[res.Tool.Name()]
		if !ok {
			return
		}
		row := &r.outdatedRows[idx]
		row.latest = res.Latest
		row.note = ""
		switch {
		case res.Error != nil:
			row.status = OutdatedStatusFailed
			row.note = res.Error.Error()
		case res.Outdated:
			row.status = OutdatedStatusOutdated
		default:
			row.status = OutdatedStatusCurrent
		}
		_, widths, _ := outdatedLayout(r.outdatedRows)
		if slices.Equal(widths, r.outdatedWidths) {
			r.redrawOutdatedRow(idx)
		} else {
			r.redrawOutdated()
		}
		return
	}

	// Update resolution still streams as append-only stderr lines.
	r.markLive(res.Tool.Name())
	status := symCheck + " " + res.Current
	switch {
	case res.Error != nil:
		status = symFail + " " + res.Error.Error()
	case res.Outdated:
		status = symOutdated + " " + res.Current + " → " + res.Latest
	}
	fmt.Fprintf(os.Stderr, "%s %-18s %s\n", progressCounter(ev.Done, ev.Total), res.Tool.Name(), status)
}

func (r *TerminalRenderer) markLive(name string) {
	if r.liveNames == nil {
		r.liveNames = make(map[string]bool)
	}
	r.liveNames[name] = true
}

func progressHeader(p tool.Progress) string {
	transition := ""
	if p.Version != "" {
		transition = p.Tool.Version() + " → " + p.Version
	}
	return strings.TrimRight(fmt.Sprintf("%s %-18s %s", progressCounter(p.Current, p.Total), p.Tool.Name(), transition), " ")
}

// progressCounter keeps the row prefix the same width from the first item to
// the last, including two- and three-digit totals.
func progressCounter(current, total int) string {
	width := len(strconv.Itoa(total))
	if width < 2 {
		width = 2
	}
	return fmt.Sprintf("[%0*d/%0*d]", width, current, width, total)
}

func infoRow(label, value string) {
	fmt.Printf("  %-9s %s\n", label+":", value)
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func display(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// printTable renders a left-aligned table with two spaces between columns.
func printTable(headers []string, minimums []int, rows [][]string) {
	for _, line := range tableLines(headers, minimums, rows) {
		fmt.Println(line)
	}
}

func tableLines(headers []string, minimums []int, rows [][]string) []string {
	return tableLinesWithWidths(headers, columnWidths(minimums, rows...), rows)
}

func tableLinesWithWidths(headers []string, widths []int, rows [][]string) []string {
	lines := make([]string, 0, len(rows)+1)
	lines = append(lines, formatRow(widths, headers))
	for _, row := range rows {
		lines = append(lines, formatRow(widths, row))
	}
	return lines
}

func formatRow(widths []int, cells []string) string {
	var b strings.Builder
	for i, cell := range cells {
		if i > 0 {
			b.WriteString("  ")
		}
		b.WriteString(cell)
		if i >= len(cells)-1 || i >= len(widths) {
			continue
		}
		if pad := widths[i] - utf8.RuneCountInString(cell); pad > 0 {
			b.WriteString(strings.Repeat(" ", pad))
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// columnWidths returns the display width of each column: the maximum rune
// count across all rows, floored element-wise by minimums. East Asian wide
// runes are counted as one; no width dependency is pulled in for that edge.
func columnWidths(minimums []int, rows ...[]string) []int {
	widths := append([]int(nil), minimums...)
	for _, row := range rows {
		for i, cell := range row {
			// Extra cells cannot be formatted without a matching minimum;
			// ignoring them keeps a caller mistake from panicking.
			if i >= len(widths) {
				break
			}
			if n := utf8.RuneCountInString(cell); n > widths[i] {
				widths[i] = n
			}
		}
	}
	return widths
}

func formatDuration(d time.Duration) string {
	// Round first so 59.96s becomes 1m0.0s instead of 60.0s.
	d = d.Round(100 * time.Millisecond)
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d.Minutes())
	secs := d.Seconds() - float64(mins*60)
	return fmt.Sprintf("%dm%.1fs", mins, secs)
}
