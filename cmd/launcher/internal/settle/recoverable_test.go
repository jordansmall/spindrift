package settle

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/seambundle"
)

// writeBundle writes a seam.bundle file into dir. The content does not matter
// because settle only stats it or deletes it on land; the fixed name is what
// relayBundle, bundlePresent and removeLandedBundle key off
// (internal/seambundle.FileName).
func writeBundle(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, seambundle.FileName), []byte("bundle"), 0o644); err != nil {
		t.Fatalf("writeBundle: %v", err)
	}
}

// ADR 0039's push-only salvage: a local run with no outcome line, a genuine
// success self-report and an outbox bundle must not park agent-failed. With
// no PR adopt path, it promotes to Recoverable.
func TestSettle_LocalPushOnly_NoOutcomeBundlePresentMarksRecoverable(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:           false,
			SelfReportFound: true,
			SelfReport:      outcome.SelfReport{Status: outcome.StatusReady},
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newLocalTrackerSettle(c, fc.AsLocalShaped(), fc.AsLocal(), backend.Local)
	s.Settle(d, issNum, 0, result)

	found := false
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			found = true
		}
		if call.Num == issNum && call.To == forge.Failed {
			t.Errorf("issue must not transition to Failed; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
	if !found {
		t.Errorf("expected a TransitionState(..., Recoverable) call; TransitionStateCalls=%+v", fc.TransitionStateCalls)
	}
}

// The same promotion from gate.go's "blocked" arm, the local counterpart to
// the PR Lander's salvage's synthetic-blocked override: when the authoritative
// outcome degraded to the ADR 0036 synthetic status=blocked backstop but the
// driver self-reported success and the bundle is in the outbox, settle
// promotes the issue to Recoverable rather than parking it agent-failed.
func TestSettle_LocalPushOnly_SyntheticBlockedBundlePresentMarksRecoverable(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	branch := forge.AgentBranchName(testBranchPrefix, issNum)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:      true,
			Provenance: outcome.ProvenanceSynthetic,
			Outcome: outcome.Outcome{
				Issue:     issNum,
				Landing:   branch,
				Status:    "blocked",
				Synthetic: true,
				Note:      "driver exited without emitting an outcome",
			},
			SelfReportFound: true,
			SelfReport:      outcome.SelfReport{Status: outcome.StatusReady},
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newLocalTrackerSettle(c, fc.AsLocalShaped(), fc.AsLocal(), backend.Local)
	s.Settle(d, issNum, 0, result)

	found := false
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			found = true
		}
		if call.Num == issNum && call.To == forge.Failed {
			t.Errorf("issue must not transition to Failed; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
	if !found {
		t.Errorf("expected a TransitionState(..., Recoverable) call; TransitionStateCalls=%+v", fc.TransitionStateCalls)
	}
}

// Proves the Synthetic guard matters: a genuine (non-synthetic) status=blocked
// is the driver's own authoritative outcome line, not the ADR 0036 backstop
// this override exists to second-guess. Even with a success self-report and a
// bundle present, the issue must still be parked agent-failed.
func TestSettle_LocalPushOnly_GenuineBlockedDoesNotMarkRecoverable(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	branch := forge.AgentBranchName(testBranchPrefix, issNum)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:      true,
			Provenance: outcome.ProvenanceGenuine,
			Outcome: outcome.Outcome{
				Issue:     issNum,
				Landing:   branch,
				Status:    "blocked",
				Synthetic: false,
				Note:      "driver reported blocked",
			},
			SelfReportFound: true,
			SelfReport:      outcome.SelfReport{Status: outcome.StatusReady},
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())
	s.Settle(d, issNum, 0, result)

	iss, _ := fc.Issue(issNum)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("issue must carry agent-failed after a genuine blocked outcome; labels=%v", iss.Labels)
	}
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			t.Errorf("issue must not transition to Recoverable on a genuine blocked outcome; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
}

// A genuine success self-report alone is not enough. No bundle in the outbox
// means there is nothing for `spindrift recover` to land, so the issue falls
// through to the normal no-outcome handling (settleUnresolved), which parks it
// agent-failed with no open PR to find.
func TestSettle_LocalPushOnly_NoOutcomeBundleMissingFallsBackToFailed(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir() // no bundle written

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:           false,
			SelfReportFound: true,
			SelfReport:      outcome.SelfReport{Status: outcome.StatusReady},
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())
	s.Settle(d, issNum, 0, result)

	iss, _ := fc.Issue(issNum)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("issue must carry agent-failed when no bundle is present in the outbox; labels=%v", iss.Labels)
	}
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			t.Errorf("issue must not transition to Recoverable when no bundle is present; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
}

