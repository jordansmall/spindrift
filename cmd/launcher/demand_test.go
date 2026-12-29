package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsandbox"
	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/connectorsetup"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
)

// demandFakeContext is a readContext over fc for kind, as newReadContext would
// build it, so a test injects forge fakes without a configured backend.
func demandFakeContext(fc *forge.Fake, kind *dispatchkind.Descriptor) readContext {
	c := applyDispatchKind(baseConfig(), kind)
	return readContext{config: c, issueTracker: fc, codeForge: fc}
}

// demandFakes is a work fake and a research fake, each labelled for its kind.
func demandFakes() (work, research *forge.Fake) {
	return forge.NewFake(testDispatchLabels), forge.NewFake(forge.ResearchDispatchLabels())
}

type demandWire struct {
	V     int `json:"v"`
	Kinds *struct {
		Work struct {
			Ready       int `json:"ready"`
			HeldOnRoute int `json:"held_on_route"`
			Held        []struct {
				Issue   string `json:"issue"`
				Blocker string `json:"blocker"`
				State   string `json:"state"`
				Error   string `json:"error"`
			} `json:"held"`
		} `json:"work"`
		Research struct{ Ready int } `json:"research"`
		Recover  struct{ Ready int } `json:"recover"`
	} `json:"kinds"`
	Error *struct {
		Class   string `json:"class"`
		Message string `json:"message"`
		Reset   string `json:"reset"`
	} `json:"error"`
}

// decodeOneRecord asserts stdout is exactly one JSON line and decodes it.
func decodeOneRecord(t *testing.T, stdout string) demandWire {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout = %q, want exactly one newline-terminated line", stdout)
	}
	var rec demandWire
	if err := json.Unmarshal([]byte(stdout), &rec); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", stdout, err)
	}
	return rec
}

func TestDemandReport_CountsReadyIssuesPerKind(t *testing.T) {
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
	work.SetIssue(forge.Issue{Number: "2", Labels: []string{"ready-for-agent"}})
	research.SetIssue(forge.Issue{Number: "3", Labels: []string{"agent-research"}})

	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)

	if code != int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d, want 0; stderr = %q", code, stderr.String())
	}
	want := `{"v":1,"kinds":{"work":{"ready":2,"held_on_route":0,"held":[],"in_progress":{"unmarked":[],"marked_locked":[],"marked_free":[]}},"research":{"ready":1,"in_progress":{"unmarked":[],"marked_locked":[],"marked_free":[]}},"recover":{"ready":0}},"error":null}` + "\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestDemandReport_EmptyQueueAnswersZero(t *testing.T) {
	work, research := demandFakes()
	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds == nil || rec.Kinds.Work.Ready != 0 || rec.Error != nil {
		t.Errorf("record = %+v, want zero counts and no error", rec)
	}
}

func TestDemandReport_ErrorsClassify(t *testing.T) {
	reset := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name      string
		err       error
		wantCode  exitcode.Demand
		wantClass string
		wantReset string
	}{
		{"rate limit with reset", &forge.RateLimitError{Reset: reset, Err: errors.New("403")}, exitcode.DemandRateLimited, "rate_limited", "2030-01-02T03:04:05Z"},
		{"rate limit without reset", &forge.RateLimitError{}, exitcode.DemandRateLimited, "rate_limited", ""},
		{"bare rate limit sentinel", forge.ErrRateLimit, exitcode.DemandRateLimited, "rate_limited", ""},
		{"auth failure", forge.ErrAuthFailure, exitcode.DemandTracker, "tracker", ""},
		{"generic failure", errors.New("boom"), exitcode.DemandTracker, "tracker", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work, research := demandFakes()
			work.ListIssuesErr = tt.err
			var stdout, stderr bytes.Buffer
			code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)

			if code != int(tt.wantCode) {
				t.Fatalf("code = %d, want %d", code, tt.wantCode)
			}
			rec := decodeOneRecord(t, stdout.String())
			if rec.V != 1 || rec.Kinds != nil || rec.Error == nil {
				t.Fatalf("record = %+v, want v=1, no kinds, an error", rec)
			}
			if rec.Error.Class != tt.wantClass || rec.Error.Reset != tt.wantReset || rec.Error.Message == "" {
				t.Errorf("error = %+v, want class %q reset %q and a message", *rec.Error, tt.wantClass, tt.wantReset)
			}
			if strings.Contains(stdout.String(), `"reset"`) != (tt.wantReset != "") {
				t.Errorf("stdout = %q, reset key present iff the forge reported one", stdout.String())
			}
		})
	}
}

