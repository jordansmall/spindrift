package dispatch

import (
	"errors"
	"fmt"
	"os"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/signalwire"
	"spindrift.dev/launcher/internal/usage"
)

// Result is the payload behind a Disposition: the parsed outcome, and a
// best-effort transient Classification when the box wrote no outcome line.
type Result struct {
	// Comment is the decoded body of the box log's last nonce-verified
	// SPINDRIFT_COMMENT line (ADR 0032, issues #1692 and #1940). The nonce
	// separates a line the Box wrote from one an untrusted issue or comment
	// author echoed into the log.
	Comment string
	// CommentFound reports whether a nonce-verified SPINDRIFT_COMMENT line was
	// present.
	CommentFound bool

	// CommentRejected splits, by cause, the SPINDRIFT_COMMENT lines that
	// attempted the signal grammar but failed to verify; a prose mention of
	// the token or a one-field doc example does not count (issue #2089).
	// Callers settle-log a warning from it (issue #2976, split #3670).
	CommentRejected outcome.Rejections

	// PRIntent is the decoded "title\n\nbody" payload of the box log's last
	// nonce-verified SPINDRIFT_PR_INTENT line (issues #1919, #1938), how a
	// read-only Box hands settle its draft-PR title and body.
	PRIntent string
	// PRIntentFound reports whether a nonce-verified SPINDRIFT_PR_INTENT line
	// was present.
	PRIntentFound bool

	// PRIntentRejected splits, by cause, the SPINDRIFT_PR_INTENT lines that
	// attempted the signal grammar but failed to verify, on CommentRejected's
	// terms (issues #2089, #2976, split #3670).
	PRIntentRejected outcome.Rejections

	// Resolved is dispatch's single outcome.Resolve-seam result (issue #2268).
	Resolved outcome.Resolved

	// IssueIntents holds the decoded payload of every nonce-verified
	// SPINDRIFT_ISSUE_INTENT line, in encounter order (issue #2018): filing is
	// 1-to-many, unlike Comment and PRIntent's "last verifying line wins".
	IssueIntents []string
	// IssueIntentsFound reports whether at least one nonce-verified
	// SPINDRIFT_ISSUE_INTENT line was present.
	IssueIntentsFound bool

	// IssueIntentsRejected splits, by cause, the SPINDRIFT_ISSUE_INTENT lines
	// that attempted the signal grammar but failed to verify, on
	// CommentRejected's terms (issues #2089, #2976, split #3670).
	IssueIntentsRejected outcome.Rejections

	// ThreadDispositions is the Box's disposition on each PR review thread or
	// review summary, from whichever carrier BOX_SIGNAL_CARRIER selects: the
	// latest per target id, in first-arrival order. Under the log carrier only
	// nonce-verified, valid SPINDRIFT_THREAD_REPLY lines count.
	ThreadDispositions []signalwire.ThreadReply

	// ThreadDispositionsRejected splits, by cause, the SPINDRIFT_THREAD_REPLY
	// lines that attempted the signal grammar but failed to verify, on
	// CommentRejected's terms (issue #8154). Always zero under the socket
	// carrier.
	ThreadDispositionsRejected outcome.Rejections

	// FreshReviews is the dispatch-time PR review snapshot's fresh summaries
	// (ADR 0080). Settle answers a summary disposition only for one of these
	// and quotes it from here, so a stale or foreign review id is never
	// answered. Empty when the Dispatch read no review or none was fresh.
	FreshReviews []forge.Review

	// ParseErr is non-nil when the box's log held an unparseable
	// SPINDRIFT_OUTCOME line, as opposed to no line at all; Classification is
	// then not attempted.
	ParseErr error

	// Classification and ClassifyErr are populated only when Resolved.Found is
	// false and ParseErr is nil, to explain what the box did instead of
	// reporting an outcome.
	Classification driver.Classification
	ClassifyErr    error

	// KilledBySignal reports whether the box exited via an external kill signal
	// (SIGTERM/143 or SIGKILL/137) rather than a clean or driver-decided exit.
	// Populated only on a Terminal classification after a non-zero exit (issue
	// #2378); settle reads it as recoverable evidence alongside a bundle
	// sitting in the outbox.
	KilledBySignal bool

	// OOMKill is set only on a Failed result whose Box's final attempt failed
	// after the kernel OOM-killed at least one process in its cgroup.
	OOMKill *runner.OOMKill

	// Passes is the pass manifest the Box wrote to its outbox (issue #2983),
	// advisory only: Resolved's tier selection and settle never consult it.
	// Nil when the manifest is missing or malformed, never an error.
	Passes []passmanifest.Entry

	// Warnings holds the settle-scan warnings outcomeResult printed, each the
	// text PrintWarning wrote. The sidecar may prefix fix-pass entries with
	// "fix pass N: " (issue #3744).
	Warnings []string

	// Err is the error once() returned on a Terminal classification whose log
	// came back empty, meaning the box never launched (issue #3119), or the
	// last pre-dispatch failure once its retry cap ran out (issue #5444), or
	// an ErrLimitExhausted wrap once consecutive holds on a model-account
	// limit ran out (issue #8460). Nil for every other failed path: those
	// settled on a genuine outcome or already printed their own explanation.
	Err error
}

// ErrLimitExhausted is the sentinel behind the "limit-exhausted: <detail>"
// note, in the manner of the "budget-exhausted:" note.
var ErrLimitExhausted = errors.New("limit-exhausted")