// The fallback for a Box that crashed and never self-reported: with no
// evidence that the run succeeded, a bundle in the outbox is not enough on its
// own, so the issue still falls through to settleUnresolved's agent-failed
// park.
func TestSettle_LocalPushOnly_NoSelfReportFallsBackToFailed(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:           false,
			SelfReportFound: false,
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())
	s.Settle(d, issNum, 0, result)

	iss, _ := fc.Issue(issNum)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("issue must carry agent-failed when the driver never self-reported; labels=%v", iss.Labels)
	}
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			t.Errorf("issue must not transition to Recoverable when the driver never self-reported; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
}

// Slice 3's positive case for the signal-kill evidence leg (issue #2378): a
// local run killed by an external signal before it printed an outcome or
// self-report line has no self-report evidence, but a bundle in the outbox is
// still real work worth recovering, so the issue must be promoted to
// Recoverable rather than parked agent-failed.
func TestSettle_LocalPushOnly_KilledBySignalBundlePresentMarksRecoverable(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		KilledBySignal: true,
		Resolved: outcome.Resolved{
			Found: false,
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newLocalTrackerSettle(c, fc.AsLocalShaped(), fc.AsLocal(), backend.Local)
	s.Settle(d, issNum, 0, result)

	found := false
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			found = true
		}
		if call.Num == issNum && call.To == forge.Failed {
			t.Errorf("issue must not transition to Failed; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
	if !found {
		t.Errorf("expected a TransitionState(..., Recoverable) call; TransitionStateCalls=%+v", fc.TransitionStateCalls)
	}
}

// A signal-killed run alone is not enough. No bundle in the outbox means there
// is nothing for `spindrift recover` to land, so the issue falls through to
// the normal no-outcome handling (settleUnresolved), which parks it
// agent-failed.
func TestSettle_LocalPushOnly_KilledBySignalBundleMissingFallsBackToFailed(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir() // no bundle written

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		KilledBySignal: true,
		Resolved: outcome.Resolved{
			Found: false,
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())
	s.Settle(d, issNum, 0, result)

	iss, _ := fc.Issue(issNum)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("issue must carry agent-failed when no bundle is present in the outbox; labels=%v", iss.Labels)
	}
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			t.Errorf("issue must not transition to Recoverable when no bundle is present; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
}

// Issue #2378: a clean, non-signal exit with a bundle but no self-report is
// untouched by the signal-kill evidence leg and still parks agent-failed.
func TestSettle_LocalPushOnly_CleanFailureBundlePresentFallsBackToFailed(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		KilledBySignal: false,
		Resolved: outcome.Resolved{
			Found: false,
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())
	s.Settle(d, issNum, 0, result)

	iss, _ := fc.Issue(issNum)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("issue must carry agent-failed on a clean non-signal exit with no self-report; labels=%v", iss.Labels)
	}
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			t.Errorf("issue must not transition to Recoverable on a clean non-signal exit with no self-report; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
}

// A push-only forge without a forge.BundleRelay has no landing arm of
// its own, so Recover relays nothing for it rather than routing it into the
// local-shaped landing.
func TestRecover_PushOnlyWithoutBundleRelayRelaysNothing(t *testing.T) {
	const issNum = "1"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	c := baseConfig()
	c.OutboxDir = func(num string) string { return t.TempDir() }
	s := newTestSettle(c, fc, fc.AsPushOnly())

	dec := s.DecideRecover(RecoverInput{Num: issNum, Resolved: readyReport()})
	_, err := s.LandRecover(dispatch.NewFake(), dec)
	if dec.Action != RecoverRelay || !errors.Is(err, ErrNothingRelayed) {
		t.Fatalf("action = %v, LandRecover err = %v, want RecoverRelay landing ErrNothingRelayed for a push-only forge without a BundleRelay", dec.Action, err)
	}
	if fc.Merged != "" {
		t.Errorf("expected no merge to have run; fc.Merged=%q", fc.Merged)
	}
}

// recoverableLabels adds the Recoverable label production wires, so a stray
// write of it is observable.
func recoverableLabels() forge.DispatchLabels {
	l := testDispatchLabels
	l.Recoverable = "agent-recoverable"
	return l
}

// Recoverable is a real tracker state only on local; a bundle relay on a
// GitHub/Jira tracker must not promote a read-only run to a label nothing
// strips (issue #8010). It parks Failed and names `spindrift recover` instead,
// except an unreviewed run, which fails with its own comment.
func TestSettle_PushOnly_NonLocalTrackerParksFailedNotRecoverable(t *testing.T) {
	const issNum = "1"
	ready := selfReportReady()
	killed := dispatch.Result{KilledBySignal: true, Resolved: ready.Resolved}
	unreviewed := selfReportReady()
	unreviewed.Passes = implementReadyPasses()
	cases := []struct {
		name        string
		cf          func(*forge.Fake) forge.CodeForge
		result      dispatch.Result
		wantComment string
		wantStatus  Status
	}{
		{"git forge, self-report", (*forge.Fake).AsGit, ready, "spindrift recover 1", StatusRelayFailed},
		{"git forge, killed by signal", (*forge.Fake).AsGit, killed, "spindrift recover 1", StatusRelayFailed},
		{"git forge, unreviewed", (*forge.Fake).AsGit, unreviewed, "stopped before its land pass finished", StatusFailed},
		{"local forge, self-report", (*forge.Fake).AsLocal, ready, "spindrift recover 1", StatusRelayFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outbox := t.TempDir()
			writeBundle(t, outbox)

			fc := forge.NewFake(recoverableLabels())
			fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

			rec := &ProgressRecorder{}
			c := baseConfig()
			c.Progress = rec
			c.OutboxDir = func(string) string { return outbox }
			s := newTestSettle(c, fc, tc.cf(fc))
			s.Settle(dispatch.NewFake(), issNum, 0, tc.result)

			for _, call := range fc.TransitionStateCalls {
				if call.To == forge.Recoverable {
					t.Errorf("must not transition to Recoverable on a non-local tracker; calls=%+v", fc.TransitionStateCalls)
				}
			}
			if n := len(fc.TransitionStateCalls); n == 0 || fc.TransitionStateCalls[n-1].To != forge.Failed {
				t.Errorf("want a final transition to Failed; calls=%+v", fc.TransitionStateCalls)
			}
			if iss, _ := fc.Issue(issNum); slices.Contains(iss.Labels, "agent-recoverable") {
				t.Errorf("labels = %v, want no agent-recoverable", iss.Labels)
			}
			bodies := fc.CommentBodies(issNum)
			if len(bodies) == 0 || !strings.Contains(bodies[0], tc.wantComment) {
				t.Errorf("comments = %q, want first containing %q", bodies, tc.wantComment)
			}
			var statuses []Status
			for _, st := range rec.Steps() {
				statuses = append(statuses, st.Status)
			}
			if !slices.Contains(statuses, tc.wantStatus) {
				t.Errorf("statuses = %v, want %q", statuses, tc.wantStatus)
			}
		})
	}
}

// The same bundle on a local tracker, which holds Recoverable as a state,
// still reaches it.
func TestSettle_GitPushOnly_LocalTrackerMarksRecoverable(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(recoverableLabels())
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	c := baseConfig()
	c.OutboxDir = func(string) string { return outbox }
	it, cf := fc.AsLocalShaped(), fc.AsGit()
	s := newLocalTrackerSettle(c, it, cf, backend.Git)
	s.Settle(dispatch.NewFake(), issNum, 0, selfReportReady())

	if n := len(fc.TransitionStateCalls); n == 0 || fc.TransitionStateCalls[n-1].To != forge.Recoverable {
		t.Errorf("want a final transition to Recoverable; calls=%+v", fc.TransitionStateCalls)
	}
}

// Local push-only with neither a bundle in the outbox nor a self-report has no
// evidence to recover from, so no merge may run.
func TestRecover_LocalPushOnlyNoBundleNoSelfReportRelaysNothing(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir() // no bundle written

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())

	dec := s.DecideRecover(RecoverInput{Num: issNum})
	_, err := s.LandRecover(dispatch.NewFake(), dec)
	if dec.Action != RecoverRelay || !errors.Is(err, ErrNothingRelayed) {
		t.Fatalf("action = %v, LandRecover err = %v, want RecoverRelay landing ErrNothingRelayed with neither a bundle nor a self-report", dec.Action, err)
	}
	if fc.Merged != "" {
		t.Errorf("expected no merge to have run; fc.Merged=%q", fc.Merged)
	}
}

// The fallback for a Box that self-reported blocked rather than success:
// isSuccessSelfReport must reject it the same way it does for
// the PR Lander's salvage (no outcome line), so the bundle's presence alone is
// not enough and the issue still falls through to settleUnresolved's
// agent-failed park.
func TestSettle_LocalPushOnly_SelfReportBlockedFallsBackToFailed(t *testing.T) {
	const issNum = "1"
	outbox := t.TempDir()
	writeBundle(t, outbox)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:           false,
			SelfReportFound: true,
			SelfReport:      outcome.SelfReport{Status: "blocked"},
		},
	}

	c := baseConfig()
	c.OutboxDir = func(num string) string { return outbox }
	s := newTestSettle(c, fc, fc.AsLocal())
	s.Settle(d, issNum, 0, result)

	iss, _ := fc.Issue(issNum)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("issue must carry agent-failed when the self-report itself says blocked; labels=%v", iss.Labels)
	}
	for _, call := range fc.TransitionStateCalls {
		if call.Num == issNum && call.To == forge.Recoverable {
			t.Errorf("issue must not transition to Recoverable when the self-report itself says blocked; TransitionStateCalls=%+v", fc.TransitionStateCalls)
		}
	}
}
