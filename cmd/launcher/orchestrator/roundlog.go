package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"spindrift.dev/launcher/internal/hostop"
)

// artifactSnapshot is the pre-pass content hash of a round-log handoff
// artifact, compared after the pass to tell a fresh write apart from a file
// this pass never touched. mtime+size cannot classify a same-second same-size
// rewrite or a byte-identical re-save (issue #2982, #2550, #2695). nil when
// there was nothing to snapshot.
type artifactSnapshot struct {
	hash [sha256.Size]byte
}

// snapshotArtifactIfPresent prepares path for this pass. An empty target, the
// corresponding run-state field going in, means nothing this round references
// the artifact, so a stale file from a prior pass is removed. Otherwise the file
// stays put, because a seeded prompt may have told the agent to read it, and its
// content hash is returned for recordArtifactPath to compare against.
func snapshotArtifactIfPresent(path, target string) *artifactSnapshot {
	if path == "" {
		return nil
	}
	if target == "" {
		os.Remove(path)
		return nil
	}
	if content, readErr := os.ReadFile(path); readErr == nil {
		return &artifactSnapshot{hash: sha256.Sum256(content)}
	}
	return nil
}

// recordArtifactPath records path into *target only when this pass left a fresh
// file there. A stat-confirmed fs.ErrNotExist clears *target; any other stat
// error, or an empty path, leaves the carried-forward value alone. A path that
// stats present but fails to read counts as fresh, because the hash compare
// cannot prove nothing changed and dropping a real artifact is the worse risk.
func recordArtifactPath(path string, target *string, preStat *artifactSnapshot) {
	if path == "" {
		return
	}
	_, statErr := os.Stat(path)
	switch {
	case statErr == nil:
		if preStat != nil {
			if content, readErr := os.ReadFile(path); readErr == nil && sha256.Sum256(content) == preStat.hash {
				*target = ""
				return
			}
		}
		*target = path
	case errors.Is(statErr, fs.ErrNotExist):
		*target = ""
	}
}

// roundLog owns the append-fresh-round-to-log and budget-tripwire behavior
// shared by the orchestrator's three per-round artifacts, dispositions,
// decisions, and findings (issue #2982). Zero meanCeiling and totalCeiling
// disable the budget tripwire, as the findings instance does: reviewer text was
// never budget-tripwired.
type roundLog struct {
	// phase names this log in ops and error messages: "dispositions",
	// "decisions", or "findings".
	phase       string
	tempPattern string
	// Both <= 0 disables this log's token-budget tripwire.
	meanCeiling, totalCeiling int
}

// checkBudget reports content's mean and total estimated tokens, one entry per
// non-empty line, and whether either ceiling is exceeded. Both ceilings <= 0
// disable the tripwire and return exceeded=false; empty content never exceeds
// either budget.
func (rl roundLog) checkBudget(content string) (mean float64, total int, exceeded bool) {
	if rl.meanCeiling <= 0 && rl.totalCeiling <= 0 {
		return 0, 0, false
	}
	var entries []string
	for _, line := range strings.Split(content, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			entries = append(entries, trimmed)
		}
	}
	if len(entries) == 0 {
		return 0, 0, false
	}
	for _, entry := range entries {
		total += estimateTokens(entry)
	}
	mean = float64(total) / float64(len(entries))
	exceeded = (rl.meanCeiling > 0 && mean > float64(rl.meanCeiling)) || (rl.totalCeiling > 0 && total > rl.totalCeiling)
	return mean, total, exceeded
}

// appendFresh checks content's token budget and appends it, under header, to
// the per-run log at *logPath, creating that log on first use. Best-effort: a
// budget or append failure goes to stderr and to a run_state_error op on stdout
// but never fails the pass, matching every other handoff-artifact write here.
func (rl roundLog) appendFresh(logPath *string, roundNum int, header, content string, stdout io.Writer) {
	if content == "" {
		return
	}
	if mean, total, exceeded := rl.checkBudget(content); exceeded {
		msg := fmt.Sprintf("round %d mean %.1f/entry (ceiling %d), total %d tokens (ceiling %d)", roundNum, mean, rl.meanCeiling, total, rl.totalCeiling)
		fmt.Fprintln(os.Stderr, "orchestrator: "+rl.phase+" budget exceeded:", msg)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpRunStateError, Phase: rl.phase + "_budget", Error: msg}))
	}
	if err := rl.appendRound(logPath, header, content); err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: append "+rl.phase+" log:", err)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpRunStateError, Phase: rl.phase + "_log", Error: err.Error()}))
	}
}

