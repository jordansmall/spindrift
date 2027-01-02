package settle

import (
	"errors"
	"fmt"
	"time"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/retry"
)

// errAbandoned marks a settle that stopped because another actor now owns the
// issue: a Reclaim (ADR 0024) or the issue's own live Box. The caller must
// post, print and commit nothing further.
var errAbandoned = errors.New("settle: abandoned (terminated, or a live run owns the issue)")

// selfHeal lands num through the Lander New chose.
func (s *Settle) selfHeal(d dispatch.Dispatcher, num, pr string, passes []passmanifest.Entry) (landingResult, string, error) {
	return s.lander.land(d, num, pr, false, passes)
}

// selfHealAdopted is selfHeal for a landing discovered independently of this
// process's own push; only there does the PR Lander require registration
// evidence (see selfHealGate).
func (s *Settle) selfHealAdopted(d dispatch.Dispatcher, num, pr string) (landingResult, string, error) {
	return s.lander.land(d, num, pr, true, nil)
}

// completeLanding is the single Complete-commit gate. It re-checks the sticky
// Registry mark, which may have landed during the forge calls before it: a
// Complete commit on a reclaimed num would leave agent-complete that
// Reconcile's InProgress-only sweep never clears.
func (s *Settle) completeLanding(num string, landed landingResult, reason string) (landingResult, error) {
	if s.terminated(num) {
		return landingFailed, errAbandoned
	}
	// An unclaimed issue (issue #4076) has no InProgress state to leave, so
	// only an actual merge commits Complete.
	if s.cfg.Unclaimed && landed != landingMerged {
		return landed, nil
	}
	s.transitionState(num, ForReason(reason), "")
	return landed, nil
}

// mergedLanding classifies an applyMergeMode reason: only a reason the
// dispatchrecord table marks Landed is a merge that actually landed.
func mergedLanding(reason string) landingResult {
	if dispatchrecord.ReasonLanded(reason) {
		return landingMerged
	}
	return landingManual
}

// catalogRows is the Chore catalog settle consults for merge-by-hand and
// marker facts; a var so tests can swap in synthetic rows.
var catalogRows = chore.Rows

func wearsFindingLabel(row chore.Row, labels []string) bool {
	return row.FindingLabel != "" && containsLabel(labels, row.FindingLabel)
}

// rebaseBudget counts a caller's rebase attempts and transient-push retries
// across its respondToConflict calls.
type rebaseBudget struct{ attempts, pushRetries int }

// rebaseOnConflict is the Code Forge half of a conflict response, shared by
// both Landers: spend one of budget's rebase attempts on ref, returning
// conflictErr once spent. A rebase that itself conflicts runs resolve; a
// clean one leaves the caller to wait out whatever the force-push reset.
func (s *Settle) rebaseOnConflict(num, ref string, cf forge.CodeForge, conflictErr error, budget *rebaseBudget, resolve func() error) (resolved bool, err error) {
	if budget.attempts >= s.cfg.MaxRebaseAttempts {
		return false, conflictErr
	}
	budget.attempts++
	s.cfg.Progress.Step(Step{Key: num, Landing: ref, Status: StatusRebaseRetry, Detail: fmt.Sprintf("attempt=%d/%d", budget.attempts, s.cfg.MaxRebaseAttempts)})
	var rbErr error
	budget.pushRetries, rbErr = s.rebaseRetryingPush(num, ref, cf, budget.pushRetries)
	if errors.Is(rbErr, errAbandoned) {
		return false, rbErr
	}
	if rbErr != nil {
		if errors.Is(rbErr, forge.ErrTransientPushFailure) {
			s.cfg.Progress.Step(Step{Key: num, Landing: ref, Status: StatusRebasePushRetriesExhausted, Detail: fmt.Sprintf("attempts=%d  !! %v", budget.pushRetries, rbErr)})
			return false, rbErr
		}
		if errors.Is(rbErr, forge.ErrMergeConflict) && resolve != nil {
			if err := resolve(); err != nil {
				return false, err
			}
			return true, nil
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: ref, Status: StatusRebaseFailed, Detail: fmt.Sprintf("!! %v", rbErr)})
		return false, rbErr
	}
	return false, nil
}

