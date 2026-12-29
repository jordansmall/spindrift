package butler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/alertsdigest"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/signalwire"
)

const alertsChore = "security"

var alertsNow = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// alertAt is a valid dependency alert created age ago, with fix as its Fix PR.
func alertAt(id string, age time.Duration, fix *forge.AlertFixPR) forge.SecurityAlert {
	return forge.SecurityAlert{
		ID: id, Kind: forge.AlertKindDependency, Severity: "high", CreatedAt: alertsNow.Add(-age),
		Dependency: &forge.AlertDependency{
			Ecosystem: "npm", Package: "left-pad", ManifestPath: "web/package.json",
			VulnerableRange: "< 1.2.3", PatchedVersion: "1.2.3", AdvisoryID: "GHSA-cfgh-2345-mpqr", FixPR: fix,
		},
	}
}

// codeAlertAt is a valid code alert created age ago.
func codeAlertAt(id string, age time.Duration) forge.SecurityAlert {
	return forge.SecurityAlert{
		ID: id, Kind: forge.AlertKindCode, Severity: "high", CreatedAt: alertsNow.Add(-age),
		Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "query built from user input"},
	}
}

func fixPR(number, checks string) *forge.AlertFixPR {
	return &forge.AlertFixPR{Number: number, Checks: checks}
}

type alertsHarness struct {
	r       *Runner
	fake    *forge.Fake
	backend ledger.Local
	chore   chore.Chore
	warn    *bytes.Buffer
	// open and closed are the finding issues findingIssue has seeded.
	open, closed []forge.Issue
}

// newAlertsHarness is a Runner over a real git Ledger and a fake forge that
// serves alerts, with an alerts-scoped Chore of the given grace.
func newAlertsHarness(t *testing.T, grace time.Duration, alerts ...forge.SecurityAlert) *alertsHarness {
	t.Helper()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(alerts...)
	c := chore.Chore{Name: alertsChore, Every: time.Hour, AlertKind: forge.AlertKindDependency, FixPRGrace: grace}
	p := testRunPolicy(0, alertsChore)
	p.Chores = []chore.Chore{c}
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	h := &alertsHarness{fake: fake, backend: backend, chore: c, warn: &bytes.Buffer{}}
	h.r = New(backend, fakeTree{head: "head1"}, fake.AsIssueFiler(), nil, p, func() time.Time { return alertsNow }).WithAlertReader(fake)
	h.r.warn = h.warn
	return h
}

// seed finishes the Chore's Ledger two days ago with the given dispositions,
// so the next tip carries them forward.
func (h *alertsHarness) seed(t *testing.T, d map[string]ledger.AlertDisposition) ledger.Tip {
	t.Helper()
	at := alertsNow.Add(-48 * time.Hour)
	claim, err := ledger.Claim(h.backend, alertsChore, ledger.Tip{}, ledger.ClaimedBy{Host: "seed", Start: at})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Finish(h.backend, alertsChore, claim, ledger.State{AlertDispositions: d}, at); err != nil {
		t.Fatal(err)
	}
	return h.tip(t)
}

func (h *alertsHarness) tip(t *testing.T) ledger.Tip {
	t.Helper()
	tip, err := h.backend.Read(alertsChore)
	if err != nil {
		t.Fatal(err)
	}
	return tip
}

func (h *alertsHarness) source(t *testing.T, tip ledger.Tip) alertsSource {
	t.Helper()
	src, err := newAlertsSource(h.r, h.chore, "head1", tip, alertsNow)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func (h *alertsHarness) due(t *testing.T, tip ledger.Tip) chore.NotDue {
	t.Helper()
	cfg := chore.DueConfig{Every: time.Hour, ClaimTimeout: testRunClaimTimeout}
	return h.source(t, tip).Due(tip, nil, alertsNow, chore.Room{}, cfg)
}

func (h *alertsHarness) setIssue(num string, state forge.IssueState) {
	h.fake.SetIssue(forge.Issue{Number: num, State: state})
}

func TestAlertsSourceDue(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	filed := func(issue string, filings int) map[string]ledger.AlertDisposition {
		return map[string]ledger.AlertDisposition{"1": {State: ledger.AlertFiled, Issue: issue, Filings: filings}}
	}
	tests := []struct {
		name   string
		alert  forge.SecurityAlert
		prior  map[string]ledger.AlertDisposition
		issue  forge.IssueState // state of finding issue 7, "" for none
		grace  time.Duration
		want   chore.NotDue
		prepID string // alert id the digest must cite when due
	}{
		{name: "passing fix PR needs no decision", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksPassing)), want: chore.NoAlertDecision},
		{name: "pending fix PR needs no decision", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksPending)), want: chore.NoAlertDecision},
		{name: "failing fix PR needs a decision", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksFailing)), want: chore.Due, prepID: "1"},
		{name: "inside grace without a fix PR", alert: alertAt("1", day-time.Hour, nil), want: chore.NoAlertDecision},
		{name: "past grace without a fix PR", alert: alertAt("1", day+time.Hour, nil), want: chore.Due, prepID: "1"},
		{name: "zero grace defaults to 24h", alert: alertAt("1", day-time.Minute, nil), grace: 0, want: chore.NoAlertDecision},
		{name: "grace override is honoured", alert: alertAt("1", 3*time.Hour, nil), grace: 2 * time.Hour, want: chore.Due, prepID: "1"},
		{name: "grace override inside", alert: alertAt("1", day+time.Hour, nil), grace: 48 * time.Hour, want: chore.NoAlertDecision},
		{
			name:  "recorded fix PR gone while inside grace",
			alert: alertAt("1", time.Hour, nil),
			prior: map[string]ledger.AlertDisposition{"1": {State: ledger.AlertDeferred, FixPR: "88"}},
			want:  chore.Due, prepID: "1",
		},
		{name: "filed with an open finding", alert: alertAt("1", 3*day, nil), prior: filed("7", 1), issue: forge.IssueOpen, want: chore.NoAlertDecision},
		{name: "filed once, finding closed", alert: alertAt("1", 3*day, nil), prior: filed("7", 1), issue: forge.IssueClosed, want: chore.Due, prepID: "1"},
		{name: "filed twice, finding closed stays with a human", alert: alertAt("1", 3*day, nil), prior: filed("7", 2), issue: forge.IssueClosed, want: chore.NoAlertDecision},
		{name: "filed with an unusable url", alert: alertAt("1", 3*day, nil), prior: filed("", 1), want: chore.NoAlertDecision},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newAlertsHarness(t, tt.grace, tt.alert)
			if tt.issue != "" {
				h.setIssue("7", tt.issue)
			}
			tip := h.seed(t, tt.prior)
			if got := h.due(t, tip); got != tt.want {
				t.Fatalf("Due = %v, want %v", got, tt.want)
			}
			if tt.want != chore.Due {
				return
			}
			got, err := h.source(t, tip).Prepare(tip)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.input, "## Alert "+tt.prepID+"\n") {
				t.Errorf("digest does not cite alert %s:\n%s", tt.prepID, got.input)
			}
			if got.scope.Head != "head1" || !got.claimTime.Equal(alertsNow) {
				t.Errorf("prepared = %+v, want head1 and the claim instant", got)
			}
		})
	}
}

