package doctor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"spindrift.dev/launcher/internal/backendkit"
)

// Reporter owns every line doctor writes to its report stream: a success
// row, a finding keyed on Tier, or a passthrough line. verbose drives the
// quiet/verbose split (issue #3777); doctor.go's quiet-only recap reads it
// directly.
type Reporter struct {
	w       io.Writer
	verbose bool
}

// NewReporter returns a Reporter that writes to w. verbose false suppresses
// Success rows and Advisory-tier Finding rows (issue #3777).
func NewReporter(w io.Writer, verbose bool) *Reporter {
	return &Reporter{w: w, verbose: verbose}
}

// NewDiscardReporter returns a Reporter that drops every row it is handed.
func NewDiscardReporter() *Reporter {
	return NewReporter(io.Discard, false)
}

// AdvisoryWriter returns the writer for a sub-component (e.g. a launch gate's
// Check) that writes raw operator-facing prose, so that prose obeys the same
// quiet gate as an advisory: row (issue #3777).
func (r *Reporter) AdvisoryWriter() io.Writer {
	if r.verbose {
		return r.w
	}
	return io.Discard
}

// visible reports whether a row at Tier t should print: Required always,
// Advisory only under --verbose.
func (r *Reporter) visible(t Tier) bool {
	return t == Required || r.verbose
}

// Success writes an "ok: " row, followed by a newline. Suppressed unless
// verbose (issue #3777): a passing check has nothing for a quiet run to act
// on.
func (r *Reporter) Success(format string, a ...any) {
	if !r.verbose {
		return
	}
	line := fmt.Sprintf(format, a...)
	fmt.Fprint(r.w, "ok: "+line+"\n")
}

// Finding writes a "MISSING: " (Required) or "advisory: " (Advisory) row,
// followed by a newline. The prefix is keyed on t, not on any Check's own
// Tier, so a caller demoting a row (e.g. for ErrDegraded) passes the demoted
// tier. Advisory is suppressed unless verbose (issue #3777).
func (r *Reporter) Finding(t Tier, format string, a ...any) {
	if !r.visible(t) {
		return
	}
	line := fmt.Sprintf(format, a...)
	fmt.Fprint(r.w, rowPrefix(t)+": "+line+"\n")
}

// Unsupported writes an "unsupported: " row naming a check the backend's
// Connector cannot serve. It is not a failure, so it carries no remedy, but a
// quiet run still prints it: a check that never ran must not read as a clean
// report.
func (r *Reporter) Unsupported(format string, a ...any) {
	fmt.Fprint(r.w, "unsupported: "+fmt.Sprintf(format, a...)+"\n")
}

// Pending writes a "pending: " row naming a deferred gap the operator fills in
// later. It is not a failure, but a quiet run still prints it; Results follows
// it with the remedy line.
func (r *Reporter) Pending(format string, a ...any) {
	fmt.Fprint(r.w, "pending: "+fmt.Sprintf(format, a...)+"\n")
}

// remedyLine writes a finding's indented "  remedy: <remedy>" line, or
// nothing when remedySuffix reports the remedy repeats the error text. It
// ignores verbose: Results gates it on the row's visibility, except for a
// pending row, which always shows.
func (r *Reporter) remedyLine(remedy, msg string) {
	if suffix := remedySuffix(remedy, msg); suffix != "" {
		fmt.Fprint(r.w, remedyLinePrefix+suffix+"\n")
	}
}

// Passthrough writes text verbatim, with no prefix and no added newline, for
// lines that are neither a success row nor a finding (e.g. the create-label
// prompt).
func (r *Reporter) Passthrough(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Fprint(r.w, line)
}

// rowPrefix returns the status-line prefix for a Tier. doctor.go's quiet-mode
// recap shares it so its rows match real advisory rows.
func rowPrefix(t Tier) string {
	if t == Advisory {
		return "advisory"
	}
	return "MISSING"
}

// Results reports one row per Result: an "ok: <name>" success row, or a
// status line keyed on r.Check.Tier plus a "  remedy: <remedy>" line on
// failure. An Err wrapping ErrDegraded prints as "advisory:" whatever the
// Check's own Tier, with the sentinel's text trimmed off; one wrapping
// backendkit.ErrUnsupported prints as "unsupported: <name> (<reason>)" with no
// remedy; one wrapping ErrPending prints as "pending: <name>: <msg>" with its
// remedy, even in a quiet run.
func (r *Reporter) Results(results []Result) {
	for _, res := range results {
		if res.Err == nil {
			if res.Check.SuccessMsg != nil {
				r.Success("%s", res.Check.SuccessMsg(res.Output))
				continue
			}
			r.Success("%s", res.Check.Name)
			continue
		}
		outcome, msg, tier := classify(res)
		switch outcome {
		case OutcomeUnsupported:
			r.Unsupported("%s (%s)", res.Check.Name, msg)
			continue
		case OutcomePending:
			r.Pending("%s: %s", res.Check.Name, msg)
			r.remedyLine(res.Check.Remedy, msg)
			continue
		}
		// visible gates both lines together: a suppressed row must not
		// leave its remedy printed underneath nothing (issue #3777).
		if !r.visible(tier) {
			continue
		}
		r.Finding(tier, "%s: %s", res.Check.Name, msg)
		r.remedyLine(res.Check.Remedy, msg)
	}
}

