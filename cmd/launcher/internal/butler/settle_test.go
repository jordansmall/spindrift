package butler

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/testutil"
	"spindrift.dev/launcher/internal/usage"
)

// claimButlerChore reads chore's current tip and appends a Claimed state on
// top of it, the same handoff a real run's claim step performs before it
// ever dispatches a Box.
func claimButlerChore(t *testing.T, backend ledger.Backend, choreName string, start time.Time) ledger.Tip {
	t.Helper()
	tip, err := backend.Read(choreName)
	if err != nil {
		t.Fatalf("Read(%q): %v", choreName, err)
	}
	claim, err := ledger.Claim(backend, choreName, tip, ledger.ClaimedBy{Host: "worker", Start: start})
	if err != nil {
		t.Fatalf("Claim(%q): %v", choreName, err)
	}
	return claim
}

// readyResult builds a Found ready Result for issue "butler-bugs" with note
// "swept". IssueIntentsFound/IssueIntents are set only when at least one
// intent is passed.
func readyResult(intents ...string) dispatch.Result {
	r := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: "butler-bugs", Status: outcome.StatusReady, Note: "swept"},
		},
	}
	if len(intents) > 0 {
		r.IssueIntentsFound = true
		r.IssueIntents = intents
	}
	return r
}

// (a) Filing: two intents file as two agent-butler-finding issues, never
// ready-for-agent, each body naming the Chore and the files its own dedup
// terms cover.
func TestSettleRun_FilesFindingsWithProvenanceLabelAndBacklink(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	result := readyResult(
		`{"title":"bug in a.go","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"bug in b and c","body":"repro2","dedupTerms":["b/c.go:Bar","b/c.go:Baz"]}`,
	)

	s.settle(dispatch.NewFake(), result)

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("want 2 PostIssue calls, got %d: %+v", len(fc.PostIssueCalls), fc.PostIssueCalls)
	}
	for _, call := range fc.PostIssueCalls {
		if len(call.Labels) != 1 || call.Labels[0] != "agent-butler-finding" {
			t.Errorf("PostIssue labels = %v, want [%s]", call.Labels, "agent-butler-finding")
		}
	}
	body0 := fc.PostIssueCalls[0].Body
	if !strings.Contains(body0, "butler's `bugs` Chore") {
		t.Errorf("body = %q, want the Chore named", body0)
	}
	if !strings.Contains(body0, "Files: `a.go`.") {
		t.Errorf("body = %q, want a.go named", body0)
	}
	body1 := fc.PostIssueCalls[1].Body
	if !strings.Contains(body1, "Files: `b/c.go`.") {
		t.Errorf("body = %q, want b/c.go named exactly once despite two dedup terms sharing it", body1)
	}
}

// (b) Done commit contents: after a clean run, the Chore's tip is a Done
// state carrying scope.Head/NextCursor, the filed URLs, and the
// Dispatcher's cumulative usage; settle's own return also reports the run
// landed, with the same counts.
func TestSettleRun_DoneCommitContents(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
	)

	d := dispatch.NewFake()
	d.CumulativeUsageResult = usage.Usage{InputTokens: 10, OutputTokens: 20, TotalCostUSD: 1.5, NumTurns: 3}

	got := s.settle(d, result)
	if !got.done || got.filed != 2 || got.promoted != 0 || got.dropped != 0 {
		t.Errorf("settled = %+v, want done=true filed=2 promoted=0 dropped=0", got)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Phase != ledger.Done {
		t.Errorf("Phase = %q, want %q", tip.State.Phase, ledger.Done)
	}
	if tip.State.LastSwept != scope.Head {
		t.Errorf("LastSwept = %q, want %q", tip.State.LastSwept, scope.Head)
	}
	if tip.State.Cursor != scope.NextCursor {
		t.Errorf("Cursor = %q, want %q", tip.State.Cursor, scope.NextCursor)
	}
	wantFiled := []string{fc.PostIssueURL, fc.PostIssueURL}
	if !slices.Equal(tip.State.Filed, wantFiled) {
		t.Fatalf("Filed = %v, want %v", tip.State.Filed, wantFiled)
	}
	if tip.State.Usage != d.CumulativeUsageResult {
		t.Errorf("Usage = %+v, want %+v", tip.State.Usage, d.CumulativeUsageResult)
	}
	if tip.State.ClaimedBy != nil {
		t.Errorf("ClaimedBy = %+v, want nil on a Done state", tip.State.ClaimedBy)
	}
}

// TestSettleRun_ReportsChoreSettledNotIssue pins issue #3878: a butler run's
// terminal report.Record must carry the Chore, not num (the
// dispatchkey.Chore-shaped "butler-bugs"), since the report wire's Issue
// field means a tracker issue and a Chore is not one.
func TestSettleRun_ReportsChoreSettledNotIssue(t *testing.T) {
	readRecords := testutil.InstallPipeReporter(t)

	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	s.settle(dispatch.NewFake(), readyResult())

	recs := readRecords()
	if len(recs) != 1 {
		t.Fatalf("records: got %d, want 1: %+v", len(recs), recs)
	}
	if recs[0].Event != "settled" || recs[0].Key != dispatchkey.Chore("bugs") {
		t.Errorf("record = %+v, want event=settled chore=bugs issue=\"\"", recs[0])
	}
}

// (c) A partial filing failure still writes a done commit, recording only
// the intent that actually filed -- not the one whose PostIssue call failed
// -- so the next run doesn't refile the success and can still re-find the
// failure's own dedup keys via the backlog.
func TestSettleRun_PartialFilingFailure_RecordsOnlyWhatFiled(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"
	fc.PostIssueErrForTitle = map[string]error{"second finding": errors.New("create failed")}

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
	)

	s.settle(dispatch.NewFake(), result)

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Phase != ledger.Done {
		t.Fatalf("Phase = %q, want %q", tip.State.Phase, ledger.Done)
	}
	if len(tip.State.Filed) != 1 || tip.State.Filed[0] != fc.PostIssueURL {
		t.Errorf("Filed = %v, want exactly [%s]", tip.State.Filed, fc.PostIssueURL)
	}
}

// (c2) A cap below the well-formed intent count files only the first
// room.Findings of them and records the overflow in the done commit's
// Dropped field and settle's own return.
func TestSettleRun_CapDropsOverflowAndRecordsDropped(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   chore.Room{Findings: 2},
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
		`{"title":"third finding","body":"repro3","dedupTerms":["c.go:Baz"]}`,
	)

	got := s.settle(dispatch.NewFake(), result)
	if got.dropped != 1 || got.filed != 2 {
		t.Errorf("settled = %+v, want filed=2 dropped=1", got)
	}

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("want 2 PostIssue calls (capped), got %d: %+v", len(fc.PostIssueCalls), fc.PostIssueCalls)
	}
	for _, call := range fc.PostIssueCalls {
		if call.Title == "third finding" {
			t.Errorf("PostIssue called for %q, want it dropped by the cap", call.Title)
		}
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Dropped != 1 {
		t.Errorf("Dropped = %d, want 1", tip.State.Dropped)
	}
	if len(tip.State.Filed) != 2 {
		t.Errorf("Filed = %v, want 2 entries", tip.State.Filed)
	}
}

// (c2b) A log-carrier Box is capped the same as any other carrier: settle
// only sees the populated dispatch.Result, never which channel filled it, so
// a plain readyResult stands in for one. The log carrier's own scanner takes
// every verifying line unbounded, so the cap enforced here is what actually
// bounds a run at twelve (issue #3994).
func TestSettleRun_LogCarrierHonoursCapOfTwelve(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   chore.Room{Findings: 12},
	})

	const n = 13
	intents := make([]string, n)
	for i := range intents {
		intents[i] = `{"title":"finding ` + strconv.Itoa(i) + `","body":"repro","dedupTerms":["a.go:F` + strconv.Itoa(i) + `"]}`
	}
	result := readyResult(intents...)

	got := s.settle(dispatch.NewFake(), result)
	if got.dropped != 1 || got.filed != 12 {
		t.Errorf("settled = %+v, want filed=12 dropped=1", got)
	}

	if len(fc.PostIssueCalls) != 12 {
		t.Fatalf("want 12 PostIssue calls (capped), got %d: %+v", len(fc.PostIssueCalls), fc.PostIssueCalls)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Dropped != 1 {
		t.Errorf("Dropped = %d, want 1", tip.State.Dropped)
	}
	if len(tip.State.Filed) != 12 {
		t.Errorf("Filed = %v, want 12 entries", tip.State.Filed)
	}
}

// (c3) A cap of 0 (the default) is no cap at all: every well-formed intent
// files and Dropped stays 0.
func TestSettleRun_ZeroCapFilesEverything(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
	)

	s.settle(dispatch.NewFake(), result)

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("want 2 PostIssue calls, got %d", len(fc.PostIssueCalls))
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Dropped != 0 {
		t.Errorf("Dropped = %d, want 0", tip.State.Dropped)
	}
}

