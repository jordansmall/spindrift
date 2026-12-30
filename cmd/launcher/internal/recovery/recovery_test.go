package recovery_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/seambundle"
	"spindrift.dev/launcher/internal/settle"
)

const (
	trigger = "agent-recover-trigger"
	prefix  = "agent/issue-"
	maxTry  = 3
	unit    = time.Minute
)

var labels = forge.DispatchLabels{
	Dispatchable: "ready-for-agent",
	InProgress:   "agent-in-progress",
	Complete:     "agent-complete",
	Failed:       "agent-failed",
}

type fixture struct {
	t   *testing.T
	pwd string
	fc  *forge.Fake
	cfg recovery.Config
	w   recovery.World
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pwd := t.TempDir()
	if err := os.MkdirAll(dispatch.HostLogDirFor(pwd), 0o755); err != nil {
		t.Fatal(err)
	}
	fc := forge.NewFake(labels)
	cf := fc.AsGithub()
	row, ok := backend.ByName("github")
	if !ok {
		t.Fatal("backend row github not found")
	}
	caps := forge.ResolveCapabilities(cf, fc, row, row)
	s := settle.New(settle.Config{
		Capabilities: caps,
		BranchPrefix: prefix,
		OutboxDir:    func(num string) string { return dispatch.OutboxDirFor(pwd, num) },
	}, fc, cf)
	return &fixture{
		t: t, pwd: pwd, fc: fc,
		cfg: recovery.Config{
			BranchPrefix: prefix, TriggerLabel: trigger,
			FailedLabel: labels.Failed, InProgressLabel: labels.InProgress, DispatchLabel: labels.Dispatchable,
			MaxAttempts: maxTry, BackoffUnit: unit, PRAttempts: 1, IncludeStranded: true,
		},
		w: recovery.World{
			Pwd: pwd, Tracker: fc, CodeForge: cf, Settle: s,
			Labeled: fc.AsLabeledBacklogListed().(forge.LabeledBacklogLister),
		},
	}
}

func (x *fixture) must(err error) {
	x.t.Helper()
	if err != nil {
		x.t.Fatal(err)
	}
}

func (x *fixture) addLabeled(num string) {
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{trigger}})
}

func (x *fixture) addStranded(num string, claimed time.Time) {
	x.addStrandedMarker(num, fmt.Sprintf(`{"kind":"work","claim_time":%q}`, claimed.Format(time.RFC3339Nano)))
}

// addStrandedNoClaimTime is addStranded for a marker that records no claim time.
func (x *fixture) addStrandedNoClaimTime(num string) {
	x.addStrandedMarker(num, `{"kind":"work"}`)
}

func (x *fixture) addStrandedMarker(num, marker string) {
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{labels.InProgress}})
	x.must(os.WriteFile(filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-"+num+".claim"), []byte(marker), 0o644))
}

// addFailed seeds an agent-failed issue with a bundle and a ready self-report.
func (x *fixture) addFailed(num string) {
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{labels.Failed}})
	outbox := dispatch.OutboxDirFor(x.pwd, num)
	x.must(os.MkdirAll(outbox, 0o755))
	x.must(os.WriteFile(filepath.Join(outbox, seambundle.FileName), []byte("bundle"), 0o644))
	logs := dispatch.HostLogDirFor(x.pwd)
	x.must(os.WriteFile(filepath.Join(logs, "issue-"+num+".run-lineage"), nil, 0o644))
	report := "SPINDRIFT_OUTCOME: issue=" + num + " landing=" + prefix + num + " status=ready\n"
	x.must(os.WriteFile(filepath.Join(logs, "issue-"+num+".log"), []byte(report), 0o644))
}

// attempts writes num's attempt record for its current bundle.
func (x *fixture) attempts(num string, count int, last time.Time, gaveUp bool) {
	id, err := record.BundleID(x.pwd, num)
	x.must(err)
	rec := record.LoadAttempt(x.pwd, num, id)
	rec.Count, rec.Last, rec.GaveUp = count, last, gaveUp
	x.must(rec.Save())
}

func (x *fixture) plans() []recovery.Plan {
	x.t.Helper()
	var out []recovery.Plan
	for p, err := range recovery.Plans(x.cfg, x.w) {
		if err != nil {
			x.t.Fatalf("Plans: %v", err)
		}
		out = append(out, p)
	}
	return out
}

