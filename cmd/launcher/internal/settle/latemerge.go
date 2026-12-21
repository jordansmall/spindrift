package settle

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/flock"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/hostpaths"
)

// LateMergeWindow bounds how far back LateMerges looks, by Record claim time,
// from now or from the last successful sweep, whichever is earlier. Without it
// every run asks the forge about every historical Record whose PR never
// merged, so the cost grows with history. A PR merged after the window stays
// un-upgraded.
const LateMergeWindow = 14 * 24 * time.Hour

// lateMergeHoldLimit is how old a failed-check Record's claim may be and still
// hold the success stamp back. A Record whose check fails forever (its repo
// deleted) would otherwise pin the window at its claim and grow it without
// bound; this retries it for one more window than the plain one.
const lateMergeHoldLimit = 2 * LateMergeWindow

// LateMergeSweepInterval is the least gap between throttled sweeps. Each
// issue-less dispatch exit, every daemon pool child included, would otherwise
// sweep, one forge call per candidate Record.
const LateMergeSweepInterval = 15 * time.Minute

// ClaimLateMergeSweep reports whether a throttled sweep may run now, and if so
// stamps now as the last sweep. It is refused within LateMergeSweepInterval of
// the last claim or while another process holds hostpaths.LateMergeSweepLock's
// flock; the stamp is written under that lock, so concurrent claimants never
// both win. A crashed sweep still blocks others for the interval, acceptable
// as back-off. A future stamp (clock stepped back) counts as stale so the
// throttle heals itself. With no log directory nothing is created.
func ClaimLateMergeSweep(root string, now time.Time) (ok bool, err error) {
	if _, err := os.Stat(hostpaths.LogDir(root)); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	path := hostpaths.LateMergeSweepLock(root)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return false, fmt.Errorf("open late-merge sweep lock %s: %w", path, err)
	}
	// Closing the fd drops the lock; the file stays to hold the stamp.
	defer file.Close()
	if err := flock.TryExclusive(file); err != nil {
		if errors.Is(err, flock.ErrHeld) {
			return false, nil
		}
		return false, fmt.Errorf("flock late-merge sweep lock %s: %w", path, err)
	}
	stamp, err := io.ReadAll(file)
	if err != nil {
		return false, fmt.Errorf("read late-merge sweep lock %s: %w", path, err)
	}
	// An empty file, just created, parses as no stamp: never swept.
	last, perr := time.Parse(time.RFC3339, strings.TrimSpace(string(stamp)))
	if perr == nil && !last.After(now) && now.Sub(last) < LateMergeSweepInterval {
		return false, nil
	}
	if err := file.Truncate(0); err != nil {
		return false, fmt.Errorf("truncate late-merge sweep lock %s: %w", path, err)
	}
	if _, err := file.WriteAt([]byte(now.UTC().Format(time.RFC3339)), 0); err != nil {
		return false, fmt.Errorf("write late-merge sweep lock %s: %w", path, err)
	}
	return true, nil
}

