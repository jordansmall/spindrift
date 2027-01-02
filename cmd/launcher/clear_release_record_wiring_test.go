package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/testutil"
)

// A Box failure settled through either settler must reach the real release
// record, resolved against the working directory at call time.
func TestClearReleaseRecordWiring_BoxFailedRemovesRealRecord(t *testing.T) {
	for name, strategy := range map[string]dispatchkind.Settle{
		"merge":    dispatchkind.SettleMerge,
		"research": dispatchkind.SettleVerdict,
	} {
		t.Run(name, func(t *testing.T) {
			testutil.InstallPipeReporter(t)
			fc := forge.NewFake(testDispatchLabels)
			fc.SetIssue(forge.Issue{Number: "7", Labels: []string{testDispatchLabels.InProgress}})
			merge, verdict, _, err := newSettlers(strategy, minimalValidConfig(), fc, testWired(fc), fc, forge.Capabilities{})
			if err != nil {
				t.Fatal(err)
			}
			var s settle.Settler = verdict
			if merge != nil {
				s = merge
			}

			dir := t.TempDir()
			t.Chdir(dir)
			path := record.ReleasePath(dir, "7")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			rec := record.LoadRelease(dir, "7")
			rec.Count = 2
			if err := rec.Save(); err != nil {
				t.Fatal(err)
			}

			testutil.CaptureStderr(t, func() { s.SettleBoxFailed(dispatch.NewFake(), "7", dispatch.Result{Err: errors.New("boom")}) })

			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("release record at %s survived: stat err = %v", path, err)
			}
		})
	}
}
