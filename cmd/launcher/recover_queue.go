package main

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"slices"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/waves"
)

// errRecoverIneligible is recoverIssue's queue-mode verdict that an issue is not
// landable and the scan should move on; it may have posted a give-up comment.
var errRecoverIneligible = errors.New("recover: issue not eligible for queue recovery")

// errNothingToSalvage is recoverIssue's verdict that strict declined an issue
// before Begin ran: no open PR and no bundle with a success self-report. It lets
// recoverStranded release the issue rather than park it. A relay that began and
// then opened nothing is not this: that issue has work to retry.
var errNothingToSalvage = errors.New("no open PR and no bundle with a success self-report")

// recoverQueueOne is recoverQueueScan with includeStranded=false, kept so the
// existing recover tests can call it; production calls recoverQueueScan.
func recoverQueueOne(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, stdout, stderr io.Writer) error {
	return recoverQueueScan(c, it, cf, caps, pwd, f, s, terminated, false, stdout, stderr)
}

// recoverQueueScan is `spindrift recover` with no issue number: it first recovers
// the oldest issue labeled with the recover trigger label (recoverLabeled), then,
// with includeStranded, the oldest stranded in-progress issue (recoverStranded),
// then walks the agent-failed issues and lands the first one carrying the evidence a
// hand-run recover trusts, through recoverIssue's relayed-branch arm, doing in process
// the label work agent-recover.yml does around a manual recover. At most one
// issue is attempted. It returns errQueueEmpty when none qualified and
// waves.ErrSignalledStop on an operator stop; a drain stop during a failing
// settle, or an abort that reclaimed nothing, still parks the issue first; an
// abort that took the issue is left to the watcher's reclaim. A
// tracker or forge outage during the scan is an error, never "nothing
// eligible", as is a failed restore or park that would strand the issue on
// agent-in-progress.
func recoverQueueScan(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, includeStranded bool, stdout, stderr io.Writer) error {
	if caps.PRForge == nil {
		return errors.New("recover: queue mode needs a PR-shaped Code Forge (github or forgejo); a CODE_FORGE=local Recoverable issue stays manual, run `spindrift recover <n>` (ADR 0039)")
	}
	// The one install for the whole scan, handed to every candidate: a second
	// install inside recoverIssue would miss a stop sent during these reads.
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()

	if waves.SignalledStopAlready(stopCh, abortCh) {
		return waves.ErrSignalledStop
	}
	// The operator's explicit "no live runner owns this" signal: tried before
	// the evidence-based scan below, and never inferred from agent-in-progress.
	if label := recoverTriggerLabel(); label != "" && caps.LabeledBacklogLister != nil && caps.IssueUnlabeler != nil {
		labeled, err := caps.LabeledBacklogLister.ListIssuesWithLabels(forge.IssueOpen, []string{label})
		if err != nil {
			return fmt.Errorf("recover: list %s issues: %w", label, err)
		}
		// Newest first, so walk backwards to take the oldest request first.
		for _, li := range slices.Backward(labeled) {
			if waves.SignalledStopAlready(stopCh, abortCh) {
				return waves.ErrSignalledStop
			}
			err := recoverLabeled(stopCh, abortCh, label, c, it, cf, caps, pwd, f, s, terminated, li.Number, stdout, stderr)
			if errors.Is(err, errRecoverIneligible) {
				continue
			}
			return err
		}
	}
	if includeStranded {
		stranded, err := strandedIssues(readContext{config: c, issueTracker: it, codeForge: cf, capabilities: caps}, pwd)
		if err != nil {
			return fmt.Errorf("recover: %w", err)
		}
		for _, num := range stranded {
			if waves.SignalledStopAlready(stopCh, abortCh) {
				return waves.ErrSignalledStop
			}
			err := recoverStranded(stopCh, abortCh, c, it, cf, caps, pwd, f, s, terminated, num, stdout, stderr)
			if errors.Is(err, errRecoverIneligible) {
				continue
			}
			return err
		}
	}
	failed, err := it.ListIssues(forge.Failed)
	if err != nil {
		return fmt.Errorf("recover: list %s issues: %w", c.FailedLabel, err)
	}
	for _, fi := range failed {
		if waves.SignalledStopAlready(stopCh, abortCh) {
			return waves.ErrSignalledStop
		}
		err := recoverIssue(stopCh, abortCh, recoverQueueFailed, c, it, cf, caps, pwd, f, s, terminated, fi.Number, stdout, stderr)
		if errors.Is(err, errRecoverIneligible) {
			continue
		}
		return err
	}
	fmt.Fprintf(stdout, "recover: no %s issue has a landable bundle and a genuine ready self-report\n", c.FailedLabel)
	return errQueueEmpty
}