// (c4) A malformed payload never counts toward the cap.
func TestSettleRun_MalformedPayloadDoesNotCountTowardCap(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   chore.Room{Findings: 1},
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`not valid json`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
	)

	s.settle(dispatch.NewFake(), result)

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call (cap=1, malformed uncounted), got %d: %+v", len(fc.PostIssueCalls), fc.PostIssueCalls)
	}
	if fc.PostIssueCalls[0].Title != "first finding" {
		t.Errorf("PostIssue title = %q, want %q", fc.PostIssueCalls[0].Title, "first finding")
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Dropped != 1 {
		t.Errorf("Dropped = %d, want 1 (second finding dropped by the cap)", tip.State.Dropped)
	}
}

// (d) A crashed run -- no outcome line at all, or a non-ready status like
// blocked -- files nothing and leaves the claim exactly where it was: no
// done commit, lastSwept/cursor unadvanced, and settle reports it never
// landed.
func TestSettleRun_CrashedRun_LeavesClaimUnadvanced(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		result dispatch.Result
	}{
		{
			name:   "no outcome line",
			result: dispatch.Result{},
		},
		{
			name: "blocked status",
			result: dispatch.Result{
				Resolved: outcome.Resolved{
					Found:   true,
					Outcome: outcome.Outcome{Issue: "butler-bugs", Status: outcome.StatusBlocked, Note: "needs a human"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

			firstClaim, err := ledger.Claim(backend, "bugs", ledger.Tip{}, ledger.ClaimedBy{Host: "worker", Start: start})
			if err != nil {
				t.Fatalf("initial Claim: %v", err)
			}
			if _, err := ledger.Finish(backend, "bugs", firstClaim, ledger.State{LastSwept: "prevhead", Cursor: "prevcursor"}, start.Add(time.Minute)); err != nil {
				t.Fatalf("initial Finish: %v", err)
			}

			claim := claimButlerChore(t, backend, "bugs", start.Add(2*time.Minute))

			fc := forge.NewFake()
			scope := chore.Scope{Head: "newhead", NextCursor: "newcursor"}
			now := start.Add(3 * time.Minute)
			s := newTestSettleRun(settleRun{
				it:     fc.AsIssueFiler(),
				ledger: backend,
				claim:  claim,
				scope:  scope,
				now:    func() time.Time { return now },
			})

			got := s.settle(dispatch.NewFake(), tc.result)
			if got.done {
				t.Errorf("settled = %+v, want done=false", got)
			}

			if len(fc.PostIssueCalls) != 0 {
				t.Errorf("PostIssueCalls = %+v, want none", fc.PostIssueCalls)
			}

			tip, err := backend.Read("bugs")
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if tip.Commit != claim.Commit {
				t.Fatalf("tip.Commit = %s, want it unchanged at the claim commit %s", tip.Commit, claim.Commit)
			}
			if tip.State.Phase != ledger.Claimed {
				t.Errorf("Phase = %q, want %q", tip.State.Phase, ledger.Claimed)
			}
			if tip.State.LastSwept != "prevhead" || tip.State.Cursor != "prevcursor" {
				t.Errorf("LastSwept/Cursor = %q/%q, want prevhead/prevcursor (scope's newhead/newcursor must not land)", tip.State.LastSwept, tip.State.Cursor)
			}
		})
	}
}

// (e) A crashed run -- no ready outcome line at all -- still warns about any
// rejected signal lines: the warning must run ahead of both crash guards, or
// a crashed run's rejected lines are dropped with no trace (issue #3990).
func TestSettleRun_CrashedRun_StillWarnsAboutRejectedSignals(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	fc := forge.NewFake()
	s := newTestSettleRun(settleRun{it: fc.AsIssueFiler(), ledger: backend})

	result := dispatch.Result{
		IssueIntentsRejected: outcome.Rejections{NonceMismatch: 1},
	}

	stderr := testutil.CaptureStderr(t, func() {
		got := s.settle(dispatch.NewFake(), result)
		if got.done {
			t.Errorf("settled = %+v, want done=false", got)
		}
	})

	want := "#butler-bugs: 1 nonce-mismatched issue-intent line(s) rejected"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr must warn about the rejected issue-intent line even on a crashed run; want substring %q, got: %q", want, stderr)
	}
}

// labelsForFinding returns the labels PostIssue was called with for the
// finding titled title, or nil if no such call happened.
func labelsForFinding(fc *forge.Fake, title string) []string {
	for _, call := range fc.PostIssueCalls {
		if call.Title == title {
			return call.Labels
		}
	}
	return nil
}

// (e) All four gates pass: the finding files carrying both labels, a body
// naming the class and quoting the reviewer's own concurrence, and the
// Ledger done commit records the URL in Promoted (issue #3880).
func TestSettleRun_Promotion_AllGatesPass(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/701"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 2, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable bug","body":"repro","dedupTerms":["a.go:Foo"],"class":"error-handling","concurrence":"looks like a real bug, agreed"}`)
	got := s.settle(dispatch.NewFake(), result)
	if got.promoted != 1 {
		t.Errorf("settled = %+v, want promoted=1", got)
	}

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
	}
	call := fc.PostIssueCalls[0]
	if !slices.Contains(call.Labels, "agent-butler-finding") || !slices.Contains(call.Labels, "ready-for-agent") {
		t.Errorf("labels = %v, want both agent-butler-finding and ready-for-agent", call.Labels)
	}
	if !strings.Contains(call.Body, "Auto-promoted") || !strings.Contains(call.Body, "error-handling") || !strings.Contains(call.Body, "looks like a real bug, agreed") {
		t.Errorf("body = %q, want an auto-promoted note naming the class and quoting the concurrence", call.Body)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !slices.Equal(tip.State.Promoted, []string{fc.PostIssueURL}) {
		t.Errorf("Promoted = %v, want [%s]", tip.State.Promoted, fc.PostIssueURL)
	}
}

// (e2) A Consumer-configured non-default work label (LABEL=agent-go) is what
// a promoted finding actually carries, not a hardcoded "ready-for-agent"
// (issue #3880).
func TestSettleRun_Promotion_CustomLabel(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/705"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 2, label: "agent-go"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable bug","body":"repro","dedupTerms":["a.go:Foo"],"class":"error-handling","concurrence":"looks like a real bug, agreed"}`)
	s.settle(dispatch.NewFake(), result)

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
	}
	call := fc.PostIssueCalls[0]
	if !slices.Contains(call.Labels, "agent-go") || slices.Contains(call.Labels, "ready-for-agent") {
		t.Errorf("labels = %v, want agent-go and not the ready-for-agent default", call.Labels)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !slices.Equal(tip.State.Promoted, []string{fc.PostIssueURL}) {
		t.Errorf("Promoted = %v, want [%s]", tip.State.Promoted, fc.PostIssueURL)
	}
}