// LateMerges upgrades each Record settled with its PR left open
// (dispatchrecord.ReasonLeavesPROpen) whose PR has since merged, claimed
// within LateMergeWindow of now or of the last successful sweep (so a
// directory idle longer than the window still catches up); the host never
// re-settles such a PR otherwise. The upgrade is a second dispatch_settled op
// appended to the primary log, which the parser's last-wins rule picks up, so
// concurrent sweeps appending twice is harmless. It returns the upgraded IDs.
//
// A Record with no primary log or claim time is skipped, as is a PR URL that
// is not absolute http(s), since the forge client takes it as an argument. A
// per-Record failure warns and moves on, except a rate limit, which ends the
// sweep. A log the store cannot decode warns once and the rest still upgrade;
// any other store error fails the sweep. mc, when non-nil, fills the merge
// commit. Records are ingested through drivers. A sweep that returns no error
// stamps hostpaths.LateMergeSweepSuccess, with now or, when the PR state or
// upgrade failed for a Record claimed within lateMergeHoldLimit, no later than
// that Record's claim time plus LateMergeWindow so the next sweep still reaches
// it; a rate-limit stop or store error leaves the stamp alone, and a failed
// stamp write only warns.
func LateMerges(root string, drivers *driver.Set, pr forge.PRForge, mc forge.MergeCommitReader, now time.Time, warn io.Writer) (merged []string, err error) {
	// No log directory means nothing to upgrade; opening the store would
	// create an empty one.
	if _, err := os.Stat(hostpaths.LogDir(root)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	store, err := dispatchrecord.Open(root, drivers)
	if err != nil {
		return nil, err
	}
	// earliestFailedClaim is the earliest claim time among Records whose check
	// failed this sweep and that are still within lateMergeHoldLimit; zero when
	// none.
	var earliestFailedClaim time.Time
	noteFailedClaim := func(claim time.Time) {
		if now.Sub(claim) >= lateMergeHoldLimit {
			return
		}
		if earliestFailedClaim.IsZero() || claim.Before(earliestFailedClaim) {
			earliestFailedClaim = claim
		}
	}
	defer func() {
		if closeErr := store.Close(); err == nil {
			err = closeErr
		}
		// A rate-limit stop reaches err through ingestErr, so it never stamps.
		if err != nil {
			return
		}
		// The upgrades are durable and a stale stamp only widens the next
		// window, so a failed write must not fail the sweep.
		if werr := writeSweepSuccess(root, stampTime(now, earliestFailedClaim)); werr != nil {
			fmt.Fprintf(warn, "    ?? %v\n", werr)
		}
	}()
	warned := map[string]bool{}
	if _, err := store.Ingest(); skipUnreadable(warn, warned, err) != nil {
		return nil, err
	}
	recs, err := store.Records()
	if err != nil {
		return nil, err
	}
	cutoff := lateMergeCutoff(root, now)
	var appended []string
	var stopErr error
	for _, r := range recs {
		if r.OutcomeSource != dispatchrecord.OutcomeSourceSettled || r.Outcome != forge.Complete.String() ||
			!dispatchrecord.ReasonLeavesPROpen(r.Reason) || !QueryablePRURL(r.PRURL) {
			continue
		}
		if r.ClaimTime.IsZero() || r.ClaimTime.Before(cutoff) {
			continue
		}
		path := primaryLog(root, r)
		if path == "" {
			continue
		}
		state, err := pr.PRState(r.PRURL)
		if errors.Is(err, forge.ErrRateLimit) {
			stopErr = fmt.Errorf("late-merge sweep stopped: %w", err)
			break
		}
		if err != nil {
			fmt.Fprintf(warn, "    ?? %s: could not read state of %s: %v\n", r.ID, r.PRURL, err)
			noteFailedClaim(r.ClaimTime)
			continue
		}
		if state != forge.PRMerged {
			continue
		}
		ds := hostop.DispatchSettled{
			RecordID: r.ID,
			State:    forge.Complete.String(),
			Reason:   dispatchrecord.ReasonMerged,
			Note:     "merged after settling " + r.Reason,
			PRURL:    r.PRURL,
		}
		ds.MergeCommit = readMergeCommit(mc, r.ID, r.PRURL, warn)
		if !dispatchrecord.AppendSettled(warn, r.ID, path, ds) {
			noteFailedClaim(r.ClaimTime)
			continue
		}
		merged = append(merged, r.ID)
		appended = append(appended, path)
	}
	ingestErr := stopErr
	for _, path := range appended {
		if _, err := store.IngestChain(filepath.Base(path)); skipUnreadable(warn, warned, err) != nil {
			ingestErr = errors.Join(ingestErr, err)
		}
	}
	return merged, ingestErr
}

// lateMergeCutoff is the earliest claim time a sweep at now checks: the
// window back from now, or back from the last successful sweep when that is
// earlier, so every Record that sweep covered stays covered. A missing or
// unparseable stamp, or a future one (clock stepped back), leaves the plain
// window. No further floor is needed for a Record still open: only open
// Records are candidates, and stampTime keeps one whose check failed within
// lateMergeHoldLimit.
func lateMergeCutoff(root string, now time.Time) time.Time {
	cutoff := now.Add(-LateMergeWindow)
	b, err := os.ReadFile(hostpaths.LateMergeSweepSuccess(root))
	if err != nil {
		return cutoff
	}
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return cutoff
	}
	if from := last.Add(-LateMergeWindow); from.Before(cutoff) {
		cutoff = from
	}
	return cutoff
}