// recoverPlans is the recovery module's plan stream over main's config and
// capabilities. The labelled source is read only when the tracker can list by
// label and strip it, the same condition recover acts on a trigger under.
func recoverPlans(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, s recovery.Settler, includeStranded bool, prAttempts int) iter.Seq2[recovery.Plan, error] {
	label := recoverTriggerLabel()
	var labelled forge.LabeledBacklogLister
	if label != "" && caps.IssueUnlabeler != nil {
		labelled = caps.LabeledBacklogLister
	}
	return recovery.Plans(recovery.Config{
		BranchPrefix:    c.BranchPrefix,
		TriggerLabel:    label,
		FailedLabel:     c.FailedLabel,
		InProgressLabel: c.InProgressLabel,
		MaxAttempts:     c.MaxRecoverAttempts,
		BackoffUnit:     time.Duration(c.TransientBackoffSecs) * time.Second,
		PRAttempts:      prAttempts,
		IncludeStranded: includeStranded,
	}, recovery.World{Pwd: pwd, Tracker: it, CodeForge: cf, Labelled: labelled, Settle: s})
}

// recoverLabeled adopts one issue the operator labeled with the recover kind's
// trigger label, doing in process what agent-recover.yml does around a manual
// recover: recoverIssue's hand-run path adopts the open PR (draft or not) or a
// relayed branch, and an issue it could not land is parked agent-failed with a
// comment naming why and the next step. The trigger is removed first by its
// own RemoveLabels call, so one label application is at most one run; the
// claim then strips the settled labels, or, for an issue stranded on
// agent-in-progress (ErrAlreadyClaimed), they are stripped separately.
// RemoveLabels is idempotent, so on an issue carrying both agent-recover and
// agent-recover-trigger the daemon cannot see that agent-recover.yml claimed it
// between this child's list and its remove; in that narrow window both sides
// recover. errRecoverIneligible means another process owns the issue and the
// label stays for the next scan; a stop returns waves.ErrSignalledStop.
func recoverLabeled(stopCh, abortCh <-chan struct{}, label string, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, num string, stdout, stderr io.Writer) error {
	// Held through the run, handed to recoverIssue as recoverLockHeld: the
	// recover record and the label moves all happen under it, so no process
	// can claim the issue in between.
	release, err := dispatch.ClaimIssue(pwd, num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		skipOwned(stdout, num)
		return errRecoverIneligible
	}
	if err != nil {
		return fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	defer release()

	if err := caps.IssueUnlabeler.RemoveLabels(num, []string{label}); err != nil {
		return fmt.Errorf("recover: clear %s on #%s: %w", label, num, err)
	}
	// ErrAlreadyClaimed is the case this label exists for: an issue stranded on
	// agent-in-progress, which the operator has vouched has no live runner.
	// A successful claim strips the settled labels itself; a failed one must
	// leave them, or the issue is orphaned with no lifecycle label.
	if err := it.TransitionState(num, forge.Dispatchable, forge.InProgress); errors.Is(err, forge.ErrAlreadyClaimed) {
		// The claim edited nothing, so strip the stale settled labels here.
		settled := forge.TransitionRemoveLabels(dispatchLabels(c), researchVerdictLabels(c), forge.Dispatchable, forge.InProgress)
		if err := caps.IssueUnlabeler.RemoveLabels(num, settled); err != nil {
			return fmt.Errorf("recover: clear settled labels on #%s: %w", num, err)
		}
	} else if err != nil {
		return fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	return recoverClaimed(stopCh, abortCh, recoverLockHeld, "re-apply `"+label+"`", c, it, cf, caps, pwd, f, s, terminated, num, stdout, stderr)
}

// skipOwned reports that num's lock is held by another launcher process.
func skipOwned(stdout io.Writer, num string) {
	fmt.Fprintf(stdout, "    #%s  status=skipped  note=another launcher process still owns this issue (Box live or run settling)\n", num)
}

// recoverStranded adopts one stranded in-progress issue: its launcher died
// before settling, leaving a claim marker and a free lock. It takes the lock and
// writes a fresh marker, as a live Dispatch would, so the recover record is
// never seen against an issue with no owner; the marker is removed before the
// lock drops. The issue is already agent-in-progress, so no label moves unless
// there is nothing to salvage, when it is released to dispatchable.
// errRecoverIneligible means another process took the lock first, or settled
// the issue after the stranded set was read.
func recoverStranded(stopCh, abortCh <-chan struct{}, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, num string, stdout, stderr io.Writer) error {
	claim, err := f.Claim(num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		skipOwned(stdout, num)
		return errRecoverIneligible
	}
	if err != nil {
		return fmt.Errorf("recover: claim #%s: %w", num, err)
	}
	defer claim.Release()
	// The stranded set predates the claim; only now, with the lock held, can
	// nothing settle num underneath us.
	inProgress, err := it.ListIssues(forge.InProgress)
	if err != nil {
		return fmt.Errorf("recover: re-list %s issues for #%s: %w", c.InProgressLabel, num, err)
	}
	if !slices.ContainsFunc(inProgress, func(i forge.Issue) bool { return i.Number == num }) {
		return errRecoverIneligible
	}
	return recoverClaimed(stopCh, abortCh, recoverStrandedHeld, "run `spindrift recover "+num+"`", c, it, cf, caps, pwd, f, s, terminated, num, stdout, stderr)
}

// recoverClaimed is the tail both adopt paths share, entered with num's lock
// held and the issue on agent-in-progress: it reports the recover record,
// runs recoverIssue in mode, and settles an issue recoverIssue left on
// agent-in-progress. One with nothing to salvage is released to dispatchable
// when mode is recoverStrandedHeld (its launcher died, the work did not fail)
// and parked otherwise, with a comment whose retryHint names how to try
// recover again.
func recoverClaimed(stopCh, abortCh <-chan struct{}, mode recoverMode, retryHint string, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, num string, stdout, stderr io.Writer) error {
	report.Box(dispatchkey.Issue(num), report.PhaseRecover, "", "")

	err := recoverIssue(stopCh, abortCh, mode, c, it, cf, caps, pwd, f, s, terminated, num, stdout, stderr)
	if err == nil {
		return nil
	}
	stopped := errors.Is(err, waves.ErrSignalledStop)
	inProgress, listErr := it.ListIssues(forge.InProgress)
	if listErr != nil {
		return fmt.Errorf("recover: re-list %s issues for #%s: %w", c.InProgressLabel, num, listErr)
	}
	// Settled or reclaimed by recoverIssue itself: nothing left to park.
	if !slices.ContainsFunc(inProgress, func(i forge.Issue) bool { return i.Number == num }) {
		if stopped {
			return err
		}
		return nil
	}
	if mode == recoverStrandedHeld && !stopped && errors.Is(err, errNothingToSalvage) {
		return releaseStranded(c, it, pwd, num, stdout, stderr)
	}
	cause := noPRCause(c, num)
	reason := dispatchrecord.ReasonRelayFailed
	if stopped {
		cause, reason = "stopped before recover finished", dispatchrecord.ReasonStopped
	} else if !errors.Is(err, errRecoverIneligible) {
		cause = normalizeCause(err.Error())
	}
	v, note, parkErr := settle.Transition(it, num, forge.InProgress, settle.ForReason(reason), cause)
	recoverSettled(c, num, v, note)
	if parkErr != nil {
		return fmt.Errorf("recover: park #%s on %s: %w", num, c.FailedLabel, parkErr)
	}
	fmt.Fprintf(stdout, "    #%s  status=failed  note=%s\n", num, cause)
	comment := fmt.Sprintf("⚠️ `spindrift recover` did not land `%s`: %s. Parked to `%s`; %s to try recover again, or `%s` to re-dispatch from scratch.",
		forge.AgentBranchName(c.BranchPrefix, num), cause, c.FailedLabel, retryHint, c.Label)
	if commentErr := it.Comment(num, comment); commentErr != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not post recover park comment: %v\n", num, commentErr)
	}
	if stopped {
		return err
	}
	return nil
}

// noPRCause is recoverClaimed's default park cause for an issue with no PR to
// adopt.
func noPRCause(c config, num string) string {
	return "no open PR on " + forge.AgentBranchName(c.BranchPrefix, num) + " and no relayed bundle to adopt"
}

// releaseStranded hands a stranded issue with nothing to salvage back to
// dispatchable. The release record is bumped first so a release never happens
// without the backoff; a failed save leaves the issue in progress for the next
// scan. A failed release or park restores the prior record, so a transient
// forge error does not spend a strand. The strand reaching
// c.MaxRecoverAttempts parks the issue on agent-failed instead, so a launcher
// that dies on it every dispatch cannot loop release, dispatch, strand forever.
func releaseStranded(c config, it forge.IssueTracker, pwd, num string, stdout, stderr io.Writer) error {
	// Not noPRCause: a bundle may sit in the outbox without the success
	// self-report the strict gate needs.
	cause := "no open PR on " + forge.AgentBranchName(c.BranchPrefix, num) + " and no bundle with a success self-report to relay"
	rec := record.LoadRelease(pwd, num)
	prior := rec
	rec.Count++
	rec.Last = time.Now()
	if err := rec.Save(); err != nil {
		return fmt.Errorf("recover: release #%s: %w", num, err)
	}
	if rec.Exhausted(c.MaxRecoverAttempts) {
		return parkStranded(c, it, pwd, num, prior, rec.Count, cause, stdout, stderr)
	}
	v, note, err := settle.Transition(it, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonReleased), cause)
	recoverSettled(c, num, v, note)
	if err != nil {
		restoreReleaseRecord(pwd, num, prior, stderr)
		return fmt.Errorf("recover: release #%s: %w", num, err)
	}
	fmt.Fprintf(stdout, "    #%s  status=released  note=%s\n", num, cause)
	comment := fmt.Sprintf("↩️ `spindrift recover` released this issue: its launcher stopped before settling, with %s. It is back to dispatchable, so the next dispatch picks it up.", cause)
	if commentErr := it.Comment(num, comment); commentErr != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not post recover release comment: %v\n", num, commentErr)
	}
	return nil
}

