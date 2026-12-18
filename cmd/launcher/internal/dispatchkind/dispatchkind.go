// Package dispatchkind declares each Dispatch kind once (issue #3872), one
// Descriptor field per kind fact. It must stay a leaf importing no other
// spindrift internal package: forge → outcome → dispatchkind, so importing
// forge back would cycle.
package dispatchkind

// AnnouncePrefix begins the Box start line that stats inference reads back.
const AnnouncePrefix = "==> claude "

// Keying is how a Dispatch of this kind is identified against the tracker.
type Keying int

const (
	ByIssue Keying = iota // a Dispatch carries one tracker issue
	ByChore               // the butler (ADR 0056, #3870) carries one Ledger Chore
)

// String is the DISPATCH_KEYING wire value (issue #3996).
func (k Keying) String() string {
	if k == ByChore {
		return "chore"
	}
	return "issue"
}

// LedgerKeyed reports whether a kind carries one Ledger Chore rather than a
// tracker issue.
func (k Keying) LedgerKeyed() bool { return k == ByChore }

// LabelFamily is the set of triage labels a kind's lifecycle moves through.
// It starts at 1 so a Descriptor that omits Labels hits forge.FamilyLabels'
// unknown-family panic rather than silently taking work's family.
type LabelFamily int

const (
	LabelsConfigured LabelFamily = iota + 1 // operator-configured LABEL/IN_PROGRESS_LABEL/... (work)
	LabelsResearch                          // fixed agent-research family, forge.ResearchDispatchLabels (ADR 0022)
	LabelsNone                              // no lifecycle labels: the butler's claims live in the Ledger, not the tracker (ADR 0056)
)

// Settle is how a finished Box's outcome gets settled against the tracker.
type Settle int

const (
	SettleMerge   Settle = iota // work's full merge gate, settle.New
	SettleVerdict               // research's one-shot verdict comment, settle.NewResearchSettle
	SettleLedger                // butler's one-shot run: files findings, writes the Ledger's done commit (ADR 0056)
)

// PromptContract is which shared contract block prompt assembly injects.
// It starts at 1 so a Descriptor that omits Contract is detectably unset,
// same idiom as LabelFamily.
type PromptContract int

const (
	ContractLanding PromptContract = iota + 1 // work: shared comms, check, and outcome contract blocks
	ContractVerdict                           // research: only the research-verdict contract
	ContractInline                            // butler: nothing; butler-prompt.md carries its own OUTCOME section (ADR 0056)
)

// Tracker is which IssueTracker instance a kind's issues live on.
type Tracker int

const (
	TrackerWork     Tracker = iota + 1 // the work IssueTracker instance
	TrackerResearch                    // the separate tracker instance carrying the research label family (issue #1708)
)

// DaemonPriority is a kind's standing in the daemon's slotOrder preference.
// The values name tiers, not ranks (PriorityNormal must stay the zero value), so
// never compare them with <; slotOrder in internal/daemon/pool.go is the only
// ordering.
type DaemonPriority int

const (
	PriorityNormal   DaemonPriority = iota // preferred whenever the research floor is met
	PriorityReserved                       // preferred only while fewer than RESEARCH_RESERVATION of them are running, behind PriorityNormal otherwise; always behind PriorityFirst and ahead of PriorityIdle
	PriorityIdle                           // tried only after every other kind on every slot (butler, ADR 0056: a slot picks it only when nothing else has work)
	PriorityFirst                          // tried ahead of every other kind on every slot (recover, issue #4656: stranded finished work lands before new work starts, rebasing onto as little new main as possible)
)

// Enablement is when the daemon draws a kind at all.
type Enablement int

const (
	EnabledAlways        Enablement = iota + 1 // drawn whenever selected
	EnabledByChores                            // drawn only while BUTLER_CHORES enables at least one Chore; the daemon resolves that, since this leaf package cannot import chore
	EnabledByOutboxRelay                       // drawn only when CODE_FORGE relays the Box's outbox bundle into a PR (OutboxRelayCapable); never on local or git; the daemon resolves it, since this leaf package cannot import backend
	EnabledBySources                           // drawn only while the row's units knob enables at least one Security source; the daemon resolves it, since this leaf package cannot import chore
)

// UnitsFromChores reports whether the Chores in BUTLER_CHORES are this kind's
// units, so doctor requires their finding labels with the kind's own.
func (e Enablement) UnitsFromChores() bool { return e == EnabledByChores }

// UnitsFromSources reports whether the entries in the row's units knob are
// Security sources, not Chores: their prompts live under the row's own
// UnitPromptDir and the Butler's Chore catalog knows nothing of them.
func (e Enablement) UnitsFromSources() bool { return e == EnabledBySources }

// UnitNoun is what the row's units are called in messages: a Security kind
// sweeps sources, the Butler chores.
func (e Enablement) UnitNoun() string {
	if e.UnitsFromSources() {
		return "source"
	}
	return "chore"
}