func (x *fixture) planFor(num string) recovery.Plan {
	x.t.Helper()
	for _, p := range x.plans() {
		if p.Num == num {
			return p
		}
	}
	x.t.Fatalf("no plan for #%s in %v", num, x.plans())
	return recovery.Plan{}
}

func nums(ps []recovery.Plan) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Num)
	}
	return out
}

func TestPlans_LabeledIssueIsTakenWhileItsLockIsFree(t *testing.T) {
	x := newFixture(t)
	x.addLabeled("7")

	p := x.planFor("7")

	if p.Source != recovery.Labeled || p.Verdict != recovery.Take {
		t.Errorf("plan = %+v, want a Labeled Take", p)
	}
}

func TestPlans_HeldLockIsLockHeldAndLeavesStrandedOut(t *testing.T) {
	x := newFixture(t)
	x.addLabeled("7")
	x.addFailed("8")
	x.addStranded("9", time.Now())
	for _, n := range []string{"7", "8", "9"} {
		release, err := dispatch.ClaimIssue(x.pwd, n)
		x.must(err)
		defer release()
	}

	for _, n := range []string{"7", "8"} {
		p := x.planFor(n)
		if p.Verdict != recovery.LockHeld {
			t.Errorf("#%s verdict = %v, want %v", n, p.Verdict, recovery.LockHeld)
		}
		if !reflect.DeepEqual(p.Evidence, recovery.Evidence{}) {
			t.Errorf("#%s evidence = %+v, want none: a held lock returns before any read", n, p.Evidence)
		}
	}
	if got := nums(x.plans()); slices.Contains(got, "9") {
		t.Errorf("plans = %v, want the stranded #9 left out while its lock is held", got)
	}
}

// requireSelfReport fails unless p carries num's ready self-report, as
// addFailed seeds it.
func requireSelfReport(t *testing.T, p recovery.Plan, num string) {
	t.Helper()
	r := p.Evidence.Resolved
	if !r.SelfReportFound || !r.SelfReport.Parsed || r.SelfReport.Status != "ready" ||
		!strings.Contains(r.SelfReport.Raw, "issue="+num+" ") {
		t.Errorf("#%s Evidence.Resolved = %+v, want the ready self-report", num, r)
	}
}

func TestPlans_FailedIssueWithARelayableBundleIsTaken(t *testing.T) {
	x := newFixture(t)
	x.addFailed("42")
	id, err := record.BundleID(x.pwd, "42")
	x.must(err)

	p := x.planFor("42")

	if p.Source != recovery.Failed || p.Verdict != recovery.Take || p.Evidence.BundleID != id {
		t.Errorf("plan = %+v, want a Failed Take on bundle %s", p, id)
	}
	requireSelfReport(t, p, "42")
}

func TestPlans_FailedIssueWithOpenPRCarriesItsURL(t *testing.T) {
	x := newFixture(t)
	x.addFailed("42")
	x.fc.SetPR(forge.AgentBranchName(prefix, "42"), forge.PR{URL: "https://example.test/pull/9"})

	p := x.planFor("42")

	if p.Verdict != recovery.OpenPR || p.Evidence.OpenPRURL != "https://example.test/pull/9" {
		t.Errorf("plan = %+v, want OpenPR with the PR's URL", p)
	}
}

func TestPlans_UnreviewedReadyIsDeclinedAsUnreviewed(t *testing.T) {
	x := newFixture(t)
	x.addFailed("42")
	passmanifest.Write(filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName),
		[]passmanifest.Entry{
			{Pass: 1, Kind: "implement", OutcomeFound: true},
			{Pass: 2, Kind: "review"},
		})

	p := x.planFor("42")
	if p.Verdict != recovery.Unreviewed {
		t.Errorf("verdict = %v, want %v", p.Verdict, recovery.Unreviewed)
	}
	requireSelfReport(t, p, "42")
}

func TestPlans_ReadyAfterALandPassIsStillTaken(t *testing.T) {
	x := newFixture(t)
	x.addFailed("42")
	passmanifest.Write(filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName),
		[]passmanifest.Entry{
			{Pass: 1, Kind: "implement", OutcomeFound: true},
			{Pass: 2, Kind: "review"},
			{Pass: 3, Kind: "land", OutcomeFound: true},
		})

	if p := x.planFor("42"); p.Verdict != recovery.Take {
		t.Errorf("verdict = %v, want %v", p.Verdict, recovery.Take)
	}
}

