package markergate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/signalwire"
)

// wantSubstitutedOutcomeShape is the one hand-typed transcription of the
// outcome fieldShape with a run's issue/landing filled in. It is the drift
// alarm if lib/prompt-contract.nix's fieldShape changes.
const wantSubstitutedOutcomeShape = "issue=7 landing=agent/issue-7 status=<status> note=<text>"

// writeLog writes contents to a temp log file and returns its path, so tests
// drive PR-intent presence and absence through the real log-scanning path
// rather than a stand-in string field.
func writeLog(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "driver.log")
	if contents != "" {
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatalf("writeLog: %v", err)
		}
	}
	return path
}

// wantRecheckRule is hand-typed rather than read from recheckRule, so a
// wording change to the shared sentence still trips these pins.
const wantRecheckRule = "Do not re-run checks or gates by default: re-run them only if the working tree changed since your last green check run in this session."

const wantAbsentOutcomeNudge = "The run ended without printing a %s line. " + wantRecheckRule + " Either way, print the required %s line as your final message."

// assertOnlyConditionalRecheck fails if got mentions checks anywhere outside
// the conditional re-run sentence, so no reworded unconditional "run the
// checks" instruction can creep back in (issue #4407).
func assertOnlyConditionalRecheck(t *testing.T, got string) {
	t.Helper()
	if !strings.Contains(got, wantRecheckRule) {
		t.Fatalf("expected conditional re-run sentence, got %q", got)
	}
	if n, want := strings.Count(strings.ToLower(got), "check"), strings.Count(wantRecheckRule, "check"); n != want {
		t.Fatalf("nudge mentions checks %d times, want only the %d in the conditional re-run sentence: %q", n, want, got)
	}
}

func TestRenderNudgePrompt_OutcomeAbsent(t *testing.T) {
	got, err := RenderNudgePrompt(NudgeConfig{Marker: MarkerOutcome})
	if err != nil {
		t.Fatalf("RenderNudgePrompt() error = %v, want nil", err)
	}
	want := fmt.Sprintf(wantAbsentOutcomeNudge, outcome.Token, outcome.Token)
	if got != want {
		t.Fatalf("RenderNudgePrompt() =\n%q\nwant\n%q", got, want)
	}
}

// A genuine I/O error scanning LogPath for a near-miss line must reach the
// caller instead of being swallowed, while the rendered prompt still falls
// back to the fail-safe "marker absent" wording (nearMiss == "").
func TestRenderNudgePrompt_OutcomeScanError(t *testing.T) {
	dirPath := t.TempDir()
	got, err := RenderNudgePrompt(NudgeConfig{Marker: MarkerOutcome, LogPath: dirPath})
	if err == nil {
		t.Fatalf("RenderNudgePrompt() error = nil, want non-nil (LogPath is a directory)")
	}
	if !strings.Contains(err.Error(), dirPath) {
		t.Fatalf("RenderNudgePrompt() error = %q, want it to name the scanned path %q", err, dirPath)
	}
	want := fmt.Sprintf(wantAbsentOutcomeNudge, outcome.Token, outcome.Token)
	if got != want {
		t.Fatalf("RenderNudgePrompt() =\n%q\nwant fail-safe generic prompt\n%q", got, want)
	}
}

