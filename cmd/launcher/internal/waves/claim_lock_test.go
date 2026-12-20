package waves

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/testutil"
)

func claimMarkerPath(dir, num string) string {
	return filepath.Join(dispatch.HostLogDirFor(dir), "issue-"+num+".claim")
}

// assertUnclaimed fails unless num's lock is free and its marker is gone.
func assertUnclaimed(t *testing.T, dir, num string) {
	t.Helper()
	if _, err := os.Stat(claimMarkerPath(dir, num)); !os.IsNotExist(err) {
		t.Errorf("#%s claim marker: stat err=%v, want not-exist", num, err)
	}
	release, err := dispatch.ClaimIssue(dir, num)
	if err != nil {
		t.Fatalf("#%s lock still held: %v", num, err)
	}
	release()
}

// lockAndMarkerHeld is a ClaimFunc body asserting that, at the moment the
// tracker claim runs, Dispatch already holds the lock and has written its marker.
func lockAndMarkerHeld(t *testing.T, dir string) func(string) error {
	return func(num string) error {
		if release, err := dispatch.ClaimIssue(dir, num); !errors.Is(err, dispatch.ErrIssueClaimed) {
			if err == nil {
				release()
			}
			t.Errorf("#%s lock during tracker claim: err=%v, want ErrIssueClaimed", num, err)
		}
		if _, err := os.Stat(claimMarkerPath(dir, num)); err != nil {
			t.Errorf("#%s marker during tracker claim: %v", num, err)
		}
		return nil
	}
}

type waveClaimHarness struct {
	c   Config
	fc  *forge.Fake
	fr  *runner.Fake
	dir string
	f   *dispatch.Factory
	q   *FakeQueue
}

func newWaveClaimHarness(t *testing.T) *waveClaimHarness {
	c := baseConfig()
	c.MaxParallel = 1
	label := "agent-trigger"
	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fr := runner.NewFake()
	dir := tempLogDir(t)
	return &waveClaimHarness{c: c, fc: fc, fr: fr, dir: dir, f: testFactory(t, dir, fr), q: NewFakeQueue()}
}

func TestDispatchWave_HoldsLockAndMarkerDuringTrackerClaim(t *testing.T) {
	h := newWaveClaimHarness(t)
	h.q.ClaimFunc = lockAndMarkerHeld(t, h.dir)
	testutil.CaptureStdout(t, func() {
		dispatchWave(h.c, h.fc, h.fc, h.f, newSettle(h.fc, h.fc), []Issue{{Number: "1"}}, OriginDiscovered, h.q, nil)
	})
	if len(h.q.ClaimCalls) != 1 {
		t.Fatalf("ClaimCalls=%v, want one", h.q.ClaimCalls)
	}
}

func TestDispatchWave_FailedTrackerClaimReleasesLockAndMarker(t *testing.T) {
	h := newWaveClaimHarness(t)
	h.q.ClaimFunc = func(string) error { return errors.New("boom") }
	out := testutil.CaptureStdout(t, func() {
		dispatchWave(h.c, h.fc, h.fc, h.f, newSettle(h.fc, h.fc), []Issue{{Number: "1"}}, OriginDiscovered, h.q, nil)
	})
	assertUnclaimed(t, h.dir, "1")
	if !strings.Contains(out, "claim failed; skipping") {
		t.Errorf("stdout=%q, want claim-failed line", out)
	}
	if len(h.fr.RunCalls) != 0 {
		t.Errorf("RunCalls=%d, want 0", len(h.fr.RunCalls))
	}
}

// A signal landing after the tracker claim but before Gate.Launch makes Launch
// decline; it hands back the tracker claim itself, so the per-issue lock and
// marker are the engine's to release.
func TestDispatchWave_StopBeforeLaunchReleasesLockAndMarker(t *testing.T) {
	h := newWaveClaimHarness(t)
	stop := make(chan struct{})
	h.c.Stop = stop
	h.q.ClaimFunc = func(string) error { close(stop); return nil }
	testutil.CaptureStdout(t, func() {
		dispatchWave(h.c, h.fc, h.fc, h.f, newSettle(h.fc, h.fc), []Issue{{Number: "1"}}, OriginDiscovered, h.q, nil)
	})
	if len(h.q.ClaimCalls) != 1 {
		t.Fatalf("ClaimCalls=%v, want one", h.q.ClaimCalls)
	}
	assertUnclaimed(t, h.dir, "1")
	if len(h.fr.RunCalls) != 0 {
		t.Errorf("RunCalls=%d, want 0 (Launch declined)", len(h.fr.RunCalls))
	}
}

