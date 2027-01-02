package waves

import (
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// TestWriteBlockedMarker verifies the marker annotates each blocker with the
// source it was resolved from: the workflow's release comment interpolates
// this file's contents verbatim.
func TestWriteBlockedMarker(t *testing.T) {
	pwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pwd, ".spindrift", "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	sources := map[string]forge.DepSource{"11": forge.DepSourceNative, "13": forge.DepSourceBody}
	if err := writeBlockedMarker(pwd, []string{"11", "13"}, sources); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(pwd, ".spindrift", "logs", blockedMarker))
	if err != nil {
		t.Fatal(err)
	}
	const want = "it is blocked by #11 (native), #13 (body), not yet `agent-complete` or closed. Re-trigger once the blockers are resolved."
	if got := string(b); got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}
