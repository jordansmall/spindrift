package settle

import (
	"errors"
	"testing"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
)

func TestTransitionState_ClearsReleaseRecord(t *testing.T) {
	c := baseConfig()
	var cleared []string
	c.ClearReleaseRecord = func(num string) error { cleared = append(cleared, num); return nil }
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{"agent-in-progress"}})
	s := newTestSettle(c, fc, fc)

	s.transitionState("1", ForReason(dispatchrecord.ReasonNoPR), "")

	if len(cleared) != 1 || cleared[0] != "1" {
		t.Errorf("ClearReleaseRecord calls = %v, want [1]", cleared)
	}
}

// An unclaimed issue never went in progress, so no live launcher settled it.
func TestTransitionState_UnclaimedSkipsClearReleaseRecord(t *testing.T) {
	c := baseConfig()
	c.Unclaimed = true
	called := false
	c.ClearReleaseRecord = func(string) error { called = true; return nil }
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: append([]string{}, butlerPatchLabels...)})
	s := newTestSettle(c, fc, fc)

	s.transitionState("1", ForReason(dispatchrecord.ReasonNoPR), "")

	if called {
		t.Error("ClearReleaseRecord called for an unclaimed failure, want it skipped")
	}
}

// A refused tracker write leaves the issue on agent-in-progress, so the
// release record must survive for the next recover pass.
func TestTransitionState_FailedTransitionKeepsReleaseRecord(t *testing.T) {
	c := baseConfig()
	called := false
	c.ClearReleaseRecord = func(string) error { called = true; return nil }
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{"agent-in-progress"}})
	fc.TransitionStateErr = errors.New("boom")
	s := newTestSettle(c, fc, fc)

	s.transitionState("1", ForReason(dispatchrecord.ReasonNoPR), "")

	if called {
		t.Error("ClearReleaseRecord called after a failed transition, want the record kept")
	}
}
