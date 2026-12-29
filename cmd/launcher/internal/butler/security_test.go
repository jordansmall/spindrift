package butler

import (
	"bytes"
	"encoding/json"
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
	"spindrift.dev/launcher/internal/settle"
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
	chores, err := chore.LoadSources(chore.Knobs{Chores: securitySource})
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

// newPromotingSecurityRunner is newSecurityRunner with the dependency source's
// allow-list loaded and perDay promotions a day.
func newPromotingSecurityRunner(t *testing.T, backend ledger.Backend, fake *forge.Fake, perDay int) *Runner {
	t.Helper()
	chores, err := chore.LoadSources(chore.Knobs{Chores: securitySource, Classes: "dependency=dependency-bump"})
	if err != nil {
		t.Fatal(err)
	}
	r := newSecurityRunner(t, backend, fake)
	r.policy.Chores = chores
	r.policy.PromotionMaxFiles = 3
	r.policy.Budgets.MaxPromotionsPerDay = perDay
	return r
}

// promotableSecurityIntent is a finding that clears every host gate but the
// budget: an allow-listed class, one manifest as its dedup term, and the
// reviewer's concurrence.
func promotableSecurityIntent(t *testing.T, class, manifest string, cites ...string) string {
	t.Helper()
	raw, err := json.Marshal(signalwire.IssueIntent{Title: "bump " + manifest, Body: "vulnerable in " + manifest, Type: "chore", Class: class, Cites: cites, DedupTerms: []string{manifest + ":left-pad"}, Concurrence: "agreed"})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func labelled(call forge.PostIssueCall) bool { return slices.Contains(call.Labels, "ready-for-agent") }

// With no promotion budget a dependency-bump finding is filed as before: the
// Security kind never reaches the work path on its own.
func TestSecuritySweepWithNoPromotionBudgetFilesWithoutTheDispatchLabel(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r := newPromotingSecurityRunner(t, securityBackend(t), fake, 0)
	var boxed dispatch.Chore
	r.newBox = func(c dispatch.Chore) dispatch.Dispatcher {
		boxed = c
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1")))
		return d
	}
	if out, err := r.Sweep([]string{securitySource}); err != nil || out.Filed != 1 {
		t.Fatalf("Sweep = %+v, %v, want 1 filed", out, err)
	}
	if len(fake.PostIssueCalls) != 1 || labelled(fake.PostIssueCalls[0]) {
		t.Errorf("PostIssueCalls = %+v, want one finding without ready-for-agent", fake.PostIssueCalls)
	}
	if len(boxed.PromotionClasses) != 0 {
		t.Errorf("Box was offered promotion classes %v with no budget to spend", boxed.PromotionClasses)
	}
}

// A positive budget promotes dependency-bump findings, labelled with the
// dispatch label, until the day's budget is spent -- within one sweep and,
// through the Ledger, across sweeps; findings past it are filed without it.
func TestSecuritySweepPromotesDependencyBumpFindingsUntilTheDayBudgetIsSpent(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"), securityAlert("2"), securityAlert("3"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	backend := securityBackend(t)
	r := newPromotingSecurityRunner(t, backend, fake, 1)
	var boxed dispatch.Chore
	var intents []string
	r.newBox = func(c dispatch.Chore) dispatch.Dispatcher {
		boxed = c
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(intents...))
		return d
	}

	intents = []string{
		promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"),
		promotableSecurityIntent(t, "dependency-bump", "api/package.json", "2"),
	}
	if out, err := r.Sweep([]string{securitySource}); err != nil || out.Filed != 2 {
		t.Fatalf("Sweep = %+v, %v, want 2 filed", out, err)
	}
	if want := []string{"dependency-bump"}; !slices.Equal(boxed.PromotionClasses, want) {
		t.Errorf("Box was offered promotion classes %v, want %v", boxed.PromotionClasses, want)
	}
	if len(fake.PostIssueCalls) != 2 || !labelled(fake.PostIssueCalls[0]) || labelled(fake.PostIssueCalls[1]) {
		t.Fatalf("PostIssueCalls = %+v, want the first labelled and the second not", fake.PostIssueCalls)
	}
	if !slices.Contains(fake.PostIssueCalls[0].Labels, "agent-security-finding") {
		t.Errorf("a promoted finding lost its provenance label: %q", fake.PostIssueCalls[0].Labels)
	}

	// The day's budget is spent: a later sweep files without the label.
	intents = []string{promotableSecurityIntent(t, "dependency-bump", "docs/package.json", "3")}
	if out, err := r.Sweep([]string{securitySource}); err != nil || out.Filed != 1 {
		t.Fatalf("second Sweep = %+v, %v, want 1 filed", out, err)
	}
	if len(boxed.PromotionClasses) != 0 {
		t.Errorf("Box was offered promotion classes %v after the budget was spent", boxed.PromotionClasses)
	}
	if len(fake.PostIssueCalls) != 3 || labelled(fake.PostIssueCalls[2]) {
		t.Errorf("PostIssueCalls = %+v, want the third filed without ready-for-agent", fake.PostIssueCalls)
	}
}

// A class off the allow-list is filed without the label however much budget is left.
func TestSecuritySweepNeverPromotesAClassOffTheAllowList(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r := newPromotingSecurityRunner(t, securityBackend(t), fake, 5)
	r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(promotableSecurityIntent(t, "no-patch", "web/package.json", "1")))
		return d
	}
	if _, err := r.Sweep([]string{securitySource}); err != nil {
		t.Fatal(err)
	}
	if len(fake.PostIssueCalls) != 1 || labelled(fake.PostIssueCalls[0]) {
		t.Errorf("PostIssueCalls = %+v, want one finding without ready-for-agent", fake.PostIssueCalls)
	}
}