func TestDemandReport_ResearchFailureFailsTheRecord(t *testing.T) {
	work, research := demandFakes()
	research.ListIssuesErr = forge.ErrAuthFailure
	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)
	if code != int(exitcode.DemandTracker) {
		t.Fatalf("code = %d, want %d", code, exitcode.DemandTracker)
	}
	if rec := decodeOneRecord(t, stdout.String()); rec.Kinds != nil {
		t.Errorf("kinds = %+v, want absent on failure", rec.Kinds)
	}
}

// A broken Launcher input fails before any verb handler runs, yet demand's
// caller still gets its one config record on stdout.
func TestMainRun_Demand_BrokenInputIsOneConfigRecord(t *testing.T) {
	dir := t.TempDir()
	malformed := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(malformed, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"unreadable": filepath.Join(dir, "missing.json"),
		"malformed":  malformed,
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := mainRunT(t, []string{"--input", path, "demand"}, &stdout, &stderr)
			if code != int(exitcode.DemandConfigInvalid) {
				t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandConfigInvalid, stderr.String())
			}
			rec := decodeOneRecord(t, stdout.String())
			if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "config" || rec.Error.Message == "" {
				t.Errorf("record = %+v, want a config error with no kinds", rec)
			}
		})
	}
}

func TestMainRun_Demand_ExtraArgumentIsConfigError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"demand", "42"}, &stdout, &stderr)
	if code != int(exitcode.DemandConfigInvalid) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandConfigInvalid, stderr.String())
	}
	if rec := decodeOneRecord(t, stdout.String()); rec.Error == nil || rec.Error.Class != "config" {
		t.Errorf("record = %+v, want a config error", rec)
	}
}

func TestMainRun_Demand_UnparseableFlagIsConfigError(t *testing.T) {
	for _, argv := range [][]string{{"demand", "--input"}, {"demand", "--bogus"}} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := mainRunT(t, argv, &stdout, &stderr)
			if code != int(exitcode.DemandConfigInvalid) {
				t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandConfigInvalid, stderr.String())
			}
			if rec := decodeOneRecord(t, stdout.String()); rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "config" {
				t.Errorf("record = %+v, want a config error with no kinds", rec)
			}
		})
	}
}

// recoverDemandContext is x's work context with the capabilities queue-mode
// recover reads, so recoverReady sees what recoverQueueOne would.
func (x *queueRecoverFixture) recoverDemandContext() readContext {
	return readContext{config: x.c, issueTracker: x.tracker, codeForge: x.cf, capabilities: capsFor(x.tracker, x.cf)}
}

func (x *queueRecoverFixture) recoverReady(t *testing.T) int {
	t.Helper()
	n, err := recoverReady(x.recoverDemandContext(), x.dir, false)
	if err != nil {
		t.Fatalf("recoverReady: %v", err)
	}
	return n
}

func TestRecoverReady_FailedIssueWithBundleAndReportCounts(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "1", "ready")
	x.addFailed(t, "2", "ready")
	if got := x.recoverReady(t); got != 2 {
		t.Errorf("recoverReady = %d, want 2", got)
	}
	x.assertUntouched(t)
	if got := x.claimed(); len(got) != 0 {
		t.Errorf("claimed = %v, want none: demand is read-only", got)
	}
}

func TestRecoverReady_IneligibleFailedIssuesAreNotCounted(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.c.TransientBackoffSecs = 60
	x.addFailed(t, "1", "ready") // eligible
	x.addFailed(t, "2", "")      // bundle but no self-report
	x.fc.SetIssue(forge.Issue{Number: "3", Labels: []string{x.c.FailedLabel}})
	x.seedReport(t, "3", forge.AgentBranchName(x.c.BranchPrefix, "3"), "ready") // report but no bundle
	x.addFailed(t, "4", "ready")
	x.fc.SetPR(forge.AgentBranchName(x.c.BranchPrefix, "4"), forge.PR{URL: testReconcilePR}) // open PR
	x.addFailed(t, "5", "ready")
	x.seedRecord(t, "5", record.Record{Count: 1, Last: time.Now()}) // backing off
	x.addFailed(t, "6", "ready")
	x.seedRecord(t, "6", record.Record{Count: x.c.MaxRecoverAttempts, GaveUp: true}) // gave up
	x.addFailed(t, "7", "ready")
	release, err := dispatch.ClaimIssue(x.dir, "7") // a live run holds the lock
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	if got := x.recoverReady(t); got != 1 {
		t.Errorf("recoverReady = %d, want 1 (only #1)", got)
	}
}