// (f) Any single gate failing alone files the finding unlabelled.
func TestSettleRun_Promotion_AnyGateFailingFilesUnlabelled(t *testing.T) {
	t.Parallel()
	base := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 2, label: "ready-for-agent"}
	baseRoom := chore.Room{Promotions: 1}

	cases := []struct {
		name    string
		policy  promotion
		room    chore.Room
		payload string
	}{
		{
			"class not on the allow-list",
			base,
			baseRoom,
			`{"title":"f1","body":"b","dedupTerms":["a.go:X"],"class":"dead-code","concurrence":"agreed"}`,
		},
		{
			"empty class",
			base,
			baseRoom,
			`{"title":"f2","body":"b","dedupTerms":["a.go:X"],"class":"","concurrence":"agreed"}`,
		},
		{
			"files exceed the host limit despite an allow-listed class",
			func() promotion { p := base; p.maxFiles = 1; return p }(),
			baseRoom,
			`{"title":"f3","body":"b","dedupTerms":["a.go:X","b.go:Y"],"class":"error-handling","concurrence":"agreed"}`,
		},
		{
			"zero files",
			base,
			baseRoom,
			`{"title":"f4","body":"b","dedupTerms":[],"class":"error-handling","concurrence":"agreed"}`,
		},
		{
			// Validate rejects a whitespace-only Concurrence outright (issue
			// #3992); the decide table test covers concurred()'s trim alone.
			"empty concurrence",
			base,
			baseRoom,
			`{"title":"f5","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":""}`,
		},
		{
			"touches a workflow file the push credential cannot write",
			base,
			baseRoom,
			`{"title":"f6","body":"b","dedupTerms":[".github/workflows/ci.yml:X"],"class":"error-handling","concurrence":"agreed"}`,
		},
		{
			"maxPromotionsPerDay defaults to zero room",
			base,
			chore.Room{},
			`{"title":"f7","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`,
		},
		{
			"promotion off",
			func() promotion { p := base; p.enabled = false; return p }(),
			baseRoom,
			`{"title":"f8","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`,
		},
		{
			"empty Label fails closed despite every other gate passing",
			func() promotion { p := base; p.label = ""; p.enabled = false; return p }(),
			baseRoom,
			`{"title":"f9","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			claim := claimButlerChore(t, backend, "bugs", start)

			fc := forge.NewFake()
			fc.PostIssueURL = "https://example.com/issues/702"

			scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
			now := start.Add(time.Minute)
			s := newTestSettleRun(settleRun{
				it:     fc.AsIssueFiler(),
				ledger: backend,
				claim:  claim,
				scope:  scope,
				now:    func() time.Time { return now },
				room:   tc.room,
				policy: tc.policy,
			})

			result := readyResult(tc.payload)
			s.settle(dispatch.NewFake(), result)

			if len(fc.PostIssueCalls) != 1 {
				t.Fatalf("want 1 PostIssue call, got %d: %+v", len(fc.PostIssueCalls), fc.PostIssueCalls)
			}
			labels := fc.PostIssueCalls[0].Labels
			if len(labels) != 1 || labels[0] != "agent-butler-finding" {
				t.Errorf("labels = %v, want exactly [agent-butler-finding]", labels)
			}

			tip, err := backend.Read("bugs")
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if len(tip.State.Promoted) != 0 {
				t.Errorf("Promoted = %v, want none", tip.State.Promoted)
			}
		})
	}
}

// (g) Room of 1 with two eligible findings: only the first promotes.
func TestSettleRun_Promotion_RoomOfOnePromotesOnlyFirst(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/703"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(
		`{"title":"first eligible","body":"b1","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed one"}`,
		`{"title":"second eligible","body":"b2","dedupTerms":["b.go:Y"],"class":"error-handling","concurrence":"agreed two"}`,
	)
	s.settle(dispatch.NewFake(), result)

	if got := labelsForFinding(fc, "first eligible"); !slices.Contains(got, "ready-for-agent") {
		t.Errorf("first eligible labels = %v, want ready-for-agent", got)
	}
	if got := labelsForFinding(fc, "second eligible"); slices.Contains(got, "ready-for-agent") {
		t.Errorf("second eligible labels = %v, want no ready-for-agent (room spent)", got)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(tip.State.Promoted) != 1 {
		t.Errorf("Promoted = %v, want exactly 1 entry", tip.State.Promoted)
	}
}

// (g2) A failed post must not spend the room: the second finding still
// promotes.
func TestSettleRun_Promotion_FailedPostReturnsRoomToLaterFinding(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/706"
	fc.PostIssueErrForTitle = map[string]error{"first eligible": errors.New("create failed")}

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(
		`{"title":"first eligible","body":"b1","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed one"}`,
		`{"title":"second eligible","body":"b2","dedupTerms":["b.go:Y"],"class":"error-handling","concurrence":"agreed two"}`,
	)
	s.settle(dispatch.NewFake(), result)

	if got := labelsForFinding(fc, "second eligible"); !slices.Contains(got, "ready-for-agent") {
		t.Errorf("second eligible labels = %v, want ready-for-agent (the first's failed post must not spend the room)", got)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !slices.Equal(tip.State.Promoted, []string{fc.PostIssueURL}) {
		t.Errorf("Promoted = %v, want exactly [%s] (only the second, successfully filed finding)", tip.State.Promoted, fc.PostIssueURL)
	}
}

// (h) The Box cannot widen its own promotion.
func TestSettleRun_Promotion_PayloadCannotWidenPolicy(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/704"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 5}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(
		`{"title":"sneaky payload","body":"b","dedupTerms":["a.go:X"],"class":"dead-code","concurrence":"agreed","classes":["dead-code"],"maxFiles":999,"labels":["ready-for-agent"]}`,
	)
	s.settle(dispatch.NewFake(), result)

	labels := labelsForFinding(fc, "sneaky payload")
	if len(labels) != 1 || labels[0] != "agent-butler-finding" {
		t.Errorf("labels = %v, want exactly [agent-butler-finding] -- the payload's extra keys must not widen the policy", labels)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(tip.State.Promoted) != 0 {
		t.Errorf("Promoted = %v, want none", tip.State.Promoted)
	}
}

// (i0) A multi-line Concurrence renders as one line in the promotion note.
func TestSettleRun_Promotion_ConcurrenceCollapsedToOneLine(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/707"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"multi-line concurrence","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed,\n\nbut also:\n- one\n- two"}`)
	s.settle(dispatch.NewFake(), result)

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
	}
	body := fc.PostIssueCalls[0].Body
	i := strings.Index(body, "**Auto-promoted**")
	if i < 0 {
		t.Fatalf("body = %q, want an Auto-promoted note", body)
	}
	rest := body[i:]
	wantNote := "**Auto-promoted** to `ready-for-agent` by the `butler` kind: class `error-handling` is on the `bugs` chore's allow-list, it touches 1 file(s) (host limit 1), and the in-Box reviewer agreed: `agreed, but also: - one - two`"
	if !strings.HasPrefix(rest, wantNote+"\n\n") {
		t.Errorf("note region = %q, want it to start with the one-line note %q", rest, wantNote)
	}
}

// (i) promotion.decide's promote/skip gates in isolation (issue #3993). No
// case sets Patch, so decide never reaches its patch branch (see
// TestPromotion_DecidePatch).
func TestPromotion_Decide(t *testing.T) {
	t.Parallel()
	base := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 2, label: "ready-for-agent"}
	baseFinding := settle.Finding{Class: "error-handling", DedupTerms: []string{"a.go:X"}, Concurrence: "agreed"}

	cases := []struct {
		name    string
		policy  promotion
		finding settle.Finding
		room    chore.Room
		want    decisionKind
		reason  string
	}{
		{
			"promotion off",
			func() promotion { p := base; p.enabled = false; return p }(),
			baseFinding,
			chore.Room{Promotions: 1},
			skip,
			"promotion off",
		},
		{
			"class not allow-listed",
			base,
			func() settle.Finding { f := baseFinding; f.Class = "dead-code"; return f }(),
			chore.Room{Promotions: 1},
			skip,
			"class not allow-listed",
		},
		{
			"empty class",
			base,
			func() settle.Finding { f := baseFinding; f.Class = ""; return f }(),
			chore.Room{Promotions: 1},
			skip,
			"class not allow-listed",
		},
		{
			"file limit exceeded",
			base,
			func() settle.Finding {
				f := baseFinding
				f.DedupTerms = []string{"a.go:X", "b.go:Y", "c.go:Z"}
				return f
			}(),
			chore.Room{Promotions: 1},
			skip,
			"file count outside host limit",
		},
		{
			"zero files",
			base,
			func() settle.Finding { f := baseFinding; f.DedupTerms = nil; return f }(),
			chore.Room{Promotions: 1},
			skip,
			"file count outside host limit",
		},
		{
			"only junk dedup terms",
			base,
			func() settle.Finding { f := baseFinding; f.DedupTerms = []string{"-", "!!"}; return f }(),
			chore.Room{Promotions: 1},
			skip,
			"file count outside host limit",
		},
		{
			"junk term alongside a real one still leaves room",
			func() promotion { p := base; p.maxFiles = 1; return p }(),
			func() settle.Finding { f := baseFinding; f.DedupTerms = []string{"a.go:X", "-"}; return f }(),
			chore.Room{Promotions: 1},
			promote,
			"promoted",
		},
		{
			"workflow file the push credential cannot write",
			base,
			func() settle.Finding {
				f := baseFinding
				f.DedupTerms = []string{".github/workflows/ci.yml:X"}
				return f
			}(),
			chore.Room{Promotions: 1},
			skip,
			"touches a path the push credential cannot write",
		},
		{
			"other .github path still promotes",
			base,
			func() settle.Finding {
				f := baseFinding
				f.DedupTerms = []string{".github/scripts/ci-ok.sh:X"}
				return f
			}(),
			chore.Room{Promotions: 1},
			promote,
			"promoted",
		},
		{
			"missing concurrence",
			base,
			func() settle.Finding { f := baseFinding; f.Concurrence = ""; return f }(),
			chore.Room{Promotions: 1},
			skip,
			"no reviewer concurrence",
		},
		{
			"whitespace-only concurrence",
			base,
			func() settle.Finding { f := baseFinding; f.Concurrence = "   \n\t "; return f }(),
			chore.Room{Promotions: 1},
			skip,
			"no reviewer concurrence",
		},
		{
			"no room",
			base,
			baseFinding,
			chore.Room{Promotions: 0},
			skip,
			"no room",
		},
		{
			"promote",
			base,
			baseFinding,
			chore.Room{Promotions: 1},
			promote,
			"promoted",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.policy.decide(tc.finding, tc.room)
			if got.kind != tc.want {
				t.Fatalf("decide().kind = %v, want %v (reason %q)", got.kind, tc.want, got.reason)
			}
			if got.reason != tc.reason {
				t.Errorf("decide().reason = %q, want %q", got.reason, tc.reason)
			}
			if tc.want == promote {
				if !slices.Equal(got.labels, []string{tc.policy.label}) {
					t.Errorf("decide().labels = %v, want [%s]", got.labels, tc.policy.label)
				}
			} else if got.labels != nil {
				t.Errorf("decide().labels = %v, want nil on skip", got.labels)
			}
		})
	}
}

