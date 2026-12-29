package recovery

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/shutdown"
	"spindrift.dev/launcher/internal/terminate"
)

// Result is what taking a plan came to.
type Result int

const (
	// NotTaken means the plan went stale or was only a give-up; Reason says
	// which. Nothing was claimed.
	NotTaken Result = iota
	// Landed means the issue's work was relayed and its attempt record cleared.
	Landed
	// Parked means the landing failed and the issue went back to agent-failed
	// with its attempt recorded; Cause is the status note.
	Parked
	// Stopped means a stop or an abort won before a verdict was recorded.
	// Nothing was parked and the attempt record is untouched.
	Stopped
)

// Reason is why a plan was not taken.
type Reason int

const (
	// ReasonLockHeld means a live Dispatch took the issue's claim since planning.
	ReasonLockHeld Reason = iota
	// ReasonBackingOff means the attempt record, re-read under the lock, is
	// inside its wait; Outcome.Count is its count.
	ReasonBackingOff
	// ReasonGaveUp means the give-up comment was already posted.
	ReasonGaveUp
	// ReasonGiveUpAttempted means the plan owed a give-up comment and Take tried to
	// send it.
	// A post that failed leaves the record unposted for the next pass and is in
	// Warnings.
	ReasonGiveUpAttempted
	// ReasonNotFailed means the issue no longer wears agent-failed.
	ReasonNotFailed
	// ReasonAlreadyClaimed means the claim write lost to another actor.
	ReasonAlreadyClaimed
)

// Outcome is what Take did. On an error return Warnings are still meaningful;
// Result and Cause only when Result is Parked: the status line is owed even
// though the park write or a record save failed.
type Outcome struct {
	Result Result
	Reason Reason // NotTaken only
	Count  int    // ReasonBackingOff only
	// Cause is the full status note of a Parked outcome, set even when the park
	// write failed.
	Cause string
	// Signalled means a drain stop, or an abort that reclaimed nothing, arrived
	// after a Landed or Parked verdict was recorded: the caller exits as stopped.
	Signalled bool
	// Warnings are failures of side work (a comment, a record removal) and the
	// evidence-read errors carried from planning, which the caller logs; Take
	// never prints.
	Warnings []string
}

// Taker takes plans: it claims the issue and lands its work. Config's
// BranchPrefix, FailedLabel, MaxAttempts and BackoffUnit apply.
type Taker struct {
	Config    Config
	Pwd       string
	Tracker   forge.IssueTracker
	CodeForge forge.CodeForge
	Factory   *dispatch.Factory
	Settle    settle.MergeSettler
	// Terminated is the settler's registry, read to tell an abort that reclaimed
	// the issue from one that did not.
	Terminated *terminate.Registry
	// SettledLabels is the shutdown gate's settled set.
	SettledLabels []string
	// OnSettled reports an attempt that ends outside the settler's own latch (a
	// park, or a restore after a stop); a landing reports through the settler.
	OnSettled func(num string, v settle.Verdict, note string)
	// Stop and Abort are the caller's one signal install, so a signal that
	// fired during planning still wins.
	Stop, Abort <-chan struct{}
}

