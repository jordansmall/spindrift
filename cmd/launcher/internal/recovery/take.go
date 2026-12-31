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
	// Stopped means a stop or an abort won before a verdict was recorded.
	// A Failed take parked nothing and left the attempt record untouched. A
	// Stranded take that stopped before its claim moved nothing and has no Cause;
	// one that stopped later put the issue back on agent-failed as stopped, with
	// the release record untouched, and says so by setting Cause: a status line
	// is owed. A Named take parks nothing, so it never has a Cause.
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
	// ReasonGiveUpAttempted means the plan owed a give-up comment and Take tried to
	// send it.
	// A post that failed leaves the record unposted for the next pass and is in
	// Warnings.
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
// is owed even though the park write or a record save failed. A Stranded take
// sets Cause only once its write landed. A Named take's miss is the error
// itself, with Miss set (and MissErr, for MissRelayFailed) and no Result.
type Outcome struct {
	Result Result
	Reason Reason // NotTaken only
	Count  int    // ReasonBackingOff only
	// Cause is the status note of a Parked, Released, Stopped or Declined
	// outcome; a Failed take's is full and set even when the park write failed.
	Cause string
	// Miss and MissErr name a missed landing, whose status line is owed before
	// the Result's own (Declined, Parked, Stopped or Settled).
	Miss    Miss
	MissErr error // MissRelayFailed only
	// PRURL is the open PR adopt resolved, which the Taker's own settled records
	// name. A landing names its PR through the settler's latch instead, and
	// takeFailed paths never have one.
	PRURL string
	// Signalled means a drain stop, or an abort that reclaimed nothing, arrived
	// after a Landed or Parked verdict was recorded: the caller exits as stopped.
	Signalled bool
	// Warnings are failures of side work (a comment, a record removal) and the
	// evidence-read errors carried from planning, which the caller logs; Take
	// never prints.
	Warnings []string
}

// Taker takes plans: it claims the issue and lands its work. Config's
// BranchPrefix, the in-progress, failed, trigger and dispatch labels,
// MaxAttempts, BackoffUnit and PRAttempts apply.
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
	// ClaimStrips is what a claim of an issue strips on its way to
	// agent-in-progress (forge.TransitionRemoveLabels over Dispatchable to
	// InProgress, verdict labels included), for the already-claimed case where
	// the claim itself edits nothing.
	ClaimStrips []string
	// OnSettled reports an attempt that ends outside the settler's own latch (a
	// park, or a restore after a stop); a landing reports through the settler.
	// The record's PRURL is the attempt's resolved open PR, empty when none.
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
// so it re-validates only what can have gone stale since: the claim lock, the
// attempt record and the issue still wearing agent-failed. Whether the issue is
// eligible is not re-derived; the plan's decision lands as made. A stop
// checkpoint ahead of every label move and Launch yields Stopped.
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