func TestRenderNudgePrompt_OutcomeNearMiss(t *testing.T) {
	logPath := writeLog(t, outcome.Token+": done\n")
	got, err := RenderNudgePrompt(NudgeConfig{
		Marker:  MarkerOutcome,
		LogPath: logPath,
		Issue:   "7",
		Landing: "agent/issue-7",
	})
	if err != nil {
		t.Fatalf("RenderNudgePrompt() error = %v, want nil", err)
	}
	if !strings.Contains(got, outcome.Token+": done") {
		t.Fatalf("expected near-miss line quoted, got %q", got)
	}
	if !strings.Contains(got, "ready, blocked, ambiguous, or already-resolved") {
		t.Fatalf("expected Oxford-comma status prose, got %q", got)
	}
	// Pins against the registry-rendered fieldShape, not a fresh hand-typed literal.
	fieldShape := outcome.MarkerChannelFieldShapes[outcome.Token]
	// The generic grammar sentence keeps literal placeholder tokens, unlike
	// the substituted "For this run" sentence checked below.
	if !strings.Contains(got, outcome.Token+" "+fieldShape) {
		t.Fatalf("expected literal placeholder grammar sentence, got %q", got)
	}
	if !strings.Contains(got, outcome.Token+" "+wantSubstitutedOutcomeShape+" -- fill in only the fields still shown as placeholders") {
		t.Fatalf("expected substituted example line with its remaining placeholders intact, got %q", got)
	}
	assertOnlyConditionalRecheck(t, got)
	if !strings.HasSuffix(got, wantRecheckRule+" Either way, print that line.") {
		t.Fatalf("expected the print instruction to follow the re-run rule unconditionally, got %q", got)
	}
}

func TestRenderNudgePrompt_PRIntent(t *testing.T) {
	originalOutcomeLine := outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done"
	got, err := RenderNudgePrompt(NudgeConfig{
		Marker:              MarkerPRIntent,
		Nonce:               "abc123",
		OriginalOutcomeLine: originalOutcomeLine,
	})
	if err != nil {
		t.Fatalf("RenderNudgePrompt() error = %v, want nil", err)
	}
	want := fmt.Sprintf(
		"Your last message ended with a status=ready %s line but printed no %s line, so the launcher has no draft PR to open. Print exactly one %s line, grammar: %s abc123 <base64-encoded title, a blank line, then the body>, built by joining the PR title, a blank line, and the PR body, then base64-encoding the result into one unbroken token with no embedded newlines or spaces. Then repeat this exact line as your final message: %s",
		outcome.Token, outcome.PRIntentToken, outcome.PRIntentToken, outcome.PRIntentToken, originalOutcomeLine,
	)
	if got != want {
		t.Fatalf("RenderNudgePrompt() =\n%q\nwant\n%q", got, want)
	}
}

// Under SignalCarrier == "socket" the rendered nudge must name the
// driver-exec signal verb instead of the log grammar, and it must stop
// mentioning the base64/nonce line grammar entirely -- the socket transport
// has neither.
func TestRenderNudgePrompt_PRIntentSocket(t *testing.T) {
	originalOutcomeLine := outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done"
	got, err := RenderNudgePrompt(NudgeConfig{
		Marker:              MarkerPRIntent,
		Nonce:               "abc123",
		OriginalOutcomeLine: originalOutcomeLine,
		SignalCarrier:       "socket",
	})
	if err != nil {
		t.Fatalf("RenderNudgePrompt() error = %v, want nil", err)
	}
	if !strings.Contains(got, "driver-exec signal pr-intent") {
		t.Fatalf("RenderNudgePrompt() socket-carrier prompt = %q, want it to name driver-exec signal pr-intent", got)
	}
	if strings.Contains(got, outcome.PRIntentToken) {
		t.Fatalf("RenderNudgePrompt() socket-carrier prompt = %q, want no mention of the log-carrier %s token", got, outcome.PRIntentToken)
	}
	if !strings.HasSuffix(got, originalOutcomeLine) {
		t.Fatalf("RenderNudgePrompt() socket-carrier prompt = %q, want it to end with the original outcome line %q", got, originalOutcomeLine)
	}
}

