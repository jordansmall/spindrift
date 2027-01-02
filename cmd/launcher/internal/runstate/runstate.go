// Package runstate owns the RunState handoff artifact passed between passes.
package runstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RunState is the run-state handoff artifact the orchestrator owns, written
// to a tmp file outside the repo so it survives context compaction. Anything
// not recorded here is lost between passes.
type RunState struct {
	// DoneSlices names each implementor slice that has already landed. Nothing
	// reads it; it stays on the wire because released handoff artifacts carry it.
	DoneSlices []string `json:"done_slices"`
	// RemainingSlices names each implementor slice still to run, in loop
	// order; like DoneSlices, nothing reads it.
	RemainingSlices []string `json:"remaining_slices"`
	// LastVerdict is the most recent reviewer verdict word (e.g. "APPROVE"
	// or "BLOCK"), empty when no review has run yet.
	LastVerdict string `json:"last_verdict"`
	// ScoutBriefPath is the path to the scout's brief (conventionally
	// /tmp/brief.md), referenced by path rather than inlined so this file
	// stays small and the brief stays the single source of scout findings.
	ScoutBriefPath string `json:"scout_brief_path"`
	// PassSummaryPath is the path to the most recent implement/fix pass's
	// free-form summary of what it did and what remains.
	PassSummaryPath string `json:"pass_summary_path"`
	// DispositionsPath is the path to the fix pass's per-finding dispositions
	// file, kept apart from PassSummaryPath so review seeding never parses
	// narrative to find dispositions.
	DispositionsPath string `json:"dispositions_path"`
	// ThreadDispositionsPath is the path to the box-local record of Thread
	// dispositions, appended to across implement/fix passes. The Box cannot read
	// dispositions back from Status, so seedblock.Review reads this instead.
	ThreadDispositionsPath string `json:"thread_dispositions_path,omitempty"`
	// DispositionsLogPath is the path to the per-run, append-only dispositions
	// log, one "## Round N" section per fix pass, so seedblock.Review sees every
	// round. Entries must stay terse: the log grows for the whole run.
	DispositionsLogPath string `json:"dispositions_log_path,omitempty"`
	// ReviewedCommitAnchor is the commit SHA the repo workdir was at when the
	// most recent review pass finished; seedblock.Review focuses
	// a later round on the range since that commit. A missing or invalid value
	// degrades to a full review, never an error.
	ReviewedCommitAnchor string `json:"reviewed_commit_anchor,omitempty"`
	// DecisionsPath is the path to the implement/fix pass's per-decision file,
	// terse lines naming what was chosen, what was rejected,
	// and the constraint that drove it.
	DecisionsPath string `json:"decisions_path"`
	// DecisionsLogPath is the path to the per-run, append-only decisions log,
	// under the same terse-entry contract as DispositionsLogPath.
	DecisionsLogPath string `json:"decisions_log_path,omitempty"`
	// ReviewFindings is the review pass's final message verbatim, so the next fix
	// pass's seeded prompt carries the findings rather than only LastVerdict.
	ReviewFindings string `json:"review_findings"`
	// TerminalLand is true once the run has committed to its one allowed
	// terminal land pass, set when a cap would otherwise stop the loop with no
	// terminal outcome.
	TerminalLand bool `json:"terminal_land"`
	// CapFired names which cap triggered TerminalLand (e.g. "no verdict"), so
	// the terminal pass can say why it is running; empty when TerminalLand is
	// false.
	CapFired string `json:"cap_fired"`
	// FindingsLogPath is the path to the per-run findings log, one "## Round N"
	// section per review round; ReviewFindings carries only the last round's.
	FindingsLogPath string `json:"findings_log_path,omitempty"`
}

// IsEmpty reports whether s carries nothing worth seeding into a fresh pass's
// prompt. Not an all-fields-empty check: counting fields seedblock.Handoff
// never renders would produce a "Run-state handoff" section with no bullets.
func (s RunState) IsEmpty() bool {
	// DispositionsLogPath needs no clause: it is appended only after a pass
	// wrote its summary, so PassSummaryPath is already set.
	return s.LastVerdict == "" &&
		s.ScoutBriefPath == "" &&
		s.PassSummaryPath == "" &&
		s.ReviewFindings == "" &&
		s.FindingsLogPath == "" &&
		!s.TerminalLand
}

// ReadRunState reads and parses the run-state artifact at path. An empty path
// or a path with no file yet (the first pass of a run) returns a zero RunState
// and no error.
func ReadRunState(path string) (RunState, error) {
	s, _, err := ReadRunStateFound(path)
	return s, err
}

// ReadRunStateFound is ReadRunState that also reports whether a file was read:
// found is false for an empty path or a path with no file yet.
func ReadRunStateFound(path string) (s RunState, found bool, err error) {
	if path == "" {
		return RunState{}, false, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return RunState{}, false, nil
	}
	if err != nil {
		return RunState{}, false, fmt.Errorf("read run state %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return RunState{}, false, fmt.Errorf("parse run state %s: %w", path, err)
	}
	return s, true, nil
}

// WriteRunState writes s to path as indented JSON; a no-op when path is empty.
// It renames a temp file into place, so a kill mid-write leaves the old valid
// file, never a half-written one that discards a prior pass's progress.
func WriteRunState(path string, s RunState) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal run state: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".run-state-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp run state: %w", err)
	}
	defer os.Remove(tmp.Name())

	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod temp run state %s: %w", tmp.Name(), err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp run state %s: %w", tmp.Name(), err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp run state %s: %w", tmp.Name(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp run state %s: %w", tmp.Name(), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("rename temp run state into %s: %w", path, err)
	}
	return nil
}