// The in-Box reviewer's concurrence is a promotion gate of its own: an
// otherwise promotable finding it did not concur with is filed unlabelled
// even with budget to spare.
func TestSecuritySweepNeverPromotesAFindingTheReviewerDidNotConcurWith(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r := newPromotingSecurityRunner(t, securityBackend(t), fake, 5)
	r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(strings.Replace(promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"), `"concurrence":"agreed"`, `"concurrence":""`, 1)))
		return d
	}
	if out, err := r.Sweep([]string{securitySource}); err != nil || out.Filed != 1 {
		t.Fatalf("Sweep = %+v, %v, want 1 filed", out, err)
	}
	if len(fake.PostIssueCalls) != 1 || labelled(fake.PostIssueCalls[0]) {
		t.Errorf("PostIssueCalls = %+v, want one finding without ready-for-agent", fake.PostIssueCalls)
	}
}

// A promoted Security finding's note speaks the kind's own vocabulary: the
// Butler's "by the butler ... Chore's allow-list" would name a unit and an
// actor the finding never met.
func TestSecuritySweepPromotionNoteNamesTheSecurityKindAndSource(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r := newPromotingSecurityRunner(t, securityBackend(t), fake, 1)
	r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1")))
		return d
	}
	if out, err := r.Sweep([]string{securitySource}); err != nil || out.Filed != 1 {
		t.Fatalf("Sweep = %+v, %v, want 1 filed", out, err)
	}
	if len(fake.PostIssueCalls) != 1 || !labelled(fake.PostIssueCalls[0]) {
		t.Fatalf("PostIssueCalls = %+v, want one promoted finding", fake.PostIssueCalls)
	}
	body := fake.PostIssueCalls[0].Body
	for _, want := range []string{"**Auto-promoted** to `ready-for-agent` by the `security` kind", "class `dependency-bump` is on the `dependency` source's allow-list", "the in-Box reviewer agreed: `agreed`", "Filed by the `dependency` Security source."} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	for _, banned := range []string{"butler", "Butler", "Chore"} {
		if strings.Contains(body, banned) {
			t.Errorf("a promoted Security finding names %q:\n%s", banned, body)
		}
	}
}

const (
	securityFiledBody = "vulnerable in web/package.json\n\n" +
		"Filed by the `dependency` Security source. Class: `dependency-bump`.\n\n" +
		"Alerts:\n- https://forge.test/o/r/security/dependabot/1"
	securityPromotionNote = "**Auto-promoted** to `ready-for-agent` by the `security` kind: class `dependency-bump` is on the `dependency` source's allow-list, it touches 1 file(s) (host limit 3), and the in-Box reviewer agreed: `agreed`"
	securityDedupMarker   = "<!-- spindrift-dedup: dependency alert 1 filing 1 -->"
)

