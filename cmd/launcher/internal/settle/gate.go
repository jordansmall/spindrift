package settle

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/promptfence"
	"spindrift.dev/launcher/internal/report"
)

// Settle interprets result and drives num to its terminal label, routing a
// parsed "ready" outcome to the self-heal merge gate. Called immediately after
// a Box exits so each issue settles independently of its wave siblings.
func (s *Settle) Settle(d dispatch.Dispatcher, num string, gen uint64, result dispatch.Result) (st Settlement) {
	defer func() { st = s.flushSettled(d, num) }()
	RecordSettleWarnings(d, num, "", result)
	if result.ParseErr != nil {
		// A malformed outcome line gets the same PR-adoption safety net as no
		// outcome line at all (issue #1898): the Box may still have landed a
		// real, open, green PR before mangling its last print, and ADR 0012
		// reserves agent-failed for "never produced a green PR".
		s.settleUnresolved(num, "", fmt.Sprintf("unparseable outcome line: %v", result.ParseErr))
		return
	}
	if !result.Resolved.Found {
		clsNote := ""
		if result.ClassifyErr != nil {
			fmt.Fprintf(os.Stderr, "    ?? #%s: classify: %v\n", num, result.ClassifyErr)
		} else {
			clsNote = fmt.Sprintf("  class=%s  reason=%s", result.Classification.Class, result.Classification.Reason)
			if result.Classification.ResetAt != nil {
				clsNote += "  resetsAt=" + result.Classification.ResetAt.UTC().Format(time.RFC3339)
			}
		}
		// A read-only Box cut short before any outcome line leaves no ADR 0036
		// synthetic backstop to key off (issue #2253), so the Lander salvages
		// from the run's own evidence: a PR forge adopts the relayed branch and
		// a push-only forge with a BundleRelay (ADR 0039) promotes to Recoverable
		// on a tracker that holds it as a state (local), else parks Failed for
		// `spindrift recover`; either fails an unreviewed run.
		if s.lander.salvage(d, num, gen, result) {
			return
		}
		s.settleUnresolved(num, clsNote, "no outcome in log")
		return
	}

	o := result.Resolved.Outcome
	// The delta-review fallback's follow-up files through the same pass below,
	// so it dedups and tallies as any land-pass finding. A blocked outcome
	// landed nothing, and an unreviewed ready is rejected below, so both file none.
	if o.Status == outcome.StatusReady && !passmanifest.UnreviewedReady(result.Passes) {
		if raw, ok := droppedLandDeltaIntent(num, s.agentBranch(num), gen, o.Landing, result.Passes); ok {
			result.IssueIntents = append(slices.Clone(result.IssueIntents), raw)
			result.IssueIntentsFound = true
		}
	}
	// Ahead of the status switch so findings file on every status (issue
	// #2019); best-effort, so a filing failure never changes the landing.
	filed := fileIssueIntentsDetailed(s.cfg.Progress, s.it, num, result, s.cfg.FindingLabel, "")
	reportFiled(s.cfg.Progress, num, filed)
	// Best-effort, like reportFiled (issue #3811).
	postSkippedComment(s.it, num, filed)

	// An already-resolved claim with commits behind it must not close the
	// issue (issue #4016, ADR 0039). The Box's harness demotes one it can
	// count commits for to a synthetic blocked line; an outbox bundle is the
	// launcher's own evidence of commits the claim still stands over.
	if o.Status == outcome.StatusAlreadyResolved && s.bundlePresent(num) {
		o.Status = outcome.StatusBlocked
		o.Note = fmt.Sprintf("agent reported already-resolved but a bundle of commits exists for %s", s.agentBranch(num))
	}

	switch o.Status {
	case outcome.StatusBlocked:
		// A synthetic status=blocked (the ADR 0036 backstop) may cover a Box cut
		// short before its final print (issue #2224), so the Lander salvages
		// from the driver's last genuine self-report (issue #2223). A genuine
		// status=blocked is authoritative and still parks Failed below.
		if result.Resolved.Provenance == outcome.ProvenanceSynthetic && s.lander.salvage(d, num, gen, result) {
			return
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: o.Landing, Status: Status(o.Status), Detail: "!! " + o.Note})
		s.transitionState(num, ForReason(dispatchrecord.ReasonBlocked), o.Note)
		// A read-only Box never pushes in-box (issue #1933), so its outbox
		// bundle and PR intent would be stranded without this relay, on any
		// forge (issue #1946). Best-effort: it never changes the outcome above.
		if errors.Is(s.relayBlockedWork(num, gen, result), errAbandoned) {
			return
		}
		s.postNoteComment(num, noteKindBlocked, o.Note)
		s.postUsageComment(num, d)
	case outcome.StatusReady:
		// A ready the land pass did not report is not trusted (issue #5973):
		// land nothing, and never reach selfHeal.
		if passmanifest.UnreviewedReady(result.Passes) {
			s.failUnreviewed(d, num, result)
			return
		}
		// Posted before landingRef so a PR that cannot open, or an abandoned
		// settle, still leaves the findings on the tracker.
		if passmanifest.ApprovedCommitLanded(result.Passes) {
			s.postNoteComment(num, noteKindDeltaFindings, o.Note)
		}
		pr, ok := s.lander.landingRef(d, num, gen, result)
		if !ok {
			return
		}
		landing, reason, err := s.selfHeal(d, num, gen, pr, result.Passes)
		if errors.Is(err, errAbandoned) {
			// Another actor owns the issue, so a usage comment would be noise.
			return
		}
		if landing == landingFailed {
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Status: StatusFailed, Detail: "!! " + reason})
		}
		s.postUsageComment(num, d)
	case "merged":
		// status=merged is off-script: no prompt asks for it, so o.Landing has
		// no legitimate provenance and settleReportedMerge ignores it. It is
		// absent from lib/prompt-contract.nix's outcomeStatusSets (issue
		// #2504), hence the literal.
		if errors.Is(s.lander.settleReportedMerge(num, gen), errAbandoned) {
			return
		}
		s.postUsageComment(num, d)
	case outcome.StatusAmbiguous:
		// A contradictory spec halted the Box before scouting (issue #2275): a
		// clean stop, never agent-failed. The Box has no fragment to post its
		// questions, so settle posts o.Note host-side.
		if o.Note != "" {
			if err := s.it.Comment(num, o.Note); err != nil {
				fmt.Fprintf(os.Stderr, "    ?? #%s: could not post ambiguous-spec comment: %v\n", num, err)
			}
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: o.Landing, Status: Status(o.Status), Detail: "note=" + o.Note})
		s.transitionState(num, ForReason(dispatchrecord.ReasonAmbiguous), o.Note)
		s.postUsageComment(num, d)
	case outcome.StatusAlreadyResolved:
		// Already on the default branch: a success with no PR to carry
		// Closes #<N> (issue #4015), so settle closes the issue itself.
		msg := "Closing this issue as completed: the work it asks for is already complete on the default branch."
		if o.Note != "" {
			msg += "\n\n" + o.Note
		}
		if err := s.it.Comment(num, msg); err != nil {
			fmt.Fprintf(os.Stderr, "    ?? #%s: could not post already-resolved comment: %v\n", num, err)
		}
		s.cfg.Progress.Step(Step{Key: num, Landing: o.Landing, Status: Status(o.Status), Detail: "note=" + o.Note})
		s.transitionState(num, ForReason(dispatchrecord.ReasonAlreadyResolved), o.Note)
		s.closeResolvedIssue(num)
		s.postUsageComment(num, d)
	default:
		s.cfg.Progress.Step(Step{Key: num, Landing: o.Landing, Status: Status(o.Status)})
		// Never transitions, so Settled never sees this Dispatch. o.Status is
		// Box-controlled, so the banner prints the in-progress state, never
		// the status itself.
		s.latchUnrecorded(num, ForReason(dispatchrecord.ReasonOffScript), "")
		s.postUsageComment(num, d)
	}
	return
}

