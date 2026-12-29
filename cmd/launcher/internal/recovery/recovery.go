// Package recovery plans what queue-mode recover would do, read-only: Plans
// walks the trigger-labeled, stranded and agent-failed issues in the one order
// recover takes them and says, per issue, whether recover would take it and if
// not why. The demand report counts the Take plans and the recover scan takes
// the first, so the two cannot disagree about which issues are eligible.
// PlanNamed makes the plan for the one issue a hand-run names.
//
// Planning writes nothing to the tracker or to any record and never prints. It
// only takes, and at once drops, each issue's claim lock (creating the lock
// file if absent).
package recovery

import (
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"slices"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/settle"
)

// Source is where a plan's issue came from, which also fixes the order Plans
// yields them in (Named is never yielded: PlanNamed makes its plan).
type Source int

const (
	// Labeled wears the recover trigger label.
	Labeled Source = iota
	// Stranded is in progress with a claim marker, a free lock and no release
	// still backing off: its launcher died before settling.
	Stranded
	// Failed wears the agent-failed label.
	Failed
	// Named is an issue an operator named for a hand-run (`spindrift recover
	// <n>`), which agent-recover.yml runs once its claim moved the issue to
	// agent-in-progress. It is lenient, holds only the claim lock (no marker),
	// and parks nothing on a miss: the workflow does.
	Named
)

// Verdict is what recover would do with an issue.
type Verdict int

const (
	// Take means recover would attempt the issue now.
	Take Verdict = iota
	// LockHeld means a live Dispatch holds the issue's claim.
	LockHeld
	// OpenPR means the issue's branch has an open PR, which queue recover
	// leaves to a hand-run or the merge gate.
	OpenPR
	// Unreviewed means the run's review loop stopped before its land pass
	// finished, so settle declines it as human triage.
	Unreviewed
	// NothingToRecover means settle's strict check declined: no bundle, or no
	// success self-report.
	NothingToRecover
	// BackingOff means the issue's last failed attempt is still inside its wait.
	BackingOff
	// GiveUpPending means attempts are exhausted and the give-up comment is not
	// yet posted: a recover pass still owes it.
	GiveUpPending
	// GaveUp means attempts are exhausted and the give-up comment is posted.
	GaveUp
)

var verdictNames = [...]string{"take", "lock-held", "open-pr", "unreviewed", "nothing-to-recover", "backing-off", "give-up-pending", "gave-up"}

func (v Verdict) String() string {
	if v < 0 || int(v) >= len(verdictNames) {
		return fmt.Sprintf("Verdict(%d)", int(v))
	}
	return verdictNames[v]
}

// Evidence is what a Failed plan's verdict rests on, filled as far as the
// verdict read.
type Evidence struct {
	OpenPRURL string
	BundleID  string
	// Attempt is loaded only once the bundle is known.
	Attempt  record.Record
	Resolved outcome.Resolved
}

// Plan is one issue's verdict.
type Plan struct {
	Num      string
	Source   Source
	Verdict  Verdict
	Evidence Evidence
	// decision is settle's ruling on a Failed plan that reached one. Its fields
	// are unexported, and Evidence keeps no pass manifest, so a take carries the
	// value rather than rebuilding it.
	decision settle.RecoverDecision
	// warnings are the evidence-read errors planning tolerated, for the taker
	// to report.
	warnings []string
}

// Config is the policy planning reads.
type Config struct {
	BranchPrefix string
	// TriggerLabel is the recover trigger label; "" or a nil World.Labeled
	// leaves the Labeled source out.
	TriggerLabel    string
	FailedLabel     string
	InProgressLabel string
	// DispatchLabel is the dispatchable label; a take's park comment names it as
	// the way to re-dispatch an issue from scratch.
	DispatchLabel string
	MaxAttempts   int
	BackoffUnit   time.Duration
	// PRAttempts is how many times the open-PR lookup is tried across transient
	// failures; 1 tries once.
	PRAttempts      int
	IncludeStranded bool
}

// Settler is the part of settle recover's eligibility is asked of.
type Settler interface {
	DecideRecover(settle.RecoverInput) settle.RecoverDecision
}

// World is what planning reads.
type World struct {
	Pwd       string
	Tracker   forge.IssueTracker
	CodeForge forge.CodeForge
	// Labeled is nil when the tracker cannot list by label, or the caller will
	// not act on a trigger.
	Labeled forge.LabeledBacklogLister
	Settle  Settler
}

// LocalError is a failure of this process's own files (a claim lock, a claim
// marker, a bundle) as opposed to the tracker or forge answering badly.
type LocalError struct{ Err error }

func (e LocalError) Error() string { return e.Err.Error() }
func (e LocalError) Unwrap() error { return e.Err }