// UnsupportedReason is err's text without the trailing backendkit.ErrUnsupported sentinel,
// which every call site wraps last.
func UnsupportedReason(err error) string {
	return strings.TrimSuffix(err.Error(), ": "+backendkit.ErrUnsupported.Error())
}

// RuntimeResultVersion is the "v" of the document WriteRuntimeResult writes. A
// consumer pins it; bump it only on a rename, removal, type change, or changed
// meaning of an existing field, never on an added one.
const RuntimeResultVersion = 1

// Outcome is how a Result reads in the Runtime-only JSON document.
type Outcome string

// Row outcomes in the Runtime-only JSON document.
const (
	OutcomePass        Outcome = "pass"
	OutcomeFail        Outcome = "fail"
	OutcomeAdvisory    Outcome = "advisory"
	OutcomePending     Outcome = "pending"
	OutcomeUnsupported Outcome = "unsupported"
)

// RuntimeOutcomes lists every Outcome a RuntimeRow can carry.
func RuntimeOutcomes() []Outcome {
	return []Outcome{OutcomePass, OutcomeFail, OutcomeAdvisory, OutcomePending, OutcomeUnsupported}
}

// classify is the one place a failed Result is sorted, shared by
// Reporter.Results and RuntimeResultOf so the text and the JSON cannot drift.
// It returns the outcome, the error text with any sentinel trimmed (the reason,
// for an unsupported row), and the tier Results renders the row at: the
// Check's own Tier, demoted to Advisory by ErrDegraded. The outcome follows
// Blocking, not that tier. res.Err must be non-nil.
func classify(res Result) (Outcome, string, Tier) {
	msg := res.Err.Error()
	switch {
	case errors.Is(res.Err, backendkit.ErrUnsupported):
		return OutcomeUnsupported, UnsupportedReason(res.Err), res.Check.Tier
	case errors.Is(res.Err, ErrPending):
		return OutcomePending, strings.TrimSuffix(msg, ": "+ErrPending.Error()), res.Check.Tier
	case errors.Is(res.Err, ErrDegraded):
		// Strips the sentinel only where every call site puts it: wrapped
		// last in the chain.
		return OutcomeAdvisory, strings.TrimSuffix(msg, ": "+ErrDegraded.Error()), Advisory
	case Blocking(res):
		return OutcomeFail, msg, res.Check.Tier
	}
	return OutcomeAdvisory, msg, res.Check.Tier
}

// RuntimeRow is one Result in the Runtime-only JSON document. Every field is
// always present: Output and Remedy are "" when there is nothing to say.
type RuntimeRow struct {
	Name    string  `json:"name"`
	Outcome Outcome `json:"outcome"`
	Output  string  `json:"output"`
	Remedy  string  `json:"remedy"`
}

// RuntimeResult is the one JSON document `doctor --runtime-only` writes. Pass is
// true when no row is Blocking.
type RuntimeResult struct {
	V    int          `json:"v"`
	Pass bool         `json:"pass"`
	Rows []RuntimeRow `json:"rows"`
}

// RuntimeResultOf builds the document for results. Unlike Reporter.Results it
// lists every row whatever the verbosity. Output is the success line on a pass
// and the failure text on a failure; for an unsupported row it is the bare
// reason, without the name and parentheses Results wraps around it.
func RuntimeResultOf(results []Result) RuntimeResult {
	doc := RuntimeResult{V: RuntimeResultVersion, Pass: true, Rows: make([]RuntimeRow, 0, len(results))}
	for _, res := range results {
		row := RuntimeRow{Name: res.Check.Name, Outcome: OutcomePass}
		if res.Err == nil {
			if res.Check.SuccessMsg != nil {
				row.Output = res.Check.SuccessMsg(res.Output)
			}
		} else {
			var msg string
			row.Outcome, msg, _ = classify(res)
			row.Output = msg
			if row.Outcome != OutcomeUnsupported {
				row.Remedy = remedySuffix(res.Check.Remedy, msg)
			}
			if row.Outcome == OutcomeFail {
				doc.Pass = false
			}
		}
		doc.Rows = append(doc.Rows, row)
	}
	return doc
}

// WriteRuntimeResult writes doc as one JSON line.
func WriteRuntimeResult(w io.Writer, doc RuntimeResult) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(doc)
}