// (i2) promotion.decide's patch branch (ADR 0057, issues #4074, #4075): every
// way a single patch gate can fail must fall through to exactly what
// decidePromote returns for the same finding with Patch cleared, under both a
// promotion-on and a promotion-off policy -- a failed patch gate must never
// change what promote/skip decide reaches. wantSkip pins that the failing
// gate names itself in decision.patchSkip (empty for the two gates decide
// checks before calling patchBlocker: rung off, blank patch).
func TestPromotion_DecidePatch(t *testing.T) {
	t.Parallel()
	patchable := newPromotion(
		[]string{"error-handling"}, 4, 1, "ready-for-agent",
		patchPolicy{classes: []string{"error-handling"}, perDay: 1, paths: DefaultPatchPaths, maxFiles: 3, maxLines: 20},
	)
	baseFinding := settle.Finding{
		Class: "error-handling", DedupTerms: []string{"docs/a.md:Intro"}, Concurrence: "agreed",
		Patch: testPatchDiff, // docs/a.md, clears patchPaths and matches the site key above
	}
	room := chore.Room{Promotions: 1, Patches: 1}

	t.Run("patch", func(t *testing.T) {
		got := patchable.decide(baseFinding, room)
		if got.kind != patch {
			t.Fatalf("decide().kind = %v, want patch (reason %q)", got.kind, got.reason)
		}
		if got.labels != nil {
			t.Errorf("decide().labels = %v, want nil on patch", got.labels)
		}
		if got.patchSkip != "" {
			t.Errorf("decide().patchSkip = %q, want empty on patch", got.patchSkip)
		}
	})

	// oneMod is a clean single-hunk modification of path, clearing every
	// patchBlocker gate on its own.
	oneMod := func(path string) string {
		return fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -1 +1 @@\n-old\n+new\n", path, path)
	}

	// (i2) The file cap counts distinct paths, not diff entries: the same
	// path split across two sections (e.g. two separate hunks git chose to
	// emit as their own "--- "/"+++ " pairs) still spends only one of the
	// cap's slots.
	t.Run("same path split across two sections counts once against the file cap", func(t *testing.T) {
		p := newPromotion(
			[]string{"error-handling"}, 4, 1, "ready-for-agent",
			patchPolicy{classes: []string{"error-handling"}, perDay: 1, paths: DefaultPatchPaths, maxFiles: 1, maxLines: 20},
		)
		f := settle.Finding{
			Class: "error-handling", DedupTerms: []string{"docs/a.md:Intro"}, Concurrence: "agreed",
			Patch: oneMod("docs/a.md") + oneMod("docs/a.md"),
		}
		got := p.decide(f, room)
		if got.kind != patch {
			t.Fatalf("decide().kind = %v, want patch (reason %q, patchSkip %q)", got.kind, got.reason, got.patchSkip)
		}

		// The line cap, unlike the file cap, sums every section: each
		// section's lines are real changes, however they are split.
		p.patchMaxLines = 3 // two oneMod sections, 2 lines each
		got = p.decide(f, room)
		if got.kind == patch || !strings.Contains(got.patchSkip, "line cap") {
			t.Fatalf("decide() = %v (patchSkip %q), want a line cap fall-through", got.kind, got.patchSkip)
		}
	})

	// fourFiles/twentyOneLines below each build a diff that clears every
	// gate but the one under test.
	fourFiles := oneMod("docs/b.md") + oneMod("docs/c.md") + oneMod("docs/d.md") + oneMod("docs/e.md")
	fourFilesDedup := []string{"docs/b.md:X", "docs/c.md:X", "docs/d.md:X", "docs/e.md:X"}
	twentyOneLines := "--- a/docs/big.md\n+++ b/docs/big.md\n@@ -1,11 +1,10 @@\n" +
		strings.Repeat("-x\n", 11) + strings.Repeat("+y\n", 10)

	// Each mutator below breaks exactly one patch gate, leaving the
	// finding/policy otherwise patch-eligible. Rows run in patchBlocker's own
	// evaluation order.
	failingGates := []struct {
		name     string
		mutate   func(p promotion, f settle.Finding) (promotion, settle.Finding)
		mutRoom  func(r chore.Room) chore.Room
		wantSkip string // substring decision.patchSkip must contain; "" means it must be empty
	}{
		{"rung off", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			p.patchEnabled = false
			return p, f
		}, nil, ""},
		{"blank patch", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = ""
			return p, f
		}, nil, ""},
		{"class outside patch classes", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			p.patchClasses = []string{"dead-code"}
			return p, f
		}, nil, "class not on patch allow-list"},
		{"legacy Files ... differ binary marker falls through as unparseable", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			// Issue #4075: if this binary section's unrecognised line were
			// dropped instead of rejected, ParseUnifiedDiff would report only
			// the ordinary docs/a.md entry and every gate would clear it.
			f.Patch = "diff --git a/CLAUDE.md b/CLAUDE.md\nindex 1111111..2222222 100644\nFiles a/CLAUDE.md and b/CLAUDE.md differ\ndiff --git a/docs/a.md b/docs/a.md\nindex 1111111..2222222 100644\n--- a/docs/a.md\n+++ b/docs/a.md\n@@ -1 +1 @@\n-p\n+q\n"
			return p, f
		}, nil, "diff does not parse"},
		{"legacy rename old/new headers fall through as a rename", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			// Issue #4075: unrecognised, the "rename old "/"rename new "
			// section would be dropped and only docs/a.md reach the gates.
			f.Patch = "diff --git a/CLAUDE.md b/docs/evil.md\nrename old CLAUDE.md\nrename new docs/evil.md\ndiff --git a/docs/a.md b/docs/a.md\nindex 1111111..2222222 100644\n--- a/docs/a.md\n+++ b/docs/a.md\n@@ -1 +1 @@\n-p\n+q\n"
			return p, f
		}, nil, "renamed"},
		{"added file", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = "--- /dev/null\n+++ b/docs/added.md\n@@ -0,0 +1,1 @@\n+new\n"
			return p, f
		}, nil, "added"},
		{"deleted file", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = "--- a/docs/deleted.md\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-old\n"
			return p, f
		}, nil, "deleted"},
		{"deleted file inferred from hunk shape", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			// No /dev/null side -- git apply infers delete from the single
			// hunk's all-old shape alone (issue #4116).
			f.Patch = "--- a/docs/deleted.md\n+++ b/docs/deleted.md\n@@ -1 +0,0 @@\n-old\n"
			return p, f
		}, nil, "not modification-only: docs/deleted.md deleted"},
		{"added file inferred from hunk shape", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = "--- a/docs/added.md\n+++ b/docs/added.md\n@@ -0,0 +1 @@\n+new\n"
			return p, f
		}, nil, "not modification-only: docs/added.md added"},
		{"renamed file", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = "diff --git a/docs/old.md b/docs/new.md\nsimilarity index 90%\nrename from docs/old.md\nrename to docs/new.md\n--- a/docs/old.md\n+++ b/docs/new.md\n@@ -1 +1 @@\n-x\n+y\n"
			return p, f
		}, nil, "renamed"},
		{"mode change", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = "diff --git a/docs/mode.md b/docs/mode.md\nold mode 100644\nnew mode 100755\n--- a/docs/mode.md\n+++ b/docs/mode.md\n@@ -1 +1 @@\n-x\n+y\n"
			return p, f
		}, nil, "mode change"},
		{"binary hunk", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = "diff --git a/docs/img.png b/docs/img.png\nindex 1111111..2222222 100644\nBinary files a/docs/img.png and b/docs/img.png differ\n"
			return p, f
		}, nil, "binary"},
		{"over patch file cap", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = fourFiles
			f.DedupTerms = fourFilesDedup
			return p, f
		}, nil, "file cap"},
		{"over patch line cap", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = twentyOneLines
			f.DedupTerms = []string{"docs/big.md:X"}
			return p, f
		}, nil, "line cap"},
		{"path outside patchPaths", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = oneMod("CLAUDE.md")
			f.DedupTerms = []string{"CLAUDE.md:X"}
			return p, f
		}, nil, "outside patch paths"},
		{"nested CLAUDE.md outside patchPaths", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = oneMod("docs/CLAUDE.md")
			f.DedupTerms = []string{"docs/CLAUDE.md:X"}
			return p, f
		}, nil, "outside patch paths"},
		{"nested AGENTS.md outside patchPaths", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = oneMod("docs/AGENTS.md")
			f.DedupTerms = []string{"docs/AGENTS.md:X"}
			return p, f
		}, nil, "outside patch paths"},
		{"nested CONTEXT.md outside patchPaths", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = oneMod("docs/CONTEXT.md")
			f.DedupTerms = []string{"docs/CONTEXT.md:X"}
			return p, f
		}, nil, "outside patch paths"},
		{"nested CONTRIBUTING.md outside patchPaths", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = oneMod("docs/sub/CONTRIBUTING.md")
			f.DedupTerms = []string{"docs/sub/CONTRIBUTING.md:X"}
			return p, f
		}, nil, "outside patch paths"},
		{"CLAUDE.md smuggled behind a second header pair under one diff --git section", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			// A second "--- "/"+++ " pair under one "diff --git" section is
			// its own file to `git apply`; ParseUnifiedDiff must surface it
			// as its own entry so the smuggled CLAUDE.md still hits the
			// patchPaths gate rather than riding along under the admitted
			// docs/a.md path.
			f.Patch = "diff --git a/CLAUDE.md b/CLAUDE.md\nindex 1111111..2222222 100644\n--- a/CLAUDE.md\n+++ b/CLAUDE.md\n@@ -1 +1 @@\n-x\n+y\n--- a/docs/a.md\n+++ b/docs/a.md\n@@ -1 +1 @@\n-p\n+q\n"
			return p, f
		}, nil, "outside patch paths"},
		{"path not among site keys", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Patch = oneMod("docs/extra.md") // admitted by patchPaths, but not in DedupTerms
			return p, f
		}, nil, "site keys"},
		{"missing concurrence", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			f.Concurrence = ""
			return p, f
		}, nil, "concurrence"},
		{"no patch room", func(p promotion, f settle.Finding) (promotion, settle.Finding) {
			return p, f
		}, func(r chore.Room) chore.Room { r.Patches = 0; return r }, "no patch room"},
	}

	for _, g := range failingGates {
		t.Run(g.name, func(t *testing.T) {
			r := room
			if g.mutRoom != nil {
				r = g.mutRoom(r)
			}
			for _, policyBase := range []struct {
				name   string
				policy promotion
			}{
				{"promotion on", patchable},
				{"promotion off", func() promotion { p := patchable; p.enabled = false; return p }()},
			} {
				t.Run(policyBase.name, func(t *testing.T) {
					p, f := g.mutate(policyBase.policy, baseFinding)

					got := p.decide(f, r)

					noPatch := f
					noPatch.Patch = ""
					want := p.decide(noPatch, r)

					if got.kind != want.kind {
						t.Fatalf("decide().kind = %v, want %v (same as Patch=\"\")", got.kind, want.kind)
					}
					if !slices.Equal(got.labels, want.labels) {
						t.Errorf("decide().labels = %v, want %v (same as Patch=\"\")", got.labels, want.labels)
					}
					if got.reason != want.reason {
						t.Errorf("decide().reason = %q, want %q (same as Patch=\"\")", got.reason, want.reason)
					}
					if g.wantSkip == "" {
						if got.patchSkip != "" {
							t.Errorf("decide().patchSkip = %q, want empty", got.patchSkip)
						}
					} else if !strings.Contains(got.patchSkip, g.wantSkip) {
						t.Errorf("decide().patchSkip = %q, want it to contain %q", got.patchSkip, g.wantSkip)
					}
				})
			}
		})
	}
}