func TestAlertsSourceCodeAlertIsDueAtOnce(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, codeAlertAt("1", time.Minute))
	h.chore.AlertKind = forge.AlertKindCode
	tip := h.seed(t, nil)
	if got := h.due(t, tip); got != chore.Due {
		t.Fatalf("Due = %v, want %v: a new code alert has no Fix PR to wait for", got, chore.Due)
	}
	got, err := h.source(t, tip).Prepare(tip)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.input, "## Alert 1\n") {
		t.Errorf("digest does not cite alert 1:\n%s", got.input)
	}
}

func TestClassifyCodeAlert(t *testing.T) {
	t.Parallel()
	const grace = 24 * time.Hour
	closed := map[string]bool{"7": true}
	a := codeAlertAt("1", time.Minute)

	needs, carried, ends := classify([]forge.SecurityAlert{a}, nil, nil, alertsNow, grace)
	if len(needs) != 1 || needs[0].Reason != alertsdigest.ReasonNew || len(carried) != 0 || !ends.IsZero() {
		t.Errorf("new: needs = %+v, carried = %+v, graceEnds = %v, want one %q need, nothing carried, no grace", needs, carried, ends, alertsdigest.ReasonNew)
	}

	open := map[string]ledger.AlertDisposition{"1": filedAt("7", 1)}
	if needs, carried, _ := classify([]forge.SecurityAlert{a}, open, nil, alertsNow, grace); len(needs) != 0 || carried["1"] != open["1"] {
		t.Errorf("open finding: needs = %+v, carried = %+v, want it carried", needs, carried)
	}
	if needs, carried, _ := classify([]forge.SecurityAlert{a}, open, closed, alertsNow, grace); len(needs) != 1 || needs[0].Reason != alertsdigest.ReasonResurfaced || carried["1"] != open["1"] {
		t.Errorf("closed finding: needs = %+v, carried = %+v, want it resurfaced", needs, carried)
	}
	twice := map[string]ledger.AlertDisposition{"1": filedAt("7", alertFilingLimit)}
	if needs, carried, _ := classify([]forge.SecurityAlert{a}, twice, closed, alertsNow, grace); len(needs) != 0 || carried["1"] != twice["1"] {
		t.Errorf("second filing closed: needs = %+v, carried = %+v, want it carried", needs, carried)
	}
}

func TestAlertsSourceNextDueIsWhenGraceEnds(t *testing.T) {
	t.Parallel()
	// Created 23h30m ago: grace ends in 30m, inside the recheck hour.
	a := alertAt("1", 23*time.Hour+30*time.Minute, nil)
	h := newAlertsHarness(t, 0, a)
	tip := h.seed(t, nil)
	cfg := chore.DueConfig{Every: time.Hour, ClaimTimeout: testRunClaimTimeout}
	at, onTipMove := h.source(t, tip).NextDue(tip, nil, alertsNow, chore.Room{}, cfg)
	if want := a.CreatedAt.Add(chore.DefaultFixPRGrace); !at.Equal(want) || onTipMove {
		t.Errorf("NextDue = (%v, %v), want (%v, false)", at, onTipMove, want)
	}
}

func TestSweepOverAlertsInsideGraceStartsNoBox(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a sweep with nothing to decide must start no Box")
		return nil
	}
	out, err := h.r.Sweep([]string{alertsChore})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != NotDue {
		t.Fatalf("Outcome = %+v, want NotDue", out)
	}
}

func TestAlertsSourceDoesNotCountARecordFailingValidation(t *testing.T) {
	t.Parallel()
	bad := alertAt("66", 3*24*time.Hour, nil)
	bad.Severity = "moderate"
	h := newAlertsHarness(t, 0, bad)
	tip := h.seed(t, nil)
	if got := h.due(t, tip); got != chore.NoAlertDecision {
		t.Errorf("Due = %v, want NoAlertDecision: an invalid alert never starts a Box", got)
	}
	if want := `?? ` + alertsChore + `: alert "66" not rendered: `; !strings.Contains(h.warn.String(), want) {
		t.Errorf("warn = %q, want it to contain %q", h.warn.String(), want)
	}
}

func TestAlertsSourceFetchFailureLeavesTheLedgerUnclaimed(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.fake.SetSecurityAlertsRefusal(connectorhost.PermissionDenied)
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a failed fetch must start no Box")
		return nil
	}
	before := h.tip(t)

	if _, err := newAlertsSource(h.r, h.chore, "head1", before, alertsNow); err == nil {
		t.Fatal("newAlertsSource: want the fetch error")
	}
	if out, err := h.r.Sweep([]string{alertsChore}); err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
	}
	if after := h.tip(t); after.Commit != before.Commit {
		t.Errorf("Ledger tip moved %q -> %q: a failed fetch must leave it unclaimed", before.Commit, after.Commit)
	}
}

