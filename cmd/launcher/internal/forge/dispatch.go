package forge

import (
	"fmt"
	"slices"

	"spindrift.dev/launcher/internal/dispatchkind"
)

// DispatchState is the canonical state of an issue in the dispatch lifecycle.
type DispatchState int

const (
	Dispatchable DispatchState = iota
	InProgress
	Complete    // agent work merged and green
	Failed      // the run failed; needs human triage (per-kind meaning on each kind's failed label)
	Recoverable // work is salvageable; needs recovery, not a fresh dispatch
	Ambiguous   // title/body describe materially unrelated work; needs human triage
	// Untriaged is not a real tracker state. It is the "from" state that a
	// promoting TransitionState(Untriaged, Dispatchable) call names for an
	// issue carrying no dispatch label yet. Its Label is "", so every
	// adapter's remove-label step is a no-op (#646).
	Untriaged
)

// String returns a stable kebab-case name for s, so the report package's
// "settled" record (issue #3627) never carries the int, which would shift if
// the const block reordered.
func (s DispatchState) String() string {
	switch s {
	case Dispatchable:
		return "dispatchable"
	case InProgress:
		return "in-progress"
	case Complete:
		return "complete"
	case Failed:
		return "failed"
	case Recoverable:
		return "recoverable"
	case Ambiguous:
		return "ambiguous"
	case Untriaged:
		return "untriaged"
	default:
		// Unreachable for a named state; an identifying fallback keeps the
		// wire's "state" field non-blank if a new state goes unnamed.
		return fmt.Sprintf("DispatchState(%d)", int(s))
	}
}

// Terminal reports whether s ends an issue's dispatch lifecycle: Complete,
// Failed, Recoverable, or Ambiguous. A transition landing on any other state
// is not settle's outcome to report.
func (s DispatchState) Terminal() bool {
	switch s {
	case Complete, Failed, Recoverable, Ambiguous:
		return true
	default:
		return false
	}
}

// DispatchLabels maps DispatchState values to issue-tracker labels. The
// label-based trackers (github, forgejo, local) drive transitions from them;
// Jira prefers its native status mapping and falls back to them.
type DispatchLabels struct {
	Dispatchable string // default "ready-for-agent"
	InProgress   string // default "agent-in-progress"
	Complete     string // default "agent-complete"
	Failed       string // default "agent-failed"
	Recoverable  string // local-tracker-only frontmatter marker; not a real GitHub label
	// Ambiguous, unlike Recoverable, is a real issue-tracker label: the fixed
	// literal "agent-ambiguous-spec".
	Ambiguous string
}

// Label returns the native label string for state s.
func (d DispatchLabels) Label(s DispatchState) string {
	switch s {
	case Dispatchable:
		return d.Dispatchable
	case InProgress:
		return d.InProgress
	case Complete:
		return d.Complete
	case Failed:
		return d.Failed
	case Recoverable:
		return d.Recoverable
	case Ambiguous:
		return d.Ambiguous
	default:
		return ""
	}
}

// AllLabels returns the dispatch labels that back a real GitHub label.
// Recoverable is excluded because it is a local-tracker-only frontmatter
// marker, so adapters like the local tracker's ListLabels must not report it as
// present. Ambiguous is a real label and is included.
func (d DispatchLabels) AllLabels() []string {
	return []string{d.Dispatchable, d.InProgress, d.Complete, d.Failed, d.Ambiguous}
}

// SettledLabels returns the non-empty, deduplicated labels a settle may write
// on reaching a terminal state (Complete, Failed, Ambiguous); a claim strips
// them all. Recoverable is excluded: it is a local-tracker-only frontmatter
// marker.
func (d DispatchLabels) SettledLabels() []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range []string{d.Complete, d.Failed, d.Ambiguous} {
		if l != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// AlreadyClaimed reports whether a TransitionState(from, to) onto an issue
// carrying labels claims an issue that is already InProgress (#3887). A from
// state sharing the InProgress label is exempt: agent-dispatch.yml claims up
// front, then runs the launcher with --label agent-in-progress, whose own
// claim must keep succeeding on the issue it already owns.
func (d DispatchLabels) AlreadyClaimed(from, to DispatchState, labels []string) bool {
	if to != InProgress || d.InProgress == "" {
		return false
	}
	if d.Label(from) == d.InProgress {
		return false
	}
	return slices.Contains(labels, d.InProgress)
}

// transitionRemoveLabels returns the labels a TransitionState(from, to)
// call removes: from's label, plus on a claim (to == InProgress) any stale
// Complete/Failed/Ambiguous label left by a prior run, matching the
// claim-remove-labels set in .github/workflows/agent-dispatch.yml (#1985)
// plus both recover hand-off labels (#8545), and on a landing
// (to == Complete) a stale Failed, since a local
// `spindrift recover` never re-claims an issue parked agent-failed (#4651).
func (d DispatchLabels) transitionRemoveLabels(from, to DispatchState) []string {
	seen := map[string]bool{}
	var out []string
	add := func(l string) {
		if l != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	add(d.Label(from))
	if to == InProgress {
		for _, l := range d.SettledLabels() {
			add(l)
		}
		for _, l := range recoverLabels() {
			add(l)
		}
	}
	if to == Complete {
		add(d.Failed)
	}
	return out
}

// recoverLabels returns every hand-off label a claim strips so none outlives
// the run it started (#8545): each kind row's TriggerLabel (today only
// recover's queue-mode agent-recover), then the Actions workflow trigger,
// which has no Go source of its own. TestRecoverLabels_MatchDoctor pins the
// result to doctor.RecoverLabelNames.
func recoverLabels() []string {
	var out []string
	for _, k := range dispatchkind.All {
		if k.TriggerLabel != "" {
			out = append(out, k.TriggerLabel)
		}
	}
	return append(out, "agent-recover-trigger")
}

// SettledLabels returns d's settled labels followed by every non-empty verdict
// label in v's entry order, deduplicated: the terminals a settle may write,
// all of which a claim strips. A research settle writes its verdict label, not
// d.Complete.
func SettledLabels(d DispatchLabels, v VerdictLabels) []string {
	out := d.SettledLabels()
	for _, e := range v.entries {
		if e.Label != "" && !slices.Contains(out, e.Label) {
			out = append(out, e.Label)
		}
	}
	return out
}

// TransitionRemoveLabels is d.transitionRemoveLabels plus, on a claim, every
// verdict label in v, so a re-queued research issue sheds the prior run's
// verdict (the CI claim's claim-remove-labels set in agent-research.yml).
func TransitionRemoveLabels(d DispatchLabels, v VerdictLabels, from, to DispatchState) []string {
	out := d.transitionRemoveLabels(from, to)
	if to != InProgress {
		return out
	}
	for _, l := range SettledLabels(d, v) {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}
