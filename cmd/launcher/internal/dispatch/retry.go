package dispatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/runner"
)

// isPermanentPreDispatchErr reports whether err carries an errno no retry can
// clear: the path itself is unusable, unlike a transient I/O or permission
// error. EACCES stays out because a log directory's mode can be fixed
// mid-run (issue #5451).
func isPermanentPreDispatchErr(err error) bool {
	return errors.Is(err, syscall.ENAMETOOLONG) || errors.Is(err, syscall.ELOOP)
}

// dispatchWithRetry calls once until it exits zero, the failure is terminal, or
// a cap is exhausted. A 429 with a known reset holds until that time, consuming
// the cap only when the previous iteration also held; other transients back off
// linearly. It covers Run and Fix alike (issue #441). A zero-exit box printing
// no SPINDRIFT_OUTCOME line is classified like a non-zero exit (issue #565).
func (d *Dispatch) dispatchWithRetry(logPath string, once func(resumeAfterHold bool) error) Disposition {
	holdCount := 0
	transientCount := 0
	prevWasHold := false
	// prevRedispatched covers any re-dispatch, hold or backoff. prevWasHold is
	// purely hold-cap accounting below and must not be repurposed for it.
	prevRedispatched := false

	for {
		resumeAfterHold := prevRedispatched
		// Reset here, not in runOnce: an attempt that fails before reaching
		// os.Create must not be judged against a prior attempt's log.
		d.attemptLog = nil
		err := once(resumeAfterHold)
		// Per iteration only: the next attempt still writes logPath itself,
		// whichever file this one settles from.
		attemptLogPath := d.reclaimAttemptLog(logPath)

		var cls driver.Classification
		if err == nil {
			result := d.successResult(attemptLogPath)
			if result.Resolved.Found || result.ParseErr != nil || result.ClassifyErr != nil {
				return Succeeded(result)
			}
			if result.Classification.Class != driver.Transient {
				return Succeeded(result)
			}
			if pr, prErr := d.cfg.OpenPRForIssue(d.number); prErr == nil && pr.Found {
				// The box's work already landed a PR; re-dispatching would
				// duplicate it. Let settle's own PR lookup route it (issue #565).
				return Succeeded(result)
			}
			cls = result.Classification
		} else {
			if errors.Is(err, runner.ErrAlreadyRunning) {
				return Skipped()
			}
			if errors.Is(err, errKilled) {
				// The abort already released this issue; waves abandons it before
				// reading its Disposition (issues #3521, #8021). A runner reports a
				// kill only via Factory.Kill, which closes the kill latch before
				// calling runner.Kill, so that release has already happened.
				return Failed(Result{})
			}

			var pErr preDispatchErr
			if errors.As(err, &pErr) {
				// Nothing was dispatched (issues #2575, #5444), so logPath may
				// hold earlier content: neither settledOutcome nor
				// ClassifyTransient may be trusted against it.
				if isPermanentPreDispatchErr(pErr) {
					fmt.Fprintf(os.Stdout, "    !! #%s: pre-dispatch failed permanently\n", d.number)
					return Failed(Result{Err: pErr})
				}
				transientCount++
				if transientCount > d.cfg.Policy.Max {
					fmt.Fprintf(os.Stdout, "    !! #%s: pre-dispatch retry cap exhausted (%d)\n",
						d.number, d.cfg.Policy.Max)
					// Result.Err is the "never launched" carrier the caller's
					// ReportFailureReason prints, so no ?? line here.
					return Failed(Result{Err: pErr})
				}
				fmt.Fprintf(os.Stderr, "    ?? #%s: %v\n", d.number, pErr)
				backoff := d.cfg.Policy.Backoff(d.clock).Duration(transientCount)
				fmt.Fprintf(os.Stdout, "    .. #%s: pre-dispatch failed; retry %d/%d in %s\n",
					d.number, transientCount, d.cfg.Policy.Max, backoff)
				d.sleepOrKilled(backoff)
				// prevRedispatched/prevWasHold stay as they were, so the retry
				// repeats the attempt that failed.
				continue
			}

			if result, ok := d.settledOutcome(attemptLogPath); ok {
				// A non-zero exit still settles on a genuine outcome the box
				// printed before dying (issue #2075): reclassifying it would
				// re-spend the tokens a post-hold resume preserved. A limit-hit
				// box prints no outcome and falls through to classification.
				return Succeeded(result)
			}

			var clsErr error
			cls, clsErr = d.classify(attemptLogPath)
			if clsErr != nil {
				fmt.Fprintf(os.Stderr, "    ?? #%s: classify error: %v\n", d.number, clsErr)
				return Failed(Result{KilledBySignal: runner.KilledBySignal(err), OOMKill: oomKillOf(err)})
			}

			if cls.Class == driver.Terminal {
				result := Result{KilledBySignal: runner.KilledBySignal(err), OOMKill: oomKillOf(err)}
				if logIsEmpty(attemptLogPath, d.attemptStampLen) {
					// A box that ran leaves something in its log, so an empty
					// log means it never launched (a pre-Box registry-proxy or
					// outbox-setup error, issue #3119): report that error
					// rather than a reason-free "FAILED".
					result.Err = err
				}
				return Failed(result)
			}
		}

		if cls.Reason == driver.RateLimit && cls.ResetAt != nil {
			// A hold following another hold means the token never recovered, so
			// it consumes the cap. A hold after any other iteration is free.
			if prevWasHold {
				holdCount++
			}
			if holdCount >= d.cfg.Policy.Max {
				fmt.Fprintf(os.Stdout, "    !! #%s: hold cap exhausted (%d consecutive no-progress hold(s))\n",
					d.number, d.cfg.Policy.Max)
				return Failed(Result{Err: fmt.Errorf(
					"%w: model-account limit still in force after %d hold(s)",
					ErrLimitExhausted, holdCount)})
			}
			wait := cls.ResetAt.Sub(d.clock.Now()) + d.cfg.Policy.Jitter
			if wait < 0 {
				wait = d.cfg.Policy.Jitter
			}
			fmt.Fprintf(os.Stdout, "    .. #%s: rate limit; holding until %s\n",
				d.number, cls.ResetAt.UTC().Format("15:04 UTC"))
			// The re-dispatch's repeated box record marks the end of the wait.
			report.LimitWait(*cls.ResetAt)
			d.sleepOrKilled(wait)
			prevWasHold = true
			prevRedispatched = true
			continue
		}

		// 529/overloaded, network, or a 429 with no known reset time.
		prevWasHold = false
		prevRedispatched = true
		transientCount++
		if transientCount > d.cfg.Policy.Max {
			fmt.Fprintf(os.Stdout, "    !! #%s: transient retry cap exhausted (%d)\n",
				d.number, d.cfg.Policy.Max)
			return Failed(Result{OOMKill: oomKillOf(err)})
		}
		backoff := d.cfg.Policy.Backoff(d.clock).Duration(transientCount)
		fmt.Fprintf(os.Stdout, "    .. #%s: transient (%s); retry %d/%d in %s\n",
			d.number, cls.Reason, transientCount, d.cfg.Policy.Max, backoff)
		if cls.Reason == driver.RateLimit {
			// A Driver that reports no reset still waits a backoff.
			report.LimitWait(time.Time{})
		}
		d.sleepOrKilled(backoff)
	}
}

