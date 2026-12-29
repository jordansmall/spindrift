package main

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/waves"
)

// errRecoverIneligible is a queue path's verdict that its issue is not takeable
// (another process owns it, or it went stale since planning) and the scan
// should move on; a Failed take may have posted a give-up comment.
var errRecoverIneligible = errors.New("recover: issue not eligible for queue recovery")

// recoverQueueOne is recoverQueueScan with includeStranded=false, kept so the
// existing recover tests can call it; production calls recoverQueueScan.
func recoverQueueOne(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, stdout, stderr io.Writer) error {
	return recoverQueueScan(c, it, cf, caps, pwd, f, s, terminated, false, stdout, stderr)
}

// recoverQueueScan is `spindrift recover` with no issue number: it walks
// recover's plans (recovery.Plans) and takes the first Take or GiveUpPending
// one through the recovery module's Taker, whatever its source, doing in
// process the label work agent-recover.yml does around a manual recover. At most
// one issue is attempted. It returns errQueueEmpty when none qualified and
// waves.ErrSignalledStop on an operator stop; a drain stop during a failing
// settle, or an abort that reclaimed nothing, still parks the issue first; an
// abort that took the issue is left to the watcher's reclaim. A tracker or
// forge outage during the scan is an error, never "nothing eligible", as is a
// failed restore or park that would strand the issue on agent-in-progress.
func recoverQueueScan(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, includeStranded bool, stdout, stderr io.Writer) error {
	if caps.PRForge == nil {
		return errors.New("recover: queue mode needs a PR-shaped Code Forge (github or forgejo); a CODE_FORGE=local Recoverable issue stays manual, run `spindrift recover <n>` (ADR 0039)")
	}
	// The one install for the whole scan, handed to every candidate: a second
	// install inside a take would miss a stop sent during these reads.
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()

	if waves.SignalledStopAlready(stopCh, abortCh) {
		return waves.ErrSignalledStop
	}
	taker := newRecoveryTaker(c, it, cf, caps, pwd, f, s, terminated, stopCh, abortCh)
	for p, err := range recoverPlans(c, it, cf, caps, pwd, s, includeStranded, c.TransientRetryMax+1) {
		if err != nil {
			return err
		}
		if waves.SignalledStopAlready(stopCh, abortCh) {
			return waves.ErrSignalledStop
		}
		switch p.Verdict {
		case recovery.LockHeld:
			skipOwned(stdout, p.Num)
		case recovery.BackingOff:
			skipBackingOff(stdout, p.Num, p.Evidence.Attempt.Count)
		case recovery.Take, recovery.GiveUpPending:
			// GiveUpPending is taken too: the Taker posts the give-up under the
			// claim lock, where a concurrent scan cannot repeat it.
			if err := recoverTake(c, taker, p, stdout, stderr); !errors.Is(err, errRecoverIneligible) {
				return err
			}
		}
	}
	fmt.Fprintf(stdout, "recover: no %s issue has a landable bundle and a genuine ready self-report\n", c.FailedLabel)
	return errQueueEmpty
}

// newRecoveryTaker is the Taker both recover verbs take every plan through: the
// queue scan and the hand-run.
func newRecoveryTaker(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, stopCh, abortCh <-chan struct{}) recovery.Taker {
	// SettledLabels is unfiltered: a Failed claim strips every one, and adopt
	// drops the ones the issue already wore, so any left is this run's own.
	return recovery.Taker{
		Config: recoveryConfig(c), Pwd: pwd, Tracker: it, CodeForge: cf, Factory: f, Settle: s,
		PriorClaim:    caps.PriorClaimStateReader,
		Unlabeler:     caps.IssueUnlabeler,
		ClaimStrips:   forge.TransitionRemoveLabels(dispatchLabels(c), researchVerdictLabels(c), forge.Dispatchable, forge.InProgress),
		Terminated:    terminated,
		SettledLabels: settledLabels(c),
		OnSettled:     func(num string, v settle.Verdict, note string) { recoverSettled(c, num, v, note) },
		Stop:          stopCh, Abort: abortCh,
	}
}

// recoverPlans is the recovery module's plan stream over main's config and
// capabilities. The labeled source is read only when the tracker can list by
// label and strip it, the same condition recover acts on a trigger under.
func recoverPlans(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, s recovery.Settler, includeStranded bool, prAttempts int) iter.Seq2[recovery.Plan, error] {
	var labeled forge.LabeledBacklogLister
	if recoverTriggerLabel() != "" && caps.IssueUnlabeler != nil {
		labeled = caps.LabeledBacklogLister
	}
	cfg := recoveryConfig(c)
	cfg.PRAttempts, cfg.IncludeStranded = prAttempts, includeStranded
	return recovery.Plans(cfg, recovery.World{Pwd: pwd, Tracker: it, CodeForge: cf, Labeled: labeled, Settle: s})
}