// RecordSettleWarnings is the one seam that prints a settle's rejection
// warnings to stderr and records result.Warnings plus those rejections to d's
// sidecar (issue #3744). tag prefixes every entry ("fix pass N: " for a fix
// pass); an empty fix-pass batch records nothing, so a clean pass cannot
// delete an earlier run's file. An issue-intent or thread-reply rejection
// leaves no other trace, so it always warns; dispatch's scan already warns
// when every comment or pr-intent line was rejected, so for those two this
// adds only the mixed case.
func RecordSettleWarnings(d dispatch.Dispatcher, num, tag string, result dispatch.Result) {
	var rejections []string
	if result.CommentFound {
		rejections = appendRejection(rejections, "comment", result.CommentRejected)
	}
	if result.PRIntentFound {
		rejections = appendRejection(rejections, "pr-intent", result.PRIntentRejected)
	}
	rejections = appendRejection(rejections, "issue-intent", result.IssueIntentsRejected)
	rejections = appendRejection(rejections, "thread-reply", result.ThreadDispositionsRejected)

	batch := slices.Concat(result.Warnings, rejections)
	if tag != "" {
		for i, w := range batch {
			batch[i] = tag + w
		}
	}
	for _, w := range rejections {
		dispatch.PrintWarning(num, tag+w)
	}
	if tag != "" && len(batch) == 0 {
		return
	}
	d.RecordWarnings(batch)
}

