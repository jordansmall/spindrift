package doctor

import (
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
		if errors.Is(res.Err, backendkit.ErrUnsupported) {
			r.Unsupported("%s (%s)", res.Check.Name, UnsupportedReason(res.Err))
			continue
		}
		if errors.Is(res.Err, ErrPending) {
			msg := strings.TrimSuffix(res.Err.Error(), ": "+ErrPending.Error())
			r.Pending("%s: %s", res.Check.Name, msg)
			r.remedyLine(res.Check.Remedy, msg)
			continue
		}
		// An indeterminate probe demotes the row's tier for rendering
		// only; the Check's own Tier is left alone.
		tier := res.Check.Tier
		msg := res.Err.Error()
		if errors.Is(res.Err, ErrDegraded) {
			tier = Advisory
			// Strips the sentinel only where every call site puts it:
			// wrapped last in the chain.
			msg = strings.TrimSuffix(msg, ": "+ErrDegraded.Error())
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