func TestPlans_NoBundleOrNoSuccessReportIsNothingToRecover(t *testing.T) {
	x := newFixture(t)
	x.addFailed("1")
	x.must(os.Remove(filepath.Join(dispatch.OutboxDirFor(x.pwd, "1"), seambundle.FileName)))
	x.addFailed("2")
	x.must(os.Remove(filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-2.log")))
	x.addFailed("3")
	x.must(os.WriteFile(filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-3.log"),
		[]byte("SPINDRIFT_OUTCOME: issue=3 landing=none status=blocked\n"), 0o644))

	for _, n := range []string{"1", "2", "3"} {
		if p := x.planFor(n); p.Verdict != recovery.NothingToRecover {
			t.Errorf("#%s verdict = %v, want %v", n, p.Verdict, recovery.NothingToRecover)
		}
	}
	requireSelfReport(t, x.planFor("1"), "1")
}

func TestPlans_AttemptRecordDecidesBackoffAndGiveUp(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		count  int
		last   time.Time
		gaveUp bool
		want   recovery.Verdict
	}{
		{"backing off after a recent failure", 1, now, false, recovery.BackingOff},
		{"due again once the wait has passed", 1, now.Add(-time.Hour), false, recovery.Take},
		{"exhausted with the give-up unposted", maxTry, now, false, recovery.GiveUpPending},
		{"exhausted with the give-up posted", maxTry, now, true, recovery.GaveUp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newFixture(t)
			x.addFailed("42")
			x.attempts("42", tc.count, tc.last, tc.gaveUp)

			p := x.planFor("42")

			if p.Verdict != tc.want {
				t.Errorf("verdict = %v, want %v", p.Verdict, tc.want)
			}
			requireSelfReport(t, p, "42")
			if p.Evidence.Attempt.Count != tc.count {
				t.Errorf("Evidence.Attempt.Count = %d, want %d", p.Evidence.Attempt.Count, tc.count)
			}
			if p.Evidence.Attempt.GaveUp != tc.gaveUp {
				t.Errorf("Evidence.Attempt.GaveUp = %v, want %v", p.Evidence.Attempt.GaveUp, tc.gaveUp)
			}
		})
	}
}

func TestPlans_StrandedOldestClaimFirstAndBackingOffReleaseLeftOut(t *testing.T) {
	x := newFixture(t)
	now := time.Now()
	x.addStranded("3", now.Add(-time.Hour))
	x.addStranded("1", now.Add(-3*time.Hour))
	x.addStranded("2", now.Add(-2*time.Hour))
	x.addStranded("4", now.Add(-4*time.Hour))
	rel := record.LoadRelease(x.pwd, "4")
	rel.Count, rel.Last = 1, now
	x.must(rel.Save())

	got := x.plans()

	if want := []string{"1", "2", "3"}; !slices.Equal(nums(got), want) {
		t.Fatalf("plans = %v, want %v (#4 is still backing off a release)", nums(got), want)
	}
	for _, p := range got {
		if p.Source != recovery.Stranded || p.Verdict != recovery.Take {
			t.Errorf("plan = %+v, want a Stranded Take", p)
		}
	}
}