func TestSubstituteFieldShape(t *testing.T) {
	tests := []struct {
		name       string
		fieldShape string
		issue      string
		landing    string
		want       string
	}{
		{
			name:       "real outcome fieldShape",
			fieldShape: outcome.MarkerChannelFieldShapes[outcome.Token],
			issue:      "7",
			landing:    "agent/issue-7",
			want:       wantSubstitutedOutcomeShape,
		},
		{
			name:       "fields in a different order",
			fieldShape: "landing=<landing-ref> issue=<num> status=<status> note=<text>",
			issue:      "7",
			landing:    "agent/issue-7",
			want:       "landing=agent/issue-7 issue=7 status=<status> note=<text>",
		},
		{
			name:       "pr-intent fieldShape has no issue=/landing= field: passes every field through unchanged",
			fieldShape: outcome.MarkerChannelFieldShapes[outcome.PRIntentToken],
			issue:      "7",
			landing:    "agent/issue-7",
			want:       "<nonce> <base64-payload>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := substituteFieldShape(tt.fieldShape, tt.issue, tt.landing)
			if got != tt.want {
				t.Fatalf("substituteFieldShape(%q, %q, %q) = %q, want %q", tt.fieldShape, tt.issue, tt.landing, got, tt.want)
			}
		})
	}
}

func TestShouldNudgeOutcome_NoLogFile(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "missing.log")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil (absent log file is not an error)", err)
	}
	if !got {
		t.Fatalf("ShouldNudgeOutcome() = false, want true (log file does not exist)")
	}
}

// A genuine I/O error scanning LogPath must stay distinguishable from the
// absent-marker case above: both read as "should nudge" (the fail-safe
// direction), but only this one carries a non-nil, path-naming error.
func TestShouldNudgeOutcome_ScanError(t *testing.T) {
	dirPath := t.TempDir()
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: dirPath})
	if err == nil {
		t.Fatalf("ShouldNudgeOutcome() error = nil, want non-nil (LogPath is a directory)")
	}
	if !strings.Contains(err.Error(), dirPath) {
		t.Fatalf("ShouldNudgeOutcome() error = %q, want it to name the scanned path %q", err, dirPath)
	}
	if !got {
		t.Fatalf("ShouldNudgeOutcome() = false, want true (fail-safe: scan error reads as marker absent)")
	}
}

func TestShouldNudgeOutcome_NearMissLine(t *testing.T) {
	logPath := writeLog(t, outcome.Token+": SUCCESS\n")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil", err)
	}
	if !got {
		t.Fatalf("ShouldNudgeOutcome() = false, want true (near-miss leading line, not fully parsed)")
	}
}

// A status= that appears only inside the note is prose, so the line is unfielded
// and the outcome still needs a nudge.
func TestShouldNudgeOutcome_StatusOnlyInNote(t *testing.T) {
	logPath := writeLog(t, outcome.Token+" issue=7 landing=x note=I set status=ready earlier\n")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil", err)
	}
	if !got {
		t.Fatalf("ShouldNudgeOutcome() = false, want true (status= appears only inside note)")
	}
}

func TestShouldNudgeOutcome_FullyValidLine(t *testing.T) {
	logPath := writeLog(t, outcome.Token+" issue=7 landing=agent/issue-7 status=ready note=done\n")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgeOutcome() = true, want false (fully-parsed genuine outcome line already present)")
	}
}

// The gate checks field-marker presence, not outcome.Parse validity: Parse
// rejects an empty landing as ErrNearMiss, but a fielded status=ready line with
// an empty landing must not nudge.
func TestShouldNudgeOutcome_FieldedEmptyLandingDoesNotNudge(t *testing.T) {
	logPath := writeLog(t, outcome.Token+" issue=7 landing= status=ready note=done\n")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgeOutcome() = true, want false (fielded line present, even with empty landing)")
	}
}

// Fielded lines are filtered before the last is taken, so a later
// token-leading line carrying neither field marker never shadows an earlier
// genuine fielded line (taking the last token-leading line wrongly nudged).
func TestShouldNudgeOutcome_FieldedLineFollowedByLaterNonFieldedLineDoesNotNudge(t *testing.T) {
	logPath := writeLog(t, outcome.Token+" issue=7 landing=agent/issue-7 status=ready note=done\n"+outcome.Token+": all set\n")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgeOutcome() = true, want false (fielded line present before a later non-fielded token-leading line)")
	}
}

func TestShouldNudgePRIntent_ReadyNoPRIntentLine(t *testing.T) {
	logPath := writeLog(t, "")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil (no PR-intent token at all is not an error)", err)
	}
	if !got {
		t.Fatalf("ShouldNudgePRIntent() = false, want true (ready status, no PR-intent line)")
	}
}

