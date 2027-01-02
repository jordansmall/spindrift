package settle

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/usage"
)

// prLander watches CI on a PR, applies the merge mode to it, and verifies a
// merge against the PR's state. pr is the PR settle opened or adopted, never
// the Box's placeholder branch-name landing= value.
type prLander struct{ *Settle }

func (s prLander) land(d dispatch.Dispatcher, num, pr string, requireRegistration bool, _ []passmanifest.Entry) (landingResult, string, error) {
	landing, reason, err := s.selfHealGate(d, num, pr, requireRegistration)
	if landing == landingMerged && !errors.Is(err, errAbandoned) {
		if verr := s.verifyMerged(num, pr); errors.Is(verr, errAbandoned) {
			err = verr
		}
	}
	return landing, reason, err
}

// landingRef returns the PR to land. A Box never opens its own PR in-box (issue
// #1919), so the outcome's landing= carries the branch name, not a PR URL, and
// selfHealGate cannot watch CI on it; the host opens the draft PR.
func (s prLander) landingRef(d dispatch.Dispatcher, num string, result dispatch.Result) (string, bool) {
	pr, handoffErr := s.hostMediateDraftPR(num, result)
	if errors.Is(handoffErr, errAbandoned) {
		return "", false
	}
	if handoffErr != nil {
		s.postUsageComment(num, d)
		return "", false
	}
	// Record the host-opened PR URL. A no-op for every tracker but local's,
	// which may pair ISSUE_TRACKER=local with a PR forge.
	s.recordLanding(num, pr, result.Passes)
	// Reached only after a successful push or relay; a failed one returns above,
	// dropping the buffered dispositions unposted.
	s.postReviewAnswers(num, pr, result)
	return pr, true
}

// settleReportedMerge verifies the merge against the PR on the agent branch,
// resolved host-side. Only a lookup that succeeds and finds no PR demotes the
// issue: one still failing after its retries proves nothing.
func (s prLander) settleReportedMerge(num string) error {
	branch := s.agentBranch(num)
	var pr string
	var found bool
	if ok, err := s.retryVerifyRead(num, branch, func() error {
		var err error
		pr, found, err = s.pr.PRForBranch(branch)
		return err
	}); !ok {
		return err
	}
	if !found {
		const reason = "no PR found on branch to verify merge"
		s.cfg.Progress.Step(Step{Key: num, Landing: branch, Status: StatusFailed, Detail: "!! " + reason})
		s.transitionState(num, ForReason(dispatchrecord.ReasonNoPR), reason)
		return nil
	}
	return s.verifyMerged(num, pr)
}

// errLandingNeverGreen marks a force-pushed head that never reached green:
// unlike a merge failure on a green PR (ADR 0012), no green PR exists, so
// selfHealGate demotes to agent-failed.
var errLandingNeverGreen = errors.New("settle: force-pushed head never went green")

// errForcePushRed is the red subset of errLandingNeverGreen: the post-force-push
// re-wait ended on a genuine CI failure, which a fix pass can address, unlike a
// timeout or API error.
var errForcePushRed = fmt.Errorf("%w: CI went red", errLandingNeverGreen)

// errConflictUnresolved marks a PR that conflicted before CI ran and whose
// conflict response ended without a green head, so the draft is failed.
var errConflictUnresolved = errors.New("settle: conflict before CI left unresolved")

// heldAfterResolveError carries a hold raised after a conflict-resolve Box
// rewrote the head (issue #8321). It deliberately does not wrap
// errLandingNeverGreen: the head is green, a human just takes it from here.
type heldAfterResolveError struct {
	reason  string
	comment func()
}

func (e *heldAfterResolveError) Error() string { return "held after conflict-resolve: " + e.reason }

// errRestoreReadyFailed marks a failed ready flip that would have restored a
// demoted PR. The PR is a draft again, so selfHealGate fails the landing
// rather than settling merge-blocked.
var errRestoreReadyFailed = errors.New("ready flip restoring a demoted PR failed")