// rebaseRetryingPush rebases ref through cf, retrying a transient push failure
// from spent retries, and returns the retries used. An errAbandoned result
// still wraps forge.ErrTransientPushFailure, so callers test errAbandoned first.
func (s *Settle) rebaseRetryingPush(num, ref string, cf forge.CodeForge, spent int) (spentAfter int, err error) {
	pushes := s.newRetryLoop(num)
	pushes.maxRetries = s.cfg.MaxRebaseAttempts
	pushes.failed = spent
	err = pushes.run(StatusRebasePushRetry, "", ref,
		func() error { return s.rebase(cf, num, ref) },
		func(err error) bool { return !errors.Is(err, forge.ErrTransientPushFailure) }, nil)
	// run counts the failure that exhausts the budget too; the budget and the
	// exhausted line's attempts= stop at the maximum.
	return min(pushes.failed, s.cfg.MaxRebaseAttempts), err
}

// mergeLoop merges ref through cf, the Code Forge half of an immediate merge
// shared by both Landers. onConflict answers each forge.ErrMergeConflict: nil
// retries the merge, an error ends the loop with it.
func (s *Settle) mergeLoop(num, ref string, cf forge.CodeForge, onConflict func(conflictErr error) error) error {
	checksBlockedAttempts := 0
	transients := s.newRetryLoop(num) // one loop: the transient budget spans every Merge below
	for {
		if s.terminated(num) {
			return errAbandoned
		}
		err := transients.run(StatusMergeTransientRetry, "", ref,
			func() error { return cf.Merge(ref) },
			func(err error) bool { return !errors.Is(err, forge.ErrMergeTransient) }, nil)
		if err == nil {
			return nil
		}
		if errors.Is(err, forge.ErrMergeBlockedByChecks) {
			if checksBlockedAttempts >= s.cfg.MaxRebaseAttempts {
				return err
			}
			checksBlockedAttempts++
			s.cfg.Progress.Step(Step{Key: num, Landing: ref, Status: StatusMergeBlockedByChecks, Detail: fmt.Sprintf("attempt=%d/%d", checksBlockedAttempts, s.cfg.MaxRebaseAttempts)})
			s.clock.Sleep(time.Duration(s.cfg.MergePollInterval) * time.Second)
			continue
		}
		if !errors.Is(err, forge.ErrMergeConflict) {
			return err
		}
		if err := onConflict(err); err != nil {
			return err
		}
	}
}

// transientBackoff builds the jittered linear backoff newRetryLoop hands every
// retryLoop (issue #2095, issue #4649).
func (s *Settle) transientBackoff() retry.LinearBackoff {
	b := s.cfg.Policy.Backoff(s.clock)
	b.Jitter = s.cfg.Policy.Jitter
	return b
}

// relayBoxBundle relays num's outbox bundle in via the Code Forge's optional
// forge.BundleRelay hook, for callers whose Box may have bundled instead of
// pushing. ref is empty, and the call a no-op, without that hook.
func (s *Settle) relayBoxBundle(num string) (ref string, err error) {
	cf := s.cfForNum(num)
	br := forge.ResolveCodeForge(cf).BundleRelay
	if br == nil {
		return "", nil
	}
	ref = s.agentBranch(num)
	if s.cfg.OutboxDir == nil {
		return ref, fmt.Errorf("settle: Config.OutboxDir is unset but the Code Forge implements forge.BundleRelay — every CODE_FORGE=local construction site must supply an OutboxDir resolver")
	}
	if err := s.retryingRelay(num, br).RelayBundle(s.cfg.OutboxDir(num), ref); err != nil {
		return ref, fmt.Errorf("%w: %w", errRelayBundle, err)
	}
	return ref, nil
}