// appendRejection adds a warning naming the actual cause -- nonce-mismatched,
// malformed, or both (issues #2976, #3670) -- when r holds any rejection.
func appendRejection(warnings []string, channel string, r outcome.Rejections) []string {
	if r.Total() == 0 {
		return warnings
	}
	return append(warnings, fmt.Sprintf("%d %s %s line(s) rejected", r.Total(), r.Cause(), channel))
}

// settleUnresolved is the shared safety net for a box result carrying no usable
// outcome line. clsNote is classification detail to log alongside a
// confirmed-missing PR, empty for the ParseErr case, which never classifies.
func (s *Settle) settleUnresolved(num, clsNote, missingNote string) {
	branch := s.agentBranch(num)

	res, prErr := forge.ResolveOpenPR(s.cf, branch)
	if prErr != nil {
		s.cfg.Progress.Step(Step{Key: num, Status: StatusMissing, Detail: strings.TrimPrefix(clsNote+fmt.Sprintf("  note=PR lookup failed: %v", prErr), "  ")})
		return
	}
	if !res.Found {
		s.cfg.Progress.Step(Step{Key: num, Status: StatusMissing, Detail: strings.TrimPrefix(clsNote+"  note="+missingNote, "  ")})
		// Folded into the note so the settled record is diagnosable on disk
		// (issue #3627).
		note := missingNote + clsNote
		s.transitionState(num, ForReason(dispatchrecord.ReasonNoOutcome), note)
		return
	}
	// No transitionState, draft or not (issue #1654): an open PR is a real
	// result, and ADR 0012 reserves agent-failed for "never produced a green
	// PR". A non-draft PR only got that way via the launcher's own MarkReady
	// at green (issue #1651).
	s.cfg.Progress.Step(Step{Key: num, Landing: res.URL, Status: StatusBlocked, Detail: fmt.Sprintf("note=no outcome line; PR on %s left for manual adopt", branch)})
}

// Transition moves num from one dispatch state to v's state and is the one
// place a refused TransitionState (a status-lifecycle tracker that could not
// move the card, issue #6353) is recognised. A refusal is commented, since
// the card would otherwise carry no trace of it, and settles as
// transition-refused keeping v's state, since the displaced outcome still
// happened; otherwise v and note come back unchanged. The TransitionState
// error is returned for the caller to log.
func Transition(it forge.IssueTracker, num string, from forge.DispatchState, v Verdict, note string) (Verdict, string, error) {
	err := it.TransitionState(num, from, v.State())
	refusal, _ := forge.CommentRefusal(it, num, err)
	if refusal == nil {
		return v, note, err
	}
	// The displaced reason and note ride in the new note: a merged PR whose
	// card could not reach Done still landed.
	displaced := v.Reason()
	if note != "" {
		displaced += ": " + note
	}
	return refused(v), fmt.Sprintf("%s (settle reason was %s)", refusal.Error(), displaced), err
}

