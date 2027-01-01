package main

import (
	"bytes"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/golden"
)

// demandReadsFixture is one dependency graph over a work and a research fake,
// with the pwd holding the claim markers and locks the in-progress groups read.
type demandReadsFixture struct {
	work, research       *forge.Fake
	workCtx, researchCtx readContext
	dir                  string
}

// newDemandReadsFixture stages the graph. Work, under route team-a:
//
//	#1 #2   ready, both blocked by the shared open blocker #5 (on route)
//	#3 #4   ready candidates; #3 is also #4's blocker
//	#6      ready, blocked by #7 (open, off route)
//	#8      ready, blocked by the cross-repo acme/x#4
//	#9      ready, unblocked
//	#11 #14 in progress, marked, lock free (stranded); #11 has a PR
//	#12     in progress, marked, lock held (a live launcher), has a PR
//	#13     in progress, unmarked
//	#15     wears the recover trigger label; #16 is agent-failed
//
// Research: #31 ready and blocked by the ready #32 (a candidate that is also a
// blocker); #32 and #34 ready, both blocked by the shared open #33; #35
// ready, unblocked; #21 stranded, #22 live, #23 unmarked.
//
// extraBlocked adds that many ready on-route work issues (#100...) blocked by #5.
func newDemandReadsFixture(t *testing.T, extraBlocked int) demandReadsFixture {
	t.Helper()
	work, research := demandFakes()
	dir := tempLogDir(t)
	workLabels, researchLabels := testDispatchLabels, forge.ResearchDispatchLabels()
	const route = demandRouteLabel

	work.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: route}}
	for _, n := range []string{"1", "2", "3", "4", "6", "8", "9"} {
		work.SetIssue(forge.Issue{Number: n, Labels: []string{workLabels.Dispatchable, route}})
	}
	work.SetIssue(forge.Issue{Number: "5", Labels: []string{route}})
	work.SetIssue(forge.Issue{Number: "7"})
	work.NativeDeps = map[string][]string{
		"1": {"5"}, "2": {"5"}, "4": {"3"}, "6": {"7"}, "8": {"acme/x#4"},
	}
	work.Foreign = map[string]forge.Issue{"acme/x#4": {Number: "4", State: forge.IssueOpen}}
	for i := range extraBlocked {
		n := strconv.Itoa(100 + i)
		work.SetIssue(forge.Issue{Number: n, Labels: []string{workLabels.Dispatchable, route}})
		work.NativeDeps[n] = []string{"5"}
	}

	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.OverlapGate = "defer"
	inProgress := []string{workLabels.InProgress, route}
	work.SetIssue(forge.Issue{Number: "11", Labels: inProgress, Body: "## Touches\n- cmd/a.go\n"})
	work.SetIssue(forge.Issue{Number: "12", Labels: inProgress})
	work.SetIssue(forge.Issue{Number: "13", Labels: inProgress})
	work.SetIssue(forge.Issue{Number: "14", Labels: inProgress})
	for _, n := range []string{"11", "12"} {
		url := "https://example.test/pr/" + n
		work.SetPR(forge.AgentBranchName(c.BranchPrefix, n), forge.PR{URL: url})
		work.SetPRFiles(url, []string{"cmd/" + n + ".go"})
	}
	work.SetIssue(forge.Issue{Number: "15", Labels: []string{recoverTriggerLabel()}})
	work.SetIssue(forge.Issue{Number: "16", Labels: []string{workLabels.Failed}})

	research.SetIssue(forge.Issue{Number: "31", Labels: []string{researchLabels.Dispatchable}})
	research.SetIssue(forge.Issue{Number: "32", Labels: []string{researchLabels.Dispatchable}})
	research.SetIssue(forge.Issue{Number: "33"})
	research.SetIssue(forge.Issue{Number: "34", Labels: []string{researchLabels.Dispatchable}})
	research.SetIssue(forge.Issue{Number: "35", Labels: []string{researchLabels.Dispatchable}})
	research.NativeDeps = map[string][]string{"31": {"32"}, "32": {"33"}, "34": {"33"}}
	for _, n := range []string{"21", "22", "23"} {
		research.SetIssue(forge.Issue{Number: n, Labels: []string{researchLabels.InProgress}})
	}

	for _, n := range []string{"11", "12", "14", "21", "22"} {
		writeClaimMarkerFile(t, dir, n)
	}
	for _, n := range []string{"12", "22"} {
		release, err := dispatch.ClaimIssue(dir, n)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
	}

	tracker := work.AsLabeledBacklogListed()
	return demandReadsFixture{
		work: work, research: research, dir: dir,
		workCtx:     readContext{config: c, issueTracker: tracker, codeForge: work, capabilities: capsFor(tracker, work)},
		researchCtx: readContext{config: applyDispatchKind(baseConfig(), dispatchkind.Research), issueTracker: research, codeForge: research, capabilities: capsFor(research, research)},
	}
}

