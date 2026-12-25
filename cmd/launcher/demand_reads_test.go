package main

import (
	"bytes"
	"maps"
	"path/filepath"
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
	// blockers cost no issue read.
	research := map[string]int{
		"/tracker/listIssues?state=dispatchable": 1,
		"/tracker/listIssues?state=in-progress":  1,
		"/tracker/issue":                         1,
		"/tracker/nativeDeps":                    4,
	}
	workBase := map[string]int{
		"/tracker/listIssues?state=dispatchable": 1,
		"/tracker/listIssues?state=in-progress":  1,
		"/tracker/listIssues?state=failed":       1,
		"/tracker/labeledIssues":                 1,
		"/tracker/issue":                         12,
		"/tracker/issue?for=route":               4,
		"/tracker/foreignIssue":                  1,
		"/tracker/nativeDeps":                    7,
		"/forge/prsForBranch":                    4,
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
		if code := demandReport(x.workCtx, x.researchCtx, x.dir, includeStranded, noSandboxFailure, &out, &stderr); code != 0 {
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

	// Shared blocker #5 is fetched once per issue it blocks, not once: each
	// extra ready issue it blocks adds one issue read.
	for _, extra := range []int{1, 2} {
		t.Run("shared blocker blocks "+strconv.Itoa(extra)+" more", func(t *testing.T) {
			_, work, _ := run(t, extra, false)
			if got, want := work["/tracker/issue"], workBase["/tracker/issue"]+extra; got != want {
				t.Errorf("issue reads = %d, want %d", got, want)
			}
		})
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
		if code := demandReport(x.workCtx, x.researchCtx, x.dir, true, noSandboxFailure, &out, &stderr); code != 0 {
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