func TestRecoverReady_BackoffThatHasElapsedCounts(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "1", "ready")
	x.seedRecord(t, "1", record.Record{Count: 1, Last: time.Now().Add(-time.Hour)})
	x.c.TransientBackoffSecs = 1
	if got := x.recoverReady(t); got != 1 {
		t.Errorf("recoverReady = %d, want 1", got)
	}
}

func TestRecoverReady_TriggerLabelledIssueCountsWhenLockIsFree(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("1")
	x.addLabeled("2")
	release, err := dispatch.ClaimIssue(x.dir, "2")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// Also failed and eligible: one issue, counted once.
	x.addFailed(t, "3", "ready")
	x.addLabeled("3", x.c.FailedLabel)

	if got := x.recoverReady(t); got != 2 {
		t.Errorf("recoverReady = %d, want 2 (#1 and #3 once)", got)
	}
}

func TestRecoverReady_WorkflowTriggerLabelIsNotDemand(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.tracker = labeledTracker{x.fc}
	x.fc.SetIssue(forge.Issue{Number: "1", Labels: []string{workflowTrigger}})
	x.addLabeled("2")

	if got := x.recoverReady(t); got != 1 {
		t.Errorf("recoverReady = %d, want 1 (only #2, the %s issue)", got, queueTrigger)
	}
}

func TestRecoverReady_PRLessForgeCountsZero(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "1", "ready")
	rc := x.recoverDemandContext()
	rc.capabilities.PRForge = nil
	n, err := recoverReady(rc, x.dir, false)
	if err != nil || n != 0 {
		t.Errorf("recoverReady = %d, %v, want 0, nil", n, err)
	}
}

func TestRecoverReady_ReadFailuresReturnTheError(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "1", "ready")
	x.fc.OpenPRForBranchErr = errors.New("forge: boom")
	if _, err := recoverReady(x.recoverDemandContext(), x.dir, false); err == nil {
		t.Error("recoverReady with a failing PR lookup returned no error")
	}
	x = newQueueRecoverFixture(t)
	x.fc.ListIssuesErr = forge.ErrRateLimit
	if _, err := recoverReady(x.recoverDemandContext(), x.dir, false); !errors.Is(err, forge.ErrRateLimit) {
		t.Errorf("err = %v, want the rate limit", err)
	}
}

func TestDemandReport_RecoverCountReachesTheRecord(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "1", "ready")
	research := demandFakeContext(forge.NewFake(forge.ResearchDispatchLabels()), dispatchkind.Research)
	var stdout, stderr bytes.Buffer
	code := demandReport(x.recoverDemandContext(), research, x.dir, false, noSandboxFailure, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	if rec := decodeOneRecord(t, stdout.String()); rec.Kinds == nil || rec.Kinds.Recover.Ready != 1 {
		t.Errorf("record = %+v, want recover ready 1", rec)
	}
}

func TestClassifyDemand_InternalAndConfigAreTheirOwnClasses(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantCode  exitcode.Demand
		wantClass string
	}{
		{"internal", demandInternalError{errors.New("getwd failed")}, exitcode.DemandInternal, "internal"},
		{"wrapped internal", fmt.Errorf("outer: %w", demandInternalError{errors.New("getwd failed")}), exitcode.DemandInternal, "internal"},
		{"recover local failure", fmt.Errorf("recover: %w", recovery.LocalError{Err: errors.New("claim lock: disk full")}), exitcode.DemandInternal, "internal"},
		{"config", demandConfigError{errors.New("bad flag")}, exitcode.DemandConfigInvalid, "config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			de, code := classifyDemand(tt.err)
			if code != tt.wantCode || de.Class != tt.wantClass || de.Message != tt.err.Error() {
				t.Errorf("classifyDemand = %+v, %d; want class %q, code %d, message %q", de, code, tt.wantClass, tt.wantCode, tt.err)
			}
		})
	}
}

