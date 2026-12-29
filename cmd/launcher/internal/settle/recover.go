package settle

import (
	"errors"
	"fmt"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
)

// ErrNothingRelayed means the landing relayed nothing without reporting an
// error. A run with no open PR and no relayable evidence is RecoverNothing
// instead, decided before anything is claimed.
var ErrNothingRelayed = errors.New("nothing relayed")

// ErrNothingToRecover is the old name of ErrNothingRelayed, kept for the
// Recover wrapper's callers until they migrate to DecideRecover.
var ErrNothingToRecover = ErrNothingRelayed

// RecoverInput is the evidence spindrift recover gathered for one issue.
type RecoverInput struct {
	Num      string
	OpenPR   string // the issue's open PR URL; "" when none was found
	Resolved outcome.Resolved
	Passes   []passmanifest.Entry
	// Strict is queue mode's eligibility: a relayed branch needs a bundle in
	// the outbox and a success self-report, else DecideRecover says
	// RecoverNothing. An unreviewed run is decided as such first, Strict or not.
	Strict bool
	// Begin claims the issue and starts its Dispatch once Recover commits to
	// landing. Its error is returned unchanged.
	Begin func() (dispatch.Dispatcher, error)
}

// RecoverGen is the terminate.Registry generation recover settles at: no Begin
// bumps it, so a caller checking for a Mark on a recovered issue must match.
const RecoverGen uint64 = 0

// RecoverAction is what DecideRecover found to do with an issue.
type RecoverAction int

const (
	RecoverUnreviewed RecoverAction = iota + 1 // stopped before its land pass; nothing claimed
	RecoverNothing                             // Strict found no open PR and no relayable evidence
	RecoverAdopt                               // adopt RecoverInput.OpenPR
	RecoverRelay                               // relay the bundle
)

func (a RecoverAction) String() string {
	switch a {
	case RecoverUnreviewed:
		return "unreviewed"
	case RecoverNothing:
		return "nothing"
	case RecoverAdopt:
		return "adopt"
	case RecoverRelay:
		return "relay"
	}
	return fmt.Sprintf("RecoverAction(%d)", int(a))
}

// RecoverDecision is DecideRecover's read-only classification; LandRecover
// lands it.
type RecoverDecision struct {
	Action RecoverAction
	in     RecoverInput
	sit    Situation
}

// DecideRecover classifies spindrift recover's evidence for one issue (issues
// #2225, #2408), so the relay-vs-adopt-vs-decline decision lives here rather
// than in the caller. It claims and writes nothing. The Action is, in order of
// precedence:
//   - RecoverUnreviewed, when the run's review loop stopped before its land
//     pass finished and the evidence is not an open PR without a success
//     self-report (issues #5973, #5984); the caller prints and fails it, since
//     nothing was claimed or recorded;
//   - RecoverNothing, under Strict with no open PR and no bundle plus success
//     self-report;
//   - RecoverAdopt with an open PR, else RecoverRelay.
func (s *Settle) DecideRecover(in RecoverInput) RecoverDecision {
	sit := s.situationFor(in.Num, in.OpenPR != "", dispatch.Result{Resolved: in.Resolved, Passes: in.Passes})
	dec := RecoverDecision{in: in, sit: sit}
	switch {
	// An open PR does not vouch for the run (issue #5973), but a run without a
	// success self-report has no stale ready to judge and is left to the adopt
	// arm's merge gate. Ahead of the Strict decline so a caller that releases
	// an ineligible issue (issue #8462) cannot discard unreviewed work.
	case sit.Unreviewed && (in.OpenPR == "" || sit.SelfReportSuccess):
		dec.Action = RecoverUnreviewed
	case in.Strict && in.OpenPR == "" && (!sit.BundlePresent || !sit.SelfReportSuccess):
		dec.Action = RecoverNothing
	case in.OpenPR != "":
		dec.Action = RecoverAdopt
	default:
		dec.Action = RecoverRelay
	}
	return dec
}

// LandRecover lands a RecoverAdopt or RecoverRelay decision on d, the
// Dispatcher the caller started after claiming the issue between the two
// calls: only that sequencing is the caller's, the decision stays here. It
// returns the landing's Settlement, zero when a stop abandoned it, or the
// relay's or draft-PR's wrapped error; the settled record is flushed at its
// return. Any other Action is an error and touches nothing.
func (s *Settle) LandRecover(d dispatch.Dispatcher, dec RecoverDecision) (Settlement, error) {
	if dec.Action != RecoverAdopt && dec.Action != RecoverRelay {
		return Settlement{}, fmt.Errorf("settle: recover #%s: decision %v is not landable", dec.in.Num, dec.Action)
	}
	s.settledMu.Lock()
	if s.recovering == nil {
		s.recovering = make(map[string]struct{})
	}
	s.recovering[dec.in.Num] = struct{}{}
	s.settledMu.Unlock()
	if dec.Action == RecoverAdopt {
		return s.settleAdopted(d, dec.in.Num, RecoverGen, dec.in.OpenPR), nil
	}
	return s.recoverRelay(d, dec.in.Num, dec.sit, dec.in.Resolved)
}

// Recover is DecideRecover, Begin and LandRecover in one call, for callers not
// yet split. It returns the unreviewed Settlement or ErrNothingToRecover
// before Begin, Begin's error unchanged, else the landing's result.
func (s *Settle) Recover(in RecoverInput) (Settlement, error) {
	dec := s.DecideRecover(in)
	switch dec.Action {
	case RecoverUnreviewed:
		return Settlement{Verdict: ForReason(dispatchrecord.ReasonUnreviewed), Note: dispatchrecord.UnreviewedNote}, nil
	case RecoverNothing:
		return Settlement{}, ErrNothingToRecover
	}
	d, err := in.Begin()
	if err != nil {
		return Settlement{}, err
	}
	return s.LandRecover(d, dec)
}

// recoverRelay lands num's relayed branch. Its Result carries no Passes, so a
// recover landing still clears the recorded landing pass rather than
// inheriting the run's (they feed only the Situation).
func (s *Settle) recoverRelay(d dispatch.Dispatcher, num string, sit Situation, resolved outcome.Resolved) (st Settlement, err error) {
	defer func() { st = s.flushSettled(d, num) }()
	relayed, err := s.lander.landRelayed(d, num, RecoverGen, sit, dispatch.Result{Resolved: resolved})
	if err == nil && !relayed {
		err = ErrNothingRelayed
	}
	return st, err
}