// selfHealGate is the PR Lander's landing: poll the merge gate, dispatch fix
// Boxes on genuine red up to MaxFixAttempts, then apply the merge mode.
// requireRegistration is for an adopted PR whose head this process may not
// have pushed: the first poll wants evidence this run's checks registered.
func (s prLander) selfHealGate(d dispatch.Dispatcher, num, pr string, requireRegistration bool) (landingResult, string, error) {
	// forcePushFixes counts fix passes on the current force-pushed head, for
	// the failure comment.
	forcePushFixes := 0
	// forcePushed tells gateRedRetry that this red follows a force-push that
	// came back red, even when a never-started re-run, not a fix pass, answered
	// it.
	forcePushed := false
	// rerun.head is the head a no-op fix pass last re-ran CI at, so that head
	// draws one such re-run; rerun.just marks the gate that follows any re-run.
	rerun := rerunState{}
	// neverStartedReruns counts the never-started re-runs at one head; they draw
	// no fix pass, so attempt advances only where a fix pass ran.
	neverStartedReruns := headCount{}
	attempt := 0
	// fixOnce is the one place a fix pass's bookkeeping advances, so no arm
	// can run a pass and forget to spend the fix budget.
	fixOnce := func() fixStop {
		fs := s.fixPass(d, num, pr, attempt, rerun.head)
		if !fs.stop {
			rerun = fs.nextRerunState(rerun)
			if forcePushed {
				forcePushFixes++
			}
			attempt++
		}
		return fs
	}
	// neverStartedOnce answers a red whose failing check never started with a
	// CI re-run; a stopping fs is the landing failure once the re-runs are spent.
	neverStartedOnce := func() (handled bool, fs fixStop) {
		handled, nerr := s.neverStartedRerun(num, pr, &neverStartedReruns)
		if !handled {
			return false, fixStop{}
		}
		if nerr != nil {
			landing, note, err := s.failForcePushedHead(num, pr, nerr, "")
			return true, fixStop{landing: landing, note: note, err: err, stop: true}
		}
		rerun = rerunState{head: rerun.head, just: true, neverStarted: true}
		return true, fixStop{}
	}
	// settleErr answers an error from the conflict response or the merge mode.
	// beforeCI marks the pre-CI conflict response, whose never-green draft fails
	// rather than hands off as merge-blocked.
	settleErr := func(err error, beforeCI bool, postHoldComment func()) fixStop {
		if errors.Is(err, errAbandoned) {
			return fixStop{stop: true, landing: landingFailed, err: errAbandoned}
		}
		// The force-push reset the head's checks and they came back red:
		// the same fix pass as a pre-merge red, drawing the same budget.
		if errors.Is(err, errForcePushRed) {
			forcePushFixes = 0
			forcePushed = true
			// Check for a Reclaim before the re-run (which comments) or the
			// fix pass.
			if s.terminated(num) {
				return fixStop{stop: true, landing: landingFailed, err: errAbandoned}
			}
			if handled, fs := neverStartedOnce(); handled {
				return fs
			}
			if attempt >= s.cfg.MaxFixAttempts {
				landing, note, err := s.failForcePushedHead(num, pr, err, s.fixBudgetNote(attempt, forcePushFixes))
				return fixStop{stop: true, landing: landing, note: note, err: err}
			}
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusPostForcePushRed})
			return fixOnce()
		}
		if errors.Is(err, errLandingNeverGreen) {
			landing, note, err := s.failForcePushedHead(num, pr, err, "")
			return fixStop{stop: true, landing: landing, note: note, err: err}
		}
		if errors.Is(err, errRestoreReadyFailed) {
			landing, note, err := s.failMarkReady(num, pr, err)
			return fixStop{stop: true, landing: landing, note: note, err: err}
		}
		if beforeCI {
			landing, note, err := s.failForcePushedHead(num, pr, fmt.Errorf("%w: %w", errConflictUnresolved, err), "")
			return fixStop{stop: true, landing: landing, note: note, err: err}
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeBlocked, Detail: fmt.Sprintf("!! %v", err)})
		s.it.Comment(num, fmt.Sprintf("merge blocked after green CI: %v", err))
		postHoldComment()
		landing, cErr := s.completeLanding(num, landingManual, dispatchrecord.ReasonMergeBlocked)
		return fixStop{stop: true, landing: landing, err: cErr}
	}
	// A forge builds no merge ref for a PR that conflicts with its base, so its
	// rollup stays NONE for the whole wait. The probe reads mergeability on a
	// draft, so it needs the forge's DraftMergeableReliable axis.
	probeConflict := s.cfg.Capabilities.ForgeDescriptor.DraftMergeableReliable
	for {
		// A never-started re-run follows a red that already proved the checks
		// registered, so it needs no registration evidence again.
		obs, gateReason := s.gateToGreen(num, pr, gateOpts{requireRegistration: requireRegistration && attempt == 0 && !rerun.neverStarted, afterRerun: rerun.just, probeConflict: probeConflict})
		// A Reclaim mark already released num back to Dispatchable, so no
		// arm past this point may commit tracker state or dispatch further
		// work for num (issue #3523).
		if errors.Is(obs.err, errAbandoned) {
			return landingFailed, "", errAbandoned
		}
		if obs.outcome == gateConflict {
			if s.terminated(num) {
				return landingFailed, "", errAbandoned
			}
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusConflictBeforeCI})
			conflictErr := fmt.Errorf("%w: %w", forge.ErrMergeConflict, errConflictBeforeCI)
			if _, err := s.respondToConflict(num, pr, d, s.cfForNum(num), conflictErr, &rebaseBudget{}, false /* wasReady */); err != nil {
				if fs := settleErr(err, true, func() {}); fs.stop {
					return fs.landing, fs.note, fs.err
				}
				continue
			}
			// The response left the head green and ready. It rewrote the head, so an
			// earlier re-run's flake evidence no longer applies.
			obs.outcome = gateGreen
			rerun = rerunState{}
		}
		switch obs.outcome {
		case gateGreen:
			// Catches a mark landing during the gate's own confirm sleep,
			// before MarkReady's idempotent ready flip below.
			if s.terminated(num) {
				return landingFailed, "", errAbandoned
			}
			// A dropped job is runner capacity, not a flaky test.
			if rerun.just && !rerun.neverStarted {
				s.fileFlakeFindings(num, pr, rerun.head, rerun.detail)
			}
			// The launcher, never the Driver, owns the draft-to-ready flip at
			// green. It precedes the hold and merge-mode checks (a PR downgraded
			// to manual must not stay a draft) and any mergeability read, since
			// Forgejo reports a draft unmergeable.
			if mrErr := s.markReady(num, pr); mrErr != nil {
				return s.failMarkReady(num, pr, mrErr)
			}
			// A hold hands the PR to a human instead of the merge below; under
			// immediate it must still merge into its base first, which the merge
			// path's own conflict handling would have checked.
			holdReason, postHoldComment := s.handOffHold(num, pr)
			held := holdReason != ""
			var mergeReason string
			var err error
			if held {
				err = s.resolveBeforeHandOff(num, pr, d)
			} else {
				mergeReason, err = s.applyMergeMode(num, pr, d)
			}
			var lateHold *heldAfterResolveError
			if errors.As(err, &lateHold) {
				held, holdReason, postHoldComment, err = true, lateHold.reason, lateHold.comment, nil
			}
			if err != nil {
				if fs := settleErr(err, false, postHoldComment); fs.stop {
					return fs.landing, fs.note, fs.err
				}
				continue
			}
			if held {
				postHoldComment()
				landing, err := s.completeLanding(num, landingManual, holdReason)
				return landing, "", err
			}
			landing, err := s.completeLanding(num, mergedLanding(mergeReason), mergeReason)
			return landing, "", err
		case gateTerminal:
			// Catches a mark landing mid-poll, before the Failed commit and
			// comment below.
			if s.terminated(num) {
				return landingFailed, "", errAbandoned
			}
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusGateTerminal, Detail: "!! " + gateReason})
			s.it.Comment(num, fmt.Sprintf("landing failed: %s", gateReason))
			s.transitionState(num, ForReason(dispatchrecord.ReasonGateTerminal), gateReason)
			return landingFailed, gateReason, nil
		case gateRedRetry:
			// Catches a mark landing mid-poll, before the fix-exhausted and
			// budget-exhausted Failed commits below.
			if s.terminated(num) {
				return landingFailed, "", errAbandoned
			}
			// Before the budget checks: re-running a job that never got a runner
			// spends no fix pass, so it works with none allowed.
			if handled, fs := neverStartedOnce(); handled {
				if fs.stop {
					return fs.landing, fs.note, fs.err
				}
				continue
			}
			// The fix pass that followed a red force-pushed head left it red:
			// a landing failure, not the generic fix-exhausted class.
			if attempt >= s.cfg.MaxFixAttempts && forcePushed {
				return s.failForcePushedHead(num, pr, forcePushRedErr(pr), s.fixBudgetNote(attempt, forcePushFixes))
			}
			if attempt >= s.cfg.MaxFixAttempts {
				if s.cfg.MaxFixAttempts > 0 {
					s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFixExhausted, Detail: fmt.Sprintf("!! exhausted %d fix pass(es)", s.cfg.MaxFixAttempts)})
				}
				reason := fmt.Sprintf("ci-red: still red after exhausting %d fix pass(es)", s.cfg.MaxFixAttempts)
				// With no fix pass allowed none ran, so the note's own ci-red is the
				// accurate class, not fix-exhausted.
				exhaustedReason := dispatchrecord.ReasonCIRed
				if s.cfg.MaxFixAttempts > 0 {
					exhaustedReason = dispatchrecord.ReasonFixExhausted
				}
				if s.cfg.Unclaimed {
					// No label records this failure (transitionState is a
					// no-op for an unclaimed issue, issue #4076), unlike the
					// gateTerminal arm above which already comments.
					if commentErr := s.it.Comment(num, fmt.Sprintf("landing failed: %s", reason)); commentErr != nil {
						fmt.Fprintf(os.Stderr, "    ?? #%s: post unclaimed-failure comment: %v\n", num, commentErr)
					}
				}
				s.transitionState(num, ForReason(exhaustedReason), reason)
				return landingFailed, reason, nil
			}
			if fs := fixOnce(); fs.stop {
				return fs.landing, fs.note, fs.err
			}
		}
	}
}