// The in-progress list is read once per kind per run. The golden Demand record
// must not change when the counts do.
func TestDemandReportReadsFixtureGraph(t *testing.T) {
	// Research is advise-only: it gates on no blocker, so its shared and chained
	// blockers cost no issue read: issue 1 is the unblocked candidate #35, and
	// nativeDeps 4 the candidates #31 #32 #34 #35.
	research := map[string]int{
		"/tracker/listIssues?state=dispatchable": 1,
		"/tracker/listIssues?state=in-progress":  1,
		"/tracker/issue":                         1,
		"/tracker/nativeDeps":                    4,
	}
	// A run reads each distinct object once, so each count below is the number
	// of distinct objects of that kind:
	//   issue 8: the unblocked candidates #9 and #3, the held blockers #5 and
	//     #7, and the in-progress #11-#14 (overlap Touches); #3 is also #4's
	//     blocker and still one read
	//   route 3, prsForBranch 3: the distinct same-tracker blockers #5, #3, #7
	//   foreignIssue 1: the cross-repo blocker acme/x#4
	//   nativeDeps 7: the candidates #1 #2 #3 #4 #6 #8 #9
	//   prsForBranch?open=1 4, files 2: the in-progress #11-#14 and the PRs of
	//     #11 and #12; read once per distinct issue, so not memoized
	// and each list is read once.
	workBase := map[string]int{
		"/tracker/listIssues?state=dispatchable": 1,
		"/tracker/listIssues?state=in-progress":  1,
		"/tracker/listIssues?state=failed":       1,
		"/tracker/labeledIssues":                 1,
		"/tracker/issue":                         8,
		"/tracker/issue?for=route":               3,
		"/tracker/foreignIssue":                  1,
		"/tracker/nativeDeps":                    7,
		"/forge/prsForBranch":                    3,
		"/forge/prsForBranch?open=1":             4,
		"/forge/files":                           2,
	}
	run := func(t *testing.T, extraBlocked int, includeStranded bool) (stdout []byte, work, research map[string]int) {
		t.Helper()
		x := newDemandReadsFixture(t, extraBlocked)
		workReads, stopWork := x.work.CountReads()
		defer stopWork()
		researchReads, stopResearch := x.research.CountReads()
		defer stopResearch()

		var out, stderr bytes.Buffer
		if code := demandReport(x.workCtx, x.researchCtx, x.dir, includeStranded, noSecurity, noSandboxFailure, &out, &stderr); code != 0 {
			t.Fatalf("code = %d; stderr = %q", code, stderr.String())
		}
		return out.Bytes(), workReads(), researchReads()
	}

	for _, tc := range []struct {
		name            string
		includeStranded bool
		golden          string
	}{
		{name: "without stranded", golden: "demand-reads.json"},
		{name: "with stranded", includeStranded: true, golden: "demand-reads-stranded.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, work, gotResearch := run(t, 0, tc.includeStranded)
			decodeOneRecord(t, string(stdout))
			goldenPath := filepath.Join("testdata", "golden", tc.golden)
			if err := golden.CompareOrUpdateJSON(goldenPath, stdout, golden.Update()); err != nil {
				t.Error(err)
			}
			if !maps.Equal(work, workBase) {
				t.Errorf("work reads = %#v, want %#v", work, workBase)
			}
			if !maps.Equal(gotResearch, research) {
				t.Errorf("research reads = %#v, want %#v", gotResearch, research)
			}
		})
	}

	// Shared blocker #5 is read once however many issues it blocks: an extra
	// ready issue it blocks adds a candidate's dependency read and nothing else.
	for _, extra := range []int{1, 2} {
		t.Run("shared blocker blocks "+strconv.Itoa(extra)+" more", func(t *testing.T) {
			_, work, _ := run(t, extra, false)
			want := maps.Clone(workBase)
			want["/tracker/nativeDeps"] += extra
			if !maps.Equal(work, want) {
				t.Errorf("work reads = %#v, want %#v", work, want)
			}
		})
	}
}