// DemandSource is how the daemon learns whether a kind has work waiting.
type DemandSource int

const (
	DemandTrackerProbe  DemandSource = iota + 1 // the host asks the kind's tracker (forge.DemandCounter), when the adapter has one
	DemandChildReported                         // only a child run knows (butler: its work is Ledger Chores, not tracker issues)
	DemandHostOutbox                            // the host counts eligible outbox bundles itself, from the filesystem alone (recover)
)

// preflightWhen is when the daemon's startup preflight passes a kind's doctor flag.
type preflightWhen int

const (
	preflightNone      preflightWhen = iota + 1 // never: doctor always checks this kind's config (work's triage labels)
	preflightWhenDrawn                          // whenever the kind survives the daemon's enablement gate, bare selector included (butler)
	preflightWhenNamed                          // only when the operator's selector names the kind: the bare every-kind default lists it unconditionally, and a repo without its labels must still start (research)
)

// DoctorPreflight is how the daemon's startup preflight treats a kind: when it
// passes the kind's doctor flag, and which flag. It is a struct so a mode and
// its flag cannot drift apart; only the constructors below build one. The zero
// value is unset, and Flag panics on it.
type DoctorPreflight struct {
	when preflightWhen
	flag string
}

// NoPreflight is the preflight of a kind whose config doctor always checks.
func NoPreflight() DoctorPreflight {
	return DoctorPreflight{when: preflightNone}
}

// PreflightWhenDrawn passes flag whenever the daemon draws the kind.
func PreflightWhenDrawn(flag string) DoctorPreflight {
	return newPreflight(preflightWhenDrawn, flag)
}

// PreflightWhenNamed passes flag only when the operator's selector names the kind.
func PreflightWhenNamed(flag string) DoctorPreflight {
	return newPreflight(preflightWhenNamed, flag)
}

func newPreflight(when preflightWhen, flag string) DoctorPreflight {
	if flag == "" {
		panic("dispatchkind: preflight needs a doctor flag")
	}
	return DoctorPreflight{when: when, flag: flag}
}

// Flag returns the doctor flag the preflight adds for this kind, or "" for
// none. explicitSelector is whether the operator named kinds rather than
// taking the bare every-kind default.
func (p DoctorPreflight) Flag(explicitSelector bool) string {
	switch p.when {
	case preflightNone:
		return ""
	case preflightWhenDrawn:
		return p.flag
	case preflightWhenNamed:
		if explicitSelector {
			return p.flag
		}
		return ""
	}
	panic("dispatchkind: doctor preflight unset")
}

// Prompts names the kind's prompt templates. A kind owns its prompt (Base
// set), selects between Issue and Fix by pass (Base empty, both set), or has
// none (all empty: recover runs no Box). SelfContainedBase is "" for a
// kind with no --self-contained sub-mode.
type Prompts struct {
	Base              string // "" = the kind has no prompt of its own; Issue/Fix apply, or none at all
	Issue             string // landing kind's initial-pass prompt; "" for a kind with its own Base
	Fix               string // landing kind's fix-pass prompt; "" for a kind with its own Base
	SelfContainedBase string // "" = kind has no --self-contained sub-mode
	// Reviewer is "" for the roster's own reviewer prompt (review-prompt.md),
	// dropped when the orchestrator's review pass replaces it; else the
	// kind's own in-Box reviewer prompt, kept under the orchestrator.
	Reviewer string
}

// LedgerKnobs names the env knobs (lib/env-schema.nix) a Ledger-keyed kind's
// engine reads; every field is "" for an issue-keyed kind.
type LedgerKnobs struct {
	Units, Every, Classes, PatchClasses string

	MaxSweepsPerDay, MaxFindingsPerDay, MaxFindingsPerSweep  string
	DailyTokenCeiling, MaxPromotionsPerDay, MaxPatchesPerDay string

	// SeverityFloor and SeverityPriorities are the Security kind's alert-severity
	// knobs (ADR 0083).
	SeverityFloor, SeverityPriorities string
}

// ByName looks up a kind by its Name. "" is not special here — callers that
// default "" to Default do so explicitly (Default.Name).
func ByName(name string) (*Descriptor, bool) {
	for _, d := range All {
		if d.Name == name {
			return d, true
		}
	}
	return nil, false
}

// ByVerb looks up a kind by its CLI/daemon Verb.
func ByVerb(verb string) (*Descriptor, bool) {
	for _, d := range All {
		if d.Verb == verb {
			return d, true
		}
	}
	return nil, false
}

// LedgerOrDefault is k, or DefaultLedger for nil, so the zero Local, GitTree,
// Policy and settleRun keep serving the default Ledger-keyed kind.
func LedgerOrDefault(k *Descriptor) *Descriptor {
	if k == nil {
		return DefaultLedger
	}
	return k
}