// TransitionLive is a live launcher's best-effort move off in-progress: it logs
// a failed write rather than returning it. clearReleaseRecord (nil disables it) drops
// num's release record, but only once the write landed: a failed one
// leaves the issue in progress for recover to count again.
func TransitionLive(it forge.IssueTracker, num string, v Verdict, note string, clearReleaseRecord func(num string) error) (Verdict, string) {
	v, note, err := Transition(it, num, forge.InProgress, v, note)
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not transition to state %s: %v\n", num, v.State(), err)
	case clearReleaseRecord != nil:
		if err := clearReleaseRecord(num); err != nil {
			fmt.Fprintf(os.Stderr, "    ?? #%s: could not clear release record: %v\n", num, err)
		}
	}
	return v, note
}

// boxFailedNote is the note a failed Box settles with: the out-of-memory kill,
// when one fired, ahead of the failure's own note.
func boxFailedNote(result dispatch.Result) string {
	note := result.FailureNote()
	if result.OOMKill == nil {
		return note
	}
	if note == "" {
		return result.OOMKill.String()
	}
	return result.OOMKill.String() + "; " + note
}

// settleBoxFailed settles num's failed Box inline. Unlike Settle.transitionState
// it never latches for flushSettled and never skips an Unclaimed issue.
func settleBoxFailed(d dispatch.Dispatcher, it forge.IssueTracker, num string, result dispatch.Result, clearReleaseRecord func(num string) error) Settlement {
	reason := dispatchrecord.ReasonBoxFailed
	if result.OOMKill != nil {
		reason = dispatchrecord.ReasonOOMKilled
	}
	v, note := TransitionLive(it, num, ForReason(reason), boxFailedNote(result), clearReleaseRecord)
	// Records even on a failed write (issue #3627): the record is what the
	// host decided, not whether the tracker write landed.
	return SettledBy(d, dispatchkey.Issue(num), v, note)
}

// settledLatch is one issue's most recently latched decision (terminal, or an
// unrecorded in-progress one), awaiting flushSettled (issue #3627).
type settledLatch struct {
	// verdict's reason is the status= class of the path that latched, the
	// vocabulary the path already prints (fix-exhausted, ci-red,
	// merge-guard-hit, ...).
	verdict Verdict
	note    string
	// unrecorded marks a decision for a Dispatch that never transitions
	// (blockHandoff, the off-script status), so flushSettled returns it without
	// a Record or report.
	unrecorded bool
}

// transitionState is a best-effort dispatch-state transition that logs but
// does not propagate errors. note is the most specific reason live at the
// call site, "" where none exists; v carries that site's status= class and
// the state it fixes.
func (s *Settle) transitionState(num string, v Verdict, note string) {
	// An unclaimed issue (issue #4076) never went agent-in-progress, so there
	// is nothing to leave and no agent-failed to apply here — only a real
	// merge (Complete, below) commits tracker state.
	if s.cfg.Unclaimed && v.State() != forge.Complete {
		return
	}
	v, note = TransitionLive(s.it, num, v, note, s.cfg.ClearReleaseRecord)
	// Latched, not emitted (issue #3627): verifyMerged can demote a
	// Complete to Failed on the same run, and emitting per call would let
	// the stale Complete race the real Failed to the daemon. Last write
	// wins. Locked because dispatchWave settles issues concurrently.
	s.settledMu.Lock()
	if s.settledLatch == nil {
		s.settledLatch = make(map[string]settledLatch)
	}
	s.settledLatch[num] = settledLatch{verdict: v, note: note}
	s.settledMu.Unlock()
}

// latchUnrecorded latches an in-progress decision no transition backs, for
// flushSettled to return as the Settlement without recording it. It never
// displaces a terminal latch, so that latch's dispatch_settled op still lands.
func (s *Settle) latchUnrecorded(num string, v Verdict, note string) {
	s.settledMu.Lock()
	defer s.settledMu.Unlock()
	if s.settledLatch == nil {
		s.settledLatch = make(map[string]settledLatch)
	}
	if prev, ok := s.settledLatch[num]; ok && !prev.unrecorded {
		return
	}
	s.settledLatch[num] = settledLatch{verdict: v, note: note, unrecorded: true}
}