// restoreReleaseRecord puts back the record releaseStranded bumped: prior, or no
// file when none existed, so a failed first strand leaves no zero-count record.
func restoreReleaseRecord(pwd, num string, prior record.Record, stderr io.Writer) {
	var err error
	if prior.Count == 0 {
		err = record.ClearRelease(pwd, num)
	} else {
		err = prior.Save()
	}
	if err != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not restore release record: %v\n", num, err)
	}
}

// parkStranded parks a stranded issue on agent-failed after its launcher died
// on it strands times running. The record is then removed: a human's
// re-dispatch starts counting afresh, and nothing reads it while the issue is
// off agent-in-progress. A failed park restores prior, so the next scan bumps
// back to the cap and parks again with the same count.
func parkStranded(c config, it forge.IssueTracker, pwd, num string, prior record.Record, strands int, cause string, stdout, stderr io.Writer) error {
	v, note, err := settle.Transition(it, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonRelayFailed), cause)
	recoverSettled(c, num, v, note)
	if err != nil {
		restoreReleaseRecord(pwd, num, prior, stderr)
		return fmt.Errorf("recover: park #%s on %s: %w", num, c.FailedLabel, err)
	}
	if err := record.ClearRelease(pwd, num); err != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not clear release record: %v\n", num, err)
	}
	fmt.Fprintf(stdout, "    #%s  status=failed  note=%s\n", num, cause)
	comment := fmt.Sprintf("⚠️ `spindrift recover` parked this issue on `%s`: its launcher stopped before settling on %d consecutive runs, with %s. Another dispatch would likely strand it again, so a human should look at why the launcher dies; then relabel it `%s` to re-dispatch.", c.FailedLabel, strands, cause, c.Label)
	if commentErr := it.Comment(num, comment); commentErr != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not post recover park comment: %v\n", num, commentErr)
	}
	return nil
}