// spyBranches records the branch of every PRForBranch lookup.
type spyBranches struct {
	*forge.Fake
	branches *[]string
}

func (s spyBranches) PRForBranch(branch string) (string, bool, error) {
	*s.branches = append(*s.branches, branch)
	return s.Fake.PRForBranch(branch)
}

// Each distinct object is read once, not just in total: #3 is both a ready
// candidate and #4's blocker, #5 blocks #1 and #2.
func TestDemandReportReadsEachObjectOnce(t *testing.T) {
	x := newDemandReadsFixture(t, 0)
	var branches []string
	x.workCtx.codeForge = spyBranches{x.work, &branches}
	x.workCtx.capabilities = capsFor(x.workCtx.issueTracker, x.workCtx.codeForge)

	var out, stderr bytes.Buffer
	if code := demandReport(x.workCtx, x.researchCtx, x.dir, false, noSecurity, noSandboxFailure, &out, &stderr); code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	for _, tc := range []struct {
		name      string
		got, want []string
	}{
		{"issue", x.work.IssueCalls, []string{"11", "12", "13", "14", "3", "5", "7", "9"}},
		{"nativeDeps", x.work.NativeDepsCalls, []string{"1", "2", "3", "4", "6", "8", "9"}},
		{"PRForBranch", branches, []string{"3", "5", "7"}},
	} {
		if got := slices.Sorted(slices.Values(tc.got)); !slices.Equal(got, tc.want) {
			t.Errorf("%s reads of %v, want each of %v once", tc.name, got, tc.want)
		}
	}
}

// failOnceIssue fails the first read of one issue with err and reads normally
// after, counting the reads of that issue it saw.
type failOnceIssue struct {
	forge.IssueTracker
	num   string
	err   error
	reads int
}

func (f *failOnceIssue) Unwrap() forge.IssueTracker { return f.IssueTracker }

func (f *failOnceIssue) Issue(num string) (forge.Issue, error) {
	if num == f.num {
		f.reads++
		if f.reads == 1 {
			return forge.Issue{}, f.err
		}
	}
	return f.IssueTracker.Issue(num)
}

// A failed read of the shared blocker #5 is not kept: the next issue it blocks
// reads it again and gets the normal on-route hold, and the record is the one
// the same reads give with no memo.
func TestDemandReportDoesNotReuseAFailedRead(t *testing.T) {
	failing := func(t *testing.T) (demandReadsFixture, *failOnceIssue) {
		x := newDemandReadsFixture(t, 0)
		f := &failOnceIssue{IssueTracker: x.workCtx.issueTracker, num: "5", err: errors.New("tracker unavailable")}
		x.workCtx.issueTracker = f
		x.workCtx.capabilities = capsFor(f, x.workCtx.codeForge)
		return x, f
	}

	plain, _ := failing(t)
	want, err := workDemand(plain.workCtx)
	if err != nil {
		t.Fatal(err)
	}

	x, f := failing(t)
	var out, stderr bytes.Buffer
	if code := demandReport(x.workCtx, x.researchCtx, x.dir, false, noSecurity, noSandboxFailure, &out, &stderr); code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	got := decodeOneRecord(t, out.String()).Kinds.Work
	if got.Ready != want.Ready || got.HeldOnRoute != want.HeldOnRoute {
		t.Errorf("ready, held on route = %d, %d; want %d, %d as with no memo", got.Ready, got.HeldOnRoute, want.Ready, want.HeldOnRoute)
	}
	var held []demandHeld
	for _, h := range got.Held {
		held = append(held, demandHeld{Issue: h.Issue, Blocker: h.Blocker, State: h.State, Error: h.Error})
	}
	if !slices.Equal(held, want.Held) {
		t.Errorf("held = %+v, want %+v as with no memo", held, want.Held)
	}
	unreadable := 0
	for _, h := range held {
		if h.Blocker == "5" && h.State == heldUnreadable {
			unreadable++
		}
	}
	if unreadable != 1 {
		t.Errorf("unreadable holds on #5 = %d, want 1: the first reader only", unreadable)
	}
	if f.reads != 2 {
		t.Errorf("reads of #5 = %d, want 2: the failed one, then one that stuck", f.reads)
	}
}