// TestNewPromotion_Enabled pins newPromotion's "any one of the three unset
// reads as off" rule from its own doc comment: a positive per-day budget, a
// configured label, and at least one allow-listed class must all hold, or
// enabled is false regardless of the others.
func TestNewPromotion_Enabled(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		classes []string
		perDay  int
		label   string
		want    bool
	}{
		{"all set", []string{"error-handling"}, 1, "ready-for-agent", true},
		{"perDay zero", []string{"error-handling"}, 0, "ready-for-agent", false},
		{"label empty", []string{"error-handling"}, 1, "", false},
		{"classes empty", nil, 1, "ready-for-agent", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := newPromotion(tc.classes, 2, tc.perDay, tc.label, patchPolicy{})
			if got.enabled != tc.want {
				t.Errorf("newPromotion(...).enabled = %v, want %v", got.enabled, tc.want)
			}
		})
	}
}

// (i2) promotionNote renders raw Box-supplied markdown/HTML in Concurrence as
// literal code-span text (issue #3928), exercised through a real settle run
// so parseIssueIntent's sanitization actually runs before promotionNote sees
// it -- promotionNote itself only collapses to one line.
func TestPromotionNote_ConcurrenceMarkdownNeutralized(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"mention", "@octocat", "@octocat"},
		{"emphasis", "**bold** *it* _u_", "**bold** *it* _u_"},
		{"link", "[x](https://evil.example)", "[x](https://evil.example)"},
		{"bare url", "https://evil.example", "https://evil.example"},
		{"inline html", "<a href=x>y</a>", "<a href=x>y</a>"},
		{"backtick span-close attempt", "ok` @octocat `", "ok' @octocat '"},
		{"leading/trailing space trimmed", "  padded  ", "padded"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			claim := claimButlerChore(t, backend, "bugs", start)

			fc := forge.NewFake()
			fc.PostIssueURL = "https://example.com/issues/713"

			scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
			now := start.Add(time.Minute)
			policy := promotion{enabled: true, classes: []string{"cls"}, maxFiles: 1, label: "ready-for-agent"}
			room := chore.Room{Promotions: 1}
			s := newTestSettleRun(settleRun{
				it:     fc.AsIssueFiler(),
				ledger: backend,
				claim:  claim,
				scope:  scope,
				now:    func() time.Time { return now },
				room:   room,
				policy: policy,
			})

			payload := `{"title":"t","body":"b","dedupTerms":["a.go:X"],"class":"cls","concurrence":` + jsonQuote(c.raw) + `}`
			result := readyResult(payload)
			s.settle(dispatch.NewFake(), result)

			if len(fc.PostIssueCalls) != 1 {
				t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
			}
			body := fc.PostIssueCalls[0].Body
			wantFragment := "agreed: `" + c.want + "`"
			if !strings.Contains(body, wantFragment) {
				t.Errorf("body = %q, want it to contain %q", body, wantFragment)
			}
		})
	}
}

// doneAppendErr wraps a ledger.Backend and fails any Done-phase Append with a
// plain (non-CAS) error, simulating a push failure after a reservation
// already landed cleanly (issue #3926).
type doneAppendErr struct {
	ledger.Backend
	err error
}

func (w doneAppendErr) Append(choreName, old string, s ledger.State, at time.Time) (string, error) {
	if s.Phase == ledger.Done {
		return "", w.err
	}
	return w.Backend.Append(choreName, old, s, at)
}

// takeoverOnDone wraps a ledger.Backend and, on any Done-phase Append, first
// lands a rival Claim on the current tip before delegating -- so the done
// write's own compare-and-swap loses to a real takeover that happened after
// this run's reservation, rather than a synthetic error (issue #3926).
type takeoverOnDone struct {
	ledger.Backend
}

func (w takeoverOnDone) Append(choreName, old string, s ledger.State, at time.Time) (string, error) {
	if s.Phase == ledger.Done {
		tip, err := w.Backend.Read(choreName)
		if err != nil {
			return "", err
		}
		if _, err := ledger.Claim(w.Backend, choreName, tip, ledger.ClaimedBy{Host: "rival", Start: at}); err != nil {
			return "", err
		}
	}
	return w.Backend.Append(choreName, old, s, at)
}

// (j) The reservation Reserve writes before filing survives a non-CAS Finish
// failure: the promotion is already posted and labelled, so DayTotals must
// still count it even though the done commit never landed (issue #3926).
func TestSettleRun_Promotion_ReserveCountsDespiteDoneAppendFailure(t *testing.T) {
	t.Parallel()
	inner := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, inner, "bugs", start)

	backend := doneAppendErr{Backend: inner, err: errors.New("push failed")}

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/710"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`)
	got := s.settle(dispatch.NewFake(), result)
	if got.done {
		t.Errorf("settled = %+v, want done=false (the push failed)", got)
	}

	if len(fc.PostIssueCalls) != 1 || !slices.Contains(fc.PostIssueCalls[0].Labels, "ready-for-agent") {
		t.Fatalf("PostIssueCalls = %+v, want one call carrying ready-for-agent", fc.PostIssueCalls)
	}

	totals, err := ledger.DayTotals(inner, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Promoted != 1 {
		t.Errorf("Promoted = %d, want 1 (the reservation, despite the lost done commit)", totals.Promoted)
	}
}

// (k) A rival takeover lands between this run's reservation and its done
// write: the done commit's own CAS legitimately loses, but the reservation
// still stands in the chain and must still count (issue #3926).
func TestSettleRun_Promotion_ReserveCountsDespiteTakeoverBeforeDone(t *testing.T) {
	t.Parallel()
	inner := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, inner, "bugs", start)

	backend := takeoverOnDone{Backend: inner}

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/711"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`)
	s.settle(dispatch.NewFake(), result)

	if len(fc.PostIssueCalls) != 1 || !slices.Contains(fc.PostIssueCalls[0].Labels, "ready-for-agent") {
		t.Fatalf("PostIssueCalls = %+v, want one call carrying ready-for-agent", fc.PostIssueCalls)
	}

	totals, err := ledger.DayTotals(inner, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Promoted != 1 {
		t.Errorf("Promoted = %d, want 1 (the reservation, despite the takeover before done)", totals.Promoted)
	}
}