// flushSettled settles num's latched decision, if any, exactly once
// (issue #3627); defer it at every settle entry point. A terminal latch is
// emitted as one dispatch_settled op; an unrecorded one is only returned. The
// returned Settlement is that decision, zero when nothing latched.
func (s *Settle) flushSettled(d dispatch.Dispatcher, num string) Settlement {
	s.settledMu.Lock()
	rec, ok := s.settledLatch[num]
	pr := s.prLatch[num]
	_, owned := s.reportKey[num]
	_, recovering := s.recovering[num]
	delete(s.settledLatch, num)
	delete(s.prLatch, num)
	delete(s.reportKey, num)
	delete(s.recovering, num)
	s.settledMu.Unlock()
	if !ok {
		return Settlement{}
	}
	if rec.unrecorded {
		return Settlement{Verdict: rec.verdict, Note: rec.note}
	}
	if owned {
		// A Chore owns this issue (SettlePatch) and already sent its one
		// terminal record; an issue-keyed one would be a kind mismatch
		// (issue #4966).
		return Settlement{Verdict: rec.verdict, PRURL: pr, Note: rec.note}
	}
	ds := hostop.DispatchSettled{Note: rec.note, PRURL: pr}
	if d != nil && dispatchrecord.ReasonLanded(rec.verdict.Reason()) && pr != "" {
		ds.MergeCommit = readMergeCommit(s.cfg.Capabilities.MergeCommitReader, "#"+num, pr, os.Stderr)
	}
	if d == nil {
		// A nil Dispatcher has no Record, so nothing is appended: the primary
		// log's stamp may name an unrelated one.
		return settled(dispatchkey.Issue(num), "", rec.verdict, ds, nil, recovering)
	}
	ds.RecordID = d.RecordID()
	var path string
	if s.cfg.LogPath != nil {
		path = s.cfg.LogPath(num)
	}
	// An adopt's Dispatcher never Ran: it carries the prior Record's ID when a
	// fix or conflict pass adopted it, else none and the stamp supplies it.
	return settledPrior(dispatchkey.Issue(num), path, rec.verdict, ds, d.Drivers(), recovering)
}

// Settled is the single terminal-record emitter for every settle path (only
// LateMerges' reconcile upgrade appends outside it): it records ds, with v's
// State and Reason, as a dispatch_settled op in the primary Pass log and the
// Record store, then reports it. Best-effort; see
// dispatchrecord.AppendSettled for what gates the append.
func Settled(key dispatchkey.Key, logPath string, v Verdict, ds hostop.DispatchSettled, drivers *driver.Set) Settlement {
	return settled(key, logPath, v, ds, drivers, false)
}

// settled is Settled, its report carrying an outcome when recovering: only a
// recover run's settled record does (issue #8463).
func settled(key dispatchkey.Key, logPath string, v Verdict, ds hostop.DispatchSettled, drivers *driver.Set, recovering bool) Settlement {
	if v.reason == "" {
		panic("settle: Settled needs a Verdict from ForReason, not the zero value")
	}
	if v.State() == forge.InProgress {
		panic("settle: Settled got an in-progress Verdict; those reasons are never recorded")
	}
	ds.State, ds.Reason = v.State().String(), v.Reason()
	dispatchrecord.RecordSettled(os.Stderr, key.String(), logPath, ds, drivers)
	if recovering {
		report.RecoverSettled(key, recoverOutcome(v), ds.State, ds.Reason, ds.Note, ds.PRURL, ds.RecordID)
	} else {
		report.Settled(key, ds.State, ds.Reason, ds.Note, ds.PRURL, ds.RecordID)
	}
	return Settlement{Verdict: v, PRURL: ds.PRURL, Note: ds.Note}
}

// recoverOutcome is how a recover run's settled record reads. Released goes
// first by reason because a release is dispatchable, not complete.
func recoverOutcome(v Verdict) report.Outcome {
	switch {
	case v.Reason() == dispatchrecord.ReasonReleased:
		return report.OutcomeReleased
	case v.State() == forge.Complete:
		return report.OutcomeLanded
	}
	return report.OutcomeParked
}