// A PR-intent line carrying the token but a nonce that fails to verify against
// cfg.Nonce (spoof or corruption) must stay distinguishable from the
// no-token-at-all case above: both still nudge (fail-safe), but only this one
// carries a non-nil error naming the scanned path.
func TestShouldNudgePRIntent_SpoofedNonceIsError(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" wrong-nonce dGVzdA==\n")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
	})
	if err == nil {
		t.Fatalf("ShouldNudgePRIntent() error = nil, want non-nil (nonce mismatch)")
	}
	if !strings.Contains(err.Error(), logPath) {
		t.Fatalf("ShouldNudgePRIntent() error = %q, want it to name the scanned path %q", err, logPath)
	}
	if !got {
		t.Fatalf("ShouldNudgePRIntent() = false, want true (fail-safe: verify failure reads as marker absent)")
	}
}

func TestShouldNudgePRIntent_ReadyWithGenuinePRIntentLine(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgePRIntent() = true, want false (genuine PR-intent line already present)")
	}
}

func TestShouldNudgePRIntent_NonReadyStatus(t *testing.T) {
	logPath := writeLog(t, "")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=blocked note=nope",
		LogPath:             logPath,
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil (short-circuits before scanning)", err)
	}
	if got {
		t.Fatalf("ShouldNudgePRIntent() = true, want false (status is not ready)")
	}
}

// outcome.Parse rejects an empty landing as ErrNearMiss, so
// ShouldNudgePRIntent must use outcome.ReadyBeforeNote's looser substring test
// and still nudge a status=ready line with an empty landing.
func TestShouldNudgePRIntent_ReadyEmptyLanding(t *testing.T) {
	logPath := writeLog(t, "")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing= status=ready note=done",
		LogPath:             logPath,
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil", err)
	}
	if !got {
		t.Fatalf("ShouldNudgePRIntent() = false, want true (status=ready before note, even with empty landing)")
	}
}

// A line with no real status= field, only a "status=ready" mention inside
// free-text note, must not nudge.
func TestShouldNudgePRIntent_StatusMentionOnlyInNote(t *testing.T) {
	logPath := writeLog(t, "")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=x note=I set status=ready earlier",
		LogPath:             logPath,
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgePRIntent() = true, want false (status=ready appears only inside note text)")
	}
}

// A line leading with the PR-intent token and a matching nonce, but a payload
// that fails the strict base64 decode, does not count as present: a looser
// "token + nonce + two fields" check would let the malformed attempt satisfy
// the gate.
func TestShouldNudgePRIntent_MalformedPRIntentPayloadStillNudges(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 not-valid-base64!!!\n")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
	})
	// A matching-nonce line whose base64 payload fails to decode is a corrupted
	// attempt, not an absent marker, so it joins the same non-nil-error family
	// as TestShouldNudgePRIntent_SpoofedNonceIsError.
	if err == nil {
		t.Fatalf("ShouldNudgePRIntent() error = nil, want non-nil (malformed base64 payload)")
	}
	if !got {
		t.Fatalf("ShouldNudgePRIntent() = false, want true (malformed base64 payload does not satisfy presence)")
	}
}

func TestShouldNudgePRIntent_MalformedOriginalOutcomeLine(t *testing.T) {
	logPath := writeLog(t, "")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: "",
		LogPath:             logPath,
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil (short-circuits before scanning)", err)
	}
	if got {
		t.Fatalf("ShouldNudgePRIntent() = true, want false (empty/malformed OriginalOutcomeLine)")
	}
}

// Log mode (empty SignalCarrier, as from an older host launcher) must never
// call SignalStatus: a call there would mean the log arm silently gained a
// network dependency.
func TestShouldNudgePRIntent_LogCarrierNeverCallsSignalStatus(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	called := false
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
		SignalStatus: func() (signalwire.Status, error) {
			called = true
			return signalwire.Status{}, nil
		},
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgePRIntent() = true, want false (genuine PR-intent line already present)")
	}
	if called {
		t.Fatalf("ShouldNudgePRIntent() called SignalStatus under the log carrier, want it left untouched")
	}
}