// A cross-repo blocker shared by two candidates is read once and holds both the
// way it holds one.
func TestDemandReportReadsASharedCrossRepoBlockerOnce(t *testing.T) {
	x := newDemandReadsFixture(t, 0)
	x.work.SetIssue(forge.Issue{Number: "17", Labels: []string{testDispatchLabels.Dispatchable, demandRouteLabel}})
	x.work.NativeDeps["17"] = []string{"acme/x#4"}
	reads, stop := x.work.CountReads()
	defer stop()

	var out, stderr bytes.Buffer
	if code := demandReport(x.workCtx, x.researchCtx, x.dir, false, noSecurity, noSandboxFailure, &out, &stderr); code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	if got := reads()["/tracker/foreignIssue"]; got != 1 {
		t.Errorf("foreignIssue reads = %d, want 1", got)
	}
	w := decodeOneRecord(t, out.String()).Kinds.Work
	held := map[string]string{}
	for _, h := range w.Held {
		if h.Blocker == "acme/x#4" {
			held[h.Issue] = h.State
		}
	}
	if want := map[string]string{"8": heldOpen, "17": heldOpen}; !maps.Equal(held, want) {
		t.Errorf("holds on acme/x#4 = %v, want %v", held, want)
	}
	if w.HeldOnRoute != 3 {
		t.Errorf("held on route = %d, want 3: the cross-repo holds are not on-route holds", w.HeldOnRoute)
	}
}

// A pull-request blocker shared by two candidates costs one refused issue read
// and one pull-request read however many issues it blocks: the first candidate
// reads #77 as an issue, then as a pull request, and the second is answered
// from what that proved. Both are held as on any open-PR blocker.
func TestDemandReportReadsASharedPRBlockerOnce(t *testing.T) {
	x := newDemandReadsFixture(t, 0)
	for _, n := range []string{"17", "18"} {
		x.work.SetIssue(forge.Issue{Number: n, Labels: []string{testDispatchLabels.Dispatchable, demandRouteLabel}})
		x.work.NativeDeps[n] = []string{"77"}
	}
	x.work.PullRequests = map[string]forge.PRState{"77": forge.PROpen}
	reads, stop := x.work.CountReads()
	defer stop()

	var out, stderr bytes.Buffer
	if code := demandReport(x.workCtx, x.researchCtx, x.dir, false, noSecurity, noSandboxFailure, &out, &stderr); code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	if got := reads()["/tracker/pullRequest"]; got != 1 {
		t.Errorf("pullRequest reads = %d, want 1", got)
	}
	if got := countOf(x.work.IssueCalls, "77"); got != 1 {
		t.Errorf("issue reads of #77 = %d, want 1: the refused read before it was known a pull request", got)
	}
	held := map[string]string{}
	for _, h := range decodeOneRecord(t, out.String()).Kinds.Work.Held {
		if h.Blocker == "77" {
			held[h.Issue] = h.State
		}
	}
	if want := map[string]string{"17": heldOpen, "18": heldOpen}; !maps.Equal(held, want) {
		t.Errorf("holds on #77 = %v, want %v", held, want)
	}
}

// A run builds its own memo: a second Demand run over the same Connectors reads
// the in-progress list again, so one run's answer never stands in for the next.
func TestDemandReportMemoDoesNotOutliveARun(t *testing.T) {
	x := newDemandReadsFixture(t, 0)
	workReads, stopWork := x.work.CountReads()
	defer stopWork()
	researchReads, stopResearch := x.research.CountReads()
	defer stopResearch()

	var records [2][]byte
	for i := range records {
		var out, stderr bytes.Buffer
		if code := demandReport(x.workCtx, x.researchCtx, x.dir, true, noSecurity, noSandboxFailure, &out, &stderr); code != 0 {
			t.Fatalf("run %d: code = %d; stderr = %q", i, code, stderr.String())
		}
		records[i] = out.Bytes()
	}
	if !bytes.Equal(records[0], records[1]) {
		t.Errorf("records differ across runs:\n%s\n%s", records[0], records[1])
	}
	const key = "/tracker/listIssues?state=in-progress"
	if got := workReads()[key]; got != 2 {
		t.Errorf("work in-progress reads over two runs = %d, want 2", got)
	}
	if got := researchReads()[key]; got != 2 {
		t.Errorf("research in-progress reads over two runs = %d, want 2", got)
	}
}

func countOf(xs []string, want string) (n int) {
	for _, x := range xs {
		if x == want {
			n++
		}
	}
	return n
}