// Take takes a Failed plan whose verdict is Take or GiveUpPending. The plan
// was made without the issue's claim, so Take re-validates only what can have
// gone stale since: the claim lock, the attempt record and the issue still
// wearing agent-failed. Whether the issue is eligible is not re-derived; the
// plan's decision lands as made. A stop checkpoint ahead of every label move
// and Launch yields Stopped.
func (t Taker) Take(p Plan) (Outcome, error) {
	if p.Source != Failed || (p.Verdict != Take && p.Verdict != GiveUpPending) ||
		(p.decision.Action != settle.RecoverAdopt && p.decision.Action != settle.RecoverRelay) {
		return Outcome{}, fmt.Errorf("recover: #%s: plan (source %d, verdict %v) is not takeable", p.Num, p.Source, p.Verdict)
	}
	num := p.Num
	var out Outcome
	warn := func(format string, args ...any) { out.warnf(num, format, args...) }
	stopped := func() (Outcome, error) {
		out.Result = Stopped
		return out, nil
	}
	notTaken := func(r Reason) (Outcome, error) {
		out.Result, out.Reason = NotTaken, r
		return out, nil
	}

	// Read before the gate is built, but a fetch failure is only acted on after
	// the first checkpoint, so a pending stop still wins over it.
	fi, fetchErr := t.Tracker.Issue(num)
	gate := shutdown.NewGate(t.Stop, t.Abort, t.Tracker, t.CodeForge, t.Config.BranchPrefix, t.Factory.AsReaper(), t.Terminated, t.SettledLabels)
	gate.Watch()
	// Settle is idempotent, so the defer covers every early return. Registered
	// right after Watch so it runs after d.Close()'s defer (LIFO): the watcher
	// must outlive the Dispatch it might still reclaim through.
	defer gate.Settle()
	if !gate.Allowed(num) {
		return stopped()
	}
	if fetchErr != nil {
		return out, fmt.Errorf("issue %s: %w", num, fetchErr)
	}

	// A live Dispatch for this issue, in any process sharing pwd, holds this
	// claim from Run through Close, so recover must not settle it too.
	release, err := dispatch.ClaimIssue(t.Pwd, num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		return notTaken(ReasonLockHeld)
	}
	if err != nil {
		return out, fmt.Errorf("issue %s: claim: %w", num, err)
	}
	defer release()
	for _, w := range p.warnings {
		warn("%s", w)
	}
	if err := os.MkdirAll(dispatch.HostLogDirFor(t.Pwd), 0o755); err != nil {
		return out, fmt.Errorf("mkdir logs: %w", err)
	}

	bundleID, err := record.BundleID(t.Pwd, num)
	if err != nil {
		return out, fmt.Errorf("recover: identify bundle for #%s: %w", num, err)
	}
	rec := record.LoadAttempt(t.Pwd, num, bundleID)
	// Re-ruled under the claim lock: planning read the record without it, and a
	// concurrent recover may have spent an attempt or posted the give-up since.
	switch AttemptVerdict(rec, time.Now(), t.Config.MaxAttempts, t.Config.BackoffUnit) {
	case BackingOff:
		out.Count = rec.Count
		return notTaken(ReasonBackingOff)
	case GaveUp:
		return notTaken(ReasonGaveUp)
	case GiveUpPending:
		// Count reaches here unposted when the bound was lowered below it, or
		// when a park's comment failed.
		if err := t.giveUp(&rec, num); err != nil {
			warn("%v", err)
		}
		if rec.GaveUp {
			if err := rec.Save(); err != nil {
				return out, err
			}
		}
		return notTaken(ReasonGiveUpAttempted)
	}

	// Re-checked here, not only at the first checkpoint: a stop sent during the
	// reads above must win before the issue's label is touched.
	if !gate.Allowed(num) {
		return stopped()
	}
	// The list is a snapshot and the claim cannot refuse an issue a human moved
	// elsewhere, so re-list; Issue.Labels would miss a Failed held as a native
	// status (Jira). This narrows the race window rather than closing it.
	fresh, err := t.Tracker.ListIssues(forge.Failed)
	if err != nil {
		return out, fmt.Errorf("recover: re-list %s issues for #%s: %w", t.Config.FailedLabel, num, err)
	}
	if !slices.ContainsFunc(fresh, func(f forge.Issue) bool { return f.Number == num }) {
		return notTaken(ReasonNotFailed)
	}
	if err := t.Tracker.TransitionState(num, forge.Failed, forge.InProgress); err != nil {
		if errors.Is(err, forge.ErrAlreadyClaimed) {
			return notTaken(ReasonAlreadyClaimed)
		}
		return out, fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	report.Box(dispatchkey.Issue(num), report.PhaseRecover, "", "")

	var d *dispatch.Dispatch
	defer func() {
		if d != nil {
			d.Close()
		}
	}()
	// New arms this issue's kill latch, so it must run under Gate's own lock and
	// before the in-flight registration, or a concurrent abort could snapshot the
	// in-flight set without it.
	if !gate.Launch(num, func() { d = t.Factory.New(num, fi.Title) }) {
		// A stop arrived after the claim above: put the label back so the issue
		// is not stranded agent-in-progress with no run.
		v, note, restoreErr := settle.Transition(t.Tracker, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonStopped), "stopped before the bundle relay")
		// Reported even if the restore failed.
		t.settled(num, v, note)
		if restoreErr != nil {
			return out, fmt.Errorf("recover: restore #%s to %s: %w", num, t.Config.FailedLabel, restoreErr)
		}
		return stopped()
	}
	// This Dispatch never calls Run, so EnsureRunLineage gives it Run's
	// quarantine-prior-run-logs guarantee.
	if err := d.EnsureRunLineage(); err != nil {
		warn("ensure run lineage: %v", err)
	}
	_, landErr := t.Settle.LandRecover(d, p.decision)
	// Leave must run before Settle's final abort re-check, or a signal landing
	// the instant after settling finishes would still find this issue in-flight
	// and reclaim it right back to Dispatchable.
	gate.Leave(num)
	gate.Settle()
	// An abort that reclaimed this issue abandoned the settle and wins over its
	// verdict. An abort that reclaimed nothing is handled like a drain stop: the
	// verdict is recorded first, so a failed settle is not stranded on
	// in-progress.
	if gate.Aborted() && t.Terminated.Marked(num, settle.RecoverGen) {
		return stopped()
	}

	if landErr == nil {
		out.Result = Landed
		if err := removeAttempt(t.Pwd, num); err != nil {
			warn("remove recover attempts: %v", err)
		}
		if err := record.ClearRelease(t.Pwd, num); err != nil {
			warn("could not clear release record: %v", err)
		}
	} else {
		// Nothing relayed is not a failure cause: the record keeps none.
		cause := landErr
		if errors.Is(landErr, settle.ErrNothingRelayed) {
			cause = nil
		}
		out.Result = Parked
		if err := t.park(rec, num, cause, &out); err != nil {
			return out, err
		}
	}
	out.Signalled = gate.Signalled()
	return out, nil
}

