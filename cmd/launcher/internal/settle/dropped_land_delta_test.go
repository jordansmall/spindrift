package settle

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/signalwire"
)

const droppedDeltaPR = "https://github.com/owner/repo/pull/2019"

func droppedDeltaResult(status string, passes []passmanifest.Entry) dispatch.Result {
	return dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: "2019", Landing: droppedDeltaPR, Status: status, Note: "note"},
		},
		Passes: passes,
	}
}

func droppedDeltaPasses(fallback bool, folded, delta string) []passmanifest.Entry {
	return []passmanifest.Entry{
		{Pass: 1, Kind: "implement", OutcomeFound: true},
		{Pass: 2, Kind: "review", Verdict: "APPROVE"},
		{Pass: 3, Kind: "land", OutcomeFound: true},
		{Pass: 4, Kind: "delta-review", Verdict: "BLOCK", ApprovedCommitLanded: fallback, FoldedFindings: folded, DeltaFindings: delta},
	}
}

func settleDroppedDelta(t *testing.T, fc *forge.Fake, result dispatch.Result) string {
	t.Helper()
	fc.SetIssue(forge.Issue{Number: "2019", Labels: []string{"agent-in-progress"}})
	fc.SetCheckStates(droppedDeltaPR, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/90"
	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	return captureStdout(t, func() { s.Settle(dispatch.NewFake(), "2019", 0, result) })
}

func TestSettle_DroppedLandDelta_FilesOneFollowUpOnFallback(t *testing.T) {
	folded := "- nit: rename foo to bar\n- nit: drop dead branch"
	delta := strings.Repeat("the delta adds a debug flag that leaks state; ", 60) + "```\nfence in the text\n```"
	if len([]rune(delta)) <= 1500 {
		t.Fatal("delta text must exceed the Outcome note's truncation")
	}
	fc := forge.NewFake(testDispatchLabels)
	stdout := settleDroppedDelta(t, fc, droppedDeltaResult("ready", droppedDeltaPasses(true, folded, delta)))

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly the one follow-up", fc.PostIssueCalls)
	}
	call := fc.PostIssueCalls[0]
	if len(call.Labels) < 1 || call.Labels[0] != "agent-review-finding" {
		t.Errorf("Labels = %v, want the settle's finding label first", call.Labels)
	}
	for _, want := range []string{"#2019", "agent/issue-2019", droppedDeltaPR, folded, delta, "Delta-review findings", "Non-blocking findings"} {
		if !strings.Contains(call.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, call.Body)
		}
	}
	for _, l := range call.Labels {
		if l == testDispatchLabels.Dispatchable {
			t.Errorf("Labels = %v, want no dispatch label on the follow-up", call.Labels)
		}
	}
	if !strings.Contains(call.Title, "#2019") {
		t.Errorf("Title = %q, want it to name the originating issue", call.Title)
	}
	if !strings.Contains(stdout, "filed=ok:1,failed:0,skipped:0,unusable:0") {
		t.Errorf("stdout = %q, want the follow-up in the filed tally", stdout)
	}
}

func TestSettle_DroppedLandDelta_FilesBesideLandPassIntent(t *testing.T) {
	result := droppedDeltaResult("ready", droppedDeltaPasses(true, "f", "d"))
	result.IssueIntentsFound = true
	result.IssueIntents = []string{`{"title":"land pass finding","body":"body"}`}
	fc := forge.NewFake(testDispatchLabels)
	stdout := settleDroppedDelta(t, fc, result)

	if len(fc.PostIssueCalls) != 2 || fc.PostIssueCalls[0].Title != "land pass finding" {
		t.Fatalf("PostIssueCalls = %+v, want the land pass finding then the follow-up", fc.PostIssueCalls)
	}
	if len(result.IssueIntents) != 1 {
		t.Errorf("caller's IssueIntents = %v, want it left untouched", result.IssueIntents)
	}
	if !strings.Contains(stdout, "filed=ok:2,") {
		t.Errorf("stdout = %q, want both counted in the filed tally", stdout)
	}
}

