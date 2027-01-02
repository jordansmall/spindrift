package settle

import (
	"errors"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
)

// TestFake_ImplementsSettler asserts that *Fake satisfies Settler.
func TestFake_ImplementsSettler(t *testing.T) {
	var _ Settler = NewFake()
}

// TestFake_RecordsCalls verifies the Fake records Settle invocations for
// callers that only need to assert wiring.
func TestFake_RecordsCalls(t *testing.T) {
	f := NewFake()
	d := dispatch.NewFake()
	result := dispatch.Result{}

	f.Settle(d, "1", 7, result)

	if len(f.SettleCalls) != 1 || f.SettleCalls[0].Num != "1" || f.SettleCalls[0].Gen != 7 {
		t.Errorf("SettleCalls = %+v, want one call for num=1, gen=7", f.SettleCalls)
	}
}

func TestFake_SettleBoxFailedRecordsCall(t *testing.T) {
	f := NewFake()
	f.Settlement = Settlement{Note: "n"}

	got := f.SettleBoxFailed(dispatch.NewFake(), "42", dispatch.Result{Err: errors.New("boom")})

	if got.Note != "n" || len(f.BoxFailedCalls) != 1 || f.BoxFailedCalls[0] != (BoxFailedCall{Num: "42", Note: "boom"}) {
		t.Errorf("got %+v, calls %+v", got, f.BoxFailedCalls)
	}
}

func TestFake_LandRecoverRecordsDecisionInputAndFiresHook(t *testing.T) {
	f := NewFake()
	fired := 0
	f.On("LandRecover", func(int) { fired++ })
	f.RecoverErr = errors.New("relay: boom")
	f.Settlement = Settlement{PRURL: "u"}

	dec := f.DecideRecover(RecoverInput{Num: "1", OpenPR: "u", Strict: true})
	st, err := f.LandRecover(dispatch.NewFake(), dec)

	if dec.Action != RecoverAdopt || fired != 1 || !errors.Is(err, f.RecoverErr) || st.PRURL != "u" {
		t.Errorf("action=%v fired=%d st=%+v err=%v, want adopt, hook once, Settlement and RecoverErr", dec.Action, fired, st, err)
	}
	if len(f.RecoverCalls) != 1 || f.RecoverCalls[0].Num != "1" || f.RecoverCalls[0].OpenPR != "u" || !f.RecoverCalls[0].Strict {
		t.Errorf("RecoverCalls = %+v, want one call for num=1", f.RecoverCalls)
	}
}

func TestFake_DecideRecoverDefaultsAndOverride(t *testing.T) {
	f := NewFake()
	if a := f.DecideRecover(RecoverInput{}).Action; a != RecoverRelay {
		t.Errorf("no open PR: action=%v, want relay", a)
	}
	if a := f.DecideRecover(RecoverInput{OpenPR: "u"}).Action; a != RecoverAdopt {
		t.Errorf("open PR: action=%v, want adopt", a)
	}
	f.RecoverAction = RecoverNothing
	if a := f.DecideRecover(RecoverInput{OpenPR: "u"}).Action; a != RecoverNothing {
		t.Errorf("override: action=%v, want nothing", a)
	}
}

func TestFake_LandRecoverRejectsNonLandableDecisions(t *testing.T) {
	for _, act := range []RecoverAction{RecoverUnreviewed, RecoverNothing, 0} {
		f := NewFake()
		fired := 0
		f.On("LandRecover", func(int) { fired++ })
		dec := f.DecideRecover(RecoverInput{Num: "1"})
		dec.Action = act
		st, err := f.LandRecover(dispatch.NewFake(), dec)
		if err == nil || st != (Settlement{}) || fired != 0 || len(f.RecoverCalls) != 0 {
			t.Errorf("action %v: st=%+v err=%v fired=%d calls=%+v, want zero, an error, no hook and no call", act, st, err, fired, f.RecoverCalls)
		}
	}
}