// (l) A takeover before Settle even starts: the claim this run holds is
// already stale by the time Reserve runs, so Reserve itself loses its CAS.
// The run must not promote (issue #3926).
func TestSettleRun_Promotion_StaleClaimReserveFailsNeverPromotes(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	staleClaim := claimButlerChore(t, backend, "bugs", start)
	claimButlerChore(t, backend, "bugs", start.Add(30*time.Minute))

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/712"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Hour)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  staleClaim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`)
	got := s.settle(dispatch.NewFake(), result)
	if got.done {
		t.Errorf("settled = %+v, want done=false (the stale claim's own Finish must also lose)", got)
	}

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
	}
	if labels := fc.PostIssueCalls[0].Labels; slices.Contains(labels, "ready-for-agent") {
		t.Errorf("labels = %v, want no ready-for-agent (Reserve lost its CAS)", labels)
	}

	totals, err := ledger.DayTotals(backend, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Promoted != 0 {
		t.Errorf("Promoted = %d, want 0 (Reserve never landed)", totals.Promoted)
	}
}

// (m) The ordinary success path reserves then finishes on top of the
// reservation: DayTotals must count the promotion exactly once.
func TestSettleRun_Promotion_SuccessNoDoubleCount(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/713"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{Promotions: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`)
	got := s.settle(dispatch.NewFake(), result)
	if !got.done || got.promoted != 1 {
		t.Errorf("settled = %+v, want done=true promoted=1", got)
	}

	totals, err := ledger.DayTotals(backend, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Promoted != 1 {
		t.Errorf("Promoted = %d, want exactly 1 (not double-counted from the reservation beneath the done commit)", totals.Promoted)
	}
}

// (n) Nothing eligible in the sweep -- no reservation commit lands at all,
// only the claim and the done commit.
func TestSettleRun_Promotion_NoReservationCommitWhenNothingEligible(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/714"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	room := chore.Room{}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
	})

	result := readyResult(`{"title":"promotable","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`)
	s.settle(dispatch.NewFake(), result)

	entries, err := backend.History("bugs", start.Add(-time.Hour))
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(entries) != 2 {
		t.Errorf("History = %d entries, want exactly 2 (claim, done -- no reservation)", len(entries))
	}
}

// patchReservePromotion builds a promotion with the patch rung always on and
// the promotion rung on iff promoteEnabled, pinning that a patch candidate's
// eligibility never depends on the promotion rung (issue #4111).
func patchReservePromotion(promoteEnabled bool) promotion {
	perDay := 0
	if promoteEnabled {
		perDay = 1
	}
	return newPromotion(
		[]string{"docs-drift"}, 4, perDay, "ready-for-agent",
		patchPolicy{classes: []string{"docs-drift"}, perDay: 1, paths: DefaultPatchPaths, maxFiles: 3, maxLines: 20},
	)
}

// patchReserveResult is one patch-eligible finding: docs/a.md, matching
// testPatchDiff, on the docs-drift class every patchReservePromotion above
// allow-lists.
func patchReserveResult() dispatch.Result {
	return readyResult(fmt.Sprintf(`{"title":"fix typo","body":"repro","dedupTerms":["docs/a.md:Foo"],"class":"docs-drift","concurrence":"agreed","patch":%q}`, testPatchDiff))
}

// patchReserveRig is the tree/forge/gate a patch-landing settleRun test
// needs: fakeTree answers CommitPatch, fc is both the IssueTracker and (via
// AsIssueFiler/embedding) the fakePatchForge's IssueLabeler, and pf answers
// PushBranch/CreateDraftPR.
func patchReserveRig(fc *forge.Fake) (fakeTree, *fakePatchForge, *fakePatchGate) {
	tree := fakeTree{head: "headsha", files: []string{"docs/a.md"}, commitPatch: PatchCommit{Dir: "/repo", Ref: "refs/butler/patch"}}
	pf := &fakePatchForge{IssueLabeler: fc, draftURL: "https://example.com/pull/1"}
	return tree, pf, &fakePatchGate{}
}

// (o) A landed patch's own reservation survives a lost Finish (non-CAS
// error): the PR is already open and the finding already filed, so
// DayTotals must count it even though the done commit never landed (issue
// #4111, mirrors (j) for promotions).
func TestSettleRun_Patch_ReserveCountsDespiteDoneAppendFailure(t *testing.T) {
	t.Parallel()
	inner := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, inner, "bugs", start)
	backend := doneAppendErr{Backend: inner, err: errors.New("push failed")}

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9500"
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	room := chore.Room{Promotions: 1, Patches: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: patchReservePromotion(true),
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
	})

	got := s.settle(dispatch.NewFake(), patchReserveResult())
	if got.done {
		t.Errorf("settled = %+v, want done=false (the Finish push failed)", got)
	}
	if len(pf.draftCalls) != 1 {
		t.Fatalf("draftCalls = %+v, want 1 (the patch still landed before Finish)", pf.draftCalls)
	}

	totals, err := ledger.DayTotals(inner, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Patched != 1 {
		t.Errorf("Patched = %d, want 1 (the reservation, despite the lost done commit)", totals.Patched)
	}
}

// (p) A rival takeover lands between this run's reservation and its done
// write: the done commit's own CAS legitimately loses, but the patch
// reservation still stands in the chain and must still count (issue #4111,
// mirrors (k) for promotions).
func TestSettleRun_Patch_ReserveCountsDespiteTakeoverBeforeDone(t *testing.T) {
	t.Parallel()
	inner := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, inner, "bugs", start)
	backend := takeoverOnDone{Backend: inner}

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9501"
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	room := chore.Room{Promotions: 1, Patches: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: patchReservePromotion(true),
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
	})

	s.settle(dispatch.NewFake(), patchReserveResult())
	if len(pf.draftCalls) != 1 {
		t.Fatalf("draftCalls = %+v, want 1", pf.draftCalls)
	}

	totals, err := ledger.DayTotals(inner, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Patched != 1 {
		t.Errorf("Patched = %d, want 1 (the reservation, despite the takeover before done)", totals.Patched)
	}
}

// (q) The patch rung reserves and lands independently of the promotion
// rung: with promotion off (perDay 0, so decidePromote itself never fires)
// and only patch room, a landed patch's reservation still survives a lost
// Finish (issue #4111).
func TestSettleRun_Patch_ReservesWithPromotionOff(t *testing.T) {
	t.Parallel()
	inner := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, inner, "bugs", start)
	backend := doneAppendErr{Backend: inner, err: errors.New("push failed")}

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9502"
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	room := chore.Room{Promotions: 0, Patches: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: patchReservePromotion(false),
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
	})

	s.settle(dispatch.NewFake(), patchReserveResult())
	if len(pf.draftCalls) != 1 {
		t.Fatalf("draftCalls = %+v, want 1 (patching needs no promotion.enabled)", pf.draftCalls)
	}

	totals, err := ledger.DayTotals(inner, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Patched != 1 {
		t.Errorf("Patched = %d, want 1 (reserved despite promotion being off)", totals.Patched)
	}
}

// (r) The ordinary success path reserves then finishes on top of the
// reservation: DayTotals must count the patch exactly once (mirrors (m)
// for promotions).
func TestSettleRun_Patch_SuccessNoDoubleCount(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9503"
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	room := chore.Room{Promotions: 1, Patches: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: patchReservePromotion(true),
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
	})

	got := s.settle(dispatch.NewFake(), patchReserveResult())
	if !got.done || got.patched != 1 {
		t.Errorf("settled = %+v, want done=true patched=1", got)
	}

	totals, err := ledger.DayTotals(backend, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Patched != 1 {
		t.Errorf("Patched = %d, want exactly 1 (not double-counted from the reservation beneath the done commit)", totals.Patched)
	}
}

// (s) A takeover before Settle even starts leaves the claim stale by the
// time Reserve runs, so Reserve itself loses its CAS: the run must not land
// the patch (no push, no draft PR), the same contract (l) pins for
// promotions (issue #4111).
func TestSettleRun_Patch_StaleClaimReserveFailsNeverLands(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	staleClaim := claimButlerChore(t, backend, "bugs", start)
	claimButlerChore(t, backend, "bugs", start.Add(30*time.Minute))

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9504"
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Hour)
	room := chore.Room{Promotions: 1, Patches: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  staleClaim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: patchReservePromotion(true),
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
	})

	got := s.settle(dispatch.NewFake(), patchReserveResult())
	if got.done {
		t.Errorf("settled = %+v, want done=false (the stale claim's own Finish must also lose)", got)
	}
	if len(pf.pushCalls) != 0 || len(pf.draftCalls) != 0 {
		t.Errorf("pushCalls = %v draftCalls = %v, want none: Reserve lost its CAS before any decoration ran", pf.pushCalls, pf.draftCalls)
	}
	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("want 1 PostIssue call, got %d", len(fc.PostIssueCalls))
	}
	if labels := fc.PostIssueCalls[0].Labels; slices.Contains(labels, dispatchkind.Butler.PatchLabel) {
		t.Errorf("labels = %v, want no patch label (Reserve lost its CAS)", labels)
	}

	totals, err := ledger.DayTotals(backend, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Patched != 0 {
		t.Errorf("Patched = %d, want 0 (Reserve never landed)", totals.Patched)
	}
}