func (t Taker) settled(num string, v settle.Verdict, note string) {
	if t.OnSettled != nil {
		t.OnSettled(num, v, note)
	}
}

// park records a failed landing and puts the issue back on agent-failed: bump
// the attempt record, try the tracker write, and restore the prior record if the
// write failed, so a failed park costs no attempt. It sets out.Cause before the
// write, so a failed park still carries its status note. The give-up comment
// follows only a landed park, once Count reaches the bound or a retry cannot
// help (a Workflows permission refusal); earlier failures stay silent and retry
// after a backoff.
func (t Taker) park(prior record.Record, num string, cause error, out *Outcome) error {
	note := "queue recover could not land the outbox bundle"
	rec := prior
	if cause != nil {
		rec.LastError = NormalizeCause(cause.Error())
		note += ": " + rec.LastError
	}
	rec.Count++
	rec.Last = time.Now()
	workflowDenied := errors.Is(cause, forge.ErrWorkflowPermissionDenied)
	if cause != nil {
		rec.WorkflowPermissionDenied = workflowDenied
	}
	// Saved before the write, not after: without the record a crash between the
	// two would retry with no backoff and no bound.
	saveErr := rec.Save()
	out.Cause = note
	v, settledNote, err := settle.Transition(t.Tracker, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonRelayFailed), note)
	// Emitted here, not through the settler's latch: a landing that returns
	// false never reaches a terminal transition there, so nothing else reports
	// this attempt's end.
	t.settled(num, v, settledNote)
	if err != nil {
		if rerr := restoreAttempt(t.Pwd, num, prior); rerr != nil {
			out.warnf(num, "could not restore attempt record: %v", rerr)
		}
		return errors.Join(fmt.Errorf("recover: park #%s on %s: %w", num, t.Config.FailedLabel, err), saveErr)
	}
	if rec.Count >= t.Config.MaxAttempts || workflowDenied {
		if gerr := t.giveUp(&rec, num); gerr != nil {
			out.warnf(num, "%v", gerr)
		}
		if rec.GaveUp {
			saveErr = errors.Join(saveErr, rec.Save())
		}
	}
	return saveErr
}

// restoreAttempt puts back prior, or no file when it had none, so a failed
// first park leaves no zero-count record.
func restoreAttempt(pwd, num string, prior record.Record) error {
	if prior.Count > 0 {
		return prior.Save()
	}
	return removeAttempt(pwd, num)
}

// removeAttempt deletes num's attempt record; a missing file is not an error.
func removeAttempt(pwd, num string) error {
	if err := os.Remove(record.AttemptPath(pwd, num)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// warnf appends a warning for issue num.
func (o *Outcome) warnf(num, format string, args ...any) {
	o.Warnings = append(o.Warnings, fmt.Sprintf("#%s: "+format, append([]any{num}, args...)...))
}

// giveUp posts the give-up comment and sets r.GaveUp. A failed post leaves
// GaveUp false, so a later pass retries; the caller saves. A record flagged
// WorkflowPermissionDenied swaps the attempt-count body for the cause and
// remedy: more attempts cannot help.
func (t Taker) giveUp(r *record.Record, num string) error {
	var body string
	if r.WorkflowPermissionDenied {
		body = "Auto-recover gave up on this issue: the outbox bundle relay was refused because " + forge.WorkflowPermissionRemedy(num)
	} else {
		why := ": the outbox bundle relay or draft PR creation kept failing"
		if r.LastError != "" {
			why = "; the last one failed with: " + r.LastError
		}
		body = fmt.Sprintf("Auto-recover gave up on this issue after %d attempts%s. It will not retry this bundle again; fix the cause, then run `spindrift recover %s`.", r.Count, why, num)
	}
	if err := t.Tracker.Comment(num, body); err != nil {
		return fmt.Errorf("comment: %w", err)
	}
	r.GaveUp = true
	return nil
}

// maxCauseBytes bounds a stored cause: it lands verbatim in a public issue
// comment and a one-line status note.
const maxCauseBytes = 500

// NormalizeCause collapses s to one line and caps it at maxCauseBytes without
// cutting a rune.
func NormalizeCause(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxCauseBytes {
		return s
	}
	cut := maxCauseBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
