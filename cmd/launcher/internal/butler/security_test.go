package butler

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/signalwire"
	"spindrift.dev/launcher/internal/testutil"
)

const securitySource = "dependency"

// securityAlert is a dependency alert three days old, past the default grace,
// carrying the URL a finding must link.
func securityAlert(id string) forge.SecurityAlert {
	a := alertAt(id, 72*time.Hour, nil)
	a.URL = "https://forge.test/o/r/security/dependabot/" + id
	return a
}

// newSecurityRunner is the Security kind's Runner over a real git Ledger under
// the kind's own ref namespace, with the dependency source the built-in
// catalog declares and the kind's own finding label.
func newSecurityRunner(t *testing.T, backend ledger.Backend, fake *forge.Fake) *Runner {
	t.Helper()
	chores, err := chore.LoadSources(securitySource)
	if err != nil {
		t.Fatal(err)
	}
	p := testRunPolicy(0)
	p.Chores = chores
	p.Kind = dispatchkind.Security
	p.FindingLabel = dispatchkind.Security.FindingLabel
	p.PatchLabel = ""
	r := New(backend, fakeTree{head: "head1"}, fake.AsIssueFiler(), nil, p, func() time.Time { return alertsNow }).WithAlertReader(fake)
	r.warn = &bytes.Buffer{}
	return r
}

func securityBackend(t *testing.T) ledger.Local {
	t.Helper()
	return ledger.Local{Repo: ledgertest.NewRepo(t), Kind: dispatchkind.Security}
}

func securityIntent(t *testing.T, class, body string, cites ...string) string {
	t.Helper()
	raw, err := json.Marshal(signalwire.IssueIntent{Title: "bump left-pad", Body: body, Type: "chore", Class: class, Cites: cites, DedupTerms: []string{"left-pad " + strings.Join(cites, ",")}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSecuritySweepFilesOneLabelledFindingLinkingEveryCitedAlert(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"), securityAlert("2"), securityAlert("3"), securityAlert("4"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	backend := securityBackend(t)
	r := newSecurityRunner(t, backend, fake)
	var boxed dispatch.Chore
	r.newBox = func(c dispatch.Chore) dispatch.Dispatcher {
		boxed = c
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(securityIntent(t, "dependency-bump", "left-pad < 1.2.3 in web/package.json; bump to 1.2.3", "1", "2", "3")))
		return d
	}

	out, err := r.Sweep([]string{securitySource})
	if err != nil || out.Kind != Swept || out.Filed != 1 {
		t.Fatalf("Sweep = %+v, %v, want Swept with 1 filed", out, err)
	}
	if boxed.MetricRequired {
		t.Error("an alert finding has no metric, yet the Box was told to require one")
	}
	if got := boxed.Name; got != securitySource {
		t.Errorf("Box chore = %q, want %q", got, securitySource)
	}
	if len(fake.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %d, want 1", len(fake.PostIssueCalls))
	}
	call := fake.PostIssueCalls[0]
	// The type label ("chore") is the finding's own; nothing else may ride
	// along, least of all a dispatch label that would put it on the work path.
	if !slices.Contains(call.Labels, "agent-security-finding") || slices.Contains(call.Labels, "ready-for-agent") || len(call.Labels) > 2 {
		t.Errorf("labels = %q, want agent-security-finding and no dispatch label, whatever the class", call.Labels)
	}
	// The Box's input is host-rendered, so these fields reach the Box from the
	// alerts rather than from anything the fake Box wrote.
	for _, want := range []string{"- package: left-pad", "- manifest: web/package.json", "- vulnerable range: < 1.2.3", "- patched version: 1.2.3"} {
		if !strings.Contains(boxed.Input, want) {
			t.Errorf("Box input missing %q:\n%s", want, boxed.Input)
		}
	}
	for _, want := range []string{"https://forge.test/o/r/security/dependabot/1", "https://forge.test/o/r/security/dependabot/2", "https://forge.test/o/r/security/dependabot/3"} {
		if !strings.Contains(call.Body, want) {
			t.Errorf("body missing %q:\n%s", want, call.Body)
		}
	}
	if strings.Contains(call.Body, "dependabot/4") {
		t.Errorf("body links an alert the finding did not cite:\n%s", call.Body)
	}
	if strings.Contains(call.Body, "butler") {
		t.Errorf("a Security finding names the butler:\n%s", call.Body)
	}

	tip, err := backend.Read(securitySource)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2", "3"} {
		if d := tip.State.AlertDispositions[id]; d != filedAt("41", 1) {
			t.Errorf("disposition %s = %+v, want filed under issue 41", id, d)
		}
	}
	if d, ok := tip.State.AlertDispositions["4"]; ok && d.State == ledger.AlertFiled {
		t.Errorf("uncited alert 4 recorded as filed: %+v", d)
	}
	if tip.State.Phase != ledger.Done {
		t.Errorf("phase = %v, want Done", tip.State.Phase)
	}
	refs, err := exec.Command("git", "-C", backend.Repo, "for-each-ref", "--format=%(refname)", "refs/spindrift/").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(refs)); got != "refs/spindrift/security/"+securitySource {
		t.Errorf("ledger refs = %q, want only refs/spindrift/security/%s", got, securitySource)
	}
}