// SignalCarrier == "socket" with Status.PRIntent != nil suppresses the
// nudge, and it must ignore LogPath entirely: pointing LogPath at a file
// that *does* carry a valid marker line proves the log is never consulted, a
// socket-mode marker line in the log carries no data (retry.go's rule).
func TestShouldNudgePRIntent_SocketCarrierPresentSuppressesNudge(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
		SignalCarrier:       "socket",
		SignalStatus: func() (signalwire.Status, error) {
			return signalwire.Status{PRIntent: &signalwire.Receipt{Kind: "pr-intent"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil", err)
	}
	if got {
		t.Fatalf("ShouldNudgePRIntent() = true, want false (Status.PRIntent set)")
	}
}

// SignalCarrier == "socket" with Status.PRIntent == nil fires the nudge even
// though LogPath carries a valid marker line -- proof the log scan never ran.
func TestShouldNudgePRIntent_SocketCarrierAbsentFiresNudgeDespiteLogMarker(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
		SignalCarrier:       "socket",
		SignalStatus: func() (signalwire.Status, error) {
			return signalwire.Status{}, nil
		},
	})
	if err != nil {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want nil", err)
	}
	if !got {
		t.Fatalf("ShouldNudgePRIntent() = false, want true (Status.PRIntent nil, log marker line must be ignored under socket carrier)")
	}
}

// A SignalStatus error must propagate rather than being read as "absent" or
// silently falling back to the log scan.
func TestShouldNudgePRIntent_SocketCarrierStatusErrorPropagates(t *testing.T) {
	wantErr := errors.New("boom")
	_, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             writeLog(t, ""),
		SignalCarrier:       "socket",
		SignalStatus: func() (signalwire.Status, error) {
			return signalwire.Status{}, wantErr
		},
	})
	if err == nil || !errors.Is(err, wantErr) {
		t.Fatalf("ShouldNudgePRIntent() error = %v, want it to wrap %v", err, wantErr)
	}
}

// A nil SignalStatus under socket carrier is a caller bug and must fail
// loudly rather than silently falling back to a log scan (ADR 0052).
func TestShouldNudgePRIntent_SocketCarrierNilStatusFuncFailsLoudly(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	got, err := ShouldNudgePRIntent(NudgeConfig{
		Nonce:               "abc123",
		OriginalOutcomeLine: outcome.Token + " issue=7 landing=agent/issue-7 status=ready note=done",
		LogPath:             logPath,
		SignalCarrier:       "socket",
	})
	if err == nil {
		t.Fatalf("ShouldNudgePRIntent() error = nil, want non-nil (nil SignalStatus under socket carrier)")
	}
	if !got {
		t.Fatalf("ShouldNudgePRIntent() = false, want true (fail-safe: nil SignalStatus reads as marker absent)")
	}
}

func TestResolve_PRIntentEmptySetsOpLine(t *testing.T) {
	got, err := Resolve(ResolveConfig{Attempts: 1})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	want := "{\"type\":\"spindrift_op\",\"spindrift_op\":{\"op\":\"decision\",\"decision\":\"stop\",\"reason\":\"read-only PR-intent nudge exhausted after 1 attempt; no marker line, handing off blocked\"}}\n"
	if got.OpLine != want {
		t.Fatalf("OpLine = %q, want %q", got.OpLine, want)
	}
}

func TestResolve_PRIntentEmptySetsOpLine_AttemptsSubstituted(t *testing.T) {
	got, err := Resolve(ResolveConfig{Attempts: 3})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	want := "{\"type\":\"spindrift_op\",\"spindrift_op\":{\"op\":\"decision\",\"decision\":\"stop\",\"reason\":\"read-only PR-intent nudge exhausted after 3 attempt; no marker line, handing off blocked\"}}\n"
	if got.OpLine != want {
		t.Fatalf("OpLine = %q, want %q", got.OpLine, want)
	}
}