// recoveryConfig is main's config as the recovery module reads it, shared by
// planning and taking so the two cannot disagree on a bound or a wait.
func recoveryConfig(c config) recovery.Config {
	return recovery.Config{
		BranchPrefix:    c.BranchPrefix,
		TriggerLabel:    recoverTriggerLabel(),
		FailedLabel:     c.FailedLabel,
		InProgressLabel: c.InProgressLabel,
		MaxAttempts:     c.MaxRecoverAttempts,
		BackoffUnit:     time.Duration(c.TransientBackoffSecs) * time.Second,
		DispatchLabel:   c.Label,
		PRAttempts:      c.TransientRetryMax + 1,
	}
}

// recoverTake takes one plan through the recovery module and renders what came
// of it. A plan gone stale since planning is errRecoverIneligible, so the scan
// moves to the next; anything tried ends the scan, with waves.ErrSignalledStop
// if a stop arrived. A missed landing's line and a Parked status line are
// printed even when Take returned an error: the verdict they report had landed.
func recoverTake(c config, taker recovery.Taker, p recovery.Plan, stdout, stderr io.Writer) error {
	out, err := taker.Take(p)
	renderOutcome(c, p.Num, out, stdout, stderr)
	if err != nil {
		return err
	}
	switch out.Result {
	case recovery.Stopped:
		return waves.ErrSignalledStop
	case recovery.NotTaken:
		switch out.Reason {
		case recovery.ReasonLockHeld:
			skipOwned(stdout, p.Num)
		case recovery.ReasonBackingOff:
			skipBackingOff(stdout, p.Num, out.Count)
		case recovery.ReasonNotFailed:
			fmt.Fprintf(stdout, "    #%s  status=skipped  note=no longer wears %s\n", p.Num, c.FailedLabel)
		case recovery.ReasonAlreadyClaimed:
			fmt.Fprintf(stdout, "    #%s  status=skipped  note=another actor already moved this issue off %s\n", p.Num, c.FailedLabel)
		}
		return errRecoverIneligible
	}
	if out.Signalled {
		return waves.ErrSignalledStop
	}
	return nil
}

// renderOutcome prints the lines every recover verb shares for a take's
// outcome: its warnings, a missed landing, and the Declined, Parked, Stopped
// and Released verdicts. Verb-specific lines (a NotTaken reason) and the exit
// verdict stay with the caller.
func renderOutcome(c config, num string, out recovery.Outcome, stdout, stderr io.Writer) {
	for _, w := range out.Warnings {
		fmt.Fprintf(stderr, "    ?? %s\n", w)
	}
	switch out.Miss {
	case recovery.MissUnreviewed:
		fmt.Fprintf(stdout, "    #%s  status=skipped  note=%s\n", num, dispatchrecord.UnreviewedNote+"; needs human triage")
	case recovery.MissRelayFailed:
		note := out.MissErr.Error()
		if errors.Is(out.MissErr, forge.ErrWorkflowPermissionDenied) {
			note += "; " + forge.WorkflowPermissionRemedy(num)
		}
		fmt.Fprintf(stdout, "    #%s  status=failed  note=%s\n", num, note)
	case recovery.MissNoPR:
		fmt.Fprintf(stdout, "    #%s  status=skipped  note=no open PR on %s\n", num, forge.AgentBranchName(c.BranchPrefix, num))
	}
	switch {
	case out.Result == recovery.Declined:
		fmt.Fprintf(stdout, "    #%s  status=recover-declined  note=%v\n", num, out.Cause)
	case out.Result == recovery.Parked, out.Result == recovery.Stopped && out.Cause != "":
		fmt.Fprintf(stdout, "    #%s  status=failed  note=%s\n", num, out.Cause)
	case out.Result == recovery.Released:
		fmt.Fprintf(stdout, "    #%s  status=released  note=%s\n", num, out.Cause)
	}
}

// skipBackingOff reports that num is waiting out its retry backoff.
func skipBackingOff(stdout io.Writer, num string, count int) {
	fmt.Fprintf(stdout, "    #%s  status=skipped  note=backing off after %d failed attempts\n", num, count)
}

// skipOwned reports that num's lock is held by another launcher process.
func skipOwned(stdout io.Writer, num string) {
	fmt.Fprintf(stdout, "    #%s  status=skipped  note=another launcher process still owns this issue (Box live or run settling)\n", num)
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