func (t Taker) settled(num string, v settle.Verdict, note, prURL string) {
	if t.OnSettled != nil {
		t.OnSettled(num, v, hostop.DispatchSettled{Note: note, PRURL: prURL})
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

// takeStranded adopts one stranded in-progress issue: its launcher died before
// settling, leaving a claim marker and a free lock. It takes the lock and writes
// a fresh marker, as a live Dispatch would, so the recover record is never seen
// against an issue with no owner; the marker is removed before the lock drops.
// The issue is already agent-in-progress, so no label moves unless there is
// nothing to salvage, when it is released to dispatchable. Planning decided
// nothing for a Stranded plan, so the whole decision is made here, under the
// claim.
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

// takeLabeled adopts one issue the operator labeled with the recover trigger
// label: it adopts the open PR (draft or not) or a relayed branch, and an issue
// it could not land is parked agent-failed with a comment naming why and the
// next step. The trigger is removed first by its own RemoveLabels call, so one
// label application is at most one run; the claim then strips the settled
// labels, or, for an issue stranded on agent-in-progress (ErrAlreadyClaimed),
// they are stripped separately. RemoveLabels is idempotent, so on an issue
// carrying both agent-recover and agent-recover-trigger the daemon cannot see
// that agent-recover.yml claimed it between this child's list and its remove;
// in that narrow window both sides recover. A held lock leaves the label for
// the next scan.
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
	// agent-in-progress, which the operator has vouched has no live runner.
	// A successful claim strips the settled labels itself; a failed one must
	// leave them, or the issue is orphaned with no lifecycle label.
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

// takeNamed adopts the issue of a hand-run (`spindrift recover <n>`), which
// agent-recover.yml runs once its claim moved the issue to agent-in-progress.
// It takes only the lock, writing no claim marker, and moves no label: the
// workflow's claim already did. Eligibility is lenient. A miss is returned as
// the error, for the workflow to park on, unless the issue was already
// agent-complete before the claim, which is restored as Declined.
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
// held and the issue on agent-in-progress: it reports the recover record, runs
// adopt, and settles an issue adopt left on agent-in-progress.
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
	// A resolveErr is a warning, not a failure: the self-report walk runs
	// alongside the genuine/synthetic tier (issue #2268), so an unparseable
	// report must stay adoptable.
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
	// shape a bundle sitting in the outbox is evidence enough (issue #2378).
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
	// in-flight set without it (#3522). Launch's decline releases nothing: the
	// claim is the caller's and its PR may still be open.
	if !gate.Launch(num, func() { d = t.Factory.New(num, fi.Title) }) {
		return errStopped
	}
	// This Dispatch never calls Run, so EnsureRunLineage gives it Run's
	// quarantine-prior-run-logs guarantee (issue #2575). The pass logs were read
	// before it existed, which can only make the Unreviewed check decline
	// wrongly, never land a PR.
	if err := d.EnsureRunLineage(); err != nil {
		out.warnf(num, "ensure run lineage: %v", err)
	}
	_, landErr := t.Settle.LandRecover(d, dec)
	// Leave must run before Settle's final abort re-check, or a signal landing
	// the instant after settling finishes would still find this issue in-flight
	// and reclaim it right back to Dispatchable (#3522).
	gate.Leave(num)
	gate.Settle()
	// An abort that reclaimed this issue abandoned the settle and wins over its
	// verdict; one that reclaimed nothing is handled like a drain stop, the
	// verdict recorded first.
	if gate.Aborted() && t.Terminated.Marked(num, settle.RecoverGen) {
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

// declineOr is adopt's single terminal-failure exit, so a recover attempt on an
// issue already agent-complete can never downgrade it to agent-failed (issue
// #2477). The claim strips the prior terminal label before adopt runs (in the
// workflow for an agent-failed plan, in this process for a Stranded or Labeled
// one), so the pre-claim state has to be read back out of the issue timeline
// via PriorClaim. It returns nil, with Result Declined, once it has
// restored agent-complete; otherwise origErr, for settleMiss.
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

// settleMiss handles an issue adopt left on agent-in-progress. One with nothing
// to salvage is released to dispatchable when the source is Stranded (strict
// eligibility: its launcher died, the work did not fail) and parked otherwise,
// with a comment whose retryHint names how to try recover again. A stop parks
// it as stopped, with the release record untouched. A Named source does none of
// that: a stop is Stopped with no Cause, and any other miss is returned as it
// came.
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
// The release record is bumped first so a release never happens without the
// backoff; a failed save leaves the issue in progress for the next scan. A
// failed release or park restores the prior record, so a transient forge error
// does not spend a strand. The strand reaching MaxAttempts parks the issue on
// agent-failed instead, so a launcher that dies on it every dispatch cannot
// loop release, dispatch, strand forever.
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

// parkStrand parks a stranded issue on agent-failed after its launcher died on
// it strands times running. The record is then removed: a human's re-dispatch
// starts counting afresh, and nothing reads it while the issue is off
// agent-in-progress. A failed park restores prior, so the next scan bumps back
// to the cap and parks again with the same count.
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