// The fake lists issues by ascending number, so #3 and #4 tie on claim time in
// tracker order 3, 4: the tie keeps that order, as a stable sort guarantees.
func TestPlans_StrandedNoClaimTimeFirstTrackerOrderBreaksTies(t *testing.T) {
	x := newFixture(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	x.addStrandedNoClaimTime("1")
	x.addStranded("2", base.Add(time.Hour))
	x.addStranded("3", base)
	x.addStranded("4", base)

	got := x.plans()

	if want := []string{"1", "3", "4", "2"}; !slices.Equal(nums(got), want) {
		t.Fatalf("plans = %v, want %v (no claim time first, ties in tracker order)", nums(got), want)
	}
	for _, p := range got {
		if p.Source != recovery.Stranded || p.Verdict != recovery.Take {
			t.Errorf("plan = %+v, want a Stranded Take", p)
		}
	}
}

func TestPlans_StrandedIssueNeedsAMarkerAFreeLockAndTheFlag(t *testing.T) {
	x := newFixture(t)
	x.addStranded("1", time.Now())
	x.fc.SetIssue(forge.Issue{Number: "2", Labels: []string{labels.InProgress}}) // no marker
	x.addStranded("3", time.Now())
	release, err := dispatch.ClaimIssue(x.pwd, "3")
	x.must(err)
	defer release()

	if got, want := nums(x.plans()), []string{"1"}; !slices.Equal(got, want) {
		t.Errorf("plans = %v, want %v", got, want)
	}

	x.cfg.IncludeStranded = false
	if got := nums(x.plans()); len(got) != 0 {
		t.Errorf("without IncludeStranded plans = %v, want none", got)
	}
}

func TestPlans_SourcesComeInRecoversOrderOldestLabeledFirst(t *testing.T) {
	x := newFixture(t)
	x.addFailed("30")
	x.addStranded("20", time.Now())
	x.addLabeled("12")
	x.addLabeled("10")

	got := x.plans()

	if want := []string{"10", "12", "20", "30"}; !slices.Equal(nums(got), want) {
		t.Errorf("order = %v, want %v", nums(got), want)
	}
	wantSrc := []recovery.Source{recovery.Labeled, recovery.Labeled, recovery.Stranded, recovery.Failed}
	for i, p := range got {
		if p.Source != wantSrc[i] {
			t.Errorf("#%s source = %v, want %v", p.Num, p.Source, wantSrc[i])
		}
	}
}

func TestPlans_AnIssueIsPlannedOnceUnderTheFirstSourceNamingIt(t *testing.T) {
	x := newFixture(t)
	x.addFailed("5")
	x.fc.SetIssue(forge.Issue{Number: "5", Labels: []string{trigger, labels.Failed}})

	got := x.plans()

	if len(got) != 1 || got[0].Source != recovery.Labeled {
		t.Errorf("plans = %+v, want one Labeled plan for #5", got)
	}
}

func TestPlans_AStrandedIssueAlsoLabeledIsPlannedOnceAsLabeled(t *testing.T) {
	x := newFixture(t)
	x.addStranded("5", time.Now())
	x.fc.SetIssue(forge.Issue{Number: "5", Labels: []string{trigger, labels.InProgress}})

	got := x.plans()

	if len(got) != 1 || got[0].Source != recovery.Labeled {
		t.Errorf("plans = %+v, want one Labeled plan for #5", got)
	}
}

func TestPlans_OnlyTheConfiguredTriggerLabelNamesALabeledIssue(t *testing.T) {
	x := newFixture(t)
	x.fc.SetIssue(forge.Issue{Number: "1", Labels: []string{"some-other-trigger"}})
	x.addLabeled("2")

	if got, want := nums(x.plans()), []string{"2"}; !slices.Equal(got, want) {
		t.Errorf("plans = %v, want %v", got, want)
	}
}

func TestPlans_AFailedPRLookupIsYieldedAsAnError(t *testing.T) {
	x := newFixture(t)
	x.addFailed("1")
	x.fc.OpenPRForBranchErr = fmt.Errorf("forge: boom")

	var errs int
	for _, err := range recovery.Plans(x.cfg, x.w) {
		if err != nil {
			errs++
		}
	}

	if errs != 1 {
		t.Errorf("errors = %d, want the PR lookup failure yielded once", errs)
	}
}

func TestPlans_StopsReadingSourcesOnceTheCallerStops(t *testing.T) {
	x := newFixture(t)
	x.addLabeled("7")
	x.addFailed("8")

	for p, err := range recovery.Plans(x.cfg, x.w) {
		if err != nil || p.Num != "7" {
			t.Fatalf("first plan = %+v, %v, want #7", p, err)
		}
		break
	}

	if len(x.fc.ListIssuesCalls) != 0 {
		t.Errorf("ListIssues calls = %v, want none: the agent-failed source was never reached", x.fc.ListIssuesCalls)
	}
}

func TestPlans_ATrackerErrorIsYieldedOnceAndEndsThePlan(t *testing.T) {
	x := newFixture(t)
	x.addLabeled("7")
	x.fc.ListIssuesErr = fmt.Errorf("tracker down")

	var plans, errs int
	for _, err := range recovery.Plans(x.cfg, x.w) {
		if err != nil {
			errs++
			continue
		}
		plans++
	}

	if plans != 1 || errs != 1 {
		t.Errorf("plans = %d, errors = %d, want the labeled plan then one error", plans, errs)
	}
}

func TestPlans_LeavesLabelsCommentsAndRecordsUntouched(t *testing.T) {
	x := newFixture(t)
	now := time.Now()
	x.addLabeled("1")
	x.addStranded("2", now)
	x.addFailed("3")
	x.attempts("3", maxTry, now, false) // give-up pending
	x.addFailed("4")
	x.attempts("4", 1, now, false) // backing off
	x.addFailed("5")
	x.fc.SetPR(forge.AgentBranchName(prefix, "5"), forge.PR{URL: "https://example.test/pull/5"})
	rel := record.LoadRelease(x.pwd, "2")
	rel.Count, rel.Last = 1, now.Add(-time.Hour)
	x.must(rel.Save())
	before := x.snapshot()

	x.plans()

	if after := x.snapshot(); !reflect.DeepEqual(before, after) {
		t.Errorf("planning changed state:\nbefore %+v\nafter  %+v", before, after)
	}
}

type snapshot struct {
	Transitions []forge.TransitionStateCall
	Comments    []forge.CommentCall
	Labels      map[string][]string
	Records     map[string]string
	Files       map[string]string // every file under pwd but the claim locks
}

func (x *fixture) snapshot() snapshot {
	s := snapshot{
		Transitions: slices.Clone(x.fc.TransitionStateCalls),
		Comments:    slices.Clone(x.fc.CommentCalls),
		Labels:      map[string][]string{},
		Records:     map[string]string{},
		Files:       map[string]string{},
	}
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		iss, err := x.fc.Issue(n)
		x.must(err)
		s.Labels[n] = slices.Clone(iss.Labels)
		for _, path := range []string{record.AttemptPath(x.pwd, n), record.ReleasePath(x.pwd, n)} {
			if b, err := os.ReadFile(path); err == nil {
				s.Records[path] = string(b)
			}
		}
	}
	x.must(filepath.WalkDir(x.pwd, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".lock") {
			return err
		}
		b, err := os.ReadFile(path)
		s.Files[path] = string(b)
		return err
	}))
	return s
}