// Mirrors TestShouldNudgePRIntent_MalformedPRIntentPayloadStillNudges for the
// resolve phase: a malformed payload must give up (OpLine set) rather than be
// mistaken for a genuine PR-intent line, and the corruption reaches the caller
// as a non-nil error via Resolve's errors.Join.
func TestResolve_MalformedPRIntentPayloadEmitsOpLine(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 not-valid-base64!!!\n")
	got, err := Resolve(ResolveConfig{Attempts: 1, LogPath: logPath, Nonce: "abc123"})
	if err == nil {
		t.Fatalf("Resolve() error = nil, want non-nil (malformed base64 payload)")
	}
	if got.OpLine == "" {
		t.Fatalf("expected non-empty OpLine (malformed base64 payload does not satisfy presence)")
	}
}

// Resolve must join both scanner errors (the PR-intent scan over LogPath and
// the near-miss scan over ResumedDriverTextLogPath) via errors.Join rather
// than report only one. Both paths are independently reachable, and a caller
// diagnosing a stuck resume needs to see both.
func TestResolve_ScanErrorsJoined(t *testing.T) {
	prIntentLogPath := writeLog(t, outcome.PRIntentToken+" wrong-nonce dGVzdA==\n")
	nearMissDirPath := t.TempDir()
	_, err := Resolve(ResolveConfig{
		Attempts:                 1,
		LogPath:                  prIntentLogPath,
		Nonce:                    "abc123",
		ResumedDriverTextLogPath: nearMissDirPath,
	})
	if err == nil {
		t.Fatalf("Resolve() error = nil, want non-nil (both scanners hit errors)")
	}
	if !strings.Contains(err.Error(), prIntentLogPath) {
		t.Fatalf("Resolve() error = %q, want it to name the PR-intent scan path %q", err, prIntentLogPath)
	}
	if !strings.Contains(err.Error(), nearMissDirPath) {
		t.Fatalf("Resolve() error = %q, want it to name the near-miss scan path %q", err, nearMissDirPath)
	}
}

func TestResolve_PRIntentPresentNoOpLine(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	got, err := Resolve(ResolveConfig{Attempts: 1, LogPath: logPath, Nonce: "abc123"})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got.OpLine != "" {
		t.Fatalf("expected empty OpLine, got %q", got.OpLine)
	}
}