// maxNeverStartedReruns bounds the CI re-runs one head draws for a failing
// check that never got a runner.
const maxNeverStartedReruns = 3

// headCount is a count kept for one head SHA.
type headCount struct {
	head string
	n    int
	// refused marks a head whose CI re-run the forge refused, so the later reds
	// at it go to a fix pass without asking, or commenting, again.
	refused bool
}

// neverStartedRerun answers a red whose failing check(s) never started, which
// no fix pass can cure, by re-running the head's failed CI jobs. handled false
// leaves the red to the fix pass; with it set, a non-nil err is the landing
// failure once the cap is spent.
func (s prLander) neverStartedRerun(num, pr string, count *headCount) (handled bool, err error) {
	if s.ciRerun == nil {
		return false, nil
	}
	names, nerr := s.ciRerun.NeverStartedChecks(pr)
	if nerr != nil {
		// A Connector without forge.ciRerun is no fault to log on every red.
		if !errors.Is(nerr, backendkit.ErrUnsupported) {
			fmt.Fprintf(os.Stderr, "    ?? #%s: read never-started checks: %v\n", num, nerr)
		}
		return false, nil
	}
	if len(names) == 0 {
		return false, nil
	}
	head, herr := s.pr.HeadCommitSHA(pr)
	if herr != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: read head for never-started re-run: %v\n", num, herr)
		return false, nil
	}
	if head != count.head {
		*count = headCount{head: head}
	}
	if count.refused {
		return false, nil
	}
	list := strings.Join(names, ", ")
	if count.n >= maxNeverStartedReruns {
		return true, fmt.Errorf("check(s) %s never got a runner after %d CI re-runs at this head", list, maxNeverStartedReruns)
	}
	if rerr := s.ciRerun.RerunFailedCI(pr); rerr != nil {
		count.refused = true
		msg := fmt.Sprintf("check(s) %s never started and re-running failed CI jobs failed: %v", list, rerr)
		fmt.Fprintf(os.Stderr, "    ?? #%s: %s\n", num, msg)
		s.it.Comment(num, msg)
		return false, nil
	}
	count.n++
	s.noteCIRerun(num, pr, fmt.Sprintf("check(s) %s never started; re-running failed CI jobs (re-run %d of %d)", list, count.n, maxNeverStartedReruns))
	return true, nil
}

// noteCIRerun records a CI re-run decision on the progress stream and the issue.
func (s prLander) noteCIRerun(num, pr, msg string) {
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusCIRerun, Detail: "~~ " + msg})
	s.it.Comment(num, msg)
}

// failForcePushedHead settles as Failed a head that never reached green, since
// no green PR exists at the current head. budgetNote is empty for a failure no
// fix pass answers.
func (s prLander) failForcePushedHead(num, pr string, err error, budgetNote string) (landingResult, string, error) {
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusLandingFailed, Detail: fmt.Sprintf("!! %v", err)})
	s.it.Comment(num, fmt.Sprintf("landing failed: %v%s — no green PR exists at the current head", err, budgetNote))
	s.transitionState(num, ForReason(dispatchrecord.ReasonLandingFailed), err.Error())
	return landingFailed, err.Error(), nil
}

// markReady flips pr to ready, retrying a forge.ErrMarkReadyTransient failure
// on the same transient budget the merge uses. errAbandoned passes through
// untouched.
func (s prLander) markReady(num, pr string) error {
	transients := s.newRetryLoop(num)
	return transients.run(StatusMarkReadyTransientRetry, "", pr,
		func() error { return s.pr.MarkReady(pr) },
		func(err error) bool { return !errors.Is(err, forge.ErrMarkReadyTransient) }, nil)
}

// failMarkReady settles a green PR whose ready flip failed: Failed with
// dispatchrecord.ReasonMarkReadyFailed. The PR is still a draft, so it is
// neither merged nor handed to a human, under any merge mode or hold.
func (s prLander) failMarkReady(num, pr string, err error) (landingResult, string, error) {
	// A non-transient failure, or the last transient one, returns from the
	// retry loop with no stop check, so a mark landing in that call lands here.
	if s.terminated(num) {
		return landingFailed, "", errAbandoned
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMarkReadyFailed, Detail: fmt.Sprintf("!! %v", err)})
	s.it.Comment(num, fmt.Sprintf("marking %s ready failed after green CI: %v — it is still a draft, so it was neither merged nor handed off", pr, err))
	s.transitionState(num, ForReason(dispatchrecord.ReasonMarkReadyFailed), err.Error())
	return landingFailed, err.Error(), nil
}

// fixBudgetNote names the fix passes a red force-pushed head left spent, in
// total and since the force-push, for its landing-failed comment.
func (s prLander) fixBudgetNote(attempt, forcePushFixes int) string {
	if s.cfg.MaxFixAttempts == 0 {
		return "; no fix passes allowed (MAX_FIX_ATTEMPTS=0)"
	}
	return fmt.Sprintf("; fix budget exhausted (%d of %d fix pass(es) used, %d on the force-pushed head)",
		attempt, s.cfg.MaxFixAttempts, forcePushFixes)
}

// fixStop is fixPass's verdict: when stop is set, selfHealGate returns the
// given landing, note and err instead of re-polling. A non-empty rerunHead
// means the pass pushed nothing and CI's failed jobs were re-run at that head.
type fixStop struct {
	landing   landingResult
	note      string
	err       error
	stop      bool
	rerunHead string
	// rerunDetail is the CI failure detail the re-run answers, kept for the
	// flake finding should the re-run go green.
	rerunDetail string
}

// rerunState is selfHealGate's memory of CI re-runs: the head whose failed
// jobs were re-run, the failure detail that re-run answered, and whether the
// gate about to run follows it.
type rerunState struct {
	head, detail string
	just         bool
	// neverStarted marks a re-run of a check that never started: its green
	// files no flake finding.
	neverStarted bool
}

// nextRerunState returns the next rerunState given the prior one: this pass's
// head and detail when it re-ran CI, else prev's head alone.
func (f fixStop) nextRerunState(prev rerunState) rerunState {
	if f.rerunHead != "" {
		return rerunState{head: f.rerunHead, detail: f.rerunDetail, just: true}
	}
	return rerunState{head: prev.head}
}