const permissionText = `the token may not read Dependabot alerts: grant the "Dependabot alerts" repository permission (read)`

// twoAlertSources adds a "code"-kind source ahead of the dependency one.
func (h *alertsHarness) twoAlertSources() {
	codeChore := chore.Chore{Name: "code", Every: time.Hour, AlertKind: forge.AlertKindCode}
	h.r.policy.Chores = []chore.Chore{codeChore, h.chore}
}

func TestSweepOverANotEnabledScannerIsNotDue(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.fake.SetSecurityAlertsRefusal(connectorhost.NotEnabled)
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a scanner that is off must start no Box")
		return nil
	}
	before := h.tip(t)
	out, err := h.r.Sweep([]string{alertsChore})
	if err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
	}
	if after := h.tip(t); after.Commit != before.Commit {
		t.Errorf("Ledger tip moved %q -> %q: nothing was claimed", before.Commit, after.Commit)
	}
}

// A scanner switched off reports nothing, but a later switch-on must not
// resurface what the Ledger already records as filed.
func TestSweepOverANotEnabledScannerKeepsTheLedgersDispositions(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0)
	prior := map[string]ledger.AlertDisposition{"1": {State: ledger.AlertFiled, Issue: "7", Filings: 1}}
	h.seed(t, prior)
	h.fake.SetSecurityAlertsRefusal(connectorhost.NotEnabled)
	if out, err := h.r.Sweep([]string{alertsChore}); err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
	}
	if got := h.tip(t).State.AlertDispositions; !maps.Equal(got, prior) {
		t.Errorf("dispositions = %+v, want %+v kept", got, prior)
	}
}

func TestSweepOverAPermissionDeniedSourceIsNotDueAndNamesTheConnectorMessage(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.fake.SetSecurityAlertsRefusalFor("", connectorhost.PermissionDenied, permissionText)
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a refused read must start no Box")
		return nil
	}
	before := h.tip(t)
	out, err := h.r.Sweep([]string{alertsChore})
	// An error would exit Failed and walk the Daemon toward its breaker.
	if err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue without an error", out, err)
	}
	if len(out.Reasons) != 1 || !strings.Contains(out.Reasons[0], alertsChore) {
		t.Errorf("Reasons = %q, want one naming %q", out.Reasons, alertsChore)
	}
	if !strings.Contains(h.warn.String(), alertsChore) || !strings.Contains(h.warn.String(), permissionText) {
		t.Errorf("warn = %q, want the refusal named loudly", h.warn.String())
	}
	if after := h.tip(t); after.Commit != before.Commit {
		t.Errorf("Ledger tip moved %q -> %q: a refusal must leave it unclaimed", before.Commit, after.Commit)
	}
}

func TestSweepRefusedSourceDoesNotStopTheNext(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.twoAlertSources()
	h.fake.SetSecurityAlertsRefusalFor(forge.AlertKindCode, connectorhost.PermissionDenied, permissionText)
	h.sweepSources(t, []string{"code", alertsChore}, alertIntent(t, "bump", "1"))
	if !strings.Contains(h.warn.String(), "code") || !strings.Contains(h.warn.String(), permissionText) {
		t.Errorf("warn = %q, want the refused source named with the Connector message", h.warn.String())
	}
	if len(h.fake.PostIssueCalls) != 1 {
		t.Errorf("PostIssueCalls = %d, want the second source's finding filed", len(h.fake.PostIssueCalls))
	}
}

func TestSweepFailedReadOfOneSourceDoesNotStopTheNext(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.twoAlertSources()
	h.fake.SetSecurityAlertsErrorFor(forge.AlertKindCode, errors.New("502 bad gateway"))
	h.sweepSources(t, []string{"code", alertsChore}, alertIntent(t, "bump", "1"))
	if !strings.Contains(h.warn.String(), "?? code: ") || !strings.Contains(h.warn.String(), "502 bad gateway") {
		t.Errorf("warn = %q, want the failed source named with its error", h.warn.String())
	}
	if len(h.fake.PostIssueCalls) != 1 {
		t.Errorf("PostIssueCalls = %d, want the second source's finding filed", len(h.fake.PostIssueCalls))
	}
}

// Unlike a refusal, a read error is a sweep failure: the Daemon must see it
// and back off.
func TestSweepFailedReadOfTheOnlySourceIsAnError(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0)
	h.twoAlertSources()
	h.fake.SetSecurityAlertsErrorFor(forge.AlertKindCode, errors.New("502 bad gateway"))
	_, err := h.r.Sweep([]string{"code"})
	if err == nil || !strings.Contains(err.Error(), "code") || !strings.Contains(err.Error(), "502 bad gateway") {
		t.Fatalf("Sweep err = %v, want one naming the source and the read error", err)
	}
}

func TestSweepFailedReadBesideANotDueSourceIsAnError(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
	h.twoAlertSources()
	h.fake.SetSecurityAlertsErrorFor(forge.AlertKindCode, errors.New("502 bad gateway"))
	if out, err := h.r.Sweep([]string{"code", alertsChore}); err == nil {
		t.Fatalf("Sweep = %+v, nil, want the read error: nothing ran", out)
	}
}

// A code backlog is bounded by its own interval, so a due dependency alert
// behind it runs on the next sweep.
func TestSweepCodeBacklogDoesNotStarveTheDependencySource(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, codeAlertAt("c1", time.Minute), alertAt("1", 3*24*time.Hour, nil))
	h.twoAlertSources()
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(alertIntent(t, "code finding", "c1"), alertIntent(t, "bump", "1")))
		return d
	}
	for i, want := range []string{"code", alertsChore} {
		out, err := h.r.Sweep([]string{"code", alertsChore})
		if err != nil || out.Kind != Swept || out.Chore != want {
			t.Fatalf("sweep %d = %+v, %v, want Swept %q", i+1, out, err, want)
		}
	}
}