// Resolve gates on the same prIntentPresent rule as ShouldNudgePRIntent, so
// it must be equally carrier-aware: socket carrier with Status.PRIntent set
// clears OpLine even though LogPath carries no marker line at all.
func TestResolve_SocketCarrierPresentNoOpLine(t *testing.T) {
	got, err := Resolve(ResolveConfig{
		Attempts:      1,
		LogPath:       writeLog(t, ""),
		SignalCarrier: "socket",
		SignalStatus: func() (signalwire.Status, error) {
			return signalwire.Status{PRIntent: &signalwire.Receipt{Kind: "pr-intent"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got.OpLine != "" {
		t.Fatalf("expected empty OpLine, got %q", got.OpLine)
	}
}

// Socket carrier with Status.PRIntent nil sets OpLine even though LogPath
// carries a valid marker line -- proof Resolve's presence check ignores the
// log under socket carrier exactly as ShouldNudgePRIntent's does.
func TestResolve_SocketCarrierAbsentSetsOpLineDespiteLogMarker(t *testing.T) {
	logPath := writeLog(t, outcome.PRIntentToken+" abc123 dGVzdA==\n")
	got, err := Resolve(ResolveConfig{
		Attempts:      1,
		LogPath:       logPath,
		Nonce:         "abc123",
		SignalCarrier: "socket",
		SignalStatus: func() (signalwire.Status, error) {
			return signalwire.Status{}, nil
		},
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got.OpLine == "" {
		t.Fatalf("expected non-empty OpLine (Status.PRIntent nil, log marker line must be ignored under socket carrier)")
	}
}

// Resolve's give-up reason is carrier-forked the same way RenderNudgePrompt's
// nudge is: the log arm names "no marker line" (there is one to scan for),
// the socket arm names the signal socket status route instead (there is no
// marker line in play under that carrier).
func TestResolve_GiveUpReasonNamesCarrier(t *testing.T) {
	got, err := Resolve(ResolveConfig{Attempts: 1, LogPath: writeLog(t, "")})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if !strings.Contains(got.OpLine, "no marker line, handing off blocked") {
		t.Fatalf("Resolve() log-carrier OpLine = %q, want it to contain %q", got.OpLine, "no marker line, handing off blocked")
	}

	gotSocket, err := Resolve(ResolveConfig{
		Attempts:      1,
		LogPath:       writeLog(t, ""),
		SignalCarrier: "socket",
		SignalStatus: func() (signalwire.Status, error) {
			return signalwire.Status{}, nil
		},
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if !strings.Contains(gotSocket.OpLine, "no PR intent on the signal socket status route, handing off blocked") {
		t.Fatalf("Resolve() socket-carrier OpLine = %q, want it to contain %q", gotSocket.OpLine, "no PR intent on the signal socket status route, handing off blocked")
	}
	if strings.Contains(gotSocket.OpLine, "no marker line") {
		t.Fatalf("Resolve() socket-carrier OpLine = %q, want no mention of the log-carrier wording", gotSocket.OpLine)
	}
}

func TestResolve_ShadowedNearMissRestoresOriginal(t *testing.T) {
	logPath := writeLog(t, outcome.Token+": oops\n")
	got, err := Resolve(ResolveConfig{
		ResumedOutcomeLine:       "",
		ResumedDriverTextLogPath: logPath,
		OriginalOutcomeLine:      "SPINDRIFT_OUTCOME issue=7 landing=agent/issue-7 status=ready note=done",
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got.OutcomeLine != "SPINDRIFT_OUTCOME issue=7 landing=agent/issue-7 status=ready note=done" {
		t.Fatalf("OutcomeLine = %q, want original outcome line", got.OutcomeLine)
	}
}

func TestResolve_NoNearMissNoOutcomeLine(t *testing.T) {
	logPath := writeLog(t, "")
	got, err := Resolve(ResolveConfig{
		ResumedOutcomeLine:       "",
		ResumedDriverTextLogPath: logPath,
		OriginalOutcomeLine:      "SPINDRIFT_OUTCOME issue=7 landing=agent/issue-7 status=ready note=done",
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got.OutcomeLine != "" {
		t.Fatalf("expected empty OutcomeLine, got %q", got.OutcomeLine)
	}
}

func TestResolve_GenuineResumedOutcomeNeverClobbered(t *testing.T) {
	logPath := writeLog(t, outcome.Token+": garbled too\n")
	got, err := Resolve(ResolveConfig{
		ResumedOutcomeLine:       "SPINDRIFT_OUTCOME issue=7 landing=agent/issue-7 status=blocked note=nope",
		ResumedDriverTextLogPath: logPath,
		OriginalOutcomeLine:      "SPINDRIFT_OUTCOME issue=7 landing=agent/issue-7 status=ready note=done",
	})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if got.OutcomeLine != "" {
		t.Fatalf("expected empty OutcomeLine when resume supplied its own genuine outcome, got %q", got.OutcomeLine)
	}
}

func TestResolve_ForceExitZero(t *testing.T) {
	cases := []struct {
		name               string
		outcomeViaBackstop bool
		resumeExitCode     int
		want               bool
	}{
		{"backstop+nonzero", true, 1, true},
		{"backstop+zero", true, 0, false},
		{"no-backstop+nonzero", false, 1, false},
		{"no-backstop+zero", false, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Resolve(ResolveConfig{OutcomeViaBackstop: c.outcomeViaBackstop, ResumeExitCode: c.resumeExitCode})
			if err != nil {
				t.Fatalf("Resolve() error = %v, want nil", err)
			}
			if got.ForceExitZero != c.want {
				t.Fatalf("ForceExitZero = %v, want %v", got.ForceExitZero, c.want)
			}
		})
	}
}

func TestStatusProse(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a or b"},
		{[]string{"a", "b", "c"}, "a, b, or c"},
		{[]string{"a", "b", "c", "d"}, "a, b, c, or d"},
	}
	for _, c := range cases {
		if got := statusProse(c.in); got != c.want {
			t.Fatalf("statusProse(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A marker glued to preceding text is never read by the parsers, so the nudge
// must quote it and say why, not claim nothing was printed.
func TestRenderNudgePrompt_OutcomeGluedTokenQuotesLineAndReason(t *testing.T) {
	glued := "nothing before or after it." + outcome.Token + " issue=917 landing=agent/issue-917 status=ready note=done"
	got, err := RenderNudgePrompt(NudgeConfig{
		Marker:  MarkerOutcome,
		LogPath: writeLog(t, glued+"\n"),
		Issue:   "917",
		Landing: "agent/issue-917",
	})
	if err != nil {
		t.Fatalf("RenderNudgePrompt() error = %v, want nil", err)
	}
	for _, want := range []string{
		glued,
		"the " + outcome.Token + " token must start its own line",
		outcome.Token + " issue=917 landing=agent/issue-917 status=<status> note=<text>",
		"ready, blocked, ambiguous, or already-resolved",
		"formatting-only fix: do no new work",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ended without printing") {
		t.Fatalf("prompt claims nothing was printed although a marker line was:\n%s", got)
	}
	assertOnlyConditionalRecheck(t, got)
}

func TestRenderNudgePrompt_OutcomeUnknownStatusNamesReason(t *testing.T) {
	line := outcome.Token + " issue=7 landing=agent/issue-7 status=SUCCESS note=done"
	got, err := RenderNudgePrompt(NudgeConfig{Marker: MarkerOutcome, LogPath: writeLog(t, line+"\n"), Issue: "7", Landing: "agent/issue-7"})
	if err != nil {
		t.Fatalf("RenderNudgePrompt() error = %v, want nil", err)
	}
	if !strings.Contains(got, line) || !strings.Contains(got, `status "SUCCESS" is not one of`) {
		t.Fatalf("prompt must quote the line and name the unknown status:\n%s", got)
	}
}

func TestShouldNudgeOutcome_UnknownStatus(t *testing.T) {
	logPath := writeLog(t, outcome.Token+" issue=7 landing=agent/issue-7 status=SUCCESS note=done\n")
	got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
	if err != nil {
		t.Fatalf("ShouldNudgeOutcome() error = %v, want nil", err)
	}
	if !got {
		t.Fatalf("ShouldNudgeOutcome() = false, want true (status SUCCESS is not a work status)")
	}
}

func TestShouldNudgeOutcome_EveryWorkStatusAccepted(t *testing.T) {
	for _, status := range outcome.WorkStatuses {
		logPath := writeLog(t, outcome.Token+" issue=7 landing=agent/issue-7 status="+status+" note=done\n")
		got, err := ShouldNudgeOutcome(NudgeConfig{LogPath: logPath})
		if err != nil || got {
			t.Fatalf("ShouldNudgeOutcome(status=%s) = (%v, %v), want (false, nil)", status, got, err)
		}
	}
}

func TestRenderOutcomeNudgeReason(t *testing.T) {
	_, wantReason, found, err := outcome.LastRejectedOutcomeLine(writeLog(t, outcome.Token+": done\n"), outcome.WorkStatuses)
	if err != nil || !found || wantReason == "" {
		t.Fatalf("setup: near-miss line must be rejected with a reason, got (%q, %v, %v)", wantReason, found, err)
	}
	tests := []struct {
		name, log, want string
	}{
		{"rejected line", outcome.Token + ": done\n", wantReason},
		{"nothing printed", "all done, no marker\n", "no " + outcome.Token + " line printed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, got, _ := RenderOutcomeNudge(NudgeConfig{LogPath: writeLog(t, tc.log)}); got != tc.want {
				t.Errorf("RenderOutcomeNudge() reason = %q, want %q", got, tc.want)
			}
		})
	}
}