// fixPass runs one red-CI fix pass for attempt (zero-based). Red before a
// merge and red after a force-push both come through here, sharing one attempt
// counter. A no-op at rerunHead, which a CI re-run already covered, is final;
// a no-op at a new head earns one re-run.
func (s prLander) fixPass(d dispatch.Dispatcher, num, pr string, attempt int, rerunHead string) fixStop {
	// The budget caps stop a runaway token or cost run even while
	// MaxFixAttempts would allow more passes. With both knobs unset the
	// check is skipped, sparing CumulativeUsage's parse of every pass log.
	if s.cfg.MaxBudgetTokens > 0 || s.cfg.MaxBudgetUSD > 0 {
		cum := d.CumulativeUsage()
		if exceeded, reason := usage.BudgetExceeded(cum.TotalTokens(), cum.TotalCostUSD, s.cfg.MaxBudgetTokens, s.cfg.MaxBudgetUSD); exceeded {
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusBudgetExhausted, Detail: "!! " + reason})
			s.it.Comment(num, fmt.Sprintf("budget exhausted (%s) — stopping self-heal before another fix pass", reason))
			note := fmt.Sprintf("budget-exhausted: %s", reason)
			s.transitionState(num, ForReason(dispatchrecord.ReasonBudgetExhausted), note)
			return fixStop{landing: landingFailed, note: note, stop: true}
		}
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Detail: fmt.Sprintf("fix-pass=%d/%d", attempt+1, s.cfg.MaxFixAttempts)})
	// Best-effort: a failure to fetch the CI failure detail must never
	// block the fix pass, so the summary falls back to empty.
	detail, detailErr := s.pr.FailureDetail(pr)
	if detailErr != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFailureDetailUnavailable, Detail: fmt.Sprintf("!! %v", detailErr)})
		detail = ""
	}
	// Best-effort: headErr suppresses the no-op check below rather than
	// aborting the fix pass outright.
	headBefore, headErr := s.pr.HeadCommitSHA(pr)
	if headErr != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusHeadShaUnavailable, Detail: fmt.Sprintf("!! %v", headErr)})
	}
	disp := d.Fix(attempt+1, detail)
	// Catches d.Fix's own exit — a non-zero result can be Reclaim's
	// SIGKILL — before the Failed commit or bundle relay below.
	if s.terminated(num) {
		return fixStop{landing: landingFailed, err: errAbandoned, stop: true}
	}
	stopped := dispatch.Route(disp,
		func() fixStop {
			// No Box started: a live run owns this issue's in-progress claim,
			// so leave its state alone and do not retry (issue #3655).
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusAlreadyInFlight, Detail: fmt.Sprintf("~~ fix pass %d skipped; live run continues", attempt+1)})
			return fixStop{landing: landingFailed, err: errAbandoned, stop: true}
		},
		func(result dispatch.Result) fixStop {
			RecordSettleWarnings(d, num, fmt.Sprintf("fix pass %d: ", attempt+1), result)
			comment := fmt.Sprintf("fix pass %d exited non-zero — aborting self-heal", attempt+1)
			note := fmt.Sprintf("fix-failed: fix pass %d exited non-zero", attempt+1)
			// Gate on the sentinel, not any Err: a launch failure's text is not a limit signal.
			if errors.Is(result.Err, dispatch.ErrLimitExhausted) {
				note = result.FailureNote()
				comment = fmt.Sprintf("fix pass %d gave up: %s — aborting self-heal", attempt+1, note)
			}
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFixFailed, Detail: "!! " + comment})
			result.ReportFailureReason(num)
			s.it.Comment(num, comment)
			s.transitionState(num, ForReason(dispatchrecord.ReasonFixFailed), note)
			return fixStop{landing: landingFailed, note: note, stop: true}
		},
		func(result dispatch.Result) fixStop {
			RecordSettleWarnings(d, num, fmt.Sprintf("fix pass %d: ", attempt+1), result)
			return fixStop{}
		})
	if stopped.stop {
		return stopped
	}
	// A read-only Box holds no push-capable token, so its fix lands only
	// through this relay, which must precede the no-op check or every
	// read-only fix pass reads as a no-op.
	if _, err := s.relayBoxBundle(num); err != nil {
		// A stop mid-backoff already released num (issue #3523); falling
		// through would log a failure and sleep the no-op confirm poll.
		if errors.Is(err, errAbandoned) {
			return fixStop{landing: landingFailed, err: errAbandoned, stop: true}
		}
		// The bundle is intact in the outbox but unrelayed, so head never
		// moved: falling through would misreport it as fix-no-op.
		if relayFailureParkable(err) {
			// The final relay attempt is not a backoff, so a mark landing
			// there yields an exhausted error, not errAbandoned.
			if s.terminated(num) {
				return fixStop{landing: landingFailed, err: errAbandoned, stop: true}
			}
			// Not parkRelayFailure: the PR is already open, so `recover`
			// re-gates it rather than relaying this bundle.
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusRelayFailed, Detail: fmt.Sprintf("!! fix pass %d: %v", attempt+1, err)})
			next := relayFailureNext(num, err, fmt.Sprintf("run `spindrift recover %s` to re-gate the PR (recover does not relay this bundle).", num))
			s.it.Comment(num, fmt.Sprintf("fix pass %d's bundle relay failed: %v. Its commits never reached the PR; %s", attempt+1, err, next))
			note := fmt.Sprintf("relay-failed: fix pass %d's bundle relay failed; its commits never reached the PR", attempt+1)
			s.transitionState(num, ForReason(dispatchrecord.ReasonRelayFailed), note)
			return fixStop{landing: landingFailed, note: note, stop: true}
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFixRelayFailed, Detail: fmt.Sprintf("!! %v", err)})
	}
	// A fix pass that exits zero but pushes no new commit leaves CI's
	// rollup unchanged, so the next gateToGreen poll would read the
	// identical terminal FAILURE as a fresh genuine red (issue #1980).
	if headErr == nil {
		if headAfter, err := s.pr.HeadCommitSHA(pr); err == nil && headAfter == headBefore {
			// Confirm before concluding no-op: the forge's API can still
			// serve the pre-push snapshot right after a genuine push.
			s.clock.Sleep(time.Duration(s.cfg.MergePollInterval) * time.Second)
			confirmed, confirmErr := s.pr.HeadCommitSHA(pr)
			if confirmErr == nil && confirmed == headBefore {
				// Catches a mark landing during the confirm sleep,
				// before the fix-no-op Failed commit below.
				if s.terminated(num) {
					return fixStop{landing: landingFailed, err: errAbandoned, stop: true}
				}
				// A no-op fix pass on a red PR is often a CI infrastructure
				// flake the Box cannot change, so re-run the failed jobs once
				// per head before giving up.
				msg := fmt.Sprintf("fix pass %d produced no new commit", attempt+1)
				if s.ciRerun != nil {
					if rerunHead == headBefore {
						msg += " after CI was already re-run once at this head"
					} else if err := s.ciRerun.RerunFailedCI(pr); err != nil {
						msg += fmt.Sprintf(" and re-running failed CI jobs failed: %v", err)
					} else {
						msg += "; re-running failed CI jobs once"
						s.noteCIRerun(num, pr, msg)
						return fixStop{rerunHead: headBefore, rerunDetail: detail}
					}
				}
				s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFixNoOp, Detail: "!! " + msg + " — aborting self-heal"})
				s.it.Comment(num, msg+" — aborting self-heal")
				note := fmt.Sprintf("fix-no-op: fix pass %d produced no new commit", attempt+1)
				s.transitionState(num, ForReason(dispatchrecord.ReasonFixNoOp), note)
				return fixStop{landing: landingFailed, note: note, stop: true}
			}
		}
	}
	return fixStop{}
}