// RecoverSettled is settledPrior for a recover run's terminal settle, whose
// report carries the outcome (issue #8463).
func RecoverSettled(key dispatchkey.Key, logPath string, v Verdict, ds hostop.DispatchSettled, drivers *driver.Set) Settlement {
	return settledPrior(key, logPath, v, ds, drivers, true)
}

// settledPrior is Settled for a Dispatch that never Ran and so minted no
// Record ID (recover's, an adopt's): the Record it settles is the prior
// Dispatch's, so a ds with no RecordID takes the one stamped at the head of
// logPath. Use it only where that prior Record is genuinely the target.
func settledPrior(key dispatchkey.Key, logPath string, v Verdict, ds hostop.DispatchSettled, drivers *driver.Set, recovering bool) Settlement {
	if ds.RecordID == "" && logPath != "" {
		if s, ok := dispatchrecord.ReadStamp(logPath); ok {
			ds.RecordID = s.RecordID
		}
	}
	return settled(key, logPath, v, ds, drivers, recovering)
}

// SettledBy settles d's own Record: the terminal state of a Dispatch that was
// Run (or failed trying), keyed by what d minted. A Dispatch that failed before
// minting a Record ID appends nothing rather than touching an earlier one.
func SettledBy(d dispatch.Dispatcher, key dispatchkey.Key, v Verdict, note string) Settlement {
	return Settled(key, d.LogPath(), v, hostop.DispatchSettled{RecordID: d.RecordID(), Note: note}, d.Drivers())
}

// latchPR records the PR num's gate is working, for flushSettled to name on
// the settled record. Only host-proven URLs latch, each at its source: Open's
// result, the agent branch's open PR, and settleAdopted's prURL. The Box's own
// landing= is never latched. Latching is not tied to merge, so a red-CI or
// failed landing still names its PR.
func (s *Settle) latchPR(num, pr string) {
	s.settledMu.Lock()
	defer s.settledMu.Unlock()
	if s.prLatch == nil {
		s.prLatch = make(map[string]string)
	}
	s.prLatch[num] = pr
}

// keyFor is the key num's report records go out under.
func (s *Settle) keyFor(num string) dispatchkey.Key {
	s.settledMu.Lock()
	defer s.settledMu.Unlock()
	if k, ok := s.reportKey[num]; ok {
		return k
	}
	return dispatchkey.Issue(num)
}

// Note kinds name a host-posted note in postNoteComment's failure log.
const (
	noteKindBlocked       = "blocked-note"
	noteKindDeltaFindings = "delta-review-findings"
)

// postNoteComment posts note host-side: the Box has no write token, so its
// blocked note travels via the outcome note= field (issue #1917), as do the
// delta-review findings of a ready that landed the approved commit (issue
// #8549). kind names the note in the failure log. Best-effort, matching
// postUsageComment's log-but-don't-propagate contract.
func (s *Settle) postNoteComment(num, kind, note string) {
	if note == "" {
		return
	}
	if err := s.it.Comment(num, note); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not post %s comment: %v\n", num, kind, err)
	}
}

// recordLanding persists landing onto the tracker issue via the optional
// LandingRecorder (ADR 0029), then the pass that produced it. An empty
// landing is a no-op, so it never clears a recorded ref; a failed landing
// write skips the pass write so the pair never disagrees. Best-effort.
func (s *Settle) recordLanding(num, landing string, passes []passmanifest.Entry) {
	if s.landing == nil || landing == "" {
		return
	}
	if err := s.landing.RecordLanding(num, landing); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not record landing: %v\n", num, err)
		return
	}
	s.recordLandingPass(num, passes)
}

// recordLandingPass persists which pass produced the landing just recorded
// (issue #2983): the last entry with OutcomeFound, else the last entry. It runs
// only from recordLanding, never off the Box-controlled outcome line (issue
// #5189). With no manifest evidence it clears the pass, so a landing written without
// it (e.g. by `spindrift recover`) never inherits an earlier run's.
// Best-effort.
func (s *Settle) recordLandingPass(num string, passes []passmanifest.Entry) {
	if s.landingPass == nil {
		return
	}
	var entry passmanifest.Entry
	if len(passes) > 0 {
		entry = passes[len(passes)-1]
	}
	for i := len(passes) - 1; i >= 0; i-- {
		if passes[i].OutcomeFound {
			entry = passes[i]
			break
		}
	}
	if err := s.landingPass.RecordLandingPass(num, entry.Pass, entry.Kind); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not record landing pass: %v\n", num, err)
	}
}