func TestSettle_DroppedLandDelta_NoFilingWithoutFallback(t *testing.T) {
	tests := []struct {
		name   string
		status string
		passes []passmanifest.Entry
	}{
		{"blocked outcome that kept the delta BLOCK", "blocked", droppedDeltaPasses(false, "", "")},
		{"blocked outcome over a fallback manifest", "blocked", droppedDeltaPasses(true, "f", "d")},
		{"delta review APPROVE", "ready", []passmanifest.Entry{
			{Pass: 1, Kind: "implement", OutcomeFound: true},
			{Pass: 2, Kind: "review", Verdict: "APPROVE"},
			{Pass: 3, Kind: "land", OutcomeFound: true},
			{Pass: 4, Kind: "delta-review", Verdict: "APPROVE"},
		}},
		{"ready the unreviewed-ready guard rejects", "ready", []passmanifest.Entry{
			{Pass: 1, Kind: "implement", OutcomeFound: true},
			{Pass: 2, Kind: "review", Verdict: "APPROVE"},
			{Pass: 3, Kind: "land"},
			{Pass: 4, Kind: "delta-review", Verdict: "BLOCK", ApprovedCommitLanded: true, FoldedFindings: "f", DeltaFindings: "d"},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fc := forge.NewFake(testDispatchLabels)
			settleDroppedDelta(t, fc, droppedDeltaResult(tc.status, tc.passes))
			if len(fc.PostIssueCalls) != 0 {
				t.Errorf("PostIssueCalls = %+v, want none", fc.PostIssueCalls)
			}
		})
	}
}

// A re-settle of the same dropped findings finds the first follow-up in the
// backlog by its findings-scoped dedup term, so it files no second copy.
func TestSettle_DroppedLandDelta_RerunDedups(t *testing.T) {
	result := droppedDeltaResult("ready", droppedDeltaPasses(true, "folded", "delta"))
	first := forge.NewFake(testDispatchLabels)
	settleDroppedDelta(t, first, result)
	if len(first.PostIssueCalls) != 1 {
		t.Fatalf("first run PostIssueCalls = %+v, want 1", first.PostIssueCalls)
	}

	second := forge.NewFake(testDispatchLabels)
	second.SetIssue(forge.Issue{Number: "91", Title: first.PostIssueCalls[0].Title, Body: first.PostIssueCalls[0].Body, Labels: first.PostIssueCalls[0].Labels})
	stdout := settleDroppedDelta(t, second, droppedDeltaResult("ready", droppedDeltaPasses(true, "folded", "delta")))
	if len(second.PostIssueCalls) != 0 {
		t.Fatalf("re-run PostIssueCalls = %+v, want none", second.PostIssueCalls)
	}
	if !strings.Contains(stdout, "skipped:1") {
		t.Errorf("stdout = %q, want the skip in the filed tally", stdout)
	}
}

func TestDroppedLandDeltaIntent_TruncatesToFitTheBodyCap(t *testing.T) {
	big := strings.Repeat("é", 40*1024) // 2 bytes a rune, so a byte cut can split one
	raw, ok := droppedLandDeltaIntent("7", "agent/issue-7", 3, "", droppedDeltaPasses(true, "small folded", big))
	if !ok {
		t.Fatal("no intent for a fallback manifest")
	}
	in, rej := parseIssueIntent(raw)
	if rej != nil {
		t.Fatalf("intent rejected: %+v", rej)
	}
	if !strings.Contains(in.Body, "small folded") {
		t.Error("the short side must keep all of its text")
	}
	if !strings.Contains(in.Body, "truncated to fit") {
		t.Error("an oversize body must say it was cut")
	}
	if len(in.Body) > signalwire.MaxBodyBytes {
		t.Errorf("body is %d bytes, want <= %d", len(in.Body), signalwire.MaxBodyBytes)
	}
}

func TestDroppedLandDeltaIntent_EmptyFindingsAndFenceEscape(t *testing.T) {
	raw, ok := droppedLandDeltaIntent("7", "agent/issue-7", 3, "", droppedDeltaPasses(true, "", "x ```` y"))
	if !ok {
		t.Fatal("no intent for a fallback manifest")
	}
	in, _ := parseIssueIntent(raw)
	if !strings.Contains(in.Body, "none recorded") {
		t.Errorf("body = %q, want an explicit none recorded", in.Body)
	}
	if !strings.Contains(in.Body, "`````\nx ```` y\n`````") {
		t.Errorf("body = %q, want a fence longer than the text's backtick run", in.Body)
	}
	if _, ok := droppedLandDeltaIntent("7", "b", 1, "", droppedDeltaPasses(false, "f", "d")); ok {
		t.Error("an intent without the fallback flag must not be produced")
	}
}