// gateOpts tunes how gateToGreen trusts its first reads.
type gateOpts struct {
	requireRegistration bool
	afterRerun          bool
	// probeConflict reads mergeability while the rollup is NONE and ends the
	// wait as gateConflict on a confirmed conflict.
	probeConflict bool
}

// errConflictBeforeCI is the checkState closure's signal, through the I/O-free
// watch.poll, that a PR with no checks is confirmed conflicting.
var errConflictBeforeCI = errors.New("PR conflicts with its base before CI ran")

// gateToGreen polls CheckState until confirmed SUCCESS, terminal failure, or
// MergePollTimeout, swapping no labels: it re-runs mid-landing, so the caller
// owns agent-complete. opts.afterRerun distrusts a FAILURE, since a CI re-run
// keeps the head SHA.
func (s prLander) gateToGreen(num, pr string, opts gateOpts) (watchObservation, string) {
	key := s.keyFor(num)
	report.CIWait(key, pr, "")
	deadline := s.cfg.MergePollTimeout
	transients := s.newRetryLoop(num)
	w := watch{
		pollInterval:        s.cfg.MergePollInterval,
		deadline:            deadline,
		requireRegistration: opts.requireRegistration,
		distrustRed:         opts.afterRerun,
		clock:               s.clock,
		transients:          &transients,
		landing:             pr,
	}
	checkState := func() (forge.RollupState, error) { return s.pr.CheckState(pr) }
	if rr := s.ciRun; rr != nil {
		// Checks may not exist when the wait starts, so announce the run URL
		// when it first appears, changes or disappears, not on every tick.
		var announced string
		checkState = func() (forge.RollupState, error) {
			state, run, err := rr.CheckRun(pr)
			if errors.Is(err, forge.ErrRunLinkUnread) {
				// The link is display-only: keep the rollup and leave the
				// announced URL as it was, so a later read announces only a
				// real change.
				return state, nil
			}
			if err == nil && run != announced {
				announced = run
				report.CIWait(key, pr, run)
			}
			return state, err
		}
	}
	if opts.probeConflict {
		checkState = s.probeConflictWhileNone(num, pr, checkState)
	}
	obs := w.poll(
		func() bool { return s.terminated(num) },
		checkState,
	)
	if errors.Is(obs.err, errConflictBeforeCI) {
		obs.outcome, obs.err = gateConflict, nil
		return obs, ""
	}

	switch obs.outcome {
	case gateGreen, gateRedRetry:
		return obs, ""
	case gateTerminal:
		// formatted below.
	default:
		panic(fmt.Sprintf("settle: unhandled gateResult %v", obs.outcome))
	}

	// poll() does no I/O of its own, so this block prints the check-state-error
	// status line as well as formatting the operator-facing reason.
	if errors.Is(obs.err, errAbandoned) {
		return obs, ""
	}
	if obs.err != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusCheckStateError, Detail: fmt.Sprintf("!! %v", obs.err)})
		return obs, gateTerminalReason(obs.err, deadline)
	}
	if opts.requireRegistration && !obs.sawNonTerminal {
		// The requireRegistration guard never saw genuine evidence, only the
		// window's elapsed fallback, so the reason is named apart from the
		// generic ci-timeout.
		return obs, gateTerminalReasonRegistration(deadline)
	}
	return obs, gateTerminalReason(nil, deadline)
}

// probeConflictWhileNone wraps checkState so a NONE rollup also reads
// mergeability, failing with errConflictBeforeCI on the second consecutive
// CONFLICTING reading: one reading can be a stale snapshot.
func (s prLander) probeConflictWhileNone(num, pr string, checkState func() (forge.RollupState, error)) func() (forge.RollupState, error) {
	conflicting := 0
	return func() (forge.RollupState, error) {
		state, err := checkState()
		if err != nil {
			return state, err
		}
		if state != forge.StateNone {
			conflicting = 0
			return state, nil
		}
		m, mErr := s.pr.Mergeable(pr)
		if mErr != nil {
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeableCheckError, Detail: fmt.Sprintf("!! %v", mErr)})
		}
		if mErr != nil || m != forge.MergeableConflicting {
			conflicting = 0
			return state, nil
		}
		if conflicting++; conflicting >= 2 {
			return state, errConflictBeforeCI
		}
		return state, nil
	}
}

// mergeGuardHit returns the PR's changed files that hit a MergeGuardPaths glob.
// A nil, nil result means the guard is disabled or matched nothing; an error
// means the changed-file list could not be read at all.
func (s prLander) mergeGuardHit(pr string) ([]string, error) {
	if strings.TrimSpace(s.cfg.MergeGuardPaths) == "" {
		return nil, nil
	}
	files, err := s.pr.ListPRFiles(pr)
	if err != nil {
		return nil, err
	}
	return matchedGuardPaths(s.cfg.MergeGuardPaths, files), nil
}

// commentHoldPR posts a merge-hold comment on the PR, where a reviewer of
// the held PR will look. A failed post is logged only: the hold stands anyway.
func (s prLander) commentHoldPR(num, pr, body string) {
	if err := s.pr.CommentPR(pr, body); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: post merge-hold PR comment: %v\n", num, err)
	}
}

// mergeByHandRows is the catalog rows whose findings the host never merges.
func mergeByHandRows() []chore.Row {
	var rows []chore.Row
	for _, r := range catalogRows() {
		if r.MergeByHand {
			rows = append(rows, r)
		}
	}
	return rows
}

// mergeByHandHold reports whether num's issue is a finding of a MergeByHand
// Chore. Where issues wear labels the finding label alone decides, so removing
// it is the override; elsewhere the body's chore=<name> marker counts too.
func (s prLander) mergeByHandHold(num string) (chore.Row, bool, error) {
	rows := mergeByHandRows()
	if len(rows) == 0 {
		return chore.Row{}, false, nil
	}
	iss, err := s.it.Issue(num)
	if err != nil {
		return chore.Row{}, false, err
	}
	wearsLabels := s.cfg.Capabilities.TrackerDescriptor.IssuesWearLabels
	for _, r := range rows {
		if wearsFindingLabel(r, iss.Labels) {
			return r, true, nil
		}
		if !wearsLabels && carriesChoreMarker(iss.Body, r.Name) {
			return r, true, nil
		}
	}
	return chore.Row{}, false, nil
}