// finishQueueSettle records queue mode's settle verdict: a landed issue's
// attempt record is cleared, a failed one is parked. It returns only the
// record/park error; the caller records the verdict before honouring a drain
// stop, which abandons nothing, since exiting early would strand a failed
// settle on in-progress (#4679).
func finishQueueSettle(c config, it forge.IssueTracker, pwd, num string, rec record.Record, settled bool, settleErr error, stdout, stderr io.Writer) error {
	if settled {
		if err := os.Remove(record.AttemptPath(pwd, num)); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "    ?? #%s: remove recover attempts: %v\n", num, err)
		}
		if err := record.ClearRelease(pwd, num); err != nil {
			fmt.Fprintf(stderr, "    ?? #%s: could not clear release record: %v\n", num, err)
		}
	} else if err := parkQueueFailure(c, it, num, rec, settleErr, time.Now(), stdout, stderr); err != nil {
		return err
	}
	return nil
}

// parkQueueFailure parks an issue queue mode claimed but could not land back on
// agent-failed and records the failed attempt. It returns nil (an issue was
// tried, so the run exits 0) unless the record save or the park fails; a
// failed park leaves the issue on agent-in-progress, which queue mode never
// revisits. Only the
// attempt reaching c.MaxRecoverAttempts, or a Workflows-permission refusal a
// retry cannot fix (issue #5411), comments once that auto-recover gave up
// (issue #4655); earlier failures stay silent and retry after a backoff. The
// comment names the last attempt's cause; a nil settleErr keeps the earlier
// one. A merge-gate failure is parked by the settler itself and never reaches
// here.
func parkQueueFailure(c config, it forge.IssueTracker, num string, rec record.Record, settleErr error, now time.Time, stdout, stderr io.Writer) error {
	note := "queue recover could not land the outbox bundle"
	if settleErr != nil {
		rec.LastError = normalizeCause(settleErr.Error())
		note += ": " + rec.LastError
	}
	fmt.Fprintf(stdout, "    #%s  status=failed  note=%s\n", num, note)
	rec.Count++
	rec.Last = now
	workflowDenied := errors.Is(settleErr, forge.ErrWorkflowPermissionDenied)
	if settleErr != nil {
		rec.WorkflowPermissionDenied = workflowDenied
	}
	if rec.Count >= c.MaxRecoverAttempts || workflowDenied {
		giveUpRecover(&rec, it, num, stderr)
	}
	// Without the record the next pass would retry with no backoff and no bound.
	saveErr := rec.Save()
	var parkErr error
	v, note, err := settle.Transition(it, num, forge.InProgress, settle.ForReason(dispatchrecord.ReasonRelayFailed), note)
	if err != nil {
		parkErr = fmt.Errorf("recover: park #%s on %s: %w", num, c.FailedLabel, err)
	}
	// Emitted here, not through the settler's latch: a landing that returns
	// false never reaches a terminal transition there, so nothing else reports
	// this attempt's end.
	recoverSettled(c, num, v, note)
	return errors.Join(saveErr, parkErr)
}

// recoverTriggerLabel is the label the operator applies to ask the daemon for a
// recover; no kind but recover declares one.
func recoverTriggerLabel() string {
	for _, d := range dispatchkind.All {
		if d.TriggerLabel != "" {
			return d.TriggerLabel
		}
	}
	return ""
}