// A rate limit on a candidate's DepsOf read leaves it held as a Failed issue in
// dispatch; demand must not report that as a zero count.
func TestDemandReport_DepsOfRateLimitFailsRecord(t *testing.T) {
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
	// An empty listed body makes the body-grammar fallback read the issue.
	work.IssueErrByNum = map[string]error{"1": &forge.RateLimitError{Reset: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}}

	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)

	if code != int(exitcode.DemandRateLimited) {
		t.Fatalf("code = %d, want %d; stdout = %q", code, exitcode.DemandRateLimited, stdout.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "rate_limited" || rec.Error.Reset != "2030-01-02T03:04:05Z" {
		t.Errorf("record = %+v, want a rate_limited error with its reset", rec)
	}
}

// rateLimitedRoute is a tracker whose route read is rate limited, the one read
// a held same-tracker blocker pays beyond dispatch's own.
type rateLimitedRoute struct{ *forge.Fake }

func (rateLimitedRoute) MatchesRoute(string) (bool, error) {
	return false, &forge.RateLimitError{Reset: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
}

// A rate limit on a held blocker's route read must fail the record, never leave
// the candidate out of a shortened held list.
func TestDemandReport_RouteReadRateLimitFailsRecord(t *testing.T) {
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
	work.SetIssue(forge.Issue{Number: "2"})
	work.NativeDeps = map[string][]string{"1": {"2"}}
	wc := demandFakeContext(work, dispatchkind.Work)
	wc.issueTracker = rateLimitedRoute{work}

	var stdout, stderr bytes.Buffer
	code := demandReport(wc, demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)

	if code != int(exitcode.DemandRateLimited) {
		t.Fatalf("code = %d, want %d; stdout = %q", code, exitcode.DemandRateLimited, stdout.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "rate_limited" || rec.Error.Reset != "2030-01-02T03:04:05Z" {
		t.Errorf("record = %+v, want a rate_limited error with its reset", rec)
	}
}

// Under a seed-branch containment capability every candidate's parent is read;
// the failed read must neither print to stdout nor hide a rate limit.
func TestDemandReport_ParentReadFailures(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantCode  exitcode.Demand
		wantReady int
	}{
		{"rate limit fails the record", &forge.RateLimitError{}, exitcode.DemandRateLimited, 0},
		{"other failure falls back to the own slug", errors.New("boom"), exitcode.DemandAnswered, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work, research := demandFakes()
			work.SetIssue(forge.Issue{Number: "1", Body: "no blockers", Labels: []string{"ready-for-agent"}})
			// The listed body spares DepsOf an Issue read, so only the parent lookup fails.
			work.IssueErrByNum = map[string]error{"1": tt.err}
			wc := demandFakeContext(work, dispatchkind.Work)
			wc.codeForge = work.AsLocal()
			wc.capabilities = capsFor(work, wc.codeForge)
			if wc.capabilities.LandingContainmentQuery == nil {
				t.Fatal("fake lacks LandingContainmentQuery; the test would not reach the parent read")
			}

			var stdout, stderr bytes.Buffer
			var code int
			if leaked := captureStdout(t, func() {
				code = demandReport(wc, demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)
			}); leaked != "" {
				t.Errorf("demandReport wrote to os.Stdout: %q", leaked)
			}
			if code != int(tt.wantCode) {
				t.Fatalf("code = %d, want %d; stdout = %q", code, tt.wantCode, stdout.String())
			}
			rec := decodeOneRecord(t, stdout.String())
			if tt.wantCode == exitcode.DemandAnswered {
				if rec.Kinds == nil || rec.Kinds.Work.Ready != tt.wantReady {
					t.Errorf("record = %+v, want work ready %d", rec, tt.wantReady)
				}
			} else if rec.Error == nil || rec.Error.Class != "rate_limited" {
				t.Errorf("record = %+v, want a rate_limited error", rec)
			}
		})
	}
}

func noSandboxFailure() error { return nil }

// erroringSandbox is the in-process engine reporting a start failure, as a
// sandbox whose runner did not start does after a load site swallowed it.
type erroringSandbox struct {
	connectorsandbox.Loader
	err error
}

func (s erroringSandbox) Err() error { return s.err }

// The whole success path: argv through mainRun, verbHandlers, cmdDemand and
// newDemandContext over a real local tracker.
func TestMainRun_Demand_CountsReadyIssuesFromTheTracker(t *testing.T) {
	setFullyLocalEnv(t)
	setArtifact(t, "RUNTIME", "echo")
	writeLocalReadyIssue(t, resolvedKnob("LOCAL_ISSUES_DIR"), "42", "ready-for-agent")
	t.Chdir(t.TempDir())

	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(t, []string{"demand"}, &stdout, &stderr)
	if code != int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandAnswered, stderr.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Error != nil || rec.Kinds == nil || rec.Kinds.Work.Ready != 1 {
		t.Errorf("record = %+v, want work.ready = 1 and no error", rec)
	}
}

// Every failure once the verb is known is one internal record, including those
// before the handler runs.
func TestMainRun_Demand_RuntimeBuildFailureIsOneInternalRecord(t *testing.T) {
	prev := newConnectorRuntime
	t.Cleanup(func() { newConnectorRuntime = prev })
	newConnectorRuntime = func(connectorsetup.Input, connectorsetup.Options) (*connectorruntime.Runtime, error) {
		return nil, errors.New("connector will not load")
	}

	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"demand"}, &stdout, &stderr)
	if code != int(exitcode.DemandInternal) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandInternal, stderr.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "internal" || !strings.Contains(rec.Error.Message, "will not load") {
		t.Errorf("record = %+v, want an internal error naming the cause", rec)
	}
}