// handOffHold decides whether the green PR is held from the merge mode for a
// human. A non-empty reason is the settled reason; comment posts the
// explanation once the hand-off is certain.
func (s prLander) handOffHold(num, pr string) (reason string, comment func()) {
	if reason, comment = s.guardHold(num, pr); reason != "" {
		return reason, comment
	}
	heldRow, isHeld, holdErr := s.mergeByHandHold(num)
	if holdErr != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeGuardCheckError, Detail: fmt.Sprintf("check=tuning  !! %v", holdErr)})
		return dispatchrecord.ReasonMergeGuardCheckError, func() {
			s.commentHoldPR(num, pr, holdCheckErrorComment(mergeByHandRows(), holdErr))
		}
	}
	if isHeld {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeByHand})
		return dispatchrecord.ReasonMergeByHand, func() { s.commentHoldPR(num, pr, holdComment(heldRow)) }
	}
	return "", func() {}
}

// guardHold is the merge-guard half of handOffHold, with the same
// reason/comment contract: an empty reason means nothing holds.
func (s prLander) guardHold(num, pr string) (reason string, comment func()) {
	matched, guardErr := s.mergeGuardHit(pr)
	if guardErr != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeGuardCheckError, Detail: fmt.Sprintf("!! %v", guardErr)})
		return dispatchrecord.ReasonMergeGuardCheckError, func() {
			s.commentHoldPR(num, pr, fmt.Sprintf("merge guard: could not list changed files (%v) — downgrading to manual as a precaution; review and merge by hand", guardErr))
		}
	}
	if len(matched) > 0 {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeGuardHit, Detail: fmt.Sprintf("paths=%v", matched)})
		return dispatchrecord.ReasonMergeGuardHit, func() { s.commentHoldPR(num, pr, mergeGuardComment(matched)) }
	}
	return "", func() {}
}

// mergeableUnknownPolls bounds how long resolveBeforeHandOff waits for the
// forge to compute a PR's mergeability before giving up on a verdict.
const mergeableUnknownPolls = 3

// awaitMergeable reads pr's mergeability, polling up to mergeableUnknownPolls
// times while the forge answers UNKNOWN. ok is false when no verdict came;
// noVerdict names in the log what the caller does without one.
func (s prLander) awaitMergeable(num, pr string, interval time.Duration, noVerdict string) (forge.MergeableState, bool) {
	for poll := 0; poll < mergeableUnknownPolls; poll++ {
		if poll > 0 {
			s.clock.Sleep(interval)
		}
		state, err := s.pr.Mergeable(pr)
		if err != nil {
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeableCheckError, Detail: fmt.Sprintf("!! %v", err)})
			return forge.MergeableUnknown, false
		}
		if state != forge.MergeableUnknown {
			return state, true
		}
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeableUnknown, Detail: "~~ " + noVerdict})
	return forge.MergeableUnknown, false
}

// resolveBeforeHandOff runs the immediate path's conflict response ahead of a
// hold's hand-off, so a human is never handed a PR that cannot merge into its
// base. Only CONFLICTING repeated one poll interval later acts: Forgejo's
// boolean is also false while its async conflict check runs.
func (s prLander) resolveBeforeHandOff(num, pr string, d dispatch.Dispatcher) error {
	if s.cfg.MergeMode != "immediate" {
		return nil
	}
	interval := time.Duration(s.cfg.MergePollInterval) * time.Second
	if state, ok := s.awaitMergeable(num, pr, interval, "handing off without a conflict check"); !ok || state != forge.MergeableConflicting {
		return nil
	}
	s.clock.Sleep(interval)
	again, ok := s.awaitMergeable(num, pr, interval, "handing off without a conflict response")
	if !ok {
		return nil
	}
	if again != forge.MergeableConflicting {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusConflictUnconfirmed, Detail: "~~ handing off without a conflict response"})
		return nil
	}
	if s.terminated(num) {
		return errAbandoned
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusHandoffConflict})
	conflictErr := fmt.Errorf("%w: PR conflicts with its base", forge.ErrMergeConflict)
	_, err := s.respondToConflict(num, pr, d, s.cfForNum(num), conflictErr, &rebaseBudget{}, true /* wasReady */)
	return err
}

// respondToConflict answers a genuine merge conflict: demote the PR to draft,
// rebase it, fall back to a conflict-resolve dispatch, and wait for the
// force-pushed head to go green. resolved means a resolve ran, so the
// caller's next conflict must not rebase.
func (s prLander) respondToConflict(num, pr string, d dispatch.Dispatcher, cf forge.CodeForge, conflictErr error, budget *rebaseBudget, wasReady bool) (resolved bool, err error) {
	// Best-effort.
	if mdErr := s.pr.MarkDraft(pr); mdErr != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMarkDraftFailed, Detail: fmt.Sprintf("!! %v", mdErr)})
	}
	var resolve func() error
	resolveRan := false
	if d != nil {
		resolve = func() error {
			resolveRan = true
			if crErr := s.resolveConflict(num, pr, d); crErr != nil {
				return crErr
			}
			return s.rewaitAfterForcePush(num, pr)
		}
	}
	resolved, err = s.rebaseOnConflict(num, pr, cf, conflictErr, budget, resolve)
	if err != nil && !resolveRan && wasReady && !errors.Is(err, errAbandoned) {
		// This call pushed nothing, so its demotion is its only change, and a
		// merge-blocked hand-off must not leave a draft. A pre-CI caller's PR
		// never went green, and a stopped one was released, so neither is restored.
		if rrErr := s.restoreReady(num, pr); rrErr != nil {
			return false, rrErr
		}
	}
	if err != nil || resolved {
		return resolved, err
	}
	// The rebase force-push reset the PR's required checks, so the next merge
	// attempt must wait for the new head to go green.
	return false, s.rewaitAfterForcePush(num, pr)
}