// stampTime is the success stamp for a sweep at now that left the Record
// claimed at failedClaim (zero: none) unchecked: failedClaim+LateMergeWindow,
// so the next cutoff still reaches it, never later than now. Callers pass only
// claims within lateMergeHoldLimit, which bounds how far a Record that fails
// forever can widen the window.
func stampTime(now, failedClaim time.Time) time.Time {
	if !failedClaim.IsZero() && failedClaim.Add(LateMergeWindow).Before(now) {
		return failedClaim.Add(LateMergeWindow)
	}
	return now
}

// writeSweepSuccess atomically records stamp as the last completed sweep's
// time, so a concurrent sweep never reads a torn stamp.
func writeSweepSuccess(root string, stamp time.Time) error {
	path := hostpaths.LateMergeSweepSuccess(root)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".late-merge-sweep-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp late-merge sweep stamp: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(stamp.UTC().Format(time.RFC3339)); err != nil {
		tmp.Close()
		return fmt.Errorf("write late-merge sweep stamp %s: %w", tmp.Name(), err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync late-merge sweep stamp %s: %w", tmp.Name(), err)
	}
	// CreateTemp makes 0600; match the sibling sweep lock.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod late-merge sweep stamp %s: %w", tmp.Name(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close late-merge sweep stamp %s: %w", tmp.Name(), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("rename late-merge sweep stamp into %s: %w", path, err)
	}
	return nil
}

// skipUnreadable names each distinct message once for an ingest error made
// only of dispatchrecord.ErrUnreadableLog entries (the store skipped those logs
// and ingested the rest) and returns nil; any other error, including one that
// mixes in a store failure, is returned unchanged with no warning. warned
// carries the messages already named, since the chain re-ingest can meet a log
// the full one skipped.
func skipUnreadable(warn io.Writer, warned map[string]bool, err error) error {
	if err == nil {
		return nil
	}
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	for _, e := range errs {
		if !errors.Is(e, dispatchrecord.ErrUnreadableLog) {
			return err
		}
	}
	for _, e := range errs {
		if msg := driverkit.SpaceLine(e.Error()); !warned[msg] {
			warned[msg] = true
			fmt.Fprintf(warn, "    ?? skipping unreadable log: %s\n", msg)
		}
	}
	return nil
}

// primaryLog returns the path of the log the Record's dispatch_start stamp
// opens, "" when no pass names one that still exists. Satellite logs carry no
// stamp, so the stamp match picks the primary even after it was rotated.
func primaryLog(root string, r dispatchrecord.Record) string {
	for _, p := range r.Passes {
		if p.Log == "" {
			continue
		}
		path := filepath.Join(hostpaths.LogDir(root), p.Log)
		if s, ok := dispatchrecord.ReadStamp(path); ok && s.RecordID == r.ID {
			return path
		}
	}
	return ""
}

// QueryablePRURL reports whether u is an absolute http(s) URL with a host. The
// Record's PR URL can come from text the Box printed, and the forge client
// passes it as an argument, so anything that could read as a flag is refused.
func QueryablePRURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != ""
}

// readMergeCommit reads the commit the merged pr landed as, for the Record's
// revert judgement (issue #4950). Best-effort: a nil reader (a forge that
// cannot report one) or a failed read yields "" and never changes the settle
// outcome.
func readMergeCommit(r forge.MergeCommitReader, who, pr string, warn io.Writer) string {
	if r == nil {
		return ""
	}
	sha, err := r.MergeCommit(pr)
	if err != nil {
		fmt.Fprintf(warn, "    ?? %s: could not read merge commit of %s: %v\n", who, pr, err)
		return ""
	}
	return sha
}