// Another verb keeps its stderr line and exit 1, with nothing on stdout.
func TestMainRun_RuntimeBuildFailureLeavesOtherVerbsOnStderr(t *testing.T) {
	prev := newConnectorRuntime
	t.Cleanup(func() { newConnectorRuntime = prev })
	newConnectorRuntime = func(connectorsetup.Input, connectorsetup.Options) (*connectorruntime.Runtime, error) {
		return nil, errors.New("connector will not load")
	}

	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"stats", "--root", t.TempDir()}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "will not load") {
		t.Errorf("code = %d, stdout = %q, stderr = %q, want 1, empty, the cause", code, stdout.String(), stderr.String())
	}
}

// A swallowed sandbox start failure under an otherwise answering demand is one
// internal failure record, not a success record followed by exit 1.
func TestMainRun_Demand_SwallowedSandboxFailureIsOneInternalRecord(t *testing.T) {
	setFullyLocalEnv(t)
	setArtifact(t, "RUNTIME", "echo")
	t.Chdir(t.TempDir())
	prev := newConnectorRuntime
	t.Cleanup(func() { newConnectorRuntime = prev })
	newConnectorRuntime = func(in connectorsetup.Input, opts connectorsetup.Options) (*connectorruntime.Runtime, error) {
		opts.Sandbox = erroringSandbox{connectorsandboxtest.InProcess(), connectorsandbox.ErrConnectorSandboxStart}
		return prev(in, opts)
	}

	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(t, []string{"demand"}, &stdout, &stderr)
	if code != int(exitcode.DemandInternal) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandInternal, stderr.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "internal" {
		t.Errorf("record = %+v, want an internal error and no kinds", rec)
	}
}

// Research dispatch ignores blocker edges, so a research candidate blocked by
// an open issue is still counted, where the same shape under work is not.
func TestDemandReport_ResearchCountsABlockedCandidate(t *testing.T) {
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
	work.SetIssue(forge.Issue{Number: "9", State: "OPEN"})
	work.NativeDeps = map[string][]string{"1": {"9"}}
	research.SetIssue(forge.Issue{Number: "3", Labels: []string{"agent-research"}})
	research.SetIssue(forge.Issue{Number: "9", State: "OPEN"})
	research.NativeDeps = map[string][]string{"3": {"9"}}

	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds == nil || rec.Kinds.Research.Ready != 1 || rec.Kinds.Work.Ready != 0 {
		t.Errorf("record = %+v, want research ready 1 (blocker ignored), work ready 0", rec)
	}
}

