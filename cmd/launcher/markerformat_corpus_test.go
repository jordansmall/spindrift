package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/markergate"
	"spindrift.dev/launcher/internal/outcome"
)

// gluedOutcomeResult is the pi Driver's decoded final text for the
// outcome-glued corpus case (its result.golden.txt, which the Connector's
// conformance check pins): the SPINDRIFT_OUTCOME token glued to the end of a
// sentence. Root package, like the other corpus readers, so it runs where the
// connectors tree is present.
func gluedOutcomeResult(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "connectors", "pi", "testdata", "corpus", "outcome-glued", "result.golden.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGluedOutcomeCorpus_RejectedAndQuotedNotMissing(t *testing.T) {
	text := gluedOutcomeResult(t)
	stripped := outcome.StripResultText(text)

	if got := outcome.ExtractOutcomeLine(stripped); got != "" {
		t.Fatalf("a glued token must stay unparsed, ExtractOutcomeLine = %q", got)
	}

	line, reason, found := outcome.RejectedOutcomeLine(stripped, outcome.WorkStatuses)
	if !found || !strings.HasSuffix(line, "SPINDRIFT_OUTCOME issue=917 landing=agent/issue-917 status=ready note=done") {
		t.Fatalf("RejectedOutcomeLine = (%q, %q, %v), want the glued line", line, reason, found)
	}
	if !strings.Contains(reason, "must start its own line") {
		t.Errorf("reason = %q, want the token-must-lead-its-line reason", reason)
	}

	log := filepath.Join(t.TempDir(), "text.log")
	if err := os.WriteFile(log, []byte(stripped), 0o644); err != nil {
		t.Fatal(err)
	}
	prompt, err := markergate.RenderNudgePrompt(markergate.NudgeConfig{
		Marker: markergate.MarkerOutcome, Issue: "917", Landing: "agent/issue-917", LogPath: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, line) || !strings.Contains(prompt, reason) {
		t.Errorf("nudge must quote the glued line and why it was rejected:\n%s", prompt)
	}
	if strings.Contains(prompt, "ended without printing") {
		t.Errorf("nudge must not claim the run printed no outcome line:\n%s", prompt)
	}
}