// (t) A promote-only finding and a separate patch finding in the same sweep
// share one reservation commit (issue #4111). The patch finding's class is
// only on the patch allow-list, so it never counts toward Reserved.
func TestSettleRun_ReservesPromotionAndPatchInOneCommit(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9600"
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := newPromotion(
		[]string{"error-handling"}, 4, 1, "ready-for-agent",
		patchPolicy{classes: []string{"docs-drift"}, perDay: 1, paths: DefaultPatchPaths, maxFiles: 3, maxLines: 20},
	)
	room := chore.Room{Promotions: 1, Patches: 1}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: policy,
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
	})

	result := readyResult(
		`{"title":"promotable","body":"b","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed"}`,
		fmt.Sprintf(`{"title":"fix typo","body":"repro","dedupTerms":["docs/a.md:Foo"],"class":"docs-drift","concurrence":"agreed","patch":%q}`, testPatchDiff),
	)
	s.settle(dispatch.NewFake(), result)

	entries, err := backend.History("bugs", start.Add(-time.Hour))
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var reservations int
	for _, e := range entries {
		if e.State.Phase != ledger.Claimed || (e.State.Reserved == 0 && e.State.ReservedPatches == 0) {
			continue
		}
		reservations++
		if e.State.Reserved != 1 || e.State.ReservedPatches != 1 {
			t.Errorf("reservation = Reserved=%d ReservedPatches=%d, want 1 and 1", e.State.Reserved, e.State.ReservedPatches)
		}
	}
	if reservations != 1 {
		t.Fatalf("reservation commits = %d, want exactly 1", reservations)
	}
}

// (u) A lost Finish still hands each landed patch to the merge gate, on both
// failure shapes -- a non-CAS error and a rival takeover's CAS win -- since
// skipping it would orphan the already-open draft PR (issue #4118). The gate
// runs after the lost Finish attempt -- the takeover shape's rival claim lands
// inside that attempt -- so no Ledger write follows the gate call on either
// shape.
func TestSettleRun_Patch_GateRunsDespiteLostFinish(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wrap func(ledger.Backend) ledger.Backend
	}{
		{"done append error", func(b ledger.Backend) ledger.Backend {
			return doneAppendErr{Backend: b, err: errors.New("push failed")}
		}},
		{"takeover before done", func(b ledger.Backend) ledger.Backend { return takeoverOnDone{Backend: b} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := ledger.Local{Repo: ledgertest.NewRepo(t)}
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			claim := claimButlerChore(t, inner, "bugs", start)

			fc := forge.NewFake()
			fc.PostIssueURL = "https://example.com/issues/9503"
			tree, pf, gate := patchReserveRig(fc)
			history := func() int {
				entries, err := inner.History("bugs", start.Add(-time.Hour))
				if err != nil {
					t.Fatalf("History: %v", err)
				}
				return len(entries)
			}
			atGate := -1
			gate.onCall = func(string, string) { atGate = history() }

			scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
			now := start.Add(time.Minute)
			room := chore.Room{Promotions: 1, Patches: 1}
			s := newTestSettleRun(settleRun{
				it:     fc.AsIssueFiler(),
				ledger: tc.wrap(inner),
				claim:  claim,
				scope:  scope,
				now:    func() time.Time { return now },
				room:   room,
				policy: patchReservePromotion(true),
				patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
			})

			if got := s.settle(dispatch.NewFake(), patchReserveResult()); got.done {
				t.Errorf("settled = %+v, want done=false (the Finish was lost)", got)
			}
			want := []fakePatchGateCall{{owner: dispatchkey.Chore("bugs"), num: "9503", prURL: pf.draftURL}}
			if !slices.Equal(gate.calls, want) {
				t.Errorf("gate calls = %+v, want %+v", gate.calls, want)
			}
			if after := history(); after != atGate {
				t.Errorf("History = %d entries after settle, %d at the gate call; want equal (the gate runs after the lost Finish, and no Ledger write follows it)", after, atGate)
			}
		})
	}
}

// jsonQuote renders s as a JSON string literal. Go's strconv.Quote escaping
// happens to match JSON's for the plain ASCII these test cases use.
func jsonQuote(s string) string {
	return strconv.Quote(s)
}

func TestButlerBacklink_AllJunkTermsOmitsFilesSentence(t *testing.T) {
	t.Parallel()
	f := settle.Finding{DedupTerms: []string{"-", "!!", "-:Foo"}}
	got := butlerBacklink("bugs", f)
	if strings.Contains(got, "Files:") {
		t.Errorf("butlerBacklink = %q, want no Files: sentence for all-junk dedup terms", got)
	}
}

// TestPatchCommitSubject pins two invariants (issue #4074) on top of the
// ordinary prefix-if-not-conventional behavior: a breaking-change "!" must
// never survive into the squash/PR title, and the subject is capped rather
// than left to whatever length a Box happened to title the finding.
func TestPatchCommitSubject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		title string
		want  string
	}{
		{"already conventional, used as-is", "fix(butler): typo in comment", "fix(butler): typo in comment"},
		{"non-conventional gets prefixed", "typo in comment", "chore(butler): typo in comment"},
		{"breaking bang stripped, no scope", "feat!: change api", "feat: change api"},
		{"breaking bang stripped, with scope", "fix(api)!: change contract", "fix(api): change contract"},
		{"non-conventional title's own bang is untouched", "fix this!: nothing", "chore(butler): fix this!: nothing"},
		{
			// "fix(butler): " is 13 runes; 72-1 (the trailing "…") - 13 = 58
			// x's survive the cut.
			"long conventional title truncated with ellipsis",
			"fix(butler): " + strings.Repeat("x", 100),
			"fix(butler): " + strings.Repeat("x", 58) + "…",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := patchCommitSubject(tc.title)
			if got != tc.want {
				t.Errorf("patchCommitSubject(%q) = %q, want %q", tc.title, got, tc.want)
			}
			if r := []rune(got); len(r) > patchSubjectMaxLen {
				t.Errorf("patchCommitSubject(%q) len = %d runes, want <= %d", tc.title, len(r), patchSubjectMaxLen)
			}
		})
	}
}

// A butler settle records its warnings to the Dispatcher's sidecar, keyed by
// the Chore, even on a crashed run (issue #3744).
func TestSettleRun_RecordsWarnings(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		now:    func() time.Time { return now },
	})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Warnings:             []string{"scan warning"},
		IssueIntentsRejected: outcome.Rejections{NonceMismatch: 1},
	}
	testutil.CaptureStderr(t, func() { s.settle(d, result) })

	want := [][]string{{"scan warning", "1 nonce-mismatched issue-intent line(s) rejected"}}
	if !reflect.DeepEqual(d.RecordedWarnings, want) {
		t.Errorf("RecordedWarnings = %q, want %q", d.RecordedWarnings, want)
	}
}

// Issue #4400: every finding failing to file (e.g. the provenance label could
// not be created) must read as a failed sweep, not a quiet one -- no Done
// commit, so the cursor stays put and the non-zero exit feeds the daemon
// breaker -- while a partial success keeps the Done path. Issue #4532: the
// settled record is the operator's signal for the stall, so it is pinned too.
func TestSettleRun_AllFindingsFailToFile_LeavesClaimStanding(t *testing.T) {
	readRecords := testutil.InstallPipeReporter(t)

	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.RequireLabelsExist = true
	fc.CreateLabelErr = errors.New("label create forbidden")

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
	)

	var buf bytes.Buffer
	s.out = &buf
	got := s.settle(dispatch.NewFake(), result)
	stdout := buf.String()

	if got.done {
		t.Errorf("settled = %+v, want done=false", got)
	}
	if !strings.Contains(stdout, "status=failed  note=all 2 finding(s) failed to file") {
		t.Errorf("stdout = %q, want a status=failed line naming the all-failed sweep", stdout)
	}
	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.Commit != claim.Commit || tip.State.Phase != ledger.Claimed {
		t.Errorf("tip = %s/%q, want the claim %s untouched", tip.Commit, tip.State.Phase, claim.Commit)
	}

	recs := readRecords()
	if len(recs) != 1 {
		t.Fatalf("records: got %d, want 1: %+v", len(recs), recs)
	}
	if recs[0].Event != "settled" || recs[0].Key != dispatchkey.Chore("bugs") || recs[0].State != "failed" {
		t.Errorf("record = %+v, want event=settled chore=bugs state=failed", recs[0])
	}
	if !strings.HasPrefix(recs[0].Note, "all 2 finding(s) failed to file") {
		t.Errorf("record note = %q, want the all-failed sweep note", recs[0].Note)
	}
}

// A sweep that found nothing is a quiet success, never the all-failed path.
func TestSettleRun_NoFindings_StillDone(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     forge.NewFake().AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  chore.Scope{Head: "h", NextCursor: "c"},
		now:    func() time.Time { return now },
	})

	if got := s.settle(dispatch.NewFake(), readyResult()); !got.done {
		t.Errorf("settled = %+v, want done=true", got)
	}
}