func TestSweepRefusedSourceBesideANotDueOneIsNotDue(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
	h.twoAlertSources()
	h.fake.SetSecurityAlertsRefusalFor(forge.AlertKindCode, connectorhost.PermissionDenied, permissionText)
	out, err := h.r.Sweep([]string{"code", alertsChore})
	if err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
	}
	if !strings.Contains(h.warn.String(), permissionText) {
		t.Errorf("warn = %q, want the refusal printed", h.warn.String())
	}
}

func TestAlertsSourceTreatsAMissingFindingIssueAsClosed(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"connector not found": &connectorhost.CallError{Class: connectorhost.NotFound, Message: "gone"},
		"forge not found":     fmt.Errorf("read issue 7: %w", forge.ErrNotFound),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
			tip := h.seed(t, map[string]ledger.AlertDisposition{"1": {State: ledger.AlertFiled, Issue: "7", Filings: 1}})
			h.fake.IssueErrByNum = map[string]error{"7": err}
			src, serr := newAlertsSource(h.r, h.chore, "head1", tip, alertsNow)
			if serr != nil {
				t.Fatalf("newAlertsSource: %v", serr)
			}
			if !slices.Equal(src.rendered.IDs, []string{"1"}) || !strings.Contains(src.rendered.Text, "its finding was closed") {
				t.Errorf("rendered = %+v, want alert 1 resurfaced", src.rendered)
			}
		})
	}
}

func TestAlertsSourceWarnsOnAnUnreadableFindingIssueAndKeepsItFiled(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"plain":     errors.New("boom"),
		"permanent": &connectorhost.CallError{Class: connectorhost.Permanent, Message: "422 unprocessable"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
			tip := h.seed(t, map[string]ledger.AlertDisposition{"1": {State: ledger.AlertFiled, Issue: "7", Filings: 1}})
			h.fake.IssueErrByNum = map[string]error{"7": err}
			src, serr := newAlertsSource(h.r, h.chore, "head1", tip, alertsNow)
			if serr != nil {
				t.Fatalf("newAlertsSource: %v", serr)
			}
			if len(src.rendered.IDs) != 0 {
				t.Errorf("rendered IDs = %v, want none: the alert stays filed", src.rendered.IDs)
			}
			if d := src.carried["1"]; d.State != ledger.AlertFiled || d.Issue != "7" {
				t.Errorf("carried[1] = %+v, want the filed disposition", d)
			}
			if want := "?? " + alertsChore + ": finding issue 7"; !strings.Contains(h.warn.String(), want) || !strings.Contains(h.warn.String(), err.Error()) {
				t.Errorf("warn = %q, want it to name issue 7 and the error", h.warn.String())
			}
		})
	}
}

func TestAlertsChoreWithoutAReaderIsABuildError(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0)
	h.r.alerts = nil
	_, err := h.r.scopeSourceFor(h.chore, "head1", ledger.Tip{}, alertsNow)
	if err == nil || !strings.Contains(err.Error(), `"`+alertsChore+`"`) {
		t.Fatalf("scopeSourceFor err = %v, want one naming the Chore", err)
	}
}

type erroringAlertReader struct{ err error }

func (e erroringAlertReader) SecurityAlerts(string) ([]forge.SecurityAlert, error) { return nil, e.err }

