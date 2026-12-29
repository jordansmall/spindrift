package butler

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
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
	// kind is the forge.SecurityAlerts kind the Chore reads.
	kind string
	head string
	warn io.Writer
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
	// priorities is the Chore's severity-to-priority-label map, which settle
	// applies to a finding by the severities in rendered.
	priorities map[string]string
}

// errSecuritySourceRefused marks an alerts read the forge refused for want of a
// permission: Sweep reports that source loudly and moves on, never as
// "nothing to decide".
var errSecuritySourceRefused = errors.New("the forge refused to read the Security source's alerts")

// newAlertsSource fetches the open alerts and the state of each recorded
// finding issue once, so the unit is judged due on the very alerts the digest
// renders. A failed alerts fetch leaves the Ledger unclaimed; a scanner that
// is off is never due and keeps its dispositions, a missing finding issue
// counts as closed, and an unreadable one only warns.
func newAlertsSource(r *Runner, c chore.Chore, head string, tip ledger.Tip, claimedAt time.Time) (alertsSource, error) {
	if r.alerts == nil {
		return alertsSource{}, fmt.Errorf("alerts-scoped chore %q has no security-alert reader", c.Name)
	}
	src := alertsSource{chore: c.Name, kind: c.AlertKind, head: head, warn: r.warn, claimedAt: claimedAt, priorities: c.SeverityPriorities}
	alerts, err := r.alerts.SecurityAlerts(c.AlertKind)
	if err != nil {
		switch connectorhost.ErrorClass(err) {
		case connectorhost.NotEnabled:
			// A scanner switched back on resurfaces nothing already filed.
			src.carried = tip.State.AlertDispositions
			return src, nil
		case connectorhost.PermissionDenied:
			return alertsSource{}, fmt.Errorf("%w: %w", errSecuritySourceRefused, err)
		default:
			return alertsSource{}, fmt.Errorf("read security alerts: %w", err)
		}
	}
	prior := tip.State.AlertDispositions
	// An alert below the severity floor is dropped before anything reads it: it
	// is never rendered, filed or counted as needing a decision. It is still
	// open, so its prior disposition is carried and survives a floor that is
	// raised and later lowered again.
	var belowFloor map[string]ledger.AlertDisposition
	alerts = slices.DeleteFunc(slices.Clone(alerts), func(a forge.SecurityAlert) bool {
		if alertsdigest.AtOrAboveFloor(a.Severity, c.SeverityFloor) {
			return false
		}
		if d, ok := prior[a.ID]; ok {
			if belowFloor == nil {
				belowFloor = map[string]ledger.AlertDisposition{}
			}
			belowFloor[a.ID] = d
		}
		return true
	})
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
	maps.Copy(carried, belowFloor)
	rendered := alertsdigest.Render(c.AlertKind, needs)
	for _, d := range rendered.Dropped {
		verb := "not rendered"
		if d.Rendered {
			verb = "rendered without its link"
		}
		fmt.Fprintf(r.warn, "    ?? %s: alert %s %s: %s\n", c.Name, d.ID, verb, d.Reason)
	}
	src.rendered, src.carried, src.graceEnds = rendered, carried, graceEnds
	return src, nil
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
		case a.Dependency == nil:
			// A code alert gets no Fix PR, so waiting out a grace period buys nothing.
			need(a, alertsdigest.ReasonNew)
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
	return s.carried, !maps.Equal(s.carried, tip.State.AlertDispositions)
}

// Stage is a no-op: the alerts were fetched when the source was built.
func (s alertsSource) Stage() error { return nil }

func (s alertsSource) Prepare(ledger.Tip) (prepared, error) {
	return prepared{
		scope: chore.Scope{Head: s.head}, input: s.rendered.Text, claimTime: s.claimedAt,
		// Settle runs in this process right after the Box, so the digest's ids
		// stay in memory rather than in a stored snapshot.
		arm: func(_ dispatch.Dispatcher, step *settleRun) error {
			step.hook = &alertsSettle{chore: s.chore, kind: s.kind, out: step.out, ids: s.rendered.IDs, links: s.rendered.Links, severities: s.rendered.Severities, priorities: s.priorities, carried: s.carried, filedNow: map[string]ledger.AlertDisposition{}}
			return nil
		},
	}, nil
}

// alertsSettle is an alerts Chore's part of settle: it holds a finding to the
// alert ids the digest served and records each one it covers as filed.
type alertsSettle struct {
	chore string
	kind  string
	out   io.Writer
	ids   []string
	// links is the digest's id-to-URL map: the host, not the Box, says where a
	// finding's alerts live.
	links map[string]string
	// severities is the digest's id-to-severity map and priorities the Chore's
	// severity-to-label map: the host, not the Box, picks a finding's priority
	// label, from the forge's own severities.
	severities map[string]string
	priorities map[string]string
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
	// With no refuse hook vetFindings returns a nil error.
	return vetFindings(a.out, num, a.chore, raw, anchors, nil)
}

