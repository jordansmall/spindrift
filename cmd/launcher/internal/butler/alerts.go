package butler

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"time"

	"spindrift.dev/launcher/internal/alertsdigest"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/settle"
)

// alertsSource scopes a Chore to the forge's open security alerts (ADR 0083):
// it owns which alerts need a decision, the digest of those, and the
// per-alert dispositions the Ledger keeps.
//
// An alerts-scoped Chore has no file slice and no cursor: its input is the
// digest, and the unit is due only when an alert needs a decision.
type alertsSource struct {
	chore string
	head  string
	warn  io.Writer
	// rendered is the digest of the alerts needing a decision; its IDs are what
	// a finding may cite and what makes the unit due.
	rendered alertsdigest.Rendered
	// carried is the Ledger's dispositions after this sweep: one per alert still
	// open, with the prior entry kept where the Box is about to decide.
	carried map[string]ledger.AlertDisposition
	// graceEnds is the earliest moment a below-grace alert leaves its grace
	// period, zero when none does.
	graceEnds time.Time
	claimedAt time.Time
}

// newAlertsSource fetches the open alerts and the state of each recorded
// finding issue once, so the unit is judged due on the very alerts the digest
// renders. A failed alerts fetch leaves the Ledger unclaimed; a missing
// finding issue counts as closed, and an unreadable one only warns.
func newAlertsSource(r *Runner, c chore.Chore, head string, tip ledger.Tip, claimedAt time.Time) (alertsSource, error) {
	if r.alerts == nil {
		return alertsSource{}, fmt.Errorf("alerts-scoped chore %q has no security-alert reader", c.Name)
	}
	alerts, err := r.alerts.SecurityAlerts(c.AlertKind)
	if err != nil {
		return alertsSource{}, fmt.Errorf("read security alerts: %w", err)
	}
	prior := tip.State.Dispositions
	closed := map[string]bool{}
	read := map[string]bool{}
	for _, a := range alerts {
		d, ok := prior[a.ID]
		if !ok || d.State != ledger.AlertFiled || d.Issue == "" || d.Filings >= alertFilingLimit || read[d.Issue] {
			continue
		}
		read[d.Issue] = true
		iss, err := r.it.Issue(d.Issue)
		switch {
		case err == nil:
			closed[d.Issue] = iss.State == forge.IssueClosed
		case isNotFound(err):
			closed[d.Issue] = true
		default:
			// One unreadable finding must not fail the sweep for every Chore
			// after it; the alert stays filed until a later sweep can read it.
			fmt.Fprintf(r.warn, "    ?? %s: finding issue %s unread, alert %s stays filed: %v\n", c.Name, d.Issue, a.ID, err)
		}
	}
	grace := c.FixPRGrace
	if grace == 0 {
		grace = chore.DefaultFixPRGrace
	}
	needs, carried, graceEnds := classify(alerts, prior, closed, claimedAt, grace)
	rendered := alertsdigest.Render(needs)
	for _, d := range rendered.Dropped {
		fmt.Fprintf(r.warn, "    ?? %s: alert %s not rendered: %s\n", c.Name, d.ID, d.Reason)
	}
	return alertsSource{
		chore: c.Name, head: head, warn: r.warn, rendered: rendered, carried: carried, graceEnds: graceEnds, claimedAt: claimedAt,
	}, nil
}

// isNotFound reports a finding issue the tracker no longer has, as the forge
// or a Connector-backed tracker says it.
func isNotFound(err error) bool {
	return errors.Is(err, forge.ErrNotFound) || connectorhost.ErrorClass(err) == connectorhost.NotFound
}

// alertFilingLimit is how many times an alert is filed: it resurfaces once, so
// after the second filing it stays with a human.
const alertFilingLimit = 2