// writeClaimMarkerFile drops a claim marker for num under pwd, as a launcher
// that claimed num would.
func writeClaimMarkerFile(t *testing.T, pwd, num string) {
	t.Helper()
	dir := dispatch.HostLogDirFor(pwd)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "issue-"+num+".claim"), []byte(`{"kind":"work"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The in-progress lock probe must neither block on a held lock nor leave a free
// one held after the report.
func TestDemandReport_InProgressLockProbeNeverBlocksOrHolds(t *testing.T) {
	pwd := t.TempDir()
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "14", Labels: []string{testDispatchLabels.InProgress}})
	work.SetIssue(forge.Issue{Number: "15", Labels: []string{testDispatchLabels.InProgress}})
	for _, n := range []string{"14", "15"} {
		writeClaimMarkerFile(t, pwd, n)
	}
	release, err := dispatch.ClaimIssue(pwd, "14")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), pwd, false, noSandboxFailure, &stdout, &stderr)
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("code = %d; stderr = %q", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("demandReport blocked on a held lock")
	}

	release15, err := dispatch.ClaimIssue(pwd, "15")
	if err != nil {
		t.Fatalf("lock for #15 still held after demandReport: %v", err)
	}
	release15()
}

// failInProgressTracker fails only the in-progress listing, so the ready count
// before it succeeds.
type failInProgressTracker struct {
	*forge.Fake
	err error
}

func (f failInProgressTracker) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	if state == forge.InProgress {
		return nil, f.err
	}
	return f.Fake.ListIssues(state)
}

func TestDemandReport_InProgressListFailureFailsTheRecord(t *testing.T) {
	work, research := demandFakes()
	rc := demandFakeContext(work, dispatchkind.Work)
	rc.issueTracker = failInProgressTracker{work, &forge.RateLimitError{}}
	var stdout, stderr bytes.Buffer
	code := demandReport(rc, demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)
	if code != int(exitcode.DemandRateLimited) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandRateLimited, stderr.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "rate_limited" {
		t.Errorf("record = %+v, want a rate_limited error and no kinds", rec)
	}
}

func TestDemandReport_InProgressMarkerKindDoesNotFilter(t *testing.T) {
	pwd := t.TempDir()
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "7", Labels: []string{testDispatchLabels.InProgress}})
	writeClaimMarkerFile(t, pwd, "7") // kind "work"; the research kind has no #7 in progress
	var stdout, stderr bytes.Buffer
	if code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), pwd, false, noSandboxFailure, &stdout, &stderr); code != 0 {
		t.Fatalf("code = %d; stderr = %q", code, stderr.String())
	}
	var rec demandRecord
	if err := json.Unmarshal(stdout.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if got := rec.Kinds.Work.InProgress.MarkedFree; len(got) != 1 || got[0] != "7" {
		t.Errorf("work marked_free = %v, want [7]", got)
	}
	if !strings.Contains(stdout.String(), `"research":{"ready":0,"in_progress":{"unmarked":[],"marked_locked":[],"marked_free":[]}}`) {
		t.Errorf("research groups not empty arrays: %s", stdout.String())
	}
}

// strandedRecoverReady is recoverReady with stranded issues counted.
func (x *queueRecoverFixture) strandedRecoverReady(t *testing.T) int {
	t.Helper()
	n, err := recoverReady(x.recoverDemandContext(), x.dir, true)
	if err != nil {
		t.Fatalf("recoverReady: %v", err)
	}
	return n
}

func (x *queueRecoverFixture) addInProgress(num string) {
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{x.c.InProgressLabel}})
}

func TestRecoverReady_IncludeStrandedCountsMarkedFreeInProgress(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "1", "ready")
	x.addInProgress("2")
	writeClaimMarkerFile(t, x.dir, "2")
	if got := x.recoverReady(t); got != 1 {
		t.Errorf("recoverReady without the flag = %d, want 1 (the stranded issue is not counted)", got)
	}
	if got := x.strandedRecoverReady(t); got != 2 {
		t.Errorf("recoverReady with the flag = %d, want 2 (the failed issue and the stranded one)", got)
	}
}

func TestRecoverReady_IncludeStrandedSkipsHeldLockAndUnmarked(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addInProgress("3")
	writeClaimMarkerFile(t, x.dir, "3")
	release, err := dispatch.ClaimIssue(x.dir, "3")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	x.addInProgress("4") // no marker: a live recover claim or an unclaimed issue
	if got := x.strandedRecoverReady(t); got != 0 {
		t.Errorf("recoverReady = %d, want 0 (held lock and unmarked never count)", got)
	}
}

func TestRecoverReady_IncludeStrandedCountsAnIssueOnce(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addInProgress("5")
	writeClaimMarkerFile(t, x.dir, "5")
	if label := recoverTriggerLabel(); label != "" {
		x.fc.SetIssue(forge.Issue{Number: "5", Labels: []string{x.c.InProgressLabel, label}})
	}
	if got := x.strandedRecoverReady(t); got != 1 {
		t.Errorf("recoverReady = %d, want 1", got)
	}
}

func TestStrandedIssues_OldestClaimFirstTrackerOrderBreaksTies(t *testing.T) {
	x := newQueueRecoverFixture(t)
	stamp := func(num string, claimed time.Time) {
		t.Helper()
		b := fmt.Sprintf(`{"kind":"work","claim_time":%q}`, claimed.Format(time.RFC3339Nano))
		if err := os.WriteFile(filepath.Join(dispatch.HostLogDirFor(x.dir), "issue-"+num+".claim"), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, n := range []string{"1", "2", "3", "4"} {
		x.addInProgress(n)
	}
	writeClaimMarkerFile(t, x.dir, "1") // no claim_time: sorts first
	stamp("2", base.Add(time.Hour))
	stamp("3", base)
	stamp("4", base)
	got, err := strandedIssues(x.recoverDemandContext(), x.dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"1", "3", "4", "2"}; !slices.Equal(got, want) {
		t.Errorf("strandedIssues = %v, want %v", got, want)
	}
}

func TestMainRun_Demand_IncludeStrandedIsAccepted(t *testing.T) {
	setFullyLocalEnv(t)
	setArtifact(t, "RUNTIME", "echo")
	t.Chdir(t.TempDir())

	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(t, []string{"demand", "--include-stranded"}, &stdout, &stderr)
	if code != int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandAnswered, stderr.String())
	}
	if rec := decodeOneRecord(t, stdout.String()); rec.Error != nil || rec.Kinds == nil {
		t.Errorf("record = %+v, want kinds and no error", rec)
	}
}

func TestMainRun_Demand_UnknownArgAlongsideIncludeStrandedIsConfigError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"demand", "--include-stranded", "42"}, &stdout, &stderr)
	if code != int(exitcode.DemandConfigInvalid) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandConfigInvalid, stderr.String())
	}
}

func TestMainRun_Demand_IncludeStrandedSpellings(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want exitcode.Demand
	}{
		{"repeated", []string{"demand", "--include-stranded", "--include-stranded"}, exitcode.DemandAnswered},
		{"with a value", []string{"demand", "--include-stranded=true"}, exitcode.DemandConfigInvalid},
		{"repeated beside a value", []string{"demand", "--include-stranded", "--include-stranded=false"}, exitcode.DemandConfigInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFullyLocalEnv(t)
			setArtifact(t, "RUNTIME", "echo")
			t.Chdir(t.TempDir())
			var stdout, stderr bytes.Buffer
			code := mainRunKnobsAsFlags(t, tc.args, &stdout, &stderr)
			if code != int(tc.want) {
				t.Fatalf("code = %d, want %d; stderr = %q", code, tc.want, stderr.String())
			}
		})
	}
}

func TestMainRun_Demand_AnswerCacheSpellings(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want exitcode.Demand
	}{
		{"alone", []string{"demand", "--answer-cache"}, exitcode.DemandAnswered},
		{"repeated", []string{"demand", "--answer-cache", "--answer-cache"}, exitcode.DemandAnswered},
		{"beside include-stranded", []string{"demand", "--include-stranded", "--answer-cache"}, exitcode.DemandAnswered},
		{"with a value", []string{"demand", "--answer-cache=true"}, exitcode.DemandConfigInvalid},
		{"with a stray argument", []string{"demand", "--answer-cache", "42"}, exitcode.DemandConfigInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFullyLocalEnv(t)
			setArtifact(t, "RUNTIME", "echo")
			t.Chdir(t.TempDir())
			var stdout, stderr bytes.Buffer
			code := mainRunKnobsAsFlags(t, tc.args, &stdout, &stderr)
			if code != int(tc.want) {
				t.Fatalf("code = %d, want %d; stderr = %q", code, tc.want, stderr.String())
			}
		})
	}
}

// With --answer-cache, a local tracker (no HTTP to validate) still answers the
// same record and saves the cache file.
func TestMainRun_Demand_AnswerCacheWithLocalTracker(t *testing.T) {
	setFullyLocalEnv(t)
	setArtifact(t, "RUNTIME", "echo")
	writeLocalReadyIssue(t, resolvedKnob("LOCAL_ISSUES_DIR"), "42", "ready-for-agent")
	dir := t.TempDir()
	t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(t, []string{"demand", "--answer-cache"}, &stdout, &stderr)
	if code != int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandAnswered, stderr.String())
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Error != nil || rec.Kinds == nil || rec.Kinds.Work.Ready != 1 {
		t.Errorf("record = %+v, want work.ready = 1 and no error", rec)
	}
	path := connectorhost.AnswerCachePath(dir)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("stat %s: %v, want the cache saved", path, err)
	}
}

// The Connector runtime is built before the verb parses its own args, so
// mainRun reads --no-build off them itself, ahead of the verb or after it, but
// only for a verb that honours it: recover and build ignore the flag.
func TestMainRun_NoBuildReachesTheConnectorInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		argv []string
		want bool
	}{
		{"absent", []string{"dispatch"}, false},
		{"after the verb", []string{"dispatch", "--no-build"}, true},
		{"before the verb", []string{"--no-build", "dispatch"}, true},
		{"a verb that ignores it, recover", []string{"recover", "--no-build"}, false},
		{"a verb that builds regardless, build", []string{"build", "--no-build"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := newConnectorRuntime
			t.Cleanup(func() { newConnectorRuntime = prev })
			var got *connectorsetup.Input
			newConnectorRuntime = func(in connectorsetup.Input, _ connectorsetup.Options) (*connectorruntime.Runtime, error) {
				got = &in
				return nil, errors.New("stop here")
			}
			var stdout, stderr bytes.Buffer
			mainRunT(t, tc.argv, &stdout, &stderr)
			if got == nil || got.NoBuild != tc.want {
				t.Errorf("Input = %+v, want NoBuild=%v", got, tc.want)
			}
		})
	}
}

// verbHonoursNoBuild reads the registered usage text, so a synopsis edit that
// drops --no-build would silently stop the forward to the Connector runtime.
// Pin the verbs whose own parser acts on the flag, and those that ignore it.
func TestVerbHonoursNoBuild(t *testing.T) {
	for verb, want := range map[string]bool{
		"dispatch": true,
		"research": true,
		"butler":   true,
		"security": true,
		"preview":  false,
		"demand":   false,
		"build":    false,
		"recover":  false,
		"unknown":  false,
	} {
		if got := verbHonoursNoBuild(verb); got != want {
			t.Errorf("verbHonoursNoBuild(%q) = %v, want %v", verb, got, want)
		}
	}
}

// A blocker ref naming a pull request is read by its own state: merged
// satisfies the candidate, open holds it as heldOpen, and neither reads as
// unreadable (the tracker refuses a PR number as an issue). Closed without
// merging is satisfied too.
func TestDemandReport_PullRequestBlocker(t *testing.T) {
	cases := []struct {
		name      string
		state     forge.PRState
		wantReady int
		wantHeld  int
	}{
		{name: "merged pull request counts as ready", state: forge.PRMerged, wantReady: 1},
		{name: "open pull request holds as open", state: forge.PROpen, wantHeld: 1},
		{name: "closed pull request counts as ready", state: forge.PRClosed, wantReady: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			work, research := demandFakes()
			work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
			work.NativeDeps = map[string][]string{"1": {"85"}}
			work.PullRequests = map[string]forge.PRState{"85": tc.state}

			var stdout, stderr bytes.Buffer
			code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, noSandboxFailure, &stdout, &stderr)

			if code != 0 {
				t.Fatalf("code = %d; stderr = %q", code, stderr.String())
			}
			rec := decodeOneRecord(t, stdout.String())
			if rec.Kinds == nil || rec.Kinds.Work.Ready != tc.wantReady || len(rec.Kinds.Work.Held) != tc.wantHeld {
				t.Fatalf("record = %+v, want ready %d, held %d", rec, tc.wantReady, tc.wantHeld)
			}
			for _, h := range rec.Kinds.Work.Held {
				if h.Issue != "1" || h.Blocker != "85" || h.State != "open" || h.Error != "" {
					t.Errorf("held = %+v, want issue 1 held by 85 in state open, no error", h)
				}
			}
		})
	}
}