// Disposition is what Run and Fix return: a Result payload tagged as skipped,
// failed or succeeded. It is opaque on purpose: Route is the only way to the
// payload and takes an arm for every kind, so omitting the skip arm is a
// compile error (an explicit nil is not). A caller that conflated a skip with
// a failure took the destructive failure path against a live run (issues
// #562, #3633, #3655, #3705).
//
// The skip contract: another run already holds this issue (its container or
// sandbox is live, or its claim is). A skip is a successful no-op: the caller
// must not transition the issue's dispatch state (the live run's in-progress
// claim stands), must not retry, and must not comment.
//
// Skip surfaces in three channels, and only the first is compiler-enforced:
//  1. Route's onSkip arm for Run and Fix, from runner.ErrAlreadyRunning in
//     dispatchWithRetry and ErrIssueClaimed in Run.
//  2. ResolveConflict's error return, which can be runner.ErrAlreadyRunning;
//     callers must errors.Is it ahead of their generic error arm (settle's
//     pr_lander.go does).
//  3. ErrIssueClaimed from a direct ClaimIssue caller, such as
//     recovery.Taker.takeNamed (issue #4364).
type Disposition struct {
	kind   dispositionKind
	result Result
}

type dispositionKind int

// dispositionFailed is the zero value so a zero Disposition routes to the
// failure arm, matching the pre-#3705 zero Result.
const (
	dispositionFailed dispositionKind = iota
	dispositionSucceeded
	dispositionSkipped
)

// Skipped reports that another run already holds this issue; see Disposition
// for what the caller must not do.
func Skipped() Disposition { return Disposition{kind: dispositionSkipped} }

// Failed wraps the Result of a dispatch whose final attempt did not exit zero
// (or never ran).
func Failed(r Result) Disposition { return Disposition{kind: dispositionFailed, result: r} }

// Succeeded wraps the Result of a dispatch whose final attempt exited zero, or
// settled on a genuine outcome the box printed before dying (issue #2075).
func Succeeded(r Result) Disposition { return Disposition{kind: dispositionSucceeded, result: r} }

// Route calls exactly one arm for d and returns its value. It is the only
// accessor for a Disposition's Result; see Disposition for the skip contract
// onSkip must honor.
func Route[T any](d Disposition, onSkip func() T, onFailure func(Result) T, onSuccess func(Result) T) T {
	switch d.kind {
	case dispositionSkipped:
		return onSkip()
	case dispositionSucceeded:
		return onSuccess(d.result)
	default:
		return onFailure(d.result)
	}
}

// ReportFailureReason prints r.Err, if set, on stderr next to the terse
// failure line a caller already printed. r.Err is set only for a box that
// never launched (issues #3119 and #5444) or a hold cap that ran out
// (ErrLimitExhausted, issue #8460), so this is a no-op elsewhere.
func (r Result) ReportFailureReason(num string) {
	if r.Err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: %v\n", num, r.Err)
	}
}

// FailureNote returns r.Err's text, or "" when unset: the same source
// ReportFailureReason prints, so the stderr line and the settled record's note
// cannot drift (issue #3627).
func (r Result) FailureNote() string {
	if r.Err == nil {
		return ""
	}
	return r.Err.Error()
}

// Dispatcher is the seam callers depend on so tests can inject a Fake instead
// of a real Dispatch.
type Dispatcher interface {
	// Run dispatches the initial box, retrying transient failures per Config.
	Run() Disposition

	// Fix dispatches a fix box for the 1-based pass number, forwarding
	// ciFailureSummary as CI_FAILURE_SUMMARY when non-empty. Subject to the
	// same retry policy as Run.
	Fix(pass int, ciFailureSummary string) Disposition

	// ResolveConflict dispatches a conflict-resolution box against pr. Not
	// retried: a short-lived rebase-conflict box never runs the main agent
	// prompt. Its error can be runner.ErrAlreadyRunning, a skip: see
	// Disposition.
	ResolveConflict(pr string) error

	// UsageReport returns the Markdown usage-summary comment body aggregated
	// across every attempt log: each pass (conflict-resolve included) and each
	// rotated-aside retry within a pass.
	UsageReport() string

	// CumulativeUsage sums every usage field across the same attempt logs
	// UsageReport aggregates; selfHealGate's budget gate (issue #2001) reads it.
	CumulativeUsage() usage.Usage

	// RecordID returns the Dispatch's Record ID, "" until one is minted.
	RecordID() string

	// LogPath returns the Dispatch's primary Pass log, the file its
	// dispatch_settled op is appended to.
	LogPath() string

	// Drivers returns the Driver set the Dispatch's Record is ingested through.
	Drivers() *driver.Set

	// RecordWarnings adds a batch of scan warnings to this Dispatch's sidecar
	// (issue #3744): the first call replaces an earlier run's file, later
	// calls (fix passes) append; no warnings at all clears it. Best-effort:
	// it never fails the settle.
	RecordWarnings(warnings []string)

	// Close evicts this issue's driver-cache entry and releases the claim
	// Run took (issue #4364).
	Close()
}

// PrintWarning writes one settle warning to stderr in the "    ?? #<n>: "
// form, the single source of that format for every settle warning (issue
// #3744).
func PrintWarning(number, w string) {
	fmt.Fprintf(os.Stderr, "    ?? #%s: %s\n", number, w)
}