// appendRound creates *logPath via rl.tempPattern on first use, then appends
// header and content. It is split out of appendFresh so that function's error
// handling stays one flat block whichever step failed.
func (rl roundLog) appendRound(logPath *string, header, content string) error {
	if *logPath == "" {
		f, err := os.CreateTemp("", rl.tempPattern)
		if err != nil {
			return fmt.Errorf("create %s log: %w", rl.phase, err)
		}
		path := f.Name()
		if err := f.Close(); err != nil {
			return fmt.Errorf("create %s log: %w", rl.phase, err)
		}
		*logPath = path
	}
	// *logPath round-trips through the run-state file, which any in-box pass
	// can rewrite, so O_NOFOLLOW stops a symlink there from redirecting the
	// append. It rejects only the final component, never a symlinked TMPDIR.
	f, err := os.OpenFile(*logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return fmt.Errorf("append %s log: %w", rl.phase, err)
	}
	defer f.Close()
	if _, err := fmt.Fprint(f, header+"\n\n"+content+"\n\n"); err != nil {
		return fmt.Errorf("append %s log: %w", rl.phase, err)
	}
	return nil
}

// readAndAppendFresh appends a freshly written *statePath to the per-run log at
// *logPath under a "## Round N" header, incrementing *round. Both guards matter:
// sourcePath == "" means the artifact is disabled for this run, and
// *statePath == "" means this pass wrote nothing fresh, so a stale value from a
// reused state file is never re-read and re-appended.
func (rl roundLog) readAndAppendFresh(sourcePath string, statePath *string, logPath *string, round *int, stdout io.Writer) {
	if sourcePath == "" || *statePath == "" {
		return
	}
	content, readErr := os.ReadFile(*statePath)
	if readErr != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: read "+rl.phase+" for log:", readErr)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpRunStateError, Phase: rl.phase + "_log", Error: readErr.Error()}))
		return
	}
	trimmed := strings.TrimSpace(string(content))
	if trimmed == "" {
		return
	}
	*round++
	rl.appendFresh(logPath, *round, fmt.Sprintf("## Round %d", *round), trimmed, stdout)
}

// nonBlockingFindingsUnion returns every non-blank line of each "## Non-blocking"
// section in a findings log (bullets, prose and continuation lines alike),
// grouped under its "## Round N" header. The land pass triages this union
// (seedblock.go), so a finding an earlier round raised and the approving round
// dropped still counts. "- none" bullets are skipped and a round left with no
// lines is omitted. Headerless text (a lone review message) yields its lines
// ungrouped.
func nonBlockingFindingsUnion(log string) string {
	var groups []string
	var header string
	var bullets []string
	inNonBlocking := false
	flush := func() {
		if len(bullets) == 0 {
			return
		}
		group := strings.Join(bullets, "\n")
		if header != "" {
			group = header + ":\n" + group
		}
		groups = append(groups, group)
		bullets = nil
	}
	for _, line := range strings.Split(log, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "## Round "):
			flush()
			header = strings.TrimPrefix(trimmed, "## ")
			inNonBlocking = false
		case strings.HasPrefix(trimmed, "## "):
			inNonBlocking = strings.EqualFold(trimmed, "## Non-blocking")
		case inNonBlocking && trimmed != "" && !strings.EqualFold(trimmed, "- none"):
			bullets = append(bullets, trimmed)
		}
	}
	flush()
	return strings.Join(groups, "\n\n")
}

// foldCandidateFindings returns the text whose non-blocking bullets the land
// pass folds: the whole findings log, or lastRound when the log path is unset
// or the file is absent, unreadable, or blank. A blank file is reachable
// because appendRound sets the path before the append that can fail.
func foldCandidateFindings(logPath, lastRound string) string {
	if logPath == "" {
		return lastRound
	}
	logText, err := os.ReadFile(logPath)
	if err != nil || strings.TrimSpace(string(logText)) == "" {
		return lastRound
	}
	return string(logText)
}