// logIsEmpty reports whether logPath is missing or holds nothing past the
// stampLen bytes of dispatch_start stamp runOnce wrote at its head, the "box
// never launched" signal behind Result.Err (issue #3119). A stat error other
// than not-exist counts as non-empty: no evidence the box never launched.
func logIsEmpty(logPath string, stampLen int64) bool {
	info, err := os.Stat(logPath)
	if err != nil {
		return os.IsNotExist(err)
	}
	return info.Size() <= stampLen
}

// successResult parses logPath's outcome line after a zero-exit dispatch,
// falling back to a best-effort classification when no line parses. It settles
// only on a genuine or synthetic outcome, never the unauthenticated self-report
// tier. The scan is not nonce-gated (ADR 0055): the freshness boundary is
// structural, since the in-box extractor guarantees the line leads the box's
// log.
func (d *Dispatch) successResult(logPath string) Result {
	resolved, err := outcome.Resolve([]outcome.PassLog{{Path: logPath}}, d.cfg.Kind)
	if err != nil {
		return Result{ParseErr: err}
	}
	if resolved.Found && resolved.IsGenuineOrSynthetic() {
		return d.outcomeResult(logPath, resolved)
	}
	cls, clsErr := d.classify(logPath)
	return Result{Classification: cls, ClassifyErr: clsErr}
}

