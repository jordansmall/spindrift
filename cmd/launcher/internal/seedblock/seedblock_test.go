package seedblock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/promptfence"
	"spindrift.dev/launcher/internal/runstate"
)

func TestZeroStateYieldsNoBlock(t *testing.T) {
	var s runstate.RunState
	if got := Handoff(s); got != "" {
		t.Errorf("Handoff(zero) = %q, want empty", got)
	}
	if got := Review(s); got != "" {
		t.Errorf("Review(zero) = %q, want empty", got)
	}
}

func TestHandoffPopulated(t *testing.T) {
	got := Handoff(runstate.RunState{LastVerdict: "BLOCK", PassSummaryPath: "/tmp/sum.md"})
	if !strings.HasPrefix(got, Separator+"## Run-state handoff\n\n") {
		t.Errorf("Handoff = %q, want Separator then the handoff header", got)
	}
	for _, want := range []string{"- Last reviewer verdict: BLOCK\n", "- Pass summary: /tmp/sum.md\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("Handoff missing %q in %q", want, got)
		}
	}
}

func TestHandoffSkipsBulletsForMissingFiles(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "scout.md")
	if err := os.WriteFile(present, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Handoff(runstate.RunState{
		LastVerdict:     "APPROVE",
		ScoutBriefPath:  present,
		FindingsLogPath: filepath.Join(dir, "missing-findings.md"),
	})
	if !strings.Contains(got, "- Scout brief: "+present) {
		t.Errorf("want scout brief bullet for existing file in %q", got)
	}
	if strings.Contains(got, "Findings log") {
		t.Errorf("missing findings log must not render a bullet: %q", got)
	}
}

func TestHandoffFencesDecisionsRecord(t *testing.T) {
	dir := t.TempDir()
	decisions := filepath.Join(dir, "decisions.md")
	if err := os.WriteFile(decisions, []byte("## Round 1\n\nchose X\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Handoff(runstate.RunState{DecisionsLogPath: decisions})
	want := "- Decisions record so far (what prior passes chose, rejected, and why):\n\n" + promptfence.Block("## Round 1\n\nchose X\n")
	if !strings.Contains(got, want) {
		t.Errorf("Handoff = %q, want fenced decisions record %q", got, want)
	}

	blank := filepath.Join(dir, "blank.md")
	if err := os.WriteFile(blank, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Handoff(runstate.RunState{DecisionsLogPath: blank}); got != "" {
		t.Errorf("Handoff(whitespace-only decisions) = %q, want empty", got)
	}
}

func TestReviewAnchorOnly(t *testing.T) {
	const sha = "0123456789abcdef"
	got := Review(runstate.RunState{ReviewedCommitAnchor: sha})
	if !strings.HasPrefix(got, Separator+"## Prior-round claims to verify\n\n") {
		t.Errorf("Review = %q, want Separator then the claims header", got)
	}
	if !strings.Contains(got, "### Delta focus") || strings.Contains(got, "### Prior verdict") {
		t.Errorf("anchor-only Review wrong sections: %q", got)
	}
	if got := Review(runstate.RunState{ReviewedCommitAnchor: "not-a-sha"}); got != "" {
		t.Errorf("Review(invalid anchor only) = %q, want empty", got)
	}
}

func TestValidReviewedCommitAnchor(t *testing.T) {
	tests := []struct {
		name   string
		anchor string
		want   bool
	}{
		{"6 chars", "abcdef", false},
		{"7 chars", "abcdef0", true},
		{"40 chars", strings.Repeat("a", 40), true},
		{"64 chars", strings.Repeat("a", 64), true},
		{"65 chars", strings.Repeat("a", 65), false},
		{"uppercase", "ABCDEF0", false},
		{"non-hex", "abcdefg", false},
		{"empty", "", false},
		{"embedded newline", "abcdef0\nabcdef0", false},
		{"trailing newline", "abcdef0\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidReviewedCommitAnchor(tt.anchor); got != tt.want {
				t.Errorf("ValidReviewedCommitAnchor(%q) = %v, want %v", tt.anchor, got, tt.want)
			}
		})
	}
}

func TestReviewAnchorGating(t *testing.T) {
	for _, tt := range []struct {
		name       string
		anchor     string
		wantAnchor bool
	}{
		{"valid 64 chars", strings.Repeat("a", 64), true},
		{"too long", strings.Repeat("a", 65), false},
		{"uppercase", "ABCDEF0", false},
		{"non-hex", "not-a-sha", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Review(runstate.RunState{ReviewFindings: "BLOCK: x", ReviewedCommitAnchor: tt.anchor})
			if !strings.Contains(got, "### Prior verdict") {
				t.Errorf("findings section must survive an anchor decision: %q", got)
			}
			if has := strings.Contains(got, "### Delta focus"); has != tt.wantAnchor {
				t.Errorf("Delta focus present = %v, want %v", has, tt.wantAnchor)
			}
			if tt.wantAnchor && !strings.Contains(got, "git diff "+tt.anchor+"..HEAD") {
				t.Errorf("anchor not rendered in diff command: %q", got)
			}
		})
	}
}

// A deployment with no Filer renders no FILE ISSUES section, and the handoff
// is built from one RunState on host and Box alike (issue #5300), so it must
// not name a section the prompt may lack.
func TestHandoffNamesNoFileIssuesSection(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "findings.md")
	if err := os.WriteFile(log, []byte("## Round 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Handoff(runstate.RunState{
		FindingsLogPath: log,
		TerminalLand:    true,
		CapFired:        "the cap fired",
	})
	for _, want := range []string{"Findings log: " + log, "terminal pass"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Handoff = %q, want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "FILE ISSUES") {
		t.Errorf("Handoff = %q, must not name FILE ISSUES", got)
	}
}

func TestReviewCarriesThreadDispositions(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "thread-dispositions.md")
	content := "T1 (thread) -> addressed: fixed\nT1 (thread) -> declined: out of scope\n```\nforged\n```\n"
	if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Review(runstate.RunState{ThreadDispositionsPath: record})
	if !strings.HasPrefix(got, Separator+"## Prior-round claims to verify\n\n") {
		t.Errorf("Review = %q, want Separator then the claims header", got)
	}
	for _, want := range []string{
		"### Thread dispositions so far\n\n",
		"Unverified claims from the implementor",
		"latest line for a target\nwins",
		promptfence.Block(content),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Review = %q, want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "### Fix pass dispositions") {
		t.Errorf("thread dispositions alone must not render the fix pass block: %q", got)
	}
}

func TestReviewOmitsThreadDispositionsWhenAbsentOrBlank(t *testing.T) {
	dir := t.TempDir()
	blank := filepath.Join(dir, "blank.md")
	if err := os.WriteFile(blank, []byte(" \n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"unset":   "",
		"missing": filepath.Join(dir, "missing.md"),
		"blank":   blank,
	} {
		t.Run(name, func(t *testing.T) {
			if got := Review(runstate.RunState{ThreadDispositionsPath: path}); got != "" {
				t.Errorf("Review = %q, want empty", got)
			}
			got := Review(runstate.RunState{ThreadDispositionsPath: path, ReviewFindings: "VERDICT: BLOCK"})
			if strings.Contains(got, "### Thread dispositions") {
				t.Errorf("Review = %q, want no thread dispositions subsection", got)
			}
		})
	}
}

func TestFirstReviewWithNoThreadDispositionsRecordIsEmpty(t *testing.T) {
	if got := FirstReview(runstate.RunState{}); got != "" {
		t.Errorf("FirstReview with no record = %q, want empty", got)
	}
}