func TestDispatchWave_SettledRunRemovesMarkerAndFreesLock(t *testing.T) {
	for name, runErr := range map[string]error{"success": nil, "failure": boxErr} {
		t.Run(name, func(t *testing.T) {
			h := newWaveClaimHarness(t)
			h.fr.RunErr = runErr
			testutil.CaptureStdout(t, func() {
				dispatchWave(h.c, h.fc, h.fc, h.f, newSettle(h.fc, h.fc), []Issue{{Number: "1"}}, OriginDiscovered, h.q, nil)
			})
			if len(h.fr.RunCalls) == 0 {
				t.Fatal("runner never ran")
			}
			assertUnclaimed(t, h.dir, "1")
		})
	}
}

func TestDispatchWave_LockHeldElsewhereSkipsTrackerClaim(t *testing.T) {
	h := newWaveClaimHarness(t)
	release, err := dispatch.ClaimIssue(h.dir, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	out := testutil.CaptureStdout(t, func() {
		dispatchWave(h.c, h.fc, h.fc, h.f, newSettle(h.fc, h.fc), []Issue{{Number: "1"}}, OriginDiscovered, h.q, nil)
	})
	if len(h.q.ClaimCalls) != 0 {
		t.Errorf("tracker claimer called: %v", h.q.ClaimCalls)
	}
	if !strings.Contains(out, "#1 already in flight; skipping (live run continues)") {
		t.Errorf("stdout=%q, want already-in-flight line", out)
	}
	if len(h.fr.RunCalls) != 0 {
		t.Errorf("RunCalls=%d, want 0", len(h.fr.RunCalls))
	}
}

// runContinuousClaim drives one RunContinuous pass over issue #1; its error is
// ignored: a refused claim leaves nothing dispatchable, which RunContinuous reports as an error.
func runContinuousClaim(t *testing.T, h *waveClaimHarness) string {
	h.q.DiscoverReturn = Batch{Issues: []Issue{{Number: "1"}}}
	fresh := func() (bool, bool, string) { return true, true, "fresh" }
	return testutil.CaptureStdout(t, func() {
		_ = RunContinuous(h.c, nil, h.fc, h.fc, h.f, settle.NewFake(), h.q, fresh)
	})
}

func TestRunContinuous_HoldsLockAndMarkerDuringTrackerClaim(t *testing.T) {
	h := newWaveClaimHarness(t)
	h.q.ClaimFunc = lockAndMarkerHeld(t, h.dir)
	runContinuousClaim(t, h)
	if len(h.q.ClaimCalls) == 0 {
		t.Fatal("tracker claimer never called")
	}
	assertUnclaimed(t, h.dir, "1")
}

func TestRunContinuous_FailedTrackerClaimReleasesLockAndMarker(t *testing.T) {
	h := newWaveClaimHarness(t)
	h.q.ClaimFunc = func(string) error { return errors.New("boom") }
	runContinuousClaim(t, h)
	assertUnclaimed(t, h.dir, "1")
	if len(h.fr.RunCalls) != 0 {
		t.Errorf("RunCalls=%d, want 0", len(h.fr.RunCalls))
	}
}

func TestRunContinuous_LockHeldElsewhereSkipsTrackerClaim(t *testing.T) {
	h := newWaveClaimHarness(t)
	release, err := dispatch.ClaimIssue(h.dir, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	out := runContinuousClaim(t, h)
	if len(h.q.ClaimCalls) != 0 {
		t.Errorf("tracker claimer called: %v", h.q.ClaimCalls)
	}
	if !strings.Contains(out, "#1 already in flight; skipping (live run continues)") {
		t.Errorf("stdout=%q, want already-in-flight line", out)
	}
}

func TestRunContinuous_SettledRunRemovesMarkerAndFreesLock(t *testing.T) {
	for name, runErr := range map[string]error{"success": nil, "failure": boxErr} {
		t.Run(name, func(t *testing.T) {
			h := newWaveClaimHarness(t)
			h.fr.RunErr = runErr
			runContinuousClaim(t, h)
			if len(h.fr.RunCalls) == 0 {
				t.Fatal("runner never ran")
			}
			assertUnclaimed(t, h.dir, "1")
		})
	}
}
