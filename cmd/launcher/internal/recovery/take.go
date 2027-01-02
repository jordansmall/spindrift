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
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/retry"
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
	// Stopped means a stop or an abort won before a verdict was recorded, with
	// the attempt and release records untouched. Cause is set only when a Stranded
	// or Labeled take put the issue back on agent-failed as stopped: a status line
	// is owed.
	Stopped
	// Released means a stranded issue with nothing to salvage went back to
	// dispatchable with its release record bumped; Cause is the status note.
	Released
	// Declined means the landing missed on an issue that was already
	// agent-complete before the claim, and that state was restored; Cause is
	// the error recover declined on.
	Declined
	// Settled means the landing missed and the issue was no longer in progress
	// afterwards, so the take had nothing left to park.
	Settled
)

// Miss is why a landing missed, when a status line naming it is owed ahead of
// the Result's own.
type Miss int

const (
	// MissNone means the landing did not miss, or no line is owed.
	MissNone Miss = iota
	// MissUnreviewed means the run's review loop stopped before its land pass.
	MissUnreviewed
	// MissRelayFailed means the bundle relay or draft PR creation failed;
	// Outcome.MissErr is the error.
	MissRelayFailed
	// MissNoPR means nothing was relayed and no PR is open on the branch.
	MissNoPR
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
	// ReasonGiveUpAttempted means the plan owed a give-up comment and Take tried
	// to send it. A failed post leaves the record unposted for the next pass and
	// is in Warnings.
	ReasonGiveUpAttempted
	// ReasonNotFailed means the issue no longer wears agent-failed.
	ReasonNotFailed
	// ReasonAlreadyClaimed means the claim write lost to another actor.
	ReasonAlreadyClaimed
	// ReasonNotInProgress means the issue no longer wears agent-in-progress, as
	// re-listed under the claim lock.
	ReasonNotInProgress
)

// Outcome is what Take did. On an error return Warnings are still meaningful;
// Result and Cause only when a Failed take's Result is Parked: the status line
// is owed even though the park write or a record save failed. A Named take's
// miss is the error itself, with Miss set and no Result.
type Outcome struct {
	Result Result
	Reason Reason // NotTaken only
	Count  int    // ReasonBackingOff only
	// Cause is the status note of a Parked, Released, Stopped or Declined outcome.
	Cause string
	// Miss and MissErr name a missed landing, whose status line is owed before
	// the Result's own (Declined, Parked, Stopped or Settled).
	Miss    Miss
	MissErr error // MissRelayFailed only
	// PRURL is the open PR adopt resolved, for the Taker's own settled records; a
	// landing names its PR through the settler's latch instead.
	PRURL string
	// Signalled means a drain stop, or an abort that reclaimed nothing, arrived
	// after a Landed or Parked verdict was recorded: the caller exits as stopped.
	Signalled bool
	// Warnings are failures of side work (a comment, a record removal) and
	// planning's evidence-read errors, for the caller to log: Take never prints.
	Warnings []string
}

// Taker takes plans: it claims the issue and lands its work.
type Taker struct {
	Config    Config
	Pwd       string
	Tracker   forge.IssueTracker
	CodeForge forge.CodeForge
	Factory   *dispatch.Factory
	Settle    settle.MergeSettler
	// PriorClaim, when set, lets a Stranded take that missed restore an issue that
	// was already agent-complete before the claim instead of parking it.
	PriorClaim forge.PriorClaimStateReader
	// Terminated is the settler's registry, read to tell an abort that reclaimed
	// the issue from one that did not.
	Terminated *terminate.Registry
	// SettledLabels is the shutdown gate's settled set.
	SettledLabels []string
	// Unlabeler clears the trigger label and, for an issue already in progress,
	// the settled labels a claim would have stripped. A Labeled take needs it.
	Unlabeler forge.IssueUnlabeler
	// ClaimStrips is what a claim strips on its way to agent-in-progress
	// (forge.TransitionRemoveLabels, verdict labels included), for the
	// already-claimed case where the claim itself edits nothing.
	ClaimStrips []string
	// OnSettled reports an attempt that ends outside the settler's own latch (a
	// park, or a restore after a stop); a landing reports through the settler.
	OnSettled func(num string, v settle.Verdict, settled hostop.DispatchSettled)
	// Stop and Abort are the caller's one signal install, so a signal that
	// fired during planning still wins.
	Stop, Abort <-chan struct{}
}