// applyMergeMode performs the merge mode's action on a green PR, before
// selfHealGate's Complete commit (see completeLanding for why). A returned
// error settles Complete as merge-blocked (ADR 0012), except errAbandoned,
// errLandingNeverGreen and errRestoreReadyFailed.
func (s prLander) applyMergeMode(num, pr string, d dispatch.Dispatcher) (string, error) {
	switch s.cfg.MergeMode {
	case "immediate":
		if err := s.mergeImmediate(num, pr, d); err != nil {
			return "", err
		}
		return dispatchrecord.ReasonMerged, nil
	case "auto":
		if err := s.pr.EnqueueAutoMerge(pr); err != nil {
			// The forge Connector's error text reaches the comment verbatim,
			// and no audit covers what a Connector puts in it.
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusAutoMergeEnqueueFailed, Detail: fmt.Sprintf("!! %v", err)})
			s.it.Comment(num, fmt.Sprintf("auto-merge enqueue failed: %v — PR is green; approve and merge manually", err))
			return dispatchrecord.ReasonMergeBlocked, nil
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusAutoMergeEnqueued})
		return dispatchrecord.ReasonAutoMergeEnqueued, nil
	case "manual":
		// CODE_FORGE=local requires MERGE_MODE=immediate (validated at launcher
		// startup, issue #1725), so a forge.BundleRelay hook never reaches
		// manual mode here.
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusAgentComplete, Detail: "merge-mode=" + s.cfg.MergeMode})
		return dispatchrecord.ReasonManual, nil
	default:
		return "", fmt.Errorf("unrecognised MERGE_MODE: %q", s.cfg.MergeMode)
	}
}

// mergeImmediate merges the green PR, rebasing on conflict. After a successful
// conflict-resolve the next conflict is retried directly, not rebased again.
// The termination check ahead of preflightStaleBase is deliberate: it
// force-pushes.
func (s prLander) mergeImmediate(num, pr string, d dispatch.Dispatcher) error {
	var budget rebaseBudget
	if s.terminated(num) {
		return errAbandoned
	}
	// preflightStaleBase keeps its own retry budget: sharing the rebase budget with
	// the conflict loop below would let one path exhaust the other's allowance.
	if err := s.preflightStaleBase(num, pr, d); err != nil {
		return err
	}
	cf := s.cfForNum(num)
	skipRebase := false
	return s.mergeLoop(num, pr, cf, func(conflictErr error) error {
		if skipRebase {
			// A resolve already ran and restored ready, so this is a stale
			// snapshot of the resolved conflict; re-demoting would leave the
			// retry merging a draft (issue #1863).
			skipRebase = false
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMergeRetrySettle})
			s.clock.Sleep(time.Duration(s.cfg.MergePollInterval) * time.Second)
			return nil
		}
		resolved, rErr := s.respondToConflict(num, pr, d, cf, conflictErr, &budget, true /* wasReady */)
		skipRebase = resolved
		if rErr == nil && resolved {
			return s.holdAfterResolve(num, pr)
		}
		return rErr
	})
}

// holdAfterResolve re-runs the merge guard once a conflict-resolve Box has
// rewritten the head: the Box can widen the diff into a guarded path the
// pre-merge check never saw. A plain host-side rebase adds no diff, and the
// Box cannot change labels, so nothing else is re-read.
func (s prLander) holdAfterResolve(num, pr string) error {
	reason, comment := s.guardHold(num, pr)
	if reason == "" {
		return nil
	}
	return &heldAfterResolveError{reason: reason, comment: comment}
}

// preflightStaleBase rebases pr when the forge reports its branch is behind
// the base, opt-in via PreflightStaleBase (ADR 0028). A NeedsUpdate error is
// swallowed, since the caller's Merge surfaces the same problem, but a Rebase
// failure is hard: staleness is confirmed and the fix failed.
func (s prLander) preflightStaleBase(num, pr string, d dispatch.Dispatcher) error {
	if !s.cfg.PreflightStaleBase {
		return nil
	}
	stale, err := s.pr.NeedsUpdate(pr)
	if err != nil {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusNeedsUpdateCheckError, Detail: fmt.Sprintf("!! %v", err)})
		return nil
	}
	if !stale || s.cfg.MaxRebaseAttempts <= 0 {
		return nil
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusStaleBaseRebase, Detail: fmt.Sprintf("attempt=1/%d", s.cfg.MaxRebaseAttempts)})
	cf := s.cfForNum(num)
	_, rbErr := s.rebaseRetryingPush(num, pr, cf, 0)
	if errors.Is(rbErr, errAbandoned) {
		return rbErr
	}
	if rbErr != nil {
		isConflict := errors.Is(rbErr, forge.ErrMergeConflict)
		if isConflict {
			// A genuine conflict: demote to draft (issue #1863) whether or not a
			// Dispatcher can resolve it.
			if mdErr := s.pr.MarkDraft(pr); mdErr != nil {
				s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusMarkDraftFailed, Detail: fmt.Sprintf("!! %v", mdErr)})
			}
		}
		if isConflict && d != nil {
			if crErr := s.resolveConflict(num, pr, d); crErr != nil {
				return crErr
			}
			// No skipRebase needed (issue #1319): the caller's merge loop has
			// not started, so its first Merge runs fresh on the green head.
			if rwErr := s.rewaitAfterForcePush(num, pr); rwErr != nil {
				return rwErr
			}
			return s.holdAfterResolve(num, pr)
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusStaleBaseRebaseFailed, Detail: fmt.Sprintf("!! %v", rbErr)})
		return rbErr
	}
	return s.rewaitAfterForcePush(num, pr)
}

// resolveConflict dispatches a Box to resolve a genuine ErrMergeConflict hit by
// a force-pushing rebase. It returns errAbandoned when Reclaim reaps the Box
// mid-dispatch or the issue's own Box is already running.
func (s prLander) resolveConflict(num, pr string, d dispatch.Dispatcher) error {
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusConflictResolve})
	crErr := d.ResolveConflict(pr)
	// Reclaim reaps this Box under num's own box name, so crErr can be its
	// SIGKILL, and the relay below would push a bundle for a released issue.
	// A genuine failure racing a mark deliberately loses its log line.
	if s.terminated(num) {
		return errAbandoned
	}
	// The issue's own Box is live and owns its state, so this is no failed
	// resolve (issue #3655).
	if errors.Is(crErr, runner.ErrAlreadyRunning) {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusAlreadyInFlight, Detail: "~~ conflict-resolve skipped; live run continues"})
		return errAbandoned
	}
	if crErr != nil {
		// Audited (issue #831): the runners send Box output to the log file,
		// never into crErr, so it is safe to surface verbatim in the comment.
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusConflictResolveFailed, Detail: fmt.Sprintf("!! %v", crErr)})
		return fmt.Errorf("%w: conflict-resolve dispatch failed: %v", errLandingNeverGreen, crErr)
	}
	// A read-only Box bundled the resolved branch to the outbox (issue #1979)
	// and nothing else relays it; without this, rewaitAfterForcePush polls the
	// still-conflicted pre-resolve head forever.
	if _, err := s.relayBoxBundle(num); err != nil {
		// A stop mid-backoff must stay errAbandoned, not demote an issue
		// Reclaim already released (issue #3523).
		if errors.Is(err, errAbandoned) {
			return err
		}
		return fmt.Errorf("%w: relay after conflict-resolve failed: %v", errLandingNeverGreen, err)
	}
	return nil
}