// Plans yields a plan per issue recover would consider, in recover's order: the
// trigger-labeled issues oldest first, then with IncludeStranded the stranded
// ones oldest claim first, then the agent-failed ones in tracker order. An
// issue appears once, under the first source naming it. It is lazy: a source is
// read, and an issue planned, only when the iteration reaches it. An error ends
// the iteration, after being yielded once.
func Plans(cfg Config, w World) iter.Seq2[Plan, error] {
	return func(yield func(Plan, error) bool) {
		seen := map[string]bool{}
		sources := []iter.Seq2[Plan, error]{labeled(cfg, w, seen)}
		if cfg.IncludeStranded {
			sources = append(sources, stranded(cfg, w, seen))
		}
		sources = append(sources, failed(cfg, w, seen))
		for _, src := range sources {
			for p, err := range src {
				if err != nil {
					yield(Plan{}, err)
					return
				}
				seen[p.Num] = true
				if !yield(p, nil) {
					return
				}
			}
		}
	}
}

func labeled(cfg Config, w World, seen map[string]bool) iter.Seq2[Plan, error] {
	return func(yield func(Plan, error) bool) {
		if cfg.TriggerLabel == "" || w.Labeled == nil {
			return
		}
		issues, err := w.Labeled.ListIssuesWithLabels(forge.IssueOpen, []string{cfg.TriggerLabel})
		if err != nil {
			yield(Plan{}, fmt.Errorf("recover: list %s issues: %w", cfg.TriggerLabel, err))
			return
		}
		// Newest first, so walk backwards to take the oldest request first.
		for _, li := range slices.Backward(issues) {
			if seen[li.Number] {
				continue
			}
			free, err := lockFree(w.Pwd, li.Number)
			if err != nil {
				yield(Plan{}, fmt.Errorf("recover: %w", err))
				return
			}
			p := Plan{Num: li.Number, Source: Labeled, Verdict: Take}
			if !free {
				p.Verdict = LockHeld
			}
			if !yield(p, nil) {
				return
			}
		}
	}
}

// stranded is the in-progress issues whose launcher died before settling,
// oldest claim first with tracker order breaking ties. One still backing off
// after a release is left out, so a launcher that keeps dying on an issue does
// not loop it through release.
func stranded(cfg Config, w World, seen map[string]bool) iter.Seq2[Plan, error] {
	return func(yield func(Plan, error) bool) {
		issues, err := w.Tracker.ListIssues(forge.InProgress)
		if err != nil {
			yield(Plan{}, fmt.Errorf("recover: list %s issues: %w", cfg.InProgressLabel, err))
			return
		}
		type entry struct {
			num     string
			claimed time.Time
		}
		var entries []entry
		now := time.Now()
		var unseen []forge.Issue
		for _, iss := range issues {
			if !seen[iss.Number] {
				unseen = append(unseen, iss)
			}
		}
		groups, err := ClassifyInProgress(w.Pwd, unseen)
		if err != nil {
			yield(Plan{}, fmt.Errorf("recover: %w", err))
			return
		}
		free := map[string]bool{}
		for _, n := range groups.MarkedFree {
			free[n] = true
		}
		for _, iss := range unseen {
			if !free[iss.Number] || record.LoadRelease(w.Pwd, iss.Number).BackingOff(now, cfg.BackoffUnit) {
				continue
			}
			t, err := dispatch.ClaimMarkerTime(w.Pwd, iss.Number)
			if errors.Is(err, fs.ErrNotExist) {
				continue // settled between the marker check and this read
			}
			if err != nil {
				yield(Plan{}, fmt.Errorf("recover: %w", LocalError{fmt.Errorf("#%s: %w", iss.Number, err)}))
				return
			}
			entries = append(entries, entry{iss.Number, t})
		}
		// A marker without a claim time reads as the zero time and so sorts first.
		slices.SortStableFunc(entries, func(a, b entry) int { return a.claimed.Compare(b.claimed) })
		for _, e := range entries {
			if !yield(Plan{Num: e.num, Source: Stranded, Verdict: Take}, nil) {
				return
			}
		}
	}
}

func failed(cfg Config, w World, seen map[string]bool) iter.Seq2[Plan, error] {
	return func(yield func(Plan, error) bool) {
		issues, err := w.Tracker.ListIssues(forge.Failed)
		if err != nil {
			yield(Plan{}, fmt.Errorf("recover: list %s issues: %w", cfg.FailedLabel, err))
			return
		}
		for _, fi := range issues {
			if seen[fi.Number] {
				continue
			}
			p, err := planFailed(cfg, w, fi.Number)
			if err != nil {
				yield(Plan{}, err)
				return
			}
			if !yield(p, nil) {
				return
			}
		}
	}
}

// PlanNamed is the plan for an issue an operator named for a hand-run. It reads
// nothing: eligibility and the lock holder are properties of the Named source.
func PlanNamed(num string) Plan {
	return Plan{Num: num, Source: Named, Verdict: Take}
}

