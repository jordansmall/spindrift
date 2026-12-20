package waves

import (
	"errors"
	"fmt"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/glob"
)

// prTouchesOf returns the changed files of num's open PR, which cover edits the
// issue never declared in ## Touches. Only a Code Forge with a PRForge has a PR
// to inspect; anywhere else, or when num has no open PR, it returns nil. A
// failed fetch returns the error too, and the caller falls back to the declared
// touches alone.
func prTouchesOf(cf forge.CodeForge, branchPrefix, num string) ([]string, error) {
	files, err := forge.ResolveOpenPRFiles(cf, forge.AgentBranchName(branchPrefix, num))
	if err != nil {
		return nil, err
	}
	return files, nil
}

// inProgressTouches is one InProgress issue's touch-set for the overlap gate:
// its declared ## Touches paths plus its open PR's changed files.
type inProgressTouches struct {
	number  string
	touches []string
}

// OverlapVerdict is OverlapSnapshot.Check's answer for one candidate.
type OverlapVerdict struct {
	// Collider is the first in-progress issue whose touch-set overlaps the
	// candidate's; empty when clear.
	Collider string
	// Err is a failed read behind a clear verdict: the gate fails open.
	Err error
}

// OverlapSnapshot is one fetch of the InProgress issues and their open PRs'
// touch-sets, taken once per wave/drain call rather than once per candidate.
// Building it and checking against it print nothing.
type OverlapSnapshot struct {
	// Notes are sentences about in-progress issues whose declared touches could
	// not be read, for dispatch to print.
	Notes []string

	entries []inProgressTouches
	// off marks a snapshot whose checks are always clear and read nothing.
	off bool
	// err is the failed InProgress listing, carried on every verdict.
	err error
	// readErrs joins the in-progress reads that failed while building entries;
	// a clear verdict carries them, since it was checked against a partial set.
	readErrs error
	it       forge.IssueTracker
}

// NewOverlapSnapshot fetches the snapshot. A gate setting other than "defer"
// yields a never-overlapping snapshot. So does IgnoreBlockers: an advise-only
// run lands no code, and a research claim has no release step, so a deferral
// would strand the issue. A failed InProgress listing also never overlaps, but
// carries its error on each verdict. The returned error is non-nil only for the
// first forge.ErrRateLimit met in any read; the snapshot is built regardless.
func NewOverlapSnapshot(cfg Config, it forge.IssueTracker, cf forge.CodeForge) (OverlapSnapshot, error) {
	if cfg.OverlapGate != "defer" || cfg.IgnoreBlockers {
		return OverlapSnapshot{off: true}, nil
	}
	var rl firstRateLimit
	inProgress, err := it.ListIssues(forge.InProgress)
	if err != nil {
		rl.see(err)
		return OverlapSnapshot{err: err}, rl.err
	}
	s := OverlapSnapshot{entries: make([]inProgressTouches, len(inProgress)), it: it}
	var readErrs []error
	for i, fi := range inProgress {
		// TouchesOf refetches the full issue: ListIssues' summary may omit the body.
		// A failed fetch falls back to the PR's files, but is noted so the gap is
		// visible.
		touches, err := forge.TouchesOf(it, fi.Number)
		rl.see(err)
		prFiles, prErr := prTouchesOf(cf, cfg.BranchPrefix, fi.Number)
		rl.see(prErr)
		readErrs = append(readErrs, err, prErr)
		if err != nil {
			if len(prFiles) > 0 {
				s.Notes = append(s.Notes, fmt.Sprintf("failed to fetch #%s's declared touches (%v); falling back to its open PR's changed files only", fi.Number, err))
			} else {
				s.Notes = append(s.Notes, fmt.Sprintf("failed to fetch #%s's declared touches (%v); no PR-changed-files available to fall back to, treating as no touches", fi.Number, err))
			}
		}
		touches = append(touches, prFiles...)
		s.entries[i] = inProgressTouches{number: fi.Number, touches: touches}
	}
	s.readErrs = errors.Join(readErrs...)
	return s, rl.err
}

// Check returns the first InProgress issue whose touch-set intersects
// candidate num's. A candidate with no declared touches, or whose fetch fails,
// never collides: the gate is advisory and fails open. The error is non-nil
// only when the candidate's fetch met forge.ErrRateLimit.
func (s OverlapSnapshot) Check(num string) (OverlapVerdict, error) {
	if s.off {
		return OverlapVerdict{}, nil
	}
	if s.err != nil {
		return OverlapVerdict{Err: s.err}, nil
	}
	v, err := overlapsInProgress(s.it, num, s.entries)
	if v.Collider == "" && v.Err == nil {
		v.Err = s.readErrs
	}
	return v, err
}

// waveOverlapCheck binds the overlap check to one snapshot (see
// NewOverlapSnapshot), printing its notes once. The per-candidate check stays
// silent, since it runs once per candidate per wave/drain tick. Dispatch fails
// open, so it ignores the snapshot's rate-limit errors.
func waveOverlapCheck(cfg Config, it forge.IssueTracker, cf forge.CodeForge) func(num string) (string, bool) {
	notes, check := overlapCheck(cfg, it, cf, &firstRateLimit{})
	for _, n := range notes {
		fmt.Printf("    .. %s\n", n)
	}
	return check
}

// overlapCheck is waveOverlapCheck without the printing: the snapshot's notes
// are returned, and the first forge.ErrRateLimit the snapshot or any check
// meets is recorded in rl.
func overlapCheck(cfg Config, it forge.IssueTracker, cf forge.CodeForge, rl *firstRateLimit) ([]string, func(num string) (string, bool)) {
	s, err := NewOverlapSnapshot(cfg, it, cf)
	rl.see(err)
	return s.Notes, func(num string) (string, bool) {
		v, err := s.Check(num)
		rl.see(err)
		return v.Collider, v.Collider != ""
	}
}

// overlapsInProgress is Check's logic against an arbitrary entry list.
func overlapsInProgress(it forge.IssueTracker, num string, inProgress []inProgressTouches) (OverlapVerdict, error) {
	touches, err := forge.TouchesOf(it, num)
	if err != nil {
		var rl firstRateLimit
		rl.see(err)
		return OverlapVerdict{Err: err}, rl.err
	}
	if len(touches) == 0 {
		return OverlapVerdict{}, nil
	}
	for _, e := range inProgress {
		if e.number == num || len(e.touches) == 0 {
			continue
		}
		if touchSetsOverlap(touches, e.touches) {
			return OverlapVerdict{Collider: e.number}, nil
		}
	}
	return OverlapVerdict{}, nil
}

// touchSetsOverlap reports whether some path could match both a glob in a and a
// glob in b.
func touchSetsOverlap(a, b []string) bool {
	for _, pa := range a {
		for _, pb := range b {
			if glob.Overlap(pa, pb) {
				return true
			}
		}
	}
	return false
}