// rewaitAfterForcePush waits for CI to reach green on the PR's current head
// after a force-push reset its required checks. Its error is distinct from
// forge.ErrMergeConflict, so the conflict-retry path is never re-entered.
func (s prLander) rewaitAfterForcePush(num, pr string) error {
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusPostForcePushWait})
	obs, gReason := s.gateToGreen(num, pr, gateOpts{})
	if errors.Is(obs.err, errAbandoned) {
		return errAbandoned
	}
	if obs.outcome == gateGreen {
		// Restore ready (issue #1863). MarkReady is idempotent, so this skips
		// tracking whether the stale-base path ever demoted.
		if err := s.restoreReady(num, pr); err != nil {
			return err
		}
	}
	return rewaitGateResultErr(obs.outcome, gReason, pr)
}

// restoreReady flips a demoted PR back to ready, tagging a failure as
// errRestoreReadyFailed so selfHealGate fails the landing instead of settling
// merge-blocked on a draft.
func (s prLander) restoreReady(num, pr string) error {
	if err := s.markReady(num, pr); err != nil {
		return fmt.Errorf("%w: %w", errRestoreReadyFailed, err)
	}
	return nil
}

// forcePushRedErr is the error for a force-pushed head on pr whose CI went red.
func forcePushRedErr(pr string) error {
	return fmt.Errorf("%w after force-push on %s", errForcePushRed, pr)
}

// rewaitGateResultErr maps a gateToGreen outcome to rewaitAfterForcePush's
// error. Every variant is named, so a future gateResult panics here instead
// of silently landing on "never green".
func rewaitGateResultErr(g gateResult, reason, pr string) error {
	switch g {
	case gateGreen:
		return nil
	case gateRedRetry:
		return forcePushRedErr(pr)
	case gateTerminal:
		if reason != "" {
			return fmt.Errorf("%w: CI did not reach green after force-push on %s (%s)", errLandingNeverGreen, pr, reason)
		}
		return fmt.Errorf("%w: CI did not reach green after force-push on %s", errLandingNeverGreen, pr)
	default:
		panic(fmt.Sprintf("settle: unhandled gateResult %v", g))
	}
}

// verifyMerged confirms a PR reported merged carries both a MERGED state and
// the CompleteLabel, else demotes the issue to Failed: something merged
// outside the gate. A read failing past its retries proves nothing and leaves
// the issue alone.
func (s prLander) verifyMerged(num, pr string) error {
	var prState forge.PRState
	var iss forge.Issue
	if ok, err := s.retryVerifyRead(num, pr, func() error {
		var err error
		prState, err = s.pr.PRState(pr)
		return err
	}); !ok {
		return err
	}
	if ok, err := s.retryVerifyRead(num, pr, func() error {
		var err error
		iss, err = s.it.Issue(num)
		return err
	}); !ok {
		return err
	}
	if prState == forge.PRMerged && containsLabel(iss.Labels, s.cfg.CompleteLabel) {
		s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusVerifiedMerged})
		s.removeLandedBundle(num)
		s.closeIssue(num)
		return nil
	}
	var reason string
	if prState != forge.PRMerged {
		reason = fmt.Sprintf("PR state is '%s', expected MERGED", prState)
	} else {
		reason = fmt.Sprintf("issue does not carry '%s'", s.cfg.CompleteLabel)
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFailed, Detail: "!! " + reason})
	s.transitionState(num, ForReason(dispatchrecord.ReasonMergeUnverified), reason)
	return nil
}

// retryVerifyRead runs read with retries and reports whether it succeeded. It
// reports a read that still fails itself, so a caller just returns err, which
// is errAbandoned only when a stop landed mid-backoff.
func (s prLander) retryVerifyRead(num, landing string, read func() error) (bool, error) {
	loop := s.newRetryLoop(num)
	err := loop.run(StatusMergeUnverifiedReadRetry, "", landing, read, nil, nil)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errAbandoned):
		return false, err
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: landing, Status: StatusMergeUnverifiedReadError, Detail: fmt.Sprintf("!! %v", err)})
	return false, nil
}

// salvage adopts a read-only Box's relayed branch into a PR when the Driver's
// last genuine success self-report contradicts the ADR 0036 synthetic blocked
// backstop or a missing outcome line. The self-report is unauthenticated, so
// any doubt returns false.
func (s prLander) salvage(d dispatch.Dispatcher, num string, result dispatch.Result) bool {
	// openPRFound is false: this function never looks for an open PR.
	sit := s.situationFor(num, false, result)
	if !sit.SelfReportSuccess {
		return false
	}
	if sit.Unreviewed {
		s.failUnreviewed(d, num, result)
		return true
	}

	note := "backstop-synthetic blocked overridden by genuine success self-report; PR opened on relayed branch"
	if !result.Resolved.Found {
		note = "no outcome line; genuine success self-report and relayed bundle; PR opened on relayed branch"
	}
	adopted, err := s.adoptAndGate(d, num, result, note)
	if err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: adopt relayed branch: %v\n", num, err)
	}
	return adopted
}

// landRelayed opens a PR on num's relayed branch once a genuine success
// self-report vouches for it (#2225).
func (s prLander) landRelayed(d dispatch.Dispatcher, num string, sit Situation, result dispatch.Result) (bool, error) {
	if !sit.SelfReportSuccess {
		return false, nil
	}
	return s.adoptAndGate(d, num, result, "genuine success self-report; PR opened on relayed branch")
}

// adoptAndGate opens a PR on num's relayed branch, then drives the "ready"
// path's merge gate. It returns true with no side effect when a stop
// abandoned the relay, so the caller leaves the released issue alone.
func (s prLander) adoptAndGate(d dispatch.Dispatcher, num string, result dispatch.Result, note string) (bool, error) {
	pr, opened, err := s.adoptRelayedBranch(num, result)
	if errors.Is(err, errAbandoned) {
		// Handled: false would send the caller's blocked handling to comment on
		// and transition an issue the stop already released (issue #3523).
		return true, nil
	}
	if !opened {
		return false, err
	}

	// Reached only after a successful push or relay; a failed one returns above,
	// dropping the buffered dispositions unposted.
	s.postReviewAnswers(num, pr, result)
	s.gateAdopted(d, num, pr, note, result.Passes)
	return true, nil
}

// adoptRelayedBranch relays num's finished branch out of the outbox and opens
// a PR on it. The branch is derived from BranchPrefix, never the outcome's
// landing= field, which a prompt-injected Box controls. With opened false,
// err is set only for a relay or draft-PR-create failure or errAbandoned.
func (s prLander) adoptRelayedBranch(num string, result dispatch.Result) (url string, opened bool, err error) {
	branch, m := s.mediationFor(num)
	url, _, _, err = m.Open(num, branch, result, FallbackDefault)
	if err != nil {
		if errors.Is(err, errAbandoned) || errors.Is(err, errRelayBundle) || errors.Is(err, errCreateDraftPR) {
			return "", false, err
		}
		return "", false, nil
	}
	return url, true, nil
}