// planFailed is queue recover's checks on an agent-failed issue, in recover's
// order: the lock, an open PR, settle's decline, then the attempt record.
func planFailed(cfg Config, w World, num string) (Plan, error) {
	p := Plan{Num: num, Source: Failed}
	free, err := lockFree(w.Pwd, num)
	if err != nil {
		return p, fmt.Errorf("recover: %w", err)
	}
	if !free {
		p.Verdict = LockHeld
		return p, nil
	}
	backoff := retry.LinearBackoff{Unit: cfg.BackoffUnit, Clock: retry.RealClock()}
	res, err := forge.ResolveOpenPRWithRetry(w.CodeForge, forge.AgentBranchName(cfg.BranchPrefix, num), backoff, cfg.PRAttempts)
	if err != nil {
		return p, fmt.Errorf("recover: #%s: resolve PR: %w", num, err)
	}
	if res.Found {
		p.Verdict, p.Evidence.OpenPRURL = OpenPR, res.URL
		return p, nil
	}
	// Errors don't fail the plan, so an unparseable report stays adoptable and
	// an unreadable manifest just means no pass evidence; they are kept for the
	// taker to report.
	resolved, resolveErr := dispatch.ResolveFromLogs(w.Pwd, num, "")
	passes, passesErr := dispatch.ReadPasses(w.Pwd, num)
	if resolveErr != nil {
		p.warnings = append(p.warnings, fmt.Sprintf("resolve pass logs: %v", resolveErr))
	}
	if passesErr != nil {
		p.warnings = append(p.warnings, fmt.Sprintf("pass-manifest scan: %v", passesErr))
	}
	p.Evidence.Resolved = resolved
	dec := w.Settle.DecideRecover(settle.RecoverInput{Num: num, Resolved: resolved, Passes: passes, Strict: true})
	switch act := dec.Action; act {
	case settle.RecoverUnreviewed:
		p.Verdict = Unreviewed
		return p, nil
	case settle.RecoverNothing:
		p.Verdict = NothingToRecover
		return p, nil
	case settle.RecoverAdopt, settle.RecoverRelay:
	default:
		return p, fmt.Errorf("recover: #%s: unexpected decision %v", num, act)
	}
	bundleID, err := record.BundleID(w.Pwd, num)
	if errors.Is(err, fs.ErrNotExist) {
		p.Verdict = NothingToRecover // removed since the strict check
		return p, nil
	}
	if err != nil {
		return p, fmt.Errorf("recover: %w", LocalError{fmt.Errorf("#%s: identify bundle: %w", num, err)})
	}
	p.decision = dec
	rec := record.LoadAttempt(w.Pwd, num, bundleID)
	p.Evidence.BundleID, p.Evidence.Attempt = bundleID, rec
	p.Verdict = AttemptVerdict(rec, time.Now(), cfg.MaxAttempts, cfg.BackoffUnit)
	return p, nil
}

// AttemptVerdict rules on an agent-failed issue's attempt record: the one place
// the give-up, backoff and attempt-bound rule lives. Planning reads the record
// without the issue's claim, so a caller about to act re-asks it under the lock.
func AttemptVerdict(rec record.Record, now time.Time, maxAttempts int, unit time.Duration) Verdict {
	switch {
	case rec.GaveUp:
		return GaveUp
	case !rec.Due(now, maxAttempts, unit):
		return BackingOff
	case rec.Exhausted(maxAttempts):
		return GiveUpPending
	}
	return Take
}

// InProgressGroups splits in-progress issue numbers by their claim, in tracker
// order. The slices are never nil, so a record of them encodes as [].
type InProgressGroups struct {
	// Unmarked has no claim marker, including a claim that holds the lock but
	// has not written one yet.
	Unmarked []string
	// MarkedLocked has a marker and a live Dispatch holding the lock.
	MarkedLocked []string
	// MarkedFree has a marker and a free lock: the Stranded classification.
	MarkedFree []string
}

// ClassifyInProgress is the one place the Stranded rule lives: a claim marker
// with a free lock. The marker's kind is ignored, as the lock is per number
// across kinds. It briefly takes and releases each marked issue's lock.
func ClassifyInProgress(pwd string, issues []forge.Issue) (InProgressGroups, error) {
	g := InProgressGroups{Unmarked: []string{}, MarkedLocked: []string{}, MarkedFree: []string{}}
	for _, iss := range issues {
		marked, err := dispatch.ClaimMarkerPresent(pwd, iss.Number)
		if err != nil {
			return g, LocalError{fmt.Errorf("#%s: %w", iss.Number, err)}
		}
		if !marked {
			g.Unmarked = append(g.Unmarked, iss.Number)
			continue
		}
		free, err := lockFree(pwd, iss.Number)
		if err != nil {
			return g, err
		}
		if free {
			g.MarkedFree = append(g.MarkedFree, iss.Number)
		} else {
			g.MarkedLocked = append(g.MarkedLocked, iss.Number)
		}
	}
	return g, nil
}

// lockFree reports whether no live Dispatch holds num's claim, releasing it at
// once when it is free.
func lockFree(pwd, num string) (bool, error) {
	release, err := dispatch.ClaimIssue(pwd, num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		return false, nil
	}
	if err != nil {
		return false, LocalError{fmt.Errorf("#%s: claim lock: %w", num, err)}
	}
	release()
	return true, nil
}