// classify sorts the open alerts into those needing a decision and the
// dispositions to carry. closed says which recorded finding issues are
// closed. An alert absent from alerts is no longer open, so it is absent from
// carried. A needs entry keeps its prior disposition in carried, so settle can
// count a second filing against it. graceEnds is the earliest instant a
// below-grace alert leaves its grace period.
func classify(alerts []forge.SecurityAlert, prior map[string]ledger.AlertDisposition, closed map[string]bool, now time.Time, grace time.Duration) (needs []alertsdigest.Item, carried map[string]ledger.AlertDisposition, graceEnds time.Time) {
	carried = make(map[string]ledger.AlertDisposition, len(alerts))
	need := func(a forge.SecurityAlert, reason string) {
		needs = append(needs, alertsdigest.Item{Alert: a, Reason: reason})
		if d, ok := prior[a.ID]; ok {
			carried[a.ID] = d
		}
	}
	for _, a := range alerts {
		d, hadPrior := prior[a.ID]
		var fix *forge.AlertFixPR
		if a.Dependency != nil {
			fix = a.Dependency.FixPR
		}
		switch {
		case hadPrior && d.State == ledger.AlertFiled:
			// An open finding is never re-filed, and a filing whose URL was
			// unusable cannot be checked, so neither needs a decision. A closed
			// finding yields to a Fix PR that is not failing, so a later sweep
			// resurfaces it only if that PR turns red or goes while the alert
			// stays open.
			fixHolds := fix != nil && fix.Checks != forge.FixChecksFailing && alertsdigest.ValidFixPR(fix) == nil
			if d.Issue != "" && closed[d.Issue] && d.Filings < alertFilingLimit && !fixHolds {
				need(a, alertsdigest.ReasonResurfaced)
			} else {
				carried[a.ID] = d
			}
		case fix != nil && (fix.Checks == forge.FixChecksFailing || alertsdigest.ValidFixPR(fix) != nil):
			// A malformed Fix PR is neither deferred to nor persisted: it goes to
			// the digest, whose Validate drops and logs it.
			need(a, alertsdigest.ReasonFixFailing)
		case fix != nil:
			carried[a.ID] = ledger.AlertDisposition{State: ledger.AlertDeferred, FixPR: fix.Number}
		case hadPrior && d.State == ledger.AlertDeferred && d.FixPR != "":
			need(a, alertsdigest.ReasonFixGone)
		case now.Sub(a.CreatedAt) >= grace:
			need(a, alertsdigest.ReasonPastGrace)
		default:
			carried[a.ID] = ledger.AlertDisposition{State: ledger.AlertBelowGrace}
			if end := a.CreatedAt.Add(grace); graceEnds.IsZero() || end.Before(graceEnds) {
				graceEnds = end
			}
		}
	}
	return needs, carried, graceEnds
}

func (s alertsSource) Due(tip ledger.Tip, recent []ledger.Entry, now time.Time, room chore.Room, cfg chore.DueConfig) chore.NotDue {
	return chore.CheckAlerts(tip, recent, len(s.rendered.IDs), now, room, cfg)
}

func (s alertsSource) NextDue(tip ledger.Tip, recent []ledger.Entry, now time.Time, room chore.Room, cfg chore.DueConfig) (time.Time, bool) {
	return chore.NextDueAlerts(tip, recent, len(s.rendered.IDs), s.graceEnds, now, room, cfg)
}

// Observed is what a not-due sweep records: the deferral and grace decisions
// the next sweep's classify reads back.
func (s alertsSource) Observed(tip ledger.Tip) (map[string]ledger.AlertDisposition, bool) {
	return s.carried, !maps.Equal(s.carried, tip.State.Dispositions)
}

// Stage is a no-op: the alerts were fetched when the source was built.
func (s alertsSource) Stage() error { return nil }

func (s alertsSource) Prepare(ledger.Tip) (prepared, error) {
	return prepared{
		scope: chore.Scope{Head: s.head}, input: s.rendered.Text, claimTime: s.claimedAt,
		// Settle runs in this process right after the Box, so the digest's ids
		// stay in memory rather than in a stored snapshot.
		arm: func(_ dispatch.Dispatcher, step *settleRun) error {
			step.hook = &alertsSettle{chore: s.chore, out: step.out, ids: s.rendered.IDs, carried: s.carried, filedNow: map[string]ledger.AlertDisposition{}}
			return nil
		},
	}, nil
}

// alertsSettle is an alerts Chore's part of settle: it holds a finding to the
// alert ids the digest served and records each one it covers as filed.
type alertsSettle struct {
	chore string
	out   io.Writer
	ids   []string
	// carried is alertsSource.carried; filedNow overlays it with this sweep's
	// filings.
	carried  map[string]ledger.AlertDisposition
	filedNow map[string]ledger.AlertDisposition
}

func (a *alertsSettle) validate(num string, raw []string) ([]string, []ledger.Drop, error) {
	anchors := make(map[string]bool, len(a.ids))
	for _, id := range a.ids {
		anchors[id] = true
	}
	var kept []string
	var drops []ledger.Drop
	for _, r := range raw {
		in, ok := settle.ParseIssueIntent(r)
		if !ok {
			kept = append(kept, r)
			continue
		}
		reason := citeDrop(in.Cites, anchors)
		if reason == "" {
			kept = append(kept, r)
			continue
		}
		fmt.Fprintf(a.out, "    #%s  dropped %s finding %q: %s\n", num, a.chore, in.Title, reason)
		drops = append(drops, ledger.Drop{Title: in.Title, Reason: reason})
	}
	return kept, drops, nil
}

func (a *alertsSettle) filed(f settle.Finding, url string) {
	issue := ""
	if url != "" {
		// An unusable URL leaves the issue blank: the filing counts, but no
		// later sweep can read the issue to resurface the alert.
		issue, _ = issueNumberFromURL(url)
	}
	for _, id := range f.Cites {
		filings := 1
		if prior := a.carried[id]; prior.State == ledger.AlertFiled {
			filings = prior.Filings + 1
		}
		a.filedNow[id] = ledger.AlertDisposition{State: ledger.AlertFiled, Issue: issue, Filings: filings}
	}
}

func (a *alertsSettle) finish(state *ledger.State) {
	state.Dispositions = map[string]ledger.AlertDisposition{}
	maps.Copy(state.Dispositions, a.carried)
	maps.Copy(state.Dispositions, a.filedNow)
}