func TestSecuritySweepWithNoAlertToDecideStartsNoBoxAndReportsNextDue(t *testing.T) {
	readRecords := testutil.InstallPipeReporter(t)
	fake := forge.NewFake()
	// Created 23h30m ago: grace (24h) ends in 30 minutes.
	young := alertAt("1", 23*time.Hour+30*time.Minute, nil)
	young.URL = "https://forge.test/o/r/security/dependabot/1"
	fake.SetSecurityAlerts(young)
	r := newSecurityRunner(t, securityBackend(t), fake)
	r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a sweep with no alert needing a decision must start no Box")
		return nil
	}
	out, err := r.Sweep([]string{securitySource})
	if err != nil || out.Kind != NotDue {
		t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
	}
	recs := readRecords()
	if len(recs) != 1 || recs[0].Event != report.EventNotDue || recs[0].Key != dispatchkey.LedgerChore(dispatchkind.Security, securitySource) {
		t.Fatalf("records = %+v, want one not_due keyed security-%s", recs, securitySource)
	}
	if want := young.CreatedAt.Add(chore.DefaultFixPRGrace); !recs[0].NextDue.At.Equal(want) {
		t.Errorf("next due = %+v, want At %v", recs[0].NextDue, want)
	}
	if got := recs[0].Key.String(); got != "security-"+securitySource {
		t.Errorf("key = %q, want security-%s", got, securitySource)
	}
}

// rendezvousClaims holds each runner's claim until every runner has reached
// it, so all of them read the same unclaimed tip first: the only thing left to
// pick the winner is the Ledger's compare-and-swap.
type rendezvousClaims struct {
	ledger.Backend
	wg *sync.WaitGroup
}

func (b rendezvousClaims) Append(name, old string, s ledger.State, at time.Time) (string, error) {
	if s.Phase == ledger.Claimed {
		b.wg.Done()
		b.wg.Wait()
	}
	return b.Backend.Append(name, old, s, at)
}

func TestSecurityTwoConcurrentSweepsCannotBothClaimTheSource(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	inner := securityBackend(t)
	var wg sync.WaitGroup
	wg.Add(2)
	var mu sync.Mutex
	boxes := 0
	outs := make([]Outcome, 2)
	errs := make([]error, 2)
	var done sync.WaitGroup
	for i := range outs {
		r := newSecurityRunner(t, rendezvousClaims{Backend: inner, wg: &wg}, fake)
		r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
			mu.Lock()
			boxes++
			mu.Unlock()
			d := dispatch.NewFake()
			d.RunResult = dispatch.Succeeded(readyResult(securityIntent(t, "dependency-bump", "bump", "1")))
			return d
		}
		done.Add(1)
		go func() {
			defer done.Done()
			outs[i], errs[i] = r.Sweep([]string{securitySource})
		}()
	}
	done.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("Sweep: %v", err)
		}
	}
	swept, lost := 0, 0
	for _, o := range outs {
		switch o.Kind {
		case Swept:
			swept++
		case LostRace:
			lost++
		}
	}
	if swept != 1 || lost != 1 || boxes != 1 {
		t.Errorf("outcomes = %+v, boxes = %d, want one Swept, one LostRace, one Box", outs, boxes)
	}
}

// A Security finding is advise-only, but the hook's footer must still compose
// with whatever the inner decoration carries rather than overwrite it.
func TestSettleRunAlertsFooterKeepsThePromotionNote(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, securitySource, start)
	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/707"
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"dependency-bump"}, maxFiles: 1, label: "ready-for-agent"}
	s := newSettleRun(fc.AsIssueFiler(), backend, securitySource, claim, chore.Scope{Head: "headsha"}, func() time.Time { return now }, chore.Room{Promotions: 1}, policy, patchRung{}, testKindLabels, io.Discard)
	s.hook = &alertsSettle{
		chore: securitySource, kind: "dependency", out: io.Discard, ids: []string{"1"},
		links:    map[string]string{"1": "https://forge.test/o/r/security/dependabot/1"},
		filedNow: map[string]ledger.AlertDisposition{},
	}

	s.settle(dispatch.NewFake(), readyResult(`{"title":"bump","body":"b","dedupTerms":["a.go:X"],"class":"dependency-bump","concurrence":"agreed","cites":["1"]}`))

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
	}
	body := fc.PostIssueCalls[0].Body
	for _, want := range []string{"**Auto-promoted**", "https://forge.test/o/r/security/dependabot/1", "Security source"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "butler's `") {
		t.Errorf("body carries the butler's own lead instead of the hook's:\n%s", body)
	}
}

func TestSecuritySweepLogsAnAlertWhoseURLIsLeftOutOfTheFooter(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	bad := securityAlert("1")
	bad.URL = "http://forge.test/plain"
	fake.SetSecurityAlerts(bad)
	r := newSecurityRunner(t, securityBackend(t), fake)
	r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(securityIntent(t, "dependency-bump", "bump", "1")))
		return d
	}
	if _, err := r.Sweep([]string{securitySource}); err != nil {
		t.Fatal(err)
	}
	if want := `alert "1" rendered without its link`; !strings.Contains(r.warn.(*bytes.Buffer).String(), want) {
		t.Errorf("warn = %q, want it to contain %q", r.warn, want)
	}
}