// trailer is empty: an alerts finding's footer is all lead.
func (a *alertsSettle) trailer(settle.Finding) string { return "" }

// lead is a finding's footer: who filed it and a link to each alert it
// cites. It stands in for the butler's, which names the butler; a promotion
// note, when the finding earns one, follows it.
func (a *alertsSettle) lead(f settle.Finding) string {
	lead := fmt.Sprintf("Filed by the `%s` Security source.", a.chore)
	if f.Class != "" {
		lead += fmt.Sprintf(" Class: `%s`.", f.Class)
	}
	var links []string
	for _, id := range f.Cites {
		if u, ok := a.links[id]; ok {
			links = append(links, "- "+u)
		}
	}
	if len(links) == 0 {
		return lead
	}
	return lead + "\n\nAlerts:\n" + strings.Join(links, "\n")
}

// labels is the priority label a finding carries: the one its highest-severity
// cited alert maps to, none when that severity is unmapped. Cites are digest
// anchors by then (validate), so each has a severity entry.
func (a *alertsSettle) labels(f settle.Finding) []string {
	var cited []string
	for _, id := range f.Cites {
		if sev, ok := a.severities[id]; ok {
			cited = append(cited, sev)
		}
	}
	if label := a.priorities[alertsdigest.Highest(cited...)]; label != "" {
		return []string{label}
	}
	return nil
}

func (a *alertsSettle) filed(f settle.Finding, issueURL string) {
	issue := ""
	if issueURL != "" {
		// An unusable URL leaves the issue blank: the filing counts, but no
		// later sweep can read the issue to resurface the alert.
		var err error
		if issue, err = issueRefFromURL(issueURL); err != nil {
			fmt.Fprintf(a.out, "    ?? %s: recording alerts %q filed without an issue: %v\n", a.chore, f.Cites, err)
		}
	}
	a.record(f.Cites, issue)
}

// issueRefFromURL is the last path segment of a filed issue's URL: a number
// on GitHub-style forges, a key like PROJ-5 on Jira. A host-less URL (the
// local tracker's "local:<slug>") names no readable issue, and a stored slug
// would read as a missing, hence closed, issue and falsely resurface. The
// tail is trusted as an id only because connectortracker.unusableFiledURL
// validated the filed URL upstream.
func issueRefFromURL(issueURL string) (string, error) {
	u, err := url.Parse(issueURL)
	if err != nil {
		return "", fmt.Errorf("issue URL %q does not parse: %w", issueURL, err)
	}
	if u.Host == "" {
		return "", fmt.Errorf("issue URL %q has no host to read an issue from", issueURL)
	}
	segs := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	if len(segs) == 0 {
		return "", fmt.Errorf("issue URL %q has no path to read an issue from", issueURL)
	}
	return segs[len(segs)-1], nil
}

// record marks each of ids as filed under issue.
func (a *alertsSettle) record(ids []string, issue string) {
	for _, id := range ids {
		a.filedNow[id] = ledger.AlertDisposition{State: ledger.AlertFiled, Issue: issue, Filings: a.filingGeneration(id)}
	}
}

// filingGeneration is the ordinal of the filing the next finding on alert id
// would be.
func (a *alertsSettle) filingGeneration(id string) int {
	if prior := a.carried[id]; prior.State == ledger.AlertFiled {
		return prior.Filings + 1
	}
	return 1
}

// dedupTerm is the key of alert id's next filing. It names the alert kind
// because ids are only unique within one.
func (a *alertsSettle) dedupTerm(id string) string {
	return fmt.Sprintf("%s alert %s filing %d", a.kind, id, a.filingGeneration(id))
}

// dedup keys each cited alert on its filing generation instead of the Box's
// own terms: those would match the alert's closed first finding, which the
// zero policy keeps as a durable key, and suppress the one resurface. A
// generation key matches only a filing of that same generation, such as one
// whose done commit was lost.
func (a *alertsSettle) dedup() settle.DedupPolicy {
	return settle.DedupPolicy{
		Terms: func(f settle.Finding) []string {
			terms := make([]string, 0, len(f.Cites))
			for _, id := range f.Cites {
				terms = append(terms, a.dedupTerm(id))
			}
			return terms
		},
		// A skipped finding never reaches filed, yet the tracker holds this
		// generation's issue, so record each alert under the backlog issue
		// covering it or the alert needs a decision on every sweep. An alert
		// covered by a same-run twin is already in filedNow under the twin's
		// issue.
		OnDuplicate: func(f settle.Finding, refByTerm map[string]string) {
			for _, id := range f.Cites {
				ref := refByTerm[a.dedupTerm(id)]
				if issue, ok := strings.CutPrefix(ref, "#"); ok && issue != "" {
					a.record([]string{id}, issue)
				}
			}
		},
	}
}

func (a *alertsSettle) finish(state *ledger.State) {
	state.AlertDispositions = map[string]ledger.AlertDisposition{}
	maps.Copy(state.AlertDispositions, a.carried)
	maps.Copy(state.AlertDispositions, a.filedNow)
}