// rerunDroppedDelta settles a first run that drops "folded"/"delta", treats the
// follow-up it filed as closed, then settles a later run of the same issue that
// drops the given findings. It returns the later run's forge and its
// labelled-backlog lister.
func rerunDroppedDelta(t *testing.T, folded, delta string) (*forge.Fake, *combinedBacklogListerFilerStub) {
	t.Helper()
	first := forge.NewFake(testDispatchLabels)
	settleDroppedDelta(t, first, droppedDeltaResult("ready", droppedDeltaPasses(true, "folded", "delta")))
	if len(first.PostIssueCalls) != 1 {
		t.Fatalf("first run PostIssueCalls = %+v, want 1", first.PostIssueCalls)
	}
	prior := first.PostIssueCalls[0]

	second := forge.NewFake(testDispatchLabels)
	second.SetIssue(forge.Issue{Number: "2019", Labels: []string{"agent-in-progress"}})
	second.SetCheckStates(droppedDeltaPR, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	filer := second.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
		issues: map[forge.IssueState][]forge.Issue{
			forge.IssueClosed: {{Number: "91", Title: prior.Title, Body: prior.Body, Labels: prior.Labels}},
		},
	}
	s := newTestSettle(baseConfig(), stub, second)
	result := droppedDeltaResult("ready", droppedDeltaPasses(true, folded, delta))
	captureStdout(t, func() { s.Settle(dispatch.NewFake(), "2019", 0, result) })
	return second, stub
}

// The labelled-backlog path indexes closed finding issues too, so a follow-up
// the first run filed and a human since closed still suppresses a second copy
// of the same findings.
func TestSettle_DroppedLandDelta_RerunDedupsAgainstClosedFollowUp(t *testing.T) {
	second, stub := rerunDroppedDelta(t, "folded", "delta")
	if stub.calls == 0 {
		t.Error("the labelled backlog lister was never consulted")
	}
	if len(second.PostIssueCalls) != 0 {
		t.Errorf("re-run PostIssueCalls = %+v, want none", second.PostIssueCalls)
	}
}

// The dedup term is scoped to the dropped findings, so a later run of the same
// issue that drops a different delta files its own follow-up even after the
// first one closed.
func TestSettle_DroppedLandDelta_DifferentFindingsFileOwnFollowUp(t *testing.T) {
	second, stub := rerunDroppedDelta(t, "other folded", "other delta")
	if stub.calls == 0 {
		t.Error("the labelled backlog lister was never consulted")
	}
	if len(second.PostIssueCalls) != 1 {
		t.Errorf("re-run PostIssueCalls = %+v, want its own follow-up", second.PostIssueCalls)
	}
}

// promptfence sizes each fence from the text's longest backtick run, so long
// runs in the findings must not push the body past the cap.
func TestDroppedLandDeltaIntent_LongBacktickRunsStayUnderTheBodyCap(t *testing.T) {
	run := strings.Repeat("`", 20000)
	text := run + strings.Repeat("x", 40*1024)
	raw, ok := droppedLandDeltaIntent("7", "agent/issue-7", 3, "", droppedDeltaPasses(true, text, text))
	if !ok {
		t.Fatal("no intent for a fallback manifest")
	}
	in, rej := parseIssueIntent(raw)
	if rej != nil {
		t.Fatalf("intent rejected: %+v", rej)
	}
	if len(in.Body) > signalwire.MaxBodyBytes {
		t.Errorf("body is %d bytes, want <= %d", len(in.Body), signalwire.MaxBodyBytes)
	}
}

func TestDroppedLandDeltaIntent_HeaderNamesBranchGenerationAndLanding(t *testing.T) {
	raw, ok := droppedLandDeltaIntent("7", "agent/issue-7", 3, "https://example.test/pr/9", droppedDeltaPasses(true, "f", "d"))
	if !ok {
		t.Fatal("no intent for a fallback manifest")
	}
	in, _ := parseIssueIntent(raw)
	want := "Follow-up to #7 (branch `agent/issue-7`, generation 3, landing `https://example.test/pr/9`)."
	if !strings.HasPrefix(in.Body, want) {
		t.Errorf("body = %q, want prefix %q", in.Body, want)
	}
}
