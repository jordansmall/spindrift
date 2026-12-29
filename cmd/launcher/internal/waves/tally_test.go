package waves

import (
	"testing"

	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
)

func oneIssueFixture(t *testing.T, boxFails bool) (Config, *forge.Fake, *runner.Fake, Claimer, string) {
	t.Helper()
	c := baseConfig()
	c.MaxParallel = 1
	label := "agent-trigger"
	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fr := runner.NewFake()
	if boxFails {
		fr.RunErr = boxErr
	}
	return c, fc, fr, NewLabelClaimer(fc, label, testInProgressLabel), tempLogDir(t)
}

func wantOutcome(t *testing.T, tally *settle.Tally, want settle.Settlement) {
	t.Helper()
	got := tally.Outcomes()
	if len(got) != 1 || got[0].Key != dispatchkey.Issue("1") || got[0].Settlement != want {
		t.Fatalf("Outcomes() = %+v, want issue 1 -> %+v", got, want)
	}
}

func wantBoxFailed(t *testing.T, tally *settle.Tally) {
	t.Helper()
	got := tally.Outcomes()
	if len(got) != 1 || got[0].Key != dispatchkey.Issue("1") || got[0].Reason() != dispatchrecord.ReasonBoxFailed || got[0].State() != forge.Failed {
		t.Fatalf("Outcomes() = %+v, want issue 1 failed (box-failed)", got)
	}
}

// wantFailedLabels asserts issue 1 ended up failed, no longer in progress.
func wantFailedLabels(t *testing.T, c Config, fc *forge.Fake) {
	t.Helper()
	iss, err := fc.Issue("1")
	if err != nil {
		t.Fatalf("Issue(1): %v", err)
	}
	if !containsLabel(iss.Labels, c.FailedLabel) || containsLabel(iss.Labels, testInProgressLabel) {
		t.Errorf("labels = %v, want %q and not %q", iss.Labels, c.FailedLabel, testInProgressLabel)
	}
}

func TestDispatch_FoldsReturnedSettlementIntoSessionTally(t *testing.T) {
	c, fc, fr, claimer, dir := oneIssueFixture(t, false)
	s := settle.NewFake()
	s.Settlement = settle.Settlement{Verdict: settle.ForReason(dispatchrecord.ReasonMerged), PRURL: "https://example.test/pr/1"}
	tally := &settle.Tally{}

	in := Input{Origin: OriginDiscovered, Batch: Batch{Issues: []Issue{{Number: "1", Title: "first"}}}}
	if err := Dispatch(c, &Session{Tally: tally}, fc, fc, dir, testFactory(t, dir, fr), s, in, claimer); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}

	wantOutcome(t, tally, s.Settlement)
}

func TestDispatch_FoldsBoxFailedSettlementIntoSessionTally(t *testing.T) {
	c, fc, fr, claimer, dir := oneIssueFixture(t, true)
	tally := &settle.Tally{}

	in := Input{Origin: OriginDiscovered, Batch: Batch{Issues: []Issue{{Number: "1", Title: "first"}}}}
	if err := Dispatch(c, &Session{Tally: tally}, fc, fc, dir, testFactory(t, dir, fr), newSettle(fc, fc), in, claimer); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}

	wantBoxFailed(t, tally)
	wantFailedLabels(t, c, fc)
}

func runContinuousOnce(t *testing.T, boxFails bool, mk func(*forge.Fake) settle.Settler, tally *settle.Tally) (Config, *forge.Fake) {
	t.Helper()
	c, fc, fr, _, dir := oneIssueFixture(t, boxFails)
	q := NewFakeQueue()
	q.DiscoverReturn = Batch{Issues: []Issue{{Number: "1"}}, Edges: map[string][]string{}}
	fresh := func() (bool, bool, string) { return true, true, "fresh" }
	if err := RunContinuous(c, &Session{Tally: tally}, fc, fc, testFactory(t, dir, fr), mk(fc), q, fresh); err != nil {
		t.Fatalf("RunContinuous: %v", err)
	}
	return c, fc
}

func TestRunContinuous_FoldsReturnedSettlementIntoSessionTally(t *testing.T) {
	s := settle.NewFake()
	s.Settlement = settle.Settlement{Verdict: settle.ForReason(dispatchrecord.ReasonMerged), PRURL: "https://example.test/pr/1"}
	tally := &settle.Tally{}

	runContinuousOnce(t, false, func(*forge.Fake) settle.Settler { return s }, tally)

	wantOutcome(t, tally, s.Settlement)
}

func TestRunContinuous_FoldsBoxFailedSettlementIntoSessionTally(t *testing.T) {
	tally := &settle.Tally{}

	c, fc := runContinuousOnce(t, true, func(fc *forge.Fake) settle.Settler { return newSettle(fc, fc) }, tally)

	wantBoxFailed(t, tally)
	wantFailedLabels(t, c, fc)
}