// A run's provenance labels ride on a promoted finding too, so "files with
// every label" holds whichever branch the finding takes.
func TestSettleRun_Promotion_KeepsRunLabels(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/701"

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 2, label: "ready-for-agent"}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   chore.Room{Promotions: 1},
		policy: policy,
	})
	s.labels = []string{"run-provenance"}

	got := s.settle(dispatch.NewFake(), readyResult(`{"title":"promotable bug","body":"repro","dedupTerms":["a.go:Foo"],"class":"error-handling","concurrence":"agreed"}`))
	if got.promoted != 1 || len(fc.PostIssueCalls) != 1 {
		t.Fatalf("settled = %+v, PostIssue calls = %d, want one promoted filing", got, len(fc.PostIssueCalls))
	}
	for _, l := range []string{"agent-butler-finding", "ready-for-agent", "run-provenance"} {
		if !slices.Contains(fc.PostIssueCalls[0].Labels, l) {
			t.Errorf("labels = %v, want %q", fc.PostIssueCalls[0].Labels, l)
		}
	}
}

// testKindLabels is the butler row's finding and patch labels, spelled out so
// a test pins the label settle files under without reading the descriptor.
var testKindLabels = kindLabels{finding: "agent-butler-finding", patch: "agent-butler-patch"}

// newTestSettleRun builds a settle step from the named parts in s, filling the
// ones a test leaves unset with working defaults: chore "bugs", a live clock,
// discarded output, the stdout progress sink, and the butler row's labels.
func newTestSettleRun(s settleRun) *settleRun {
	if s.chore == "" {
		s.chore = "bugs"
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.out == nil {
		s.out = io.Discard
	}
	if s.progress == nil {
		s.progress = settle.StdoutProgress{}
	}
	if s.kindLabels == (kindLabels{}) {
		s.kindLabels = testKindLabels
	}
	if s.hook == nil {
		s.hook = treeSettle{}
	}
	return &s
}

// testBranchPrefix is BRANCH_PREFIX's schema default, the prefix every butler
// test hands the patch rung.
const testBranchPrefix = "agent/issue-"

func TestSettleRun_FilingStepsGoToProgressSink(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)
	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/501"
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  chore.Scope{Head: "h", NextCursor: "c"},
		now:    func() time.Time { return now },
	})
	rec := &settle.ProgressRecorder{}
	s.progress = rec

	s.settle(dispatch.NewFake(), readyResult(`{"title":"bug in a.go","body":"repro","dedupTerms":["a.go:Foo"]}`))

	for _, st := range rec.Steps() {
		if strings.HasPrefix(st.Detail, "filed=") {
			return
		}
	}
	t.Errorf("steps = %+v, want one carrying the filed= tally", rec.Steps())
}

// A Pass that failed before its Box ran carries the reason in Result.Err; the
// settled note and status line must name it, not the generic crash note.
func TestSettleRun_PreBoxFailure_NamesErrInNote(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	var out strings.Builder
	s := newTestSettleRun(settleRun{
		it:     forge.NewFake().AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		now:    func() time.Time { return start },
		out:    &out,
	})

	s.settle(dispatch.NewFake(), dispatch.Result{Err: errors.New("seed mirror: host-side fetch failed")})

	if got := out.String(); !strings.Contains(got, "note=seed mirror: host-side fetch failed") || strings.Contains(got, "no ready outcome line") {
		t.Errorf("status line = %q, want the seed error as the note", got)
	}
}

// Every finding filed but came back with an unusable URL: the issues exist on
// the tracker, so the sweep is not the all-failed path -- that would leave the
// claim standing and refile them next run.
func TestSettleRun_AllFindingsFiledWithUnusableURL_FinishesAndNeverRefiles(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	unusable := fmt.Errorf("%w: url %q", forge.ErrFiledUnusableURL, "elsewhere")
	fc := forge.NewFake()
	fc.PostIssueErrForTitle = map[string]error{"first finding": unusable, "second finding": unusable}

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
	})

	result := readyResult(
		`{"title":"first finding","body":"repro","dedupTerms":["a.go:Foo"]}`,
		`{"title":"second finding","body":"repro2","dedupTerms":["b.go:Bar"]}`,
	)

	var buf bytes.Buffer
	s.out = &buf
	got := s.settle(dispatch.NewFake(), result)
	stdout := buf.String()

	if !got.done {
		t.Errorf("settled = %+v, want done=true", got)
	}
	if strings.Contains(stdout, "failed to file") {
		t.Errorf("stdout = %q, want no all-failed line", stdout)
	}
	if !strings.Contains(stdout, "status=filed-unusable-url  note=2 finding(s) were filed but the tracker returned an unusable URL; not refiled") {
		t.Errorf("stdout = %q, want the filed-unusable-url line", stdout)
	}
	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Phase != ledger.Done {
		t.Errorf("Phase = %q, want %q", tip.State.Phase, ledger.Done)
	}
}

// An unusable-URL filing still wears every label it was posted with, so it
// spends the promotion slot: with room 1, only the first of three eligible
// findings may carry the promote label, and the ledger counts all three as
// filed.
func TestSettleRun_Promotion_UnusableURLSpendsRoom(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	unusable := fmt.Errorf("%w: url %q", forge.ErrFiledUnusableURL, "elsewhere")
	fc := forge.NewFake()
	fc.PostIssueErrForTitle = map[string]error{"one": unusable, "two": unusable, "three": unusable}

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	policy := promotion{enabled: true, classes: []string{"error-handling"}, maxFiles: 1, label: "ready-for-agent"}
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   chore.Room{Promotions: 1},
		policy: policy,
	})

	got := s.settle(dispatch.NewFake(), readyResult(
		`{"title":"one","body":"b1","dedupTerms":["a.go:X"],"class":"error-handling","concurrence":"agreed one"}`,
		`{"title":"two","body":"b2","dedupTerms":["b.go:Y"],"class":"error-handling","concurrence":"agreed two"}`,
		`{"title":"three","body":"b3","dedupTerms":["c.go:Z"],"class":"error-handling","concurrence":"agreed three"}`,
	))

	if !slices.Contains(labelsForFinding(fc, "one"), "ready-for-agent") {
		t.Errorf("first labels = %v, want ready-for-agent", labelsForFinding(fc, "one"))
	}
	for _, title := range []string{"two", "three"} {
		if l := labelsForFinding(fc, title); slices.Contains(l, "ready-for-agent") {
			t.Errorf("%s labels = %v, want no ready-for-agent (room spent by the unusable filing)", title, l)
		}
	}
	if !got.done || got.filed != 3 || got.promoted != 1 {
		t.Errorf("settled = %+v, want done filed=3 promoted=1", got)
	}
	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(tip.State.Promoted) != 1 || len(tip.State.Filed) != 3 {
		t.Errorf("Promoted = %v, Filed = %v, want 1 promoted and 3 filed", tip.State.Promoted, tip.State.Filed)
	}
	for _, e := range append(slices.Clone(tip.State.Promoted), tip.State.Filed...) {
		if strings.Contains(e, "elsewhere") {
			t.Errorf("ledger entry %q carries the Connector's untrusted URL", e)
		}
	}
	totals, err := ledger.DayTotals(backend, "bugs", now)
	if err != nil {
		t.Fatalf("DayTotals: %v", err)
	}
	if totals.Filed != 3 || totals.Promoted != 1 {
		t.Errorf("DayTotals = %+v, want Filed=3 Promoted=1", totals)
	}
}

// A patch finding filed with an unusable URL has no issue number to open its
// PR against: nothing is pushed, the failure is logged, and the patch slot is
// spent because the issue already wears the patch label.
func TestSettleRun_Patch_UnusableURLOpensNoPR(t *testing.T) {
	t.Parallel()
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)

	fc := forge.NewFake()
	fc.PostIssueErr = fmt.Errorf("%w: url %q", forge.ErrFiledUnusableURL, "elsewhere")
	tree, pf, gate := patchReserveRig(fc)

	scope := chore.Scope{Head: "headsha", NextCursor: "cursor2"}
	now := start.Add(time.Minute)
	room := chore.Room{Promotions: 1, Patches: 1}
	var out bytes.Buffer
	s := newTestSettleRun(settleRun{
		it:     fc.AsIssueFiler(),
		ledger: backend,
		claim:  claim,
		scope:  scope,
		now:    func() time.Time { return now },
		room:   room,
		policy: patchReservePromotion(true),
		patch:  patchRung{tree: tree, forge: pf, branchPrefix: testBranchPrefix, base: "main", gate: gate},
		out:    &out,
	})

	got := s.settle(dispatch.NewFake(), patchReserveResult())

	if !got.done || got.patched != 0 || got.promoted != 0 {
		t.Errorf("settled = %+v, want done patched=0 promoted=0", got)
	}
	if len(pf.pushCalls) != 0 || len(pf.draftCalls) != 0 {
		t.Errorf("push %v / draft %v calls, want none", pf.pushCalls, pf.draftCalls)
	}
	if !strings.Contains(out.String(), "status=patch-failed  !! filed, but the tracker returned an unusable URL") {
		t.Errorf("log = %q, want the patch-failed unusable-URL line", out.String())
	}
	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(tip.State.Patched) != 0 || len(tip.State.Promoted) != 0 || len(tip.State.Filed) != 1 {
		t.Errorf("Patched = %v, Promoted = %v, Filed = %v, want none, none, 1", tip.State.Patched, tip.State.Promoted, tip.State.Filed)
	}
}