// outcomeResult builds the fully populated Result for a parsed outcome,
// gathering the comment, PR-intent and issue-intent signals from whichever
// carrier BOX_SIGNAL_CARRIER selects (issue #3725). Shared by the zero-exit
// and non-zero-exit settled paths (issue #2075).
func (d *Dispatch) outcomeResult(logPath string, resolved outcome.Resolved) Result {
	var warnings []string
	warn := func(format string, a ...any) {
		w := fmt.Sprintf(format, a...)
		PrintWarning(d.number, w)
		warnings = append(warnings, w)
	}
	comment, commentFound, commentRejected, commentErr := outcome.LastCommentLineInLog(logPath, d.nonce)
	if commentErr != nil {
		warn("comment scan: %v", commentErr)
	}
	prIntent, prIntentFound, prIntentRejected, prIntentErr := outcome.LastPRIntentInLog(logPath, d.nonce)
	if prIntentErr != nil {
		warn("pr-intent scan: %v", prIntentErr)
	}
	issueIntents, issueIntentsRejected, issueIntentsErr := outcome.AllIssueIntentLinesInLog(logPath, d.nonce)
	if issueIntentsErr != nil {
		warn("issue-intent scan: %v", issueIntentsErr)
	}
	threadReplies, threadRepliesRejected, threadRepliesErr := outcome.ThreadRepliesInLog(logPath, d.nonce, d.botOnly)
	if threadRepliesErr != nil {
		warn("thread-reply scan: %v", threadRepliesErr)
	}
	// Under the socket carrier the log scan only warns: a marker line in the
	// log (a Box or an untrusted echo wrote one anyway) is stale and must
	// contribute no data, rejected lines included. A line that failed to
	// verify still warns: it is as stale as a verifying one. d.signalBuffer
	// is the sole source of truth here.
	if d.cfg.signalCarrierSocket() {
		warnStaleMarker := func(channel string, found bool, rejected outcome.Rejections) {
			if !found && rejected.Total() == 0 {
				return
			}
			warn("%s marker line found in log under BOX_SIGNAL_CARRIER=socket; ignored", channel)
		}
		warnStaleMarker("comment", commentFound, commentRejected)
		warnStaleMarker("pr-intent", prIntentFound, prIntentRejected)
		warnStaleMarker("issue-intent", len(issueIntents) > 0, issueIntentsRejected)
		warnStaleMarker("thread-reply", len(threadReplies) > 0, threadRepliesRejected)
		comment, commentFound, prIntent, prIntentFound, issueIntents = signalResultFromBuffer(d.signalBuffer)
		threadReplies = d.signalBuffer.ThreadReplies()
		commentRejected, prIntentRejected, issueIntentsRejected, threadRepliesRejected = outcome.Rejections{}, outcome.Rejections{}, outcome.Rejections{}, outcome.Rejections{}
	}
	if resolved.SelfReportError != nil {
		warn("self-report scan: %v", resolved.SelfReportError)
	}
	passes, passesErr := ReadPasses(d.pwd, d.number)
	if passesErr != nil {
		warn("pass-manifest scan: %v", passesErr)
	}
	return Result{
		Resolved: resolved,
		Comment:  comment, CommentFound: commentFound, CommentRejected: commentRejected,
		PRIntent: prIntent, PRIntentFound: prIntentFound, PRIntentRejected: prIntentRejected,
		IssueIntents: issueIntents, IssueIntentsFound: len(issueIntents) > 0, IssueIntentsRejected: issueIntentsRejected,
		ThreadDispositions: threadReplies, ThreadDispositionsRejected: threadRepliesRejected,
		FreshReviews: d.freshReviews,
		Passes:       passes, Warnings: warnings,
	}
}

// reclaimAttemptLog returns the path to settle this attempt from: logPath, or
// wherever a rename moved the attempt's log mid-run -- e.g. another process's
// quarantinePriorRunLogs renaming a live log (issue #3886), which left Settle
// reporting "no outcome in log" though the Box printed one.
func (d *Dispatch) reclaimAttemptLog(logPath string) string {
	if d.attemptLog == nil {
		return logPath
	}
	if info, err := os.Stat(logPath); err == nil && os.SameFile(info, d.attemptLog) {
		return logPath
	}

	dir := filepath.Dir(logPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return logPath
	}
	var moved string
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if os.SameFile(info, d.attemptLog) {
			moved = filepath.Join(dir, entry.Name())
			break
		}
	}
	if moved == "" {
		return logPath
	}

	if _, err := os.Stat(logPath); os.IsNotExist(err) {
		// Rename back, not copy: usage roll-up, drill-in and recover read only
		// the canonical path and its .N siblings, and must count it once.
		if err := os.Rename(moved, logPath); err == nil {
			fmt.Fprintf(os.Stderr, "    !! #%s: attempt log %s was moved mid-run to %s; restored it\n",
				d.number, logPath, moved)
			return logPath
		}
	}
	// logPath is another file now, or the restore failed: leave both alone.
	fmt.Fprintf(os.Stderr, "    !! #%s: attempt log %s was moved mid-run to %s; settling from there\n",
		d.number, logPath, moved)
	return moved
}

// settledOutcome returns the Result for an outcome line printed before a
// NON-ZERO exit, so a run that finished its work and died after emitting its
// verdict (issue #2075) settles on it instead of re-spending the tokens a resume
// preserved. ok=false when none parses, and the caller classifies instead. Like
// successResult it excludes the self-report tier, and is not nonce-gated (ADR
// 0055), with the same leading-line boundary.
func (d *Dispatch) settledOutcome(logPath string) (Result, bool) {
	resolved, err := outcome.Resolve([]outcome.PassLog{{Path: logPath}}, d.cfg.Kind)
	if err != nil || !resolved.Found || !resolved.IsGenuineOrSynthetic() {
		return Result{}, false
	}
	return d.outcomeResult(logPath, resolved), true
}