// sweepCriticalFinding files one promotable critical-alert finding with perDay
// promotions a day and returns the one issue it filed.
func sweepCriticalFinding(t *testing.T, perDay int) forge.PostIssueCall {
	t.Helper()
	return sweepCriticalFindingWrapped(t, perDay, nil)
}

// sweepCriticalFindingWrapped is sweepCriticalFinding with the Security hook
// wrapped by wrap when it is non-nil.
func sweepCriticalFindingWrapped(t *testing.T, perDay int, wrap func(scopeSettle) scopeSettle) forge.PostIssueCall {
	t.Helper()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(severeAlert("1", "critical"))
	r := newSeveritySecurityRunner(t, fake, perDay, "", defaultSeverityPriorities)
	r.wrapHook = wrap
	sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"))
	if len(fake.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %d, want 1", len(fake.PostIssueCalls))
	}
	return fake.PostIssueCalls[0]
}

// A filed Security finding's body is the Box's body, the Security footer, any
// promotion note, then the dedup marker; the priority label is host-derived.
func TestSecuritySweepFilesTheSecurityFooterWithAndWithoutAPromotionNote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		perDay int
		want   string
		labels []string
	}{
		{"no promotion note", 0, securityFiledBody + "\n\n" + securityDedupMarker, []string{"agent-security-finding", "chore", "agent-priority-critical"}},
		{"promotion note", 1, securityFiledBody + "\n\n" + securityPromotionNote + "\n\n" + securityDedupMarker, []string{"agent-security-finding", "chore", "ready-for-agent", "agent-priority-critical"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			call := sweepCriticalFinding(t, tc.perDay)
			if call.Body != tc.want {
				t.Errorf("body = %q, want %q", call.Body, tc.want)
			}
			if !slices.Equal(call.Labels, tc.labels) {
				t.Errorf("labels = %q, want %q", call.Labels, tc.labels)
			}
		})
	}
}

// leadlessTrailing is the Security hook with no lead and a trailer: a shape no
// production hook has, so the butler-footer fallback and the trailer's place in
// the body are reachable only through it.
type leadlessTrailing struct{ scopeSettle }

const securityTestTrailer = "Trailer from the hook."

func (leadlessTrailing) lead(settle.Finding) string    { return "" }
func (leadlessTrailing) trailer(settle.Finding) string { return securityTestTrailer }

// A hook with no lead files under the butler's footer, and its trailer follows
// any promotion note, then the dedup marker.
func TestSecuritySweepFilesAHookTrailerAfterTheButlerFooterAndAnyPromotionNote(t *testing.T) {
	t.Parallel()
	const boxBody = "vulnerable in web/package.json"
	const butlerFooterText = "Filed by the butler's `dependency` Chore. Class: `dependency-bump`. Files: `web/package.json`."
	for _, tc := range []struct {
		name   string
		perDay int
		want   string
	}{
		{"no promotion note", 0, boxBody + "\n\n" + butlerFooterText + "\n\n" + securityTestTrailer + "\n\n" + securityDedupMarker},
		{"promotion note", 1, boxBody + "\n\n" + butlerFooterText + "\n\n" + securityPromotionNote + "\n\n" + securityTestTrailer + "\n\n" + securityDedupMarker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			call := sweepCriticalFindingWrapped(t, tc.perDay, func(s scopeSettle) scopeSettle { return leadlessTrailing{s} })
			if call.Body != tc.want {
				t.Errorf("body = %q, want %q", call.Body, tc.want)
			}
		})
	}
}

// The source's lead stands in for the butler's footer rather than being
// spliced over its wording, so rewording the butler's footer neither drops the
// lead nor leaks the butler's text. Not parallel: it swaps a package var that
// every other sweep reads.
func TestSecurityFooterSurvivesAChangeToTheButlersFooterWording(t *testing.T) {
	orig := butlerFooter
	t.Cleanup(func() { butlerFooter = orig })
	butlerFooter = func(choreName string, f settle.Finding) string {
		return "Opened by the butler's reworded footer for " + choreName + "."
	}
	call := sweepCriticalFinding(t, 1)
	want := securityFiledBody + "\n\n" + securityPromotionNote + "\n\n" + securityDedupMarker
	if call.Body != want {
		t.Errorf("body = %q, want %q", call.Body, want)
	}
}
