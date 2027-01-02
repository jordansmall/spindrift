// Package passmanifest holds the pass-manifest file contract: the in-Box
// orchestrator writes it and the host-side dispatch package parses it back. It
// is a separate package because orchestrator is package main and cannot be
// imported.
package passmanifest

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"spindrift.dev/launcher/internal/landdelta"
	"spindrift.dev/launcher/internal/passmachine"
	"spindrift.dev/launcher/internal/usage"
)

// FileName is the manifest's fixed name within the outbox mount, shared by
// every Go call site that must agree on the path.
const FileName = "manifest.json"

// maxManifestBytes bounds what Read buffers: a sandboxed, potentially
// prompt-injected Box writes manifest.json through a 0o777 outbox mount, so a
// file past the cap is corrupt or hostile.
const maxManifestBytes = 4 * 1024 * 1024

// Entry is one pass's summary, Box-authored: only UnreviewedReady's
// settle/recover backstop consults it, which guards model mistakes, not an
// adversarial Box that could forge entries.
type Entry struct {
	Pass         int         `json:"pass"`
	Kind         string      `json:"kind"`
	Verdict      string      `json:"verdict,omitempty"`
	OutcomeFound bool        `json:"outcome_found"`
	Usage        usage.Usage `json:"usage"`
	// LandDelta is the terminal land pass's tree delta relative to the tree the
	// reviewer APPROVEd. Always non-nil on a land entry: an unknown delta
	// (Known: false) still counts as a value.
	LandDelta *landdelta.Delta `json:"land_delta,omitempty"`
	// ApprovedCommitLanded is set only on a delta-review entry whose BLOCK
	// dropped the post-approval land delta and landed the approved commit
	// instead. It tells that fallback from a plain approve.
	ApprovedCommitLanded bool `json:"approved_commit_landed,omitempty"`
	// FoldedFindings and DeltaFindings are set only alongside
	// ApprovedCommitLanded: the findings log's non-blocking findings and the
	// delta review's, both whole. Box-authored model output, so untrusted.
	FoldedFindings string `json:"folded_findings,omitempty"`
	DeltaFindings  string `json:"delta_findings,omitempty"`
	// RejectedOutcomeLine and RejectedOutcomeReason are the pass's last
	// token-bearing outcome line the Box did not accept and why. The line is
	// model output, capped by its writer.
	RejectedOutcomeLine   string `json:"rejected_outcome_line,omitempty"`
	RejectedOutcomeReason string `json:"rejected_outcome_reason,omitempty"`
}

// Write overwrites path best-effort, logging a failure to stderr: the manifest
// is advisory evidence, never a gate. It renames a temp file into place, so a
// concurrent Read never sees a torn file.
func Write(path string, manifest []Entry) {
	if path == "" {
		return
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "passmanifest: encode pass manifest:", err)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".pass-manifest-*.json.tmp")
	if err != nil {
		fmt.Fprintln(os.Stderr, "passmanifest: create temp pass manifest:", err)
		return
	}
	defer os.Remove(tmp.Name())

	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		fmt.Fprintln(os.Stderr, "passmanifest: chmod temp pass manifest:", err)
		return
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		fmt.Fprintln(os.Stderr, "passmanifest: write temp pass manifest:", err)
		return
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		fmt.Fprintln(os.Stderr, "passmanifest: sync temp pass manifest:", err)
		return
	}
	if err := tmp.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "passmanifest: close temp pass manifest:", err)
		return
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		fmt.Fprintln(os.Stderr, "passmanifest: rename temp pass manifest:", err)
	}
}

// Read parses the manifest file at path. A missing file returns (nil, nil);
// one that exists but fails to parse or is not a regular file returns an
// error for the caller to log and proceed anyway (issue #2983 AC2).
func Read(path string) ([]Entry, error) {
	// path is Box-authored: Stat the descriptor, not the path, to avoid a
	// TOCTOU swap. O_NOFOLLOW refuses a symlink to a host file; O_NONBLOCK
	// keeps a FIFO from wedging settle.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("pass manifest %s is not a regular file (mode %s)", path, info.Mode())
	}

	b, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxManifestBytes {
		return nil, fmt.Errorf("pass manifest exceeds %d bytes", maxManifestBytes)
	}
	var entries []Entry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// UnreviewedReady reports whether a ready run got that ready from a pass other
// than its land pass. With L the last implement, fix or land entry: no L fails
// open, and land at L counts as reviewed only if an outcome follows it
// (otherwise land crashed and the ready is stale).
func UnreviewedReady(entries []Entry) bool {
	last := lastWork(entries)
	if last < 0 {
		return false
	}
	if !isLand(entries[last]) {
		return true
	}
	for _, en := range entries[last:] {
		if en.OutcomeFound {
			return false
		}
	}
	return true
}

// ApprovedCommitLanded reports whether any entry records the delta-review
// fallback that landed the approved commit.
func ApprovedCommitLanded(entries []Entry) bool {
	for _, en := range entries {
		if en.ApprovedCommitLanded {
			return true
		}
	}
	return false
}

// RejectedLastAttempt returns the rejected outcome line, and why, that left a
// run's ready unreviewed. It reports the last rejection at or after the land
// pass: a final resume that answered in prose with no marker must not hide the
// earlier one.
func RejectedLastAttempt(entries []Entry) (line, reason string, ok bool) {
	if !UnreviewedReady(entries) || !isLand(entries[lastWork(entries)]) {
		return "", "", false
	}
	for _, en := range entries[lastWork(entries):] {
		if en.RejectedOutcomeLine != "" {
			line, reason, ok = en.RejectedOutcomeLine, en.RejectedOutcomeReason, true
		}
	}
	return line, reason, ok
}

// StoppedBeforeLand reports whether the last implement, fix or land entry is
// implement or fix rather than land. No such entry fails open.
func StoppedBeforeLand(entries []Entry) bool {
	last := lastWork(entries)
	return last >= 0 && !isLand(entries[last])
}

func isLand(e Entry) bool { return e.Kind == passmachine.KindLand.ManifestKind() }

// lastWork returns the index of the last implement, fix or land entry, or -1.
func lastWork(entries []Entry) int {
	work := map[string]bool{
		passmachine.KindImplement.ManifestKind(): true,
		passmachine.KindFix.ManifestKind():       true,
		passmachine.KindLand.ManifestKind():      true,
	}
	last := -1
	for i, en := range entries {
		if work[en.Kind] {
			last = i
		}
	}
	return last
}
