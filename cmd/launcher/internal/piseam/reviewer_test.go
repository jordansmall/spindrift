//go:build integration

package piseam

import (
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/drivertest"
	"spindrift.dev/launcher/internal/passmachine"
)

// TestPiReviewerVerdict pins that a pi reviewer reply reaches passmachine.Scan
// as APPROVE through the pi Driver's RenderTranscript. The reasoning model and
// --thinking high make the captured stream show a non-off thinking level.
func TestPiReviewerVerdict(t *testing.T) {
	t.Parallel()
	s := newStub(t, reasoningTextReply("Checking the diff for blocking defects.",
		"VERDICT: APPROVE\n\n## Blocking\n- none\n\n## Non-blocking\n- none"))

	r := runPiWith(t, s, piOpts{
		reasoning: true,
		args:      []string{"--model", stubModelRef, "--thinking", "high"},
	}, "Review the change and open with a VERDICT line.")
	if r.err != nil {
		t.Fatalf("pi failed (%s)\nstderr:\n%s\nstdout:\n%s", exitDetail(r.err), r.stderr, r.stdout)
	}
	log := filepath.Join(t.TempDir(), "stream.log")
	if err := os.WriteFile(log, []byte(r.stdout), 0o600); err != nil {
		t.Fatal(err)
	}
	pi, err := drivertest.Drivers(t).New("pi")
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := pi.RenderTranscript(log, driverkit.RenderOptions{TopLevelRole: driverkit.ReviewerRole})
	if err != nil {
		t.Fatalf("RenderTranscript: %v", err)
	}
	if got := passmachine.Scan(rendered, passmachine.KindReview).Verdict; got != passmachine.VerdictApprove {
		t.Errorf("scanned verdict = %q, want %q:\n%s", got, passmachine.VerdictApprove, rendered)
	}
}
