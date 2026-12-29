package settle

import (
	"fmt"
	"sync"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/fakehook"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
)

// SettleCall records one Settle invocation.
type SettleCall struct {
	Num    string
	Gen    uint64
	Result dispatch.Result
}

// SettlePatchCall records one SettlePatch invocation.
type SettlePatchCall struct {
	Owner      dispatchkey.Key
	Num, PRURL string
}

// RecoverCall records one Recover or LandRecover invocation that passed its
// pre-Begin declines and whose Begin succeeded.
type RecoverCall struct {
	Num, OpenPR string
	Strict      bool
	Resolved    outcome.Resolved
	Passes      []passmanifest.Entry
}

// Fake is an in-memory Settler for tests that assert call wiring rather than
// merge-gate behavior. All methods are safe for concurrent use.
type Fake struct {
	// Hooks lets a test run a callback inside Recover, before the call is
	// recorded; see fakehook.
	fakehook.Hooks

	mu sync.Mutex

	SettleCalls      []SettleCall
	SettlePatchCalls []SettlePatchCall
	// Settlement is what Settle, SettlePatch and Recover return.
	Settlement   Settlement
	RecoverCalls []RecoverCall
	// RecoverDecline, when non-zero, is returned by Recover before Begin, as
	// the real Recover's unreviewed decline is.
	RecoverDecline Settlement
	// RecoverNothing makes Recover return ErrNothingToRecover before Begin.
	RecoverNothing bool
	// RecoverErr is returned by Recover after a successful Begin, and by
	// LandRecover.
	RecoverErr error
	// RecoverAction overrides DecideRecover's Action; zero decides RecoverAdopt
	// when the input has an open PR, else RecoverRelay.
	RecoverAction RecoverAction
}

var _ Settler = (*Fake)(nil)
var _ MergeSettler = (*Fake)(nil)

// NewFake returns an empty Fake.
func NewFake() *Fake {
	return &Fake{}
}

// Settle records the call.
func (f *Fake) Settle(d dispatch.Dispatcher, num string, gen uint64, result dispatch.Result) Settlement {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.SettleCalls = append(f.SettleCalls, SettleCall{Num: num, Gen: gen, Result: result})
	return f.Settlement
}

// SettlePatch records the call.
func (f *Fake) SettlePatch(owner dispatchkey.Key, num, prURL string) Settlement {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.SettlePatchCalls = append(f.SettlePatchCalls, SettlePatchCall{Owner: owner, Num: num, PRURL: prURL})
	return f.Settlement
}

// Recover returns RecoverDecline or ErrNothingToRecover without calling Begin
// when set. Otherwise it calls Begin and returns its error unchanged, so a
// declined Begin records nothing and RecoverCalls proves a landing was tried;
// then it returns Settlement and RecoverErr.
func (f *Fake) Recover(in RecoverInput) (Settlement, error) {
	if f.RecoverDecline != (Settlement{}) {
		return f.RecoverDecline, nil
	}
	if f.RecoverNothing {
		return Settlement{}, ErrNothingToRecover
	}
	if _, err := in.Begin(); err != nil {
		return Settlement{}, err
	}
	f.Fire("Recover")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.RecoverCalls = append(f.RecoverCalls, RecoverCall{Num: in.Num, OpenPR: in.OpenPR, Strict: in.Strict, Resolved: in.Resolved, Passes: in.Passes})
	return f.Settlement, f.RecoverErr
}

// DecideRecover returns the decision RecoverAction names, keeping in.
func (f *Fake) DecideRecover(in RecoverInput) RecoverDecision {
	act := f.RecoverAction
	if act == 0 {
		act = RecoverRelay
		if in.OpenPR != "" {
			act = RecoverAdopt
		}
	}
	return RecoverDecision{Action: act, in: in}
}

// LandRecover fires the "LandRecover" hook, records the decision's input as a
// RecoverCall, and returns Settlement and RecoverErr. Like Settle.LandRecover it
// errors, firing and recording nothing, on a decision that is not landable.
func (f *Fake) LandRecover(_ dispatch.Dispatcher, dec RecoverDecision) (Settlement, error) {
	if dec.Action != RecoverAdopt && dec.Action != RecoverRelay {
		return Settlement{}, fmt.Errorf("settle: recover #%s: decision %v is not landable", dec.in.Num, dec.Action)
	}
	f.Fire("LandRecover")
	f.mu.Lock()
	defer f.mu.Unlock()
	in := dec.in
	f.RecoverCalls = append(f.RecoverCalls, RecoverCall{Num: in.Num, OpenPR: in.OpenPR, Strict: in.Strict, Resolved: in.Resolved, Passes: in.Passes})
	return f.Settlement, f.RecoverErr
}