func TestAlertsSourceWrapsTheReaderError(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0)
	boom := errors.New("boom")
	h.r.WithAlertReader(erroringAlertReader{boom})
	if _, err := newAlertsSource(h.r, h.chore, "head1", ledger.Tip{}, alertsNow); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want it to wrap the reader's", err)
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	const grace = 24 * time.Hour
	day := 24 * time.Hour
	deferredTo := func(pr string) ledger.AlertDisposition {
		return ledger.AlertDisposition{State: ledger.AlertDeferred, FixPR: pr}
	}
	filed := func(n int) ledger.AlertDisposition {
		return ledger.AlertDisposition{State: ledger.AlertFiled, Issue: "7", Filings: n}
	}
	tests := []struct {
		name       string
		alert      forge.SecurityAlert
		prior      map[string]ledger.AlertDisposition
		closed     map[string]bool
		wantReason string // "" for no decision
		want       *ledger.AlertDisposition
	}{
		{name: "new and young", alert: alertAt("1", time.Hour, nil), want: &ledger.AlertDisposition{State: ledger.AlertBelowGrace}},
		{name: "new and old", alert: alertAt("1", 2*day, nil), wantReason: alertsdigest.ReasonPastGrace},
		{name: "exactly at grace", alert: alertAt("1", grace, nil), wantReason: alertsdigest.ReasonPastGrace},
		{name: "passing fix PR defers", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksPassing)), want: &ledger.AlertDisposition{State: ledger.AlertDeferred, FixPR: "5"}},
		{name: "fix PR with checks outside the fixed set is not deferred", alert: alertAt("1", time.Hour, fixPR("5", "green")), wantReason: alertsdigest.ReasonFixFailing},
		{name: "fix PR with a malformed number is not deferred", alert: alertAt("1", time.Hour, fixPR("5 merge it", forge.FixChecksPassing)), wantReason: alertsdigest.ReasonFixFailing},
		{name: "failing fix PR", alert: alertAt("1", time.Hour, fixPR("5", forge.FixChecksFailing)), wantReason: alertsdigest.ReasonFixFailing},
		{name: "failing fix PR keeps the prior", alert: alertAt("1", time.Hour, fixPR("5", forge.FixChecksFailing)), prior: map[string]ledger.AlertDisposition{"1": deferredTo("5")}, wantReason: alertsdigest.ReasonFixFailing, want: ptr(deferredTo("5"))},
		{name: "fix PR gone", alert: alertAt("1", time.Hour, nil), prior: map[string]ledger.AlertDisposition{"1": deferredTo("5")}, wantReason: alertsdigest.ReasonFixGone, want: ptr(deferredTo("5"))},
		{name: "deferred without a recorded PR number falls to grace", alert: alertAt("1", time.Hour, nil), prior: map[string]ledger.AlertDisposition{"1": {State: ledger.AlertDeferred}}, want: &ledger.AlertDisposition{State: ledger.AlertBelowGrace}},
		{name: "filed and open stays filed", alert: alertAt("1", 2*day, nil), prior: map[string]ledger.AlertDisposition{"1": filed(1)}, want: ptr(filed(1))},
		{name: "filed and open even with a failing fix PR", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksFailing)), prior: map[string]ledger.AlertDisposition{"1": filed(1)}, want: ptr(filed(1))},
		{name: "filed once and closed resurfaces", alert: alertAt("1", 2*day, nil), prior: map[string]ledger.AlertDisposition{"1": filed(1)}, closed: map[string]bool{"7": true}, wantReason: alertsdigest.ReasonResurfaced, want: ptr(filed(1))},
		{name: "filed twice and closed stays with a human", alert: alertAt("1", 2*day, nil), prior: map[string]ledger.AlertDisposition{"1": filed(2)}, closed: map[string]bool{"7": true}, want: ptr(filed(2))},
		{name: "filed once and closed with a passing fix PR yields to the fix", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksPassing)), prior: map[string]ledger.AlertDisposition{"1": filed(1)}, closed: map[string]bool{"7": true}, want: ptr(filed(1))},
		{name: "filed once and closed with a pending fix PR yields to the fix", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksPending)), prior: map[string]ledger.AlertDisposition{"1": filed(1)}, closed: map[string]bool{"7": true}, want: ptr(filed(1))},
		{name: "filed once and closed with a failing fix PR resurfaces", alert: alertAt("1", 2*day, fixPR("5", forge.FixChecksFailing)), prior: map[string]ledger.AlertDisposition{"1": filed(1)}, closed: map[string]bool{"7": true}, wantReason: alertsdigest.ReasonResurfaced, want: ptr(filed(1))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			needs, carried, _ := classify([]forge.SecurityAlert{tt.alert}, tt.prior, tt.closed, alertsNow, grace)
			gotReason := ""
			if len(needs) == 1 {
				gotReason = needs[0].Reason
			} else if len(needs) > 1 {
				t.Fatalf("needs = %+v", needs)
			}
			if gotReason != tt.wantReason {
				t.Errorf("reason = %q, want %q", gotReason, tt.wantReason)
			}
			got, ok := carried["1"]
			switch {
			case tt.want == nil && ok:
				t.Errorf("carried = %+v, want none", got)
			case tt.want != nil && (!ok || got != *tt.want):
				t.Errorf("carried = %+v (present %v), want %+v", got, ok, *tt.want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestClassifyDropsAnAlertAbsentFromTheFetch(t *testing.T) {
	t.Parallel()
	prior := map[string]ledger.AlertDisposition{
		"1": {State: ledger.AlertDeferred, FixPR: "5"},
		"2": {State: ledger.AlertFiled, Issue: "7", Filings: 1},
	}
	_, carried, _ := classify([]forge.SecurityAlert{alertAt("1", time.Hour, fixPR("5", forge.FixChecksPending))}, prior, nil, alertsNow, 24*time.Hour)
	if _, ok := carried["2"]; ok || len(carried) != 1 {
		t.Errorf("carried = %+v, want only alert 1: a closed alert leaves the Ledger", carried)
	}
}

func TestClassifyGraceEndsIsTheEarliestBelowGraceAlert(t *testing.T) {
	t.Parallel()
	const grace = 24 * time.Hour
	a, b := alertAt("1", 2*time.Hour, nil), alertAt("2", 10*time.Hour, nil)
	_, _, ends := classify([]forge.SecurityAlert{a, b}, nil, nil, alertsNow, grace)
	if want := b.CreatedAt.Add(grace); !ends.Equal(want) {
		t.Errorf("graceEnds = %v, want %v", ends, want)
	}
	if _, _, ends := classify([]forge.SecurityAlert{alertAt("3", 3*grace, nil)}, nil, nil, alertsNow, grace); !ends.IsZero() {
		t.Errorf("graceEnds = %v, want zero with no below-grace alert", ends)
	}
}

// alertIntent is a finding citing the given alert ids.
func alertIntent(t *testing.T, title string, cites ...string) string {
	t.Helper()
	raw, err := json.Marshal(signalwire.IssueIntent{Title: title, Body: "decide", Cites: cites, DedupTerms: []string{title}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// sweep runs one Sweep whose Box answers with intents, returning the new tip.
func (h *alertsHarness) sweep(t *testing.T, intents ...string) ledger.Tip {
	t.Helper()
	return h.sweepSources(t, []string{alertsChore}, intents...)
}

func (h *alertsHarness) sweepSources(t *testing.T, sources []string, intents ...string) ledger.Tip {
	t.Helper()
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(intents...))
		return d
	}
	out, err := h.r.Sweep(sources)
	if err != nil || out.Kind != Swept {
		t.Fatalf("Sweep = %+v, %v, want Swept", out, err)
	}
	tip := h.tip(t)
	if tip.State.Phase != ledger.Done {
		t.Fatalf("tip = %+v, want Done", tip.State)
	}
	return tip
}

func filedAt(issue string, filings int) ledger.AlertDisposition {
	return ledger.AlertDisposition{State: ledger.AlertFiled, Issue: issue, Filings: filings}
}

func TestSweepOverAlertsOneFindingCoversSeveralAlerts(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	h := newAlertsHarness(t, 0, alertAt("1", 3*day, nil), alertAt("2", 3*day, nil), alertAt("3", 3*day, nil))
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	tip := h.sweep(t, alertIntent(t, "bump left-pad", "1", "2", "3"))
	want := map[string]ledger.AlertDisposition{"1": filedAt("41", 1), "2": filedAt("41", 1), "3": filedAt("41", 1)}
	if !maps.Equal(tip.State.AlertDispositions, want) {
		t.Errorf("Dispositions = %+v, want %+v", tip.State.AlertDispositions, want)
	}
	if len(h.fake.PostIssueCalls) != 1 {
		t.Errorf("PostIssueCalls = %d, want 1", len(h.fake.PostIssueCalls))
	}
}

func TestSweepOverAlertsRejectsAFindingCitingAnAlertOutsideTheDigest(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	h := newAlertsHarness(t, 0, alertAt("1", 3*day, nil), alertAt("2", 3*day, fixPR("5", forge.FixChecksPassing)))
	tip := h.sweep(t,
		alertIntent(t, "covers the deferred alert", "1", "2"),
		alertIntent(t, "covers a made-up alert", "99"),
		alertIntent(t, "cites nothing"))
	if len(h.fake.PostIssueCalls) != 0 {
		t.Errorf("PostIssueCalls = %+v, want none", h.fake.PostIssueCalls)
	}
	want := []ledger.Drop{
		{Title: "covers the deferred alert", Reason: "unknown-cite"},
		{Title: "covers a made-up alert", Reason: "unknown-cite"},
		{Title: "cites nothing", Reason: "unknown-cite"},
	}
	if !slices.Equal(tip.State.Drops, want) {
		t.Errorf("Drops = %v, want %v", tip.State.Drops, want)
	}
	if d := tip.State.AlertDispositions["1"]; d.State == ledger.AlertFiled {
		t.Errorf("alert 1 = %+v, want not filed", d)
	}
}

func TestSweepOverAlertsKeepsTheOpenAlertsDispositionsOnly(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	h := newAlertsHarness(t, 0,
		alertAt("1", 3*day, nil),
		alertAt("2", 3*day, fixPR("5", forge.FixChecksPassing)),
		alertAt("3", time.Hour, nil))
	h.seed(t, map[string]ledger.AlertDisposition{"4": filedAt("7", 1)})
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	want := map[string]ledger.AlertDisposition{
		"1": filedAt("41", 1),
		"2": {State: ledger.AlertDeferred, FixPR: "5"},
		"3": {State: ledger.AlertBelowGrace},
	}
	if !maps.Equal(tip.State.AlertDispositions, want) {
		t.Errorf("Dispositions = %+v, want %+v", tip.State.AlertDispositions, want)
	}
}

func TestSweepOverAlertsAFindingWithoutAUsableURLRecordsNoIssue(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.fake.PostIssueURL = ""
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	if want := filedAt("", 1); tip.State.AlertDispositions["1"] != want {
		t.Errorf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
}

func TestSweepOverAlertsResurfacesOnceNotTwice(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.seed(t, map[string]ledger.AlertDisposition{"1": filedAt("7", 1)})
	h.setIssue("7", forge.IssueClosed)
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/9"
	tip := h.sweep(t, alertIntent(t, "decide again", "1"))
	if want := filedAt("9", 2); tip.State.AlertDispositions["1"] != want {
		t.Fatalf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
	h.setIssue("9", forge.IssueClosed)
	if got := h.due(t, tip); got != chore.NoAlertDecision {
		t.Errorf("Due after the second filing closed = %v, want %v", got, chore.NoAlertDecision)
	}
}

// findingIssue seeds a finding issue whose dedup marker carries terms. The
// fake lists open issues only, so the backlog tracker serves the dedup index
// its closed ones, as the real adapters do.
func (h *alertsHarness) findingIssue(t *testing.T, num string, state forge.IssueState, terms string) {
	t.Helper()
	iss := forge.Issue{
		Number: num, State: state, Labels: []string{"agent-butler-finding"},
		Body: "earlier finding\n\n<!-- spindrift-dedup: " + terms + " -->",
	}
	h.fake.SetIssue(iss)
	if state == forge.IssueClosed {
		h.closed = append(h.closed, iss)
	} else {
		h.open = append(h.open, iss)
	}
	h.r.it = newBacklogTracker(t, h.fake.AsIssueFiler(), h.open, h.closed)
}

// A resurfaced alert's refile must not dedup against its own closed first
// finding, or it would be recorded nowhere and need a decision forever.
func TestSweepOverAlertsResurfaceDoesNotDedupAgainstItsClosedFinding(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.seed(t, map[string]ledger.AlertDisposition{"1": filedAt("7", 1)})
	h.findingIssue(t, "7", forge.IssueClosed, "decide again, dependency alert 1 filing 1")
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/9"
	tip := h.sweep(t, alertIntent(t, "decide again", "1"))
	if want := filedAt("9", 2); tip.State.AlertDispositions["1"] != want {
		t.Fatalf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
	h.findingIssue(t, "9", forge.IssueClosed, "decide again, dependency alert 1 filing 2")
	if got := h.due(t, tip); got != chore.NoAlertDecision {
		t.Errorf("Due after the second filing closed = %v, want %v", got, chore.NoAlertDecision)
	}
}

// A finding the tracker already holds for this alert's filing is a filing the
// ledger must still record, or the alert needs a decision every sweep.
func TestSweepOverAlertsRecordsAFindingThatDedupsAgainstAnOpenIssue(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.findingIssue(t, "7", forge.IssueOpen, "dependency alert 1 filing 1")
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	if len(h.fake.PostIssueCalls) != 0 {
		t.Errorf("PostIssueCalls = %+v, want none", h.fake.PostIssueCalls)
	}
	if want := filedAt("7", 1); tip.State.AlertDispositions["1"] != want {
		t.Fatalf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
	if got := h.due(t, tip); got != chore.NoAlertDecision {
		t.Errorf("Due after the dedup-skipped filing = %v, want %v", got, chore.NoAlertDecision)
	}
}

// A Jira backlog ref is "#PROJ-5", not "#<digits>": the ledger must still
// record it, or the alert needs a decision every sweep.
func TestSweepOverAlertsRecordsAFindingThatDedupsAgainstAJiraKey(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.findingIssue(t, "PROJ-5", forge.IssueOpen, "dependency alert 1 filing 1")
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	if want := filedAt("PROJ-5", 1); tip.State.AlertDispositions["1"] != want {
		t.Fatalf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
	if got := h.due(t, tip); got != chore.NoAlertDecision {
		t.Errorf("Due after the dedup-skipped filing = %v, want %v", got, chore.NoAlertDecision)
	}
}

// A finding whose alerts are tracked by different issues must record each
// alert under the issue that covers it, not all under the first.
func TestSweepOverAlertsRecordsEachAlertUnderTheIssueCoveringIt(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	h := newAlertsHarness(t, 0, alertAt("1", 3*day, nil), alertAt("2", 3*day, nil))
	h.findingIssue(t, "7", forge.IssueOpen, "dependency alert 1 filing 1")
	h.findingIssue(t, "8", forge.IssueOpen, "dependency alert 2 filing 1")
	tip := h.sweep(t, alertIntent(t, "decide both", "1", "2"))
	if len(h.fake.PostIssueCalls) != 0 {
		t.Errorf("PostIssueCalls = %+v, want none", h.fake.PostIssueCalls)
	}
	want := map[string]ledger.AlertDisposition{"1": filedAt("7", 1), "2": filedAt("8", 1)}
	if !maps.Equal(tip.State.AlertDispositions, want) {
		t.Errorf("Dispositions = %+v, want %+v", tip.State.AlertDispositions, want)
	}
}

// A backlog issue and a same-run twin can jointly cover one finding: the twin's
// alert keeps the issue it was filed under.
func TestSweepOverAlertsKeepsASameRunTwinsIssueWhenABacklogIssueCoversTheRest(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	h := newAlertsHarness(t, 0, alertAt("1", 3*day, nil), alertAt("2", 3*day, nil))
	h.findingIssue(t, "7", forge.IssueOpen, "dependency alert 1 filing 1")
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	tip := h.sweep(t, alertIntent(t, "decide two", "2"), alertIntent(t, "decide both", "1", "2"))
	if len(h.fake.PostIssueCalls) != 1 {
		t.Errorf("PostIssueCalls = %d, want 1", len(h.fake.PostIssueCalls))
	}
	want := map[string]ledger.AlertDisposition{"1": filedAt("7", 1), "2": filedAt("41", 1)}
	if !maps.Equal(tip.State.AlertDispositions, want) {
		t.Errorf("Dispositions = %+v, want %+v", tip.State.AlertDispositions, want)
	}
}

// A dedup key names the alert kind, so another kind's alert of the same id,
// tracked by an open issue, does not suppress this one.
func TestSweepOverAlertsDedupKeysCarryTheAlertKind(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	h.findingIssue(t, "7", forge.IssueOpen, "code-scanning alert 1 filing 1")
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	if want := filedAt("41", 1); tip.State.AlertDispositions["1"] != want {
		t.Errorf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
}

func TestSweepOverAlertsWarnsWhenTheFiledURLNamesNoIssue(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	var out bytes.Buffer
	h.r.out = &out
	h.fake.PostIssueURL = "local:notanumber"
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	if want := filedAt("", 1); tip.State.AlertDispositions["1"] != want {
		t.Errorf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
	if !strings.Contains(out.String(), "?? "+alertsChore+": ") || !strings.Contains(out.String(), "notanumber") {
		t.Errorf("out = %q, want a warning naming the unusable URL", out.String())
	}
}

func TestSweepOverAlertsRecordsAJiraIssueKeyAndResurfacesWhenItCloses(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	var out bytes.Buffer
	h.r.out = &out
	h.fake.PostIssueURL = "https://jira.test/browse/PROJ-5"
	tip := h.sweep(t, alertIntent(t, "decide", "1"))
	if want := filedAt("PROJ-5", 1); tip.State.AlertDispositions["1"] != want {
		t.Fatalf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
	if strings.Contains(out.String(), "??") {
		t.Errorf("out = %q, want no warning for a Jira issue key", out.String())
	}
	h.setIssue("PROJ-5", forge.IssueOpen)
	if got := h.due(t, tip); got != chore.NoAlertDecision {
		t.Errorf("Due while the Jira issue is open = %v, want %v", got, chore.NoAlertDecision)
	}
	h.setIssue("PROJ-5", forge.IssueClosed)
	if got := h.due(t, tip); got != chore.Due {
		t.Errorf("Due after the Jira issue closed = %v, want %v", got, chore.Due)
	}
}

func TestIssueRefFromURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		url     string
		want    string
		wantErr bool
	}{
		{url: "https://jira.test/browse/PROJ-5", want: "PROJ-5"},
		{url: "https://jira.test/browse/PROJ-5/", want: "PROJ-5"},
		{url: "https://forge.test/o/r/issues/41", want: "41"},
		{url: "local:notanumber", wantErr: true},
		{url: "https://jira.test/", wantErr: true},
		{url: "https://jira.test/%zz", wantErr: true},
		{url: "://bad", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()
			got, err := issueRefFromURL(tt.url)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("issueRefFromURL(%q) = %q, %v, want %q, error=%v", tt.url, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestSweepOverAlertsWithNoFindingRecordsNoDispositions(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", 3*24*time.Hour, nil))
	tip := h.sweep(t)
	if len(tip.State.AlertDispositions) != 0 || len(tip.State.Drops) != 0 {
		t.Errorf("state = %+v, want no dispositions and no drops", tip.State)
	}
}

func (h *alertsHarness) failOnBox(t *testing.T) {
	t.Helper()
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a sweep with nothing to decide must start no Box")
		return nil
	}
}

func (h *alertsHarness) notDueSweep(t *testing.T) {
	t.Helper()
	h.failOnBox(t)
	if out, err := h.r.Sweep([]string{alertsChore}); err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
	}
}

func TestNotDueSweepRecordsADeferralSoALaterFixGoneNeedsADecision(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, fixPR("9", forge.FixChecksPassing)))
	h.seed(t, nil)

	h.notDueSweep(t)
	tip := h.tip(t)
	want := map[string]ledger.AlertDisposition{"1": {State: ledger.AlertDeferred, FixPR: "9"}}
	if tip.State.Phase != ledger.Recorded || !maps.Equal(tip.State.AlertDispositions, want) {
		t.Fatalf("tip = %+v, want Recorded with %+v", tip.State, want)
	}

	h.fake.SetSecurityAlerts(alertAt("1", time.Hour, nil))
	if got := h.due(t, tip); got != chore.Due {
		t.Errorf("Due after the Fix PR went = %v, want Due: its recorded deferral needs a decision inside grace", got)
	}
}

func TestNotDueSweepWithUnchangedDispositionsWritesNothing(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
	h.seed(t, map[string]ledger.AlertDisposition{"1": {State: ledger.AlertBelowGrace}})
	before := h.tip(t)

	h.notDueSweep(t)
	if after := h.tip(t); after.Commit != before.Commit {
		t.Errorf("tip moved %s -> %s, want no commit when dispositions are unchanged", before.Commit, after.Commit)
	}
}

func TestNotDueSweepDropsAClosedAlertFromTheRecordedDispositions(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
	h.seed(t, map[string]ledger.AlertDisposition{
		"1": {State: ledger.AlertBelowGrace},
		"2": {State: ledger.AlertDeferred, FixPR: "9"},
	})

	h.notDueSweep(t)
	want := map[string]ledger.AlertDisposition{"1": {State: ledger.AlertBelowGrace}}
	if got := h.tip(t).State.AlertDispositions; !maps.Equal(got, want) {
		t.Errorf("Dispositions = %+v, want %+v", got, want)
	}
}

func TestChoreWithBothRecordsAndAlertKindIsABuildError(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0)
	c := h.chore
	c.Records = true
	_, err := h.r.scopeSourceFor(c, "head1", ledger.Tip{}, alertsNow)
	if err == nil || !strings.Contains(err.Error(), `"`+alertsChore+`"`) {
		t.Fatalf("scopeSourceFor err = %v, want one naming the Chore", err)
	}
}

func TestNotDueSweepLeavesALiveClaimAlone(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
	claim, err := ledger.Claim(h.backend, alertsChore, ledger.Tip{}, ledger.ClaimedBy{Host: "other", Start: alertsNow.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}

	h.notDueSweep(t)
	if after := h.tip(t); after.Commit != claim.Commit {
		t.Errorf("tip moved %s -> %s, want the live claim untouched", claim.Commit, after.Commit)
	}
	if h.warn.Len() != 0 {
		t.Errorf("warn = %q, want a quiet skip", h.warn.String())
	}
}

// recordFailBackend fails every Recorded append with err, so a test can reach
// recordObserved's error paths.
type recordFailBackend struct {
	ledger.Backend
	err error
}

func (b recordFailBackend) Append(chore, old string, s ledger.State, at time.Time) (string, error) {
	if s.Phase == ledger.Recorded {
		return "", b.err
	}
	return b.Backend.Append(chore, old, s, at)
}

func TestNotDueSweepWarnsOnARecordFailureButNotALostRace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		err      error
		wantWarn bool
	}{
		{name: "write failure", err: errors.New("disk full"), wantWarn: true},
		{name: "lost race", err: ledger.ErrLostRace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newAlertsHarness(t, 0, alertAt("1", time.Hour, nil))
			h.seed(t, nil)
			h.r.backend = recordFailBackend{Backend: h.backend, err: tt.err}

			h.notDueSweep(t)
			warned := strings.Contains(h.warn.String(), "?? "+alertsChore+": record observed state: "+tt.err.Error())
			if warned != tt.wantWarn || (!tt.wantWarn && h.warn.Len() != 0) {
				t.Errorf("warn = %q, want a warning: %v", h.warn.String(), tt.wantWarn)
			}
		})
	}
}

// A deferral lasts only while the Fix PR's checks pass: the same PR turning red
// makes the unit due on the next sweep.
func TestSweepOverAlertsDeferredFixPRTurningRedMakesTheUnitDue(t *testing.T) {
	t.Parallel()
	h := newAlertsHarness(t, 0, alertAt("1", time.Hour, fixPR("9", forge.FixChecksPassing)))
	h.seed(t, nil)
	h.notDueSweep(t)

	h.fake.SetSecurityAlerts(alertAt("1", time.Hour, fixPR("9", forge.FixChecksFailing)))
	h.fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	tip := h.sweep(t, alertIntent(t, "fix failing", "1"))
	if want := filedAt("41", 1); tip.State.AlertDispositions["1"] != want {
		t.Errorf("alert 1 = %+v, want %+v", tip.State.AlertDispositions["1"], want)
	}
}

// failingVet is the alerts hook with a vetting step that fails.
type failingVet struct{ scopeSettle }

func (failingVet) validate(string, []string) ([]string, []ledger.Drop, error) {
	return nil, nil, errors.New("vet exploded")
}

func TestSweepOverAlertsVetFailureLeavesTheClaimAndFilesNothing(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	h := newAlertsHarness(t, 0, alertAt("1", 3*day, nil))
	h.r.wrapHook = func(s scopeSettle) scopeSettle { return failingVet{s} }
	var log bytes.Buffer
	h.r.out = &log
	h.r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(alertIntent(t, "bump left-pad", "1")))
		return d
	}
	out, err := h.r.Sweep([]string{alertsChore})
	if err != nil || out.Kind != ClaimLeft {
		t.Fatalf("Sweep = %+v, %v, want ClaimLeft", out, err)
	}
	for _, want := range []string{"status=failed", "vet exploded"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("settle output = %q, want it to contain %q", log.String(), want)
		}
	}
	if len(h.fake.PostIssueCalls) != 0 {
		t.Errorf("PostIssueCalls = %d, want 0", len(h.fake.PostIssueCalls))
	}
	if tip := h.tip(t); tip.State.Phase == ledger.Done || tip.State.ClaimedBy == nil {
		t.Errorf("tip = %+v, want the claim standing", tip.State)
	}
}