func TestAttemptVerdict(t *testing.T) {
	now := time.Now()
	unit := time.Minute
	for name, tc := range map[string]struct {
		rec  record.Record
		want recovery.Verdict
	}{
		"gave up":            {record.Record{Count: 3, Last: now.Add(-time.Hour), GaveUp: true}, recovery.GaveUp},
		"backing off":        {record.Record{Count: 1, Last: now}, recovery.BackingOff},
		"exhausted unposted": {record.Record{Count: maxTry, Last: now}, recovery.GiveUpPending},
		"due":                {record.Record{Count: 1, Last: now.Add(-time.Hour)}, recovery.Take},
	} {
		t.Run(name, func(t *testing.T) {
			if got := recovery.AttemptVerdict(tc.rec, now, maxTry, unit); got != tc.want {
				t.Errorf("verdict = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClassifyInProgress_SplitsByMarkerAndLockInOrder(t *testing.T) {
	x := newFixture(t)
	x.addStranded("1", time.Now())
	x.fc.SetIssue(forge.Issue{Number: "2", Labels: []string{labels.InProgress}}) // no marker
	x.addStranded("3", time.Now())
	release, err := dispatch.ClaimIssue(x.pwd, "3")
	x.must(err)
	defer release()
	x.addStranded("4", time.Now())

	issues := []forge.Issue{{Number: "1"}, {Number: "2"}, {Number: "3"}, {Number: "4"}}
	got, err := recovery.ClassifyInProgress(x.pwd, issues)
	x.must(err)

	want := recovery.InProgressGroups{Unmarked: []string{"2"}, MarkedLocked: []string{"3"}, MarkedFree: []string{"1", "4"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %+v, want %+v", got, want)
	}
}

func TestClassifyInProgress_NoIssuesGivesEmptyNonNilGroups(t *testing.T) {
	got, err := recovery.ClassifyInProgress(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Unmarked == nil || got.MarkedLocked == nil || got.MarkedFree == nil {
		t.Errorf("groups = %+v, want non-nil empty slices", got)
	}
}