// Take takes a Take plan from the Labeled, Stranded or Named source, or a
// Failed plan whose verdict is Take or GiveUpPending.
func (t Taker) Take(p Plan) (Outcome, error) {
	if p.Verdict == Take {
		switch p.Source {
		case Stranded:
			return t.takeStranded(p.Num)
		case Labeled:
			return t.takeLabeled(p.Num)
		case Named:
			return t.takeNamed(p.Num)
		}
	}
	return t.takeFailed(p)
}

// takeFailed takes a Failed plan. The plan was made without the issue's claim,
// so it re-validates only what can have gone stale since (the claim lock, the
// attempt record, the agent-failed label); eligibility is not re-derived.
func (t Taker) takeFailed(p Plan) (Outcome, error) {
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
		t.settled(num, v, note, "")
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
	// verdict. One that reclaimed nothing is handled like a drain stop: the verdict
	// is recorded first, so a failed settle is not stranded on in-progress.
	if gate.Aborted() && t.Terminated.Marked(num) {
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

func (t Taker) settled(num string, v settle.Verdict, note, prURL string) {
	if t.OnSettled != nil {
		t.OnSettled(num, v, hostop.DispatchSettled{Note: note, PRURL: prURL})
	}
}

// park records a failed landing and puts the issue back on agent-failed. A
// failed write restores the prior record, so it costs no attempt, yet still
// carries its status note in out.Cause. The give-up comment follows only a
// landed park, at the bound or on a Workflows permission refusal.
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
	t.settled(num, v, settledNote, "")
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

// giveUp posts the give-up comment and sets r.GaveUp; the caller saves. A
// failed post leaves GaveUp false, so a later pass retries.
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

// errStopped is adopt's signal that a stop or an abort won after the first
// checkpoint; settleMiss puts the issue back.
var errStopped = errors.New("recover: stopped")

// errNothingToSalvage is adopt's verdict that strict eligibility declined:
// no open PR and no bundle with a success self-report. A relay that began and
// then opened nothing is not this: that issue has work to retry.
var errNothingToSalvage = errors.New("no open PR and no bundle with a success self-report")

// adoption is how takeClaimed differs by source.
type adoption struct {
	// source fixes the eligibility and miss policy: see settleMiss.
	source Source
	// retryHint names how to try recover again, for a park comment.
	retryHint string
}

// takeStranded adopts one stranded issue. It takes the lock and writes a fresh
// claim marker, as a live Dispatch would, so the recover record is never seen
// against an issue with no owner. Planning decided nothing for a Stranded plan,
// so the whole decision is made here, under the claim.
func (t Taker) takeStranded(num string) (Outcome, error) {
	var out Outcome
	if t.signalled() {
		out.Result = Stopped
		return out, nil
	}
	claim, err := t.Factory.Claim(num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		out.Reason = ReasonLockHeld
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	defer claim.Release()
	// The stranded set predates the claim; only now, with the lock held, can
	// nothing settle num underneath us.
	inProgress, err := t.Tracker.ListIssues(forge.InProgress)
	if err != nil {
		return out, fmt.Errorf("recover: re-list %s issues for #%s: %w", t.Config.InProgressLabel, num, err)
	}
	if !slices.ContainsFunc(inProgress, func(i forge.Issue) bool { return i.Number == num }) {
		out.Reason = ReasonNotInProgress
		return out, nil
	}
	return t.takeClaimed(num, adoption{source: Stranded, retryHint: "run `spindrift recover " + num + "`"})
}

// takeLabeled adopts one issue wearing the recover trigger label. The trigger
// is removed first, in its own call, so one label application is at most one
// run; a held lock leaves it for the next scan. RemoveLabels is idempotent, so
// on an issue also wearing agent-recover-trigger it cannot tell that
// agent-recover.yml claimed the issue first: in that window both sides recover.
func (t Taker) takeLabeled(num string) (Outcome, error) {
	var out Outcome
	trigger := t.Config.TriggerLabel
	if trigger == "" || t.Unlabeler == nil {
		return out, fmt.Errorf("recover: #%s: a Labeled take needs a trigger label and an Unlabeler", num)
	}
	if t.signalled() {
		out.Result = Stopped
		return out, nil
	}
	// Held through the take: the recover record and the label moves all happen
	// under it, so no process can claim the issue in between.
	release, err := dispatch.ClaimIssue(t.Pwd, num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		out.Reason = ReasonLockHeld
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	defer release()

	if err := t.Unlabeler.RemoveLabels(num, []string{trigger}); err != nil {
		return out, fmt.Errorf("recover: clear %s on #%s: %w", trigger, num, err)
	}
	// ErrAlreadyClaimed is the case this label exists for: an issue stranded on
	// agent-in-progress that the operator vouches has no live runner. Any other
	// failure must leave the settled labels, or the issue has no lifecycle label.
	if err := t.Tracker.TransitionState(num, forge.Dispatchable, forge.InProgress); errors.Is(err, forge.ErrAlreadyClaimed) {
		// The claim edited nothing, so strip the stale settled labels here.
		if err := t.Unlabeler.RemoveLabels(num, t.ClaimStrips); err != nil {
			return out, fmt.Errorf("recover: clear settled labels on #%s: %w", num, err)
		}
	} else if err != nil {
		return out, fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	return t.takeClaimed(num, adoption{source: Labeled, retryHint: "re-apply `" + trigger + "`"})
}

// takeNamed adopts the issue of a hand-run. It takes only the lock and moves no
// label: agent-recover.yml's claim already did. A miss is returned as the
// error, for the workflow to park on, unless the issue was agent-complete
// before the claim, which is restored as Declined.
func (t Taker) takeNamed(num string) (Outcome, error) {
	var out Outcome
	if t.signalled() {
		out.Result = Stopped
		return out, nil
	}
	release, err := dispatch.ClaimIssue(t.Pwd, num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		out.Reason = ReasonLockHeld
		return out, nil
	}
	if err != nil {
		return out, t.declineOr(num, fmt.Errorf("issue %s: claim: %w", num, err), &out)
	}
	defer release()
	return t.takeClaimed(num, adoption{source: Named})
}

// signalled reports, without blocking, whether a stop or an abort has fired. An
// adopt-style take checks it before its lock and any label move, where a stop
// leaves everything as found; after them, only adopt's checkpoints apply.
func (t Taker) signalled() bool {
	select {
	case <-t.Stop:
		return true
	case <-t.Abort:
		return true
	default:
		return false
	}
}

// takeClaimed is the tail every adopt source shares, entered with num's lock
// held and the issue on agent-in-progress.
func (t Taker) takeClaimed(num string, a adoption) (Outcome, error) {
	var out Outcome
	report.Box(dispatchkey.Issue(num), report.PhaseRecover, "", "")
	if err := t.adopt(num, a, &out); err != nil {
		return out, t.settleMiss(num, a, err, &out)
	}
	return out, nil
}

// adopt lands what num has: an open PR, or a relayable bundle. A nil return
// means out holds the verdict (a landing or a decline); an error is a miss for
// settleMiss. Every stop checkpoint yields errStopped, so the issue is put back.
func (t Taker) adopt(num string, a adoption, out *Outcome) error {
	// Read before the gate is built, but a fetch failure is only acted on after
	// the first checkpoint, so a pending stop still wins over it.
	fi, fetchErr := t.Tracker.Issue(num)
	// A settled label the issue already wore is not this run's settle, while one
	// the claim stripped first and this run rewrote is.
	gateSettled := slices.DeleteFunc(slices.Clone(t.SettledLabels), func(l string) bool { return slices.Contains(fi.Labels, l) })
	gate := shutdown.NewGate(t.Stop, t.Abort, t.Tracker, t.CodeForge, t.Config.BranchPrefix, t.Factory.AsReaper(), t.Terminated, gateSettled)
	gate.Watch()
	// Settle is idempotent, so the defer covers every early return. Registered
	// right after Watch so it runs after d.Close()'s defer (LIFO): the watcher
	// must outlive the Dispatch it might still reclaim through.
	defer gate.Settle()

	// The caller's claim holds the issue on agent-in-progress and releasing it
	// drops the marker, so even this stop parks the issue as stopped rather than
	// orphan it.
	if !gate.Allowed(num) {
		return errStopped
	}
	if fetchErr != nil {
		return t.declineOr(num, fmt.Errorf("issue %s: %w", num, fetchErr), out)
	}
	branch := forge.AgentBranchName(t.Config.BranchPrefix, num)
	backoff := retry.LinearBackoff{Unit: t.Config.BackoffUnit, Clock: retry.RealClock()}
	res, prErr := forge.ResolveOpenPRWithRetry(t.CodeForge, branch, backoff, t.Config.PRAttempts)
	if prErr != nil {
		return t.declineOr(num, fmt.Errorf("issue %s: resolve PR: %w", num, prErr), out)
	}
	// A resolveErr is only a warning: the self-report walk runs alongside the
	// genuine/synthetic tier, so an unparseable report must stay adoptable.
	resolved, resolveErr := dispatch.ResolveFromLogs(t.Pwd, num, "")
	if resolveErr != nil {
		out.warnf(num, "resolve pass logs: %v", resolveErr)
	}
	if err := os.MkdirAll(dispatch.HostLogDirFor(t.Pwd), 0o755); err != nil {
		return fmt.Errorf("mkdir logs: %w", err)
	}
	passes, passesErr := dispatch.ReadPasses(t.Pwd, num)
	if passesErr != nil {
		out.warnf(num, "pass-manifest scan: %v", passesErr)
	}
	var d *dispatch.Dispatch
	defer func() {
		if d != nil {
			d.Close()
		}
	}()
	// Attempted even with no self-report at all, since for the local push-only
	// shape a bundle sitting in the outbox is evidence enough.
	in := settle.RecoverInput{Num: num, Resolved: resolved, Passes: passes, Strict: a.source == Stranded}
	if res.Found {
		in.OpenPR = res.URL
		out.PRURL = res.URL
	}
	dec := t.Settle.DecideRecover(in)
	switch dec.Action {
	case settle.RecoverUnreviewed:
		// Allowed, not Signalled: only it latches a stop that closed since the
		// first checkpoint.
		if !gate.Allowed(num) {
			return errStopped
		}
		out.Miss = MissUnreviewed
		return t.declineOr(num, fmt.Errorf("issue %s: %s; needs human triage", num, dispatchrecord.UnreviewedNote), out)
	case settle.RecoverNothing:
		if a.source == Stranded {
			if !gate.Allowed(num) {
				return errStopped
			}
			return t.declineOr(num, fmt.Errorf("issue %s: %w", num, errNothingToSalvage), out)
		}
	}
	// New arms this issue's kill latch, so it must run under Gate's own lock and
	// before the in-flight registration, or a concurrent abort could snapshot the
	// in-flight set without it. Launch's decline releases nothing: the claim is
	// the caller's and its PR may still be open.
	if !gate.Launch(num, func() { d = t.Factory.New(num, fi.Title) }) {
		return errStopped
	}
	// This Dispatch never calls Run, so EnsureRunLineage gives it Run's
	// quarantine-prior-run-logs guarantee. The pass logs were read before it
	// existed, which can at worst make the Unreviewed check decline wrongly.
	if err := d.EnsureRunLineage(); err != nil {
		out.warnf(num, "ensure run lineage: %v", err)
	}
	_, landErr := t.Settle.LandRecover(d, dec)
	// Leave must run before Settle's final abort re-check, or a signal landing
	// the instant after settling finishes would still find this issue in-flight
	// and reclaim it right back to Dispatchable.
	gate.Leave(num)
	gate.Settle()
	// An abort that reclaimed this issue abandoned the settle and wins over its
	// verdict; one that reclaimed nothing is handled like a drain stop, the
	// verdict recorded first.
	if gate.Aborted() && t.Terminated.Marked(num) {
		return errStopped
	}
	relayed := landErr == nil
	if relayed {
		if err := record.ClearRelease(t.Pwd, num); err != nil {
			out.warnf(num, "could not clear release record: %v", err)
		}
	}
	if gate.Signalled() {
		if relayed {
			out.Result, out.Signalled = Landed, true
			return nil
		}
		return errStopped
	}
	if relayed {
		out.Result = Landed
		return nil
	}
	// Nothing relayed is not a failure cause: it reports as no open PR.
	if !errors.Is(landErr, settle.ErrNothingRelayed) {
		out.Miss, out.MissErr = MissRelayFailed, landErr
		return t.declineOr(num, fmt.Errorf("issue %s: %w", num, landErr), out)
	}
	out.Miss = MissNoPR
	return t.declineOr(num, fmt.Errorf("issue %s: no open PR", num), out)
}

// declineOr is the adopt sources' single terminal-failure exit, so recover
// never downgrades an issue that was agent-complete to agent-failed. The claim
// stripped that label before adopt ran, so the pre-claim state is read back
// from the issue timeline via PriorClaim; a nil return means it was restored.
func (t Taker) declineOr(num string, origErr error, out *Outcome) error {
	if t.PriorClaim == nil {
		return origErr
	}
	prior, found, err := t.PriorClaim.PriorClaimState(num)
	if err != nil {
		out.warnf(num, "could not determine pre-claim state: %v", err)
		return origErr
	}
	if !found || prior != forge.Complete {
		return origErr
	}
	v := settle.ForReason(dispatchrecord.ReasonRecoverDeclined)
	// The returned Verdict and note are dropped: the caller settles the failure.
	if _, _, err := settle.Transition(t.Tracker, num, forge.InProgress, v, ""); err != nil {
		out.warnf(num, "could not restore agent-complete: %v", err)
		return origErr
	}
	note := fmt.Sprintf("recover attempted and declined to change anything: %v. This issue was already `agent-complete` before recover claimed it — that state is restored rather than parking `agent-failed`.", origErr)
	// Reported only once the transition succeeded; a failed one returns origErr
	// for settleMiss to settle.
	t.settled(num, v, note, out.PRURL)
	t.comment(num, note, "recover-declined comment", out)
	out.Result, out.Cause = Declined, origErr.Error()
	return nil
}

// settleMiss settles an issue adopt left on agent-in-progress. A Stranded one
// with nothing to salvage is released to dispatchable (its launcher died, the
// work did not fail); any other miss is parked, a stop as stopped. A Named
// source parks nothing: the workflow does.
func (t Taker) settleMiss(num string, a adoption, err error, out *Outcome) error {
	stopped := errors.Is(err, errStopped)
	if a.source == Named {
		if stopped {
			out.Result = Stopped
			return nil
		}
		return err
	}
	inProgress, listErr := t.Tracker.ListIssues(forge.InProgress)
	if listErr != nil {
		return fmt.Errorf("recover: re-list %s issues for #%s: %w", t.Config.InProgressLabel, num, listErr)
	}
	// Settled or reclaimed by adopt itself: nothing left to park.
	if !slices.ContainsFunc(inProgress, func(i forge.Issue) bool { return i.Number == num }) {
		out.Result = Settled
		if stopped {
			out.Result = Stopped
		}
		return nil
	}
	if a.source == Stranded && !stopped && errors.Is(err, errNothingToSalvage) {
		return t.release(num, out)
	}
	cause := NormalizeCause(err.Error())
	reason := dispatchrecord.ReasonRelayFailed
	if stopped {
		cause, reason = "stopped before recover finished", dispatchrecord.ReasonStopped
	}
	v, note, parkErr := settle.Transition(t.Tracker, num, forge.InProgress, settle.ForReason(reason), cause)
	t.settled(num, v, note, out.PRURL)
	if parkErr != nil {
		return fmt.Errorf("recover: park #%s on %s: %w", num, t.Config.FailedLabel, parkErr)
	}
	out.Result, out.Cause = Parked, cause
	if stopped {
		out.Result = Stopped
	}
	t.comment(num, fmt.Sprintf("⚠️ `spindrift recover` did not land `%s`: %s. Parked to `%s`; %s to try recover again, or `%s` to re-dispatch from scratch.",
		forge.AgentBranchName(t.Config.BranchPrefix, num), cause, t.Config.FailedLabel, a.retryHint, t.Config.DispatchLabel), "recover park comment", out)
	return nil
}

// release hands a stranded issue with nothing to salvage back to dispatchable.
// The release record is bumped first, so no release skips its backoff, and
// restored if the write fails, so a forge error spends no strand. At
// MaxAttempts strands it parks instead, or a dying launcher would loop forever.
func (t Taker) release(num string, out *Outcome) error {
	// Not "no relayed bundle": a bundle may sit in the outbox without the
	// success self-report the strict gate needs.
	cause := "no open PR on " + forge.AgentBranchName(t.Config.BranchPrefix, num) + " and no bundle with a success self-report to relay"
	rec := record.LoadRelease(t.Pwd, num)
	prior := rec
	rec.Count++
	rec.Last = time.Now()
	if err := rec.Save(); err != nil {
		return fmt.Errorf("recover: release #%s: %w", num, err)
	}
	if rec.Exhausted(t.Config.MaxAttempts) {
		return t.parkStrand(num, prior, rec.Count, cause, out)
	}
	v, note, err := settle.Transition(t.Tracker, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonReleased), cause)
	t.settled(num, v, note, out.PRURL)
	if err != nil {
		t.restoreRelease(num, prior, out)
		return fmt.Errorf("recover: release #%s: %w", num, err)
	}
	out.Result, out.Cause = Released, cause
	t.comment(num, fmt.Sprintf("↩️ `spindrift recover` released this issue: its launcher stopped before settling, with %s. It is back to dispatchable, so the next dispatch picks it up.", cause), "recover release comment", out)
	return nil
}

// parkStrand parks a stranded issue on agent-failed, then removes the record: a
// human's re-dispatch starts counting afresh. A failed park restores prior, so
// the next scan bumps back to the cap and parks again.
func (t Taker) parkStrand(num string, prior record.Record, strands int, cause string, out *Outcome) error {
	v, note, err := settle.Transition(t.Tracker, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonRelayFailed), cause)
	t.settled(num, v, note, out.PRURL)
	if err != nil {
		t.restoreRelease(num, prior, out)
		return fmt.Errorf("recover: park #%s on %s: %w", num, t.Config.FailedLabel, err)
	}
	if err := record.ClearRelease(t.Pwd, num); err != nil {
		out.warnf(num, "could not clear release record: %v", err)
	}
	out.Result, out.Cause = Parked, cause
	t.comment(num, fmt.Sprintf("⚠️ `spindrift recover` parked this issue on `%s`: its launcher stopped before settling on %d consecutive runs, with %s. Another dispatch would likely strand it again, so a human should look at why the launcher dies; then relabel it `%s` to re-dispatch.", t.Config.FailedLabel, strands, cause, t.Config.DispatchLabel), "recover park comment", out)
	return nil
}

// restoreRelease puts back the record release bumped: prior, or no file when
// none existed, so a failed first strand leaves no zero-count record.
func (t Taker) restoreRelease(num string, prior record.Record, out *Outcome) {
	var err error
	if prior.Count == 0 {
		err = record.ClearRelease(t.Pwd, num)
	} else {
		err = prior.Save()
	}
	if err != nil {
		out.warnf(num, "could not restore release record: %v", err)
	}
}

// comment posts body on num; a failed post is a warning, as the verdict it
// narrates already landed.
func (t Taker) comment(num, body, what string, out *Outcome) {
	if err := t.Tracker.Comment(num, body); err != nil {
		out.warnf(num, "could not post %s: %v", what, err)
	}
}