// reportCloseErr logs a close failure; a failed close never fails settle.
func reportCloseErr(num string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not close issue: %v\n", num, err)
	}
}

// closeIssue closes num through the tracker's optional MergeCloser (issue
// #1892), a backstop for github's auto-close, which needs a literal Closes
// #<N> in the PR body. Not IssueCloser, so it is a no-op for local, whose
// closed: axis is reconcile's alone (ADR 0029). Reports whether the tracker implements MergeCloser.
func (s *Settle) closeIssue(num string) bool {
	closer, ok := forge.As[forge.MergeCloser](s.it)
	if !ok {
		return false
	}
	reportCloseErr(num, closer.CloseMergedIssue(num))
	return true
}

// closeResolvedIssue closes num for a status=already-resolved outcome (issue
// #4017). With no merge, reconcile would never close a local issue, so this is
// the one direct close outside ADR 0029's reconcile-only closed: axis. It uses
// MergeCloser when present, else IssueCloser.
func (s *Settle) closeResolvedIssue(num string) {
	if s.closeIssue(num) {
		return
	}
	if closer, ok := forge.As[forge.IssueCloser](s.it); ok {
		reportCloseErr(num, closer.CloseIssue(num))
	}
}

// unreviewedLanding is the landing= value for an unreviewed fail: the outcome
// line's own when there is one, else the issue's derived agent branch.
func (s *Settle) unreviewedLanding(num string, result dispatch.Result) string {
	if result.Resolved.Found {
		return result.Resolved.Outcome.Landing
	}
	return s.agentBranch(num)
}

// failUnreviewed settles num as agent-failed for a run the review loop never
// carried through its land pass: a ready from another pass (issue #5973) or a
// signal-killed run stopped before land (issue #5984). Nothing is landed and
// selfHeal never runs. When the land pass and its format retries printed only
// rejected outcome lines, the reason names that format and quotes the last
// attempt instead.
func (s *Settle) failUnreviewed(d dispatch.Dispatcher, num string, result dispatch.Result) {
	landing := s.unreviewedLanding(num, result)
	reason, note := dispatchrecord.ReasonUnreviewed, dispatchrecord.UnreviewedNote
	body := "The run's review loop stopped before its land pass finished, so the work was never reviewed and landed; nothing was landed."
	commentKind := "unreviewed"
	if line, why, ok := passmanifest.RejectedLastAttempt(result.Passes); ok {
		reason = dispatchrecord.ReasonMarkerRejected
		commentKind = "marker-rejected"
		note = fmt.Sprintf("the Driver's final %s line was rejected (%s): %q", outcome.Token, why, line)
		body = fmt.Sprintf("The Driver's final %s line was rejected (%s), so the run could not settle; nothing was landed. Its last rejected line:\n\n%s\n\n`MARKER_FORMAT_RETRIES` caps how many times the Driver is asked to reprint it.", outcome.Token, why, promptfence.Block(line))
	}
	s.cfg.Progress.Step(Step{Key: num, Landing: landing, Status: StatusFailed, Detail: "!! " + note})
	s.transitionState(num, ForReason(reason), note)
	retry := "re-apply the dispatch label"
	if s.cfg.DispatchLabel != "" {
		retry = fmt.Sprintf("re-apply `%s`", s.cfg.DispatchLabel)
	}
	if err := s.it.Comment(num, body+" To re-run it, "+retry+"."); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not post %s comment: %v\n", num, commentKind, err)
	}
	s.postUsageComment(num, d)
}

// SettleBoxFailed moves num off in-progress to Failed after its Box failed (oom-killed when the out-of-memory killer fired in it), and returns the settlement recorded.
func (s *Settle) SettleBoxFailed(d dispatch.Dispatcher, num string, result dispatch.Result) Settlement {
	return settleBoxFailed(d, s.it, num, result, s.cfg.ClearReleaseRecord)
}
