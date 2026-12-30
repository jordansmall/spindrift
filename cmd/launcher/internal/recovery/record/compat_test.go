package record

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/hostpaths"
)

// A record written before LastError existed still loads, with no cause.
func TestARecordWrittenBeforeLastErrorExistedStillLoads(t *testing.T) {
	pwd := t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(pwd), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AttemptPath(pwd, "42"), []byte(`{"count":2,"last":"2026-01-02T03:04:05Z","bundle":"abc","gave_up":false}`), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := LoadAttempt(pwd, "42", "abc")

	if rec.Count != 2 || rec.LastError != "" {
		t.Errorf("rec = %+v, want count 2 and no LastError", rec)
	}
}

// Record file names, locations and formats are unchanged by the move into this
// package, so records an older launcher wrote still read. The bytes below are
// what the previous code's json.Marshal produced; do not regenerate them from
// Record.Save.
func TestRecordsWrittenByThePreviousLauncherStillLoad(t *testing.T) {
	pwd := t.TempDir()
	logDir := hostpaths.LogDir(pwd)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	attemptFile := filepath.Join(logDir, "issue-7.recover.json")
	releaseFile := filepath.Join(logDir, "issue-7.stranded.json")
	if got := AttemptPath(pwd, "7"); got != attemptFile {
		t.Errorf("AttemptPath = %q, want %q", got, attemptFile)
	}
	if got := ReleasePath(pwd, "7"); got != releaseFile {
		t.Errorf("ReleasePath = %q, want %q", got, releaseFile)
	}

	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(attemptFile, `{"count":2,"last":"2026-01-02T03:04:05Z","bundle":"abc","gave_up":false,"last_error":"push refused","workflow_permission_denied":true}`)
	write(releaseFile, `{"count":3,"last":"2026-01-02T03:04:05Z","bundle":"","gave_up":false}`)

	last := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	got := LoadAttempt(pwd, "7", "abc")
	if got.Count != 2 || !got.Last.Equal(last) || got.Bundle != "abc" || got.GaveUp ||
		got.LastError != "push refused" || !got.WorkflowPermissionDenied {
		t.Errorf("LoadAttempt = %+v, want the attempt record as written", got)
	}
	if other := LoadAttempt(pwd, "7", "other"); other.Count != 0 {
		t.Errorf("LoadAttempt for another bundle = %+v, want no attempts", other)
	}
	rel := LoadRelease(pwd, "7")
	if rel.Count != 3 || !rel.Last.Equal(last) || rel.Bundle != "" || rel.GaveUp {
		t.Errorf("LoadRelease = %+v, want the release record as written", rel)
	}
}
