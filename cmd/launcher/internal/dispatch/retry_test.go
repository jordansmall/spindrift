package dispatch

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/testutil"
)

// noOpenPR is the default OpenPRForIssue: no PR exists yet, so a zero-exit
// transient classification proceeds to retry rather than short-circuiting.
func noOpenPR(string) (forge.OpenPR, error) { return forge.OpenPR{}, nil }

func retryConfig(max, backoffSecs, holdJitter int) Config {
	return Config{
		Policy: retry.Policy{
			Max:    max,
			Unit:   time.Duration(backoffSecs) * time.Second,
			Jitter: time.Duration(holdJitter) * time.Second,
		},
		OpenPRForIssue: noOpenPR,
	}
}

func fakeClock(now time.Time, calls *[]time.Duration) Clock {
	return Clock{
		Now:   func() time.Time { return now },
		Sleep: func(d time.Duration) { *calls = append(*calls, d) },
	}
}

// newTestDispatch builds a Dispatch through NewFactory with an injected fake
// Clock, which the ordinary constructors do not allow.
func newTestDispatch(t *testing.T, cfg Config, fr runner.Runner, drv fakeDriver, clock Clock) *Dispatch {
	t.Helper()
	dir := tempLogDir(t)
	f, err := NewFactory(cfg, dir, fr, drv, clock)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	t.Cleanup(f.Cleanup)
	return f.New("1", "t")
}

func TestDispatchWithRetry_SuccessOnFirstRun(t *testing.T) {
	fr := runner.NewFake()
	called := false
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		called = true
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok")

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded, got false")
	}
	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.Resolved.Outcome.Status != "ready" {
		t.Errorf("Outcome.Status: got %q, want %q", result.result.Resolved.Outcome.Status, "ready")
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls: got %d, want 1", len(fr.RunCalls))
	}
	if called {
		t.Error("classify should not be called when an outcome line was found")
	}
	if len(sleeps) != 0 {
		t.Errorf("sleep calls: got %d, want 0", len(sleeps))
	}
}

// A single-line, nonce-guarded SPINDRIFT_COMMENT is the host-mediated write
// channel for a local Dispatch's verdict or blocked comment (ADR 0032, issue
// #1692), carried as one base64 line instead of a multi-line block (issue
// #1940).
func TestDispatchWithRetry_SuccessWithCommentLinePopulatesResult(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	encoded := base64.StdEncoding.EncodeToString([]byte("verdict body"))
	fr.WriteToOutput = append([]byte("SPINDRIFT_COMMENT "+d.nonce+" "+encoded+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=none status=recommend note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if !result.result.CommentFound {
		t.Fatal("want CommentFound=true")
	}
	if result.result.Comment != "verdict body" {
		t.Errorf("Comment: got %q, want %q", result.result.Comment, "verdict body")
	}
}

// A SPINDRIFT_COMMENT line whose nonce does not match this run's own never
// surfaces on Result.Comment, the same guarantee LastCommentLineInLog
// documents (issue #1940).
func TestDispatchWithRetry_CommentLineWithWrongNonceNotFound(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	encoded := base64.StdEncoding.EncodeToString([]byte("attacker-controlled"))
	fr.WriteToOutput = append([]byte("SPINDRIFT_COMMENT not-this-runs-nonce "+encoded+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=none status=recommend note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.CommentFound {
		t.Fatal("want CommentFound=false for a nonce mismatch")
	}
	if result.result.Comment != "" {
		t.Errorf("Comment: got %q, want empty", result.result.Comment)
	}
}

// A nonce mismatch still counts on Result.CommentRejected, so a caller can
// log a warning that distinguishes no comment signal at all from a comment
// signal that failed nonce verification (issue #2976).
func TestDispatchWithRetry_CommentLineWithWrongNoncePopulatesRejectedCount(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	encoded := base64.StdEncoding.EncodeToString([]byte("attacker-controlled"))
	fr.WriteToOutput = append([]byte("SPINDRIFT_COMMENT not-this-runs-nonce "+encoded+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=none status=recommend note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.CommentRejected.Total() != 1 {
		t.Errorf("CommentRejected: got %d, want 1", result.result.CommentRejected.Total())
	}
}

// SPINDRIFT_PR_INTENT is the host-mediated draft-PR-create channel a
// read-only github Box uses in place of its own gh pr create (issue #1919),
// carried as one base64-encoded line instead of a multi-line block (issue
// #1938).
func TestDispatchWithRetry_SuccessWithPRIntentLinePopulatesResult(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	payload := base64.StdEncoding.EncodeToString([]byte("feat: add widget\n\nAdds a widget."))
	fr.WriteToOutput = append([]byte("SPINDRIFT_PR_INTENT "+d.nonce+" "+payload+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if !result.result.PRIntentFound {
		t.Fatal("want PRIntentFound=true")
	}
	want := "feat: add widget\n\nAdds a widget."
	if result.result.PRIntent != want {
		t.Errorf("PRIntent: got %q, want %q", result.result.PRIntent, want)
	}
}

// A synthetic backstop line (ADR 0036) wins the authoritative outcome by
// last-line-wins, but the driver's own near-miss self-report must still
// survive on Result.Resolved.SelfReport (issues #2223 and #2224).
// outcome.Resolve takes the backstop line as authoritative with no nonce
// check (ADR 0055).
func TestDispatchWithRetry_SelfReportSurvivesSyntheticBackstop(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	fr.WriteToOutput = append([]byte("SPINDRIFT_OUTCOME: success\n"),
		[]byte("SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=blocked synthetic=true note=backstop\n")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if !result.result.Resolved.Outcome.Synthetic {
		t.Error("Outcome.Synthetic: got false, want true")
	}
	if result.result.Resolved.Outcome.Status != "blocked" {
		t.Errorf("Outcome.Status: got %q, want %q", result.result.Resolved.Outcome.Status, "blocked")
	}
	if !result.result.Resolved.SelfReportFound {
		t.Fatal("want SelfReportFound=true")
	}
	if result.result.Resolved.SelfReport.Status != "success" {
		t.Errorf("SelfReport.Status: got %q, want %q", result.result.Resolved.SelfReport.Status, "success")
	}
	if result.result.Resolved.SelfReport.Parsed {
		t.Error("SelfReport.Parsed: got true, want false (near-miss line does not parse the full grammar)")
	}
}

// outcomeResult must print resolved.SelfReportError to stderr with the
// "self-report scan" message (issue #2343). One log file cannot make the
// outcome tier succeed while the self-report tier hits an I/O error, so this
// calls outcomeResult directly with an injected Resolved.
func TestDispatchOutcomeResult_SelfReportErrorLoggedToStderr(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	logPath := d.logPath()
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatalf("write empty log: %v", err)
	}

	selfReportErr := errors.New("self-report boom")
	resolved := outcome.Resolved{
		Found:           true,
		Provenance:      outcome.ProvenanceGenuine,
		Outcome:         outcome.Outcome{Status: "ready"},
		SelfReportError: selfReportErr,
	}

	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	d.outcomeResult(logPath, resolved)
	w.Close()
	os.Stderr = old
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	stderr := string(captured)

	if !strings.Contains(stderr, "self-report scan") {
		t.Errorf("stderr must contain %q, got: %s", "self-report scan", stderr)
	}
	if !strings.Contains(stderr, selfReportErr.Error()) {
		t.Errorf("stderr must contain the injected error text %q, got: %s", selfReportErr.Error(), stderr)
	}
}

// SPINDRIFT_ISSUE_INTENT is the host-mediated issue-filing relay (issue
// #2018). Unlike PR-intent and comment it is one-to-many: every verifying
// line contributes its own payload.
func TestDispatchWithRetry_SuccessWithIssueIntentLinesPopulatesResult(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	first := base64.StdEncoding.EncodeToString([]byte(`{"title":"first"}`))
	second := base64.StdEncoding.EncodeToString([]byte(`{"title":"second"}`))
	fr.WriteToOutput = append([]byte("SPINDRIFT_ISSUE_INTENT "+d.nonce+" "+first+"\n"),
		append([]byte("SPINDRIFT_ISSUE_INTENT "+d.nonce+" "+second+"\n"),
			nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=ok")...)...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if !result.result.IssueIntentsFound {
		t.Fatal("want IssueIntentsFound=true")
	}
	want := []string{`{"title":"first"}`, `{"title":"second"}`}
	if len(result.result.IssueIntents) != len(want) || result.result.IssueIntents[0] != want[0] || result.result.IssueIntents[1] != want[1] {
		t.Errorf("IssueIntents: got %v, want %v", result.result.IssueIntents, want)
	}
}

// Ordinary runs emit no issue-intent signal, so false and nil
// must be the default shape (issue #2018's "no existing run path changes"
// acceptance criterion).
func TestDispatchWithRetry_NoIssueIntentLinesLeavesResultEmpty(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=ok")

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.IssueIntentsFound {
		t.Fatal("want IssueIntentsFound=false")
	}
	if len(result.result.IssueIntents) != 0 {
		t.Errorf("IssueIntents: got %v, want empty", result.result.IssueIntents)
	}
}

// A nonce mismatch still counts on Result.IssueIntentsRejected, so a caller
// can log a warning that distinguishes no issue-intent signal at all from one
// that failed nonce verification (issue #2976).
func TestDispatchWithRetry_IssueIntentLineWithWrongNoncePopulatesRejectedCount(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	encoded := base64.StdEncoding.EncodeToString([]byte(`{"title":"evil"}`))
	fr.WriteToOutput = append([]byte("SPINDRIFT_ISSUE_INTENT not-this-runs-nonce "+encoded+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.IssueIntentsFound {
		t.Fatal("want IssueIntentsFound=false for a nonce mismatch")
	}
	if result.result.IssueIntentsRejected.Total() != 1 {
		t.Errorf("IssueIntentsRejected: got %d, want 1", result.result.IssueIntentsRejected.Total())
	}
}

func TestDispatchWithRetry_PRIntentLineWithWrongNonceNotFound(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	encoded := base64.StdEncoding.EncodeToString([]byte("evil title\n\nevil body"))
	fr.WriteToOutput = append([]byte("SPINDRIFT_PR_INTENT not-this-runs-nonce "+encoded+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.PRIntentFound {
		t.Fatal("want PRIntentFound=false for a nonce mismatch")
	}
	if result.result.PRIntent != "" {
		t.Errorf("PRIntent: got %q, want empty", result.result.PRIntent)
	}
}

// A nonce mismatch still counts on Result.PRIntentRejected, so a caller can
// log a warning that distinguishes no PR-intent signal at all from one that
// failed nonce verification (issue #2976).
func TestDispatchWithRetry_PRIntentLineWithWrongNoncePopulatesRejectedCount(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	encoded := base64.StdEncoding.EncodeToString([]byte("evil title\n\nevil body"))
	fr.WriteToOutput = append([]byte("SPINDRIFT_PR_INTENT not-this-runs-nonce "+encoded+"\n"),
		nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=ok")...)

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true")
	}
	if result.result.PRIntentRejected.Total() != 1 {
		t.Errorf("PRIntentRejected: got %d, want 1", result.result.PRIntentRejected.Total())
	}
}

// A zero-exit box that wrote no outcome line still gets a best-effort
// classification, so gateIssue-style callers can explain what happened
// without reading the log themselves.
func TestDispatchWithRetry_SuccessWithoutOutcomeClassifies(t *testing.T) {
	fr := runner.NewFake()
	wantCls := driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return wantCls, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded, got false")
	}
	if result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=false")
	}
	if result.result.Classification != wantCls {
		t.Errorf("Classification: got %+v, want %+v", result.result.Classification, wantCls)
	}
}

func TestDispatchWithRetry_SuccessWithMalformedOutcomeSetsParseErr(t *testing.T) {
	fr := runner.NewFake()
	called := false
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		called = true
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1") // missing landing= and status=

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded, got false")
	}
	if result.result.ParseErr == nil {
		t.Fatal("want ParseErr set for an unparseable outcome line")
	}
	if result.result.Resolved.Found {
		t.Error("want OutcomeFound=false for an unparseable outcome line")
	}
	if called {
		t.Error("classify should not be called when the outcome line failed to parse")
	}
}

func TestDispatchWithRetry_TerminalNeverRetried(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (terminal failure), got true")
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls: got %d, want 1 (no retry on terminal)", len(fr.RunCalls))
	}
	if len(sleeps) != 0 {
		t.Errorf("sleep calls: got %d, want 0 (no sleep on terminal)", len(sleeps))
	}
	// The fake box wrote nothing to its log, so this is the "box never
	// launched" case (issue #3119): the error once() returned must surface on
	// Result.Err.
	if !errors.Is(result.result.Err, boxErr) {
		t.Errorf("Err: got %v, want boxErr", result.result.Err)
	}
}

// A terminal failure whose box produced log output ran and genuinely failed,
// so Result.Err stays nil. Only a pre-launch failure with no log content
// surfaces there (issue #3119).
func TestDispatchWithRetry_TerminalWithNonEmptyLogLeavesErrNil(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = boxErr
	fr.WriteToOutput = []byte("some box output before it failed\n")
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (terminal failure), got true")
	}
	if result.result.Err != nil {
		t.Errorf("Err: got %v, want nil (box ran and produced log output)", result.result.Err)
	}
}

func TestDispatchWithRetry_TerminalWithoutKillSignalLeavesKilledBySignalFalse(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (terminal failure), got true")
	}
	if result.result.KilledBySignal {
		t.Error("want KilledBySignal=false (plain error, not a signal kill), got true")
	}
}

// A terminal failure whose underlying error is a *runner.RunError with a
// signal-kill exit code sets Result.KilledBySignal (issue #2378).
func TestDispatchWithRetry_TerminalWithKillSignalSetsKilledBySignal(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = &runner.RunError{ExitCode: 143}
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (terminal failure), got true")
	}
	if !result.result.KilledBySignal {
		t.Error("want KilledBySignal=true (RunError ExitCode=143, SIGTERM), got false")
	}
}

// The hold a 429 with resetsAt causes does not consume the retry cap when the
// re-dispatch succeeds.
func TestDispatchWithRetry_HoldThenSuccess(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(2 * time.Hour)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps)) // holdJitter=0 for determinism
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded (success after hold), got false")
	}
	if len(fr.RunCalls) != 2 {
		t.Errorf("RunCalls: got %d, want 2 (initial + hold re-dispatch)", len(fr.RunCalls))
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	wantSleep := 2 * time.Hour // resetAt - fixedNow, jitter=0
	if sleeps[0] != wantSleep {
		t.Errorf("sleep duration: got %v, want %v", sleeps[0], wantSleep)
	}
}

// Only the re-dispatch following a 429 hold carries RESUME_AFTER_HOLD=1, so
// the box resumes its pinned session instead of re-pinning.
func TestDispatchWithRetry_HoldReDispatchSetsResumeAfterHold(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(2 * time.Hour)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps)) // holdJitter=0 for determinism
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls: got %d, want 2 (initial + hold re-dispatch)", len(fr.RunCalls))
	}
	if _, ok := fr.RunCalls[0].Env["RESUME_AFTER_HOLD"]; ok {
		t.Errorf("initial dispatch env has RESUME_AFTER_HOLD set, want absent: %v", fr.RunCalls[0].Env)
	}
	if got := fr.RunCalls[1].Env["RESUME_AFTER_HOLD"]; got != "1" {
		t.Errorf("hold re-dispatch env RESUME_AFTER_HOLD: got %q, want \"1\"", got)
	}
}

// The held first attempt burns real tokens before dying, and that content
// must still reach AllAttemptLogPaths and CumulativeUsage after the resumed
// attempt runs: Run's !resumeAfterHold guard on quarantinePriorRunLogs
// (box.go) stops the second dispatch from renaming the first attempt's
// rotated .1 log out of scanning range (issue #2575 AC3/AC4).
func TestDispatchWithRetry_HoldResumeCountsBothAttemptsUsage(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(2 * time.Hour)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps)) // holdJitter=0 for determinism

	firstAttemptResult := []byte(usageLine("", 5000, 250, 3.00))
	secondAttemptOutcome := nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok")

	calls := 0
	fr.RunFunc = func(box runner.Box) error {
		i := calls
		calls++
		if i == 0 {
			// The rate limit killed the box before it could print a verdict,
			// so the hold path fires while the log still holds real usage
			// data.
			box.Output.Write(firstAttemptResult) //nolint:errcheck
			return boxErr
		}
		box.Output.Write(secondAttemptOutcome) //nolint:errcheck
		return nil
	}

	result := d.Run()

	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls: got %d, want 2 (initial + hold re-dispatch)", len(fr.RunCalls))
	}
	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want a settled, successful outcome from the resumed attempt; got: %+v", result)
	}

	paths := AllAttemptLogPaths(d.pwd, d.number)
	if len(paths) != 2 {
		t.Fatalf("AllAttemptLogPaths: got %d entries, want 2 (the held first attempt's rotated .1 sibling plus the resumed second attempt's bare log): %+v", len(paths), paths)
	}

	got := d.CumulativeUsage()
	if diff := got.TotalCostUSD - 3.00; diff > 0.0001 || diff < -0.0001 {
		t.Errorf("TotalCostUSD = %v, want ~3.00 (the held first attempt's spend must still be counted, not lost to a wrongly re-fired quarantine)", got.TotalCostUSD)
	}
	if got.InputTokens != 5000 {
		t.Errorf("InputTokens = %d, want 5000 (the held first attempt's tokens must still be counted)", got.InputTokens)
	}
	if got.OutputTokens != 250 {
		t.Errorf("OutputTokens = %d, want 250 (the held first attempt's tokens must still be counted)", got.OutputTokens)
	}
}

// The re-dispatch following a 529 backoff transient, not just a 429 hold,
// also carries RESUME_AFTER_HOLD=1, so a cold restart on the backoff path
// does not re-pin --session-id on a possibly-existing session.
func TestDispatchWithRetry_TransientBackoffReDispatchSetsResumeAfterHold(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Overloaded}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 10, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls: got %d, want 2 (initial + backoff re-dispatch)", len(fr.RunCalls))
	}
	if _, ok := fr.RunCalls[0].Env["RESUME_AFTER_HOLD"]; ok {
		t.Errorf("initial dispatch env has RESUME_AFTER_HOLD set, want absent: %v", fr.RunCalls[0].Env)
	}
	if got := fr.RunCalls[1].Env["RESUME_AFTER_HOLD"]; got != "1" {
		t.Errorf("backoff re-dispatch env RESUME_AFTER_HOLD: got %q, want \"1\"", got)
	}
}

// A box that prints a valid SPINDRIFT_OUTCOME but then exits non-zero
// settles on that printed outcome (issue #2075) instead of being
// reclassified into a hold or an agent-failed.
func TestDispatchWithRetry_NonZeroExitWithOutcomeSettles(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = boxErr
	classified := false
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		classified = true
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=done")

	result := d.Run()

	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true (printed outcome settles despite non-zero exit)")
	}
	if !result.ok() {
		t.Error("want succeeded so the wave engine routes to Settle, not FAILED")
	}
	if result.result.Resolved.Outcome.Status != "ready" {
		t.Errorf("Outcome.Status: got %q, want \"ready\"", result.result.Resolved.Outcome.Status)
	}
	if classified {
		t.Error("classify was called; want the printed outcome to settle before classification")
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls: got %d, want 1 (no re-dispatch)", len(fr.RunCalls))
	}
	if len(sleeps) != 0 {
		t.Errorf("sleep calls: got %d, want 0 (no hold)", len(sleeps))
	}
}

func TestDispatchWithRetry_HoldJitterAdded(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(1 * time.Hour)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 10), fr, drv, fakeClock(fixedNow, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	wantSleep := 1*time.Hour + 10*time.Second
	if sleeps[0] != wantSleep {
		t.Errorf("sleep duration: got %v, want %v", sleeps[0], wantSleep)
	}
}

func TestDispatchWithRetry_ConsecutiveHoldsConsumeCapAndFail(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(30 * time.Minute)

	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (cap exhausted), got true")
	}
	// With max=3 the first hold is free and the next three count, so the
	// fourth 429 hits the cap before it sleeps: 4 runs, 3 sleeps.
	if len(fr.RunCalls) != 4 {
		t.Errorf("RunCalls: got %d, want 4", len(fr.RunCalls))
	}
	if len(sleeps) != 3 {
		t.Errorf("sleep calls: got %d, want 3 (one per hold before cap)", len(sleeps))
	}
}

// An exhausted hold cap on a fix pass fails with a distinguishable
// limit-exhausted note (issue #8460). The initial pass is pinned at the waves
// seam, which reaches the same retry loop.
func TestDispatchWithRetry_FixHoldCapExhaustionCarriesLimitExhaustedNote(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(30 * time.Minute)

	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))

	result := d.Fix(1, "ci failure detail")

	if result.ok() {
		t.Fatal("Fix succeeded, want a limit-exhausted failure")
	}
	if !errors.Is(result.result.Err, ErrLimitExhausted) {
		t.Errorf("Err: got %v, want ErrLimitExhausted", result.result.Err)
	}
	if note := result.result.FailureNote(); !strings.HasPrefix(note, "limit-exhausted: ") {
		t.Errorf("FailureNote: got %q, want limit-exhausted: prefix", note)
	}
}

// The hold and rate-limit status lines reach stdout (issue #1847, matching
// #1829's precedent for the announce line).
func TestDispatchWithRetry_ConsecutiveHoldsEmitToStdoutWithoutOverride(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(30 * time.Minute)

	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))

	var result Disposition
	out := testutil.CaptureStdout(t, func() { result = d.Run() })

	if result.ok() {
		t.Error("want failed (cap exhausted), got true")
	}
	if !strings.Contains(out, "rate limit; holding until") {
		t.Errorf("stdout missing rate-limit-hold status line, got %q", out)
	}
	if !strings.Contains(out, "hold cap exhausted") {
		t.Errorf("stdout missing hold-cap-exhausted status line, got %q", out)
	}
}

// The transient-backoff and transient-cap-exhausted status lines reach stdout
// (issue #1847).
func TestDispatchWithRetry_TransientRetriesEmitToStdoutWithoutOverride(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Network}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(2, 5, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	var result Disposition
	out := testutil.CaptureStdout(t, func() { result = d.Run() })

	if result.ok() {
		t.Error("want failed (cap exhausted), got true")
	}
	if !strings.Contains(out, "transient (network); retry") {
		t.Errorf("stdout missing transient-backoff status line, got %q", out)
	}
	if !strings.Contains(out, "transient retry cap exhausted") {
		t.Errorf("stdout missing transient-cap-exhausted status line, got %q", out)
	}
}

// holdCount resets after a non-429 outcome, so a hold, then a different
// transient, then a success does not accumulate cap from the first hold.
func TestDispatchWithRetry_HoldNotCountedAfterProgress(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(30 * time.Minute)

	fr := runner.NewFake()

	rateLimitCls := driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}
	overloadedCls := driver.Classification{Class: driver.Transient, Reason: driver.Overloaded}
	calls := 0
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		calls++
		if calls == 1 {
			return rateLimitCls, nil
		}
		return overloadedCls, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(1, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	result := d.Run()

	// Even with max=1 the sequence succeeds: run 1 holds on a 429 for free and
	// sets prevWasHold, run 2 is a 529 that resets prevWasHold and counts as
	// the first transient, and run 3 succeeds.
	if !result.ok() {
		t.Error("want succeeded (succeeded after mixed transients), got false")
	}
	if len(fr.RunCalls) != 3 {
		t.Errorf("RunCalls: got %d, want 3", len(fr.RunCalls))
	}
}

func TestDispatchWithRetry_TransientBackoffRetryAndSucceed(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Overloaded}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 10, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded (success after backoff retry), got false")
	}
	if len(fr.RunCalls) != 2 {
		t.Errorf("RunCalls: got %d, want 2", len(fr.RunCalls))
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	if sleeps[0] != 10*time.Second {
		t.Errorf("sleep duration: got %v, want %v", sleeps[0], 10*time.Second)
	}
}

func TestDispatchWithRetry_TransientCapExhausted(t *testing.T) {
	fr := runner.NewFake()
	fr.RunErr = boxErr
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Network}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(2, 5, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (cap exhausted), got true")
	}
	// max=2: initial run + 2 retries = 3 total runs, 2 sleeps.
	if len(fr.RunCalls) != 3 {
		t.Errorf("RunCalls: got %d, want 3", len(fr.RunCalls))
	}
	if len(sleeps) != 2 {
		t.Fatalf("sleep calls: got %d, want 2", len(sleeps))
	}
	// The backoff is linear, so retry 1 sleeps 5s and retry 2 sleeps 10s.
	if sleeps[0] != 5*time.Second {
		t.Errorf("sleep[0]: got %v, want %v", sleeps[0], 5*time.Second)
	}
	if sleeps[1] != 10*time.Second {
		t.Errorf("sleep[1]: got %v, want %v", sleeps[1], 10*time.Second)
	}
	// The cap-exhaustion path prints its own "!!" status line, so Result.Err
	// must stay nil or a caller duplicates it (issue #3119).
	if result.result.Err != nil {
		t.Errorf("Err: got %v, want nil (cap-exhaustion path prints its own message)", result.result.Err)
	}
}

// Dispatch treats a 429 with no resetsAt as a plain transient: backoff retry,
// not hold.
func TestDispatchWithRetry_RateLimitWithoutResetAtUsesBackoff(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: nil}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 15, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded (success after backoff for 429 without resetsAt), got false")
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	if sleeps[0] != 15*time.Second {
		t.Errorf("sleep duration: got %v, want 15s (backoff, not hold)", sleeps[0])
	}
}

// boxAndLimitWaitEvents keeps only the box and limit_wait records, the pair
// whose order marks a wait's start and end.
func boxAndLimitWaitEvents(recs []report.Record) (events []string, waits []report.Record) {
	for _, r := range recs {
		switch r.Event {
		case report.EventBox:
			events = append(events, r.Event)
		case report.EventLimitWait:
			events = append(events, r.Event)
			waits = append(waits, r)
		}
	}
	return events, waits
}

// A hold announces limit_wait carrying the full reset date and zone, and the
// re-dispatch's repeated box record ends the wait.
func TestDispatchWithRetry_HoldEmitsLimitWaitWithResetAt(t *testing.T) {
	read := testutil.InstallPipeReporter(t)
	fixedNow := time.Unix(1_000_000, 0).UTC()
	zone := time.FixedZone("UTC+5", 5*60*60)
	resetAt := fixedNow.Add(2 * time.Hour).In(zone)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	events, waits := boxAndLimitWaitEvents(read())
	if want := []string{"box", "limit_wait", "box"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events: got %v, want %v", events, want)
	}
	if want := "1970-01-12T15:46:40Z"; waits[0].ResetAt != want {
		t.Errorf("reset_at: got %q, want %q", waits[0].ResetAt, want)
	}
}

// A rate limit with no known reset falls to the transient backoff and still
// announces limit_wait, without reset_at.
func TestDispatchWithRetry_RateLimitWithoutResetAtEmitsLimitWait(t *testing.T) {
	read := testutil.InstallPipeReporter(t)
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 15, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	events, waits := boxAndLimitWaitEvents(read())
	if want := []string{"box", "limit_wait", "box"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events: got %v, want %v", events, want)
	}
	if waits[0].ResetAt != "" {
		t.Errorf("reset_at: got %q, want empty", waits[0].ResetAt)
	}
}

// Only a rate limit is a limit wait: other transient backoffs stay silent.
func TestDispatchWithRetry_OverloadedBackoffEmitsNoLimitWait(t *testing.T) {
	read := testutil.InstallPipeReporter(t)
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Overloaded}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 15, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	if _, waits := boxAndLimitWaitEvents(read()); len(waits) != 0 {
		t.Fatalf("overloaded backoff emitted limit_wait: %+v", waits)
	}
}

func TestDispatchWithRetry_HoldWithPastResetUsesJitterOnly(t *testing.T) {
	fixedNow := time.Unix(2_000_000, 0).UTC()
	resetAt := fixedNow.Add(-1 * time.Hour)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 7), fr, drv, fakeClock(fixedNow, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	d.Run()

	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	if sleeps[0] != 7*time.Second {
		t.Errorf("sleep duration: got %v, want 7s (clamped to jitter)", sleeps[0])
	}
}

// Dispatch holds and re-dispatches a box that exits zero and writes no
// SPINDRIFT_OUTCOME line when its log classifies as a rate limit with a known
// resetsAt, the same as a non-zero 429 exit, instead of dead-ending as
// status=missing (issue #565).
func TestDispatchWithRetry_ZeroExitRateLimitHoldsAndRedispatches(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(2 * time.Hour)

	fr := runner.NewFake()
	calls := 0
	fr.RunFunc = func(box runner.Box) error {
		calls++
		if calls == 2 && box.Output != nil {
			box.Output.Write([]byte("SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok nonce=" + box.Env["RUN_NONCE"] + "\n")) //nolint:errcheck
		}
		return nil
	}
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded, got false")
	}
	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true after hold + re-dispatch")
	}
	if calls != 2 {
		t.Errorf("Run calls: got %d, want 2 (initial zero-exit + hold re-dispatch)", calls)
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	wantSleep := 2 * time.Hour
	if sleeps[0] != wantSleep {
		t.Errorf("sleep duration: got %v, want %v", sleeps[0], wantSleep)
	}
}

// A zero-exit, no-outcome run whose log carries a transient marker but no
// resetsAt follows the backoff-retry path rather than an indefinite hold or
// an immediate status=missing (issue #565's third acceptance criterion).
func TestDispatchWithRetry_ZeroExitTransientWithoutResetAtUsesBackoff(t *testing.T) {
	fr := runner.NewFake()
	calls := 0
	fr.RunFunc = func(box runner.Box) error {
		calls++
		if calls == 2 && box.Output != nil {
			box.Output.Write([]byte("SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok nonce=" + box.Env["RUN_NONCE"] + "\n")) //nolint:errcheck
		}
		return nil
	}
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Overloaded}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 15, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded, got false")
	}
	if !result.result.Resolved.Found {
		t.Fatal("want OutcomeFound=true after backoff + re-dispatch")
	}
	if calls != 2 {
		t.Errorf("Run calls: got %d, want 2 (initial zero-exit + backoff re-dispatch)", calls)
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1", len(sleeps))
	}
	if sleeps[0] != 15*time.Second {
		t.Errorf("sleep duration: got %v, want 15s (backoff, not hold)", sleeps[0])
	}
}

// Consecutive zero-exit rate-limit holds that never recover count against the
// transient retry cap and land on failed rather than a silent or
// confusing status=missing (issue #565's second acceptance criterion).
func TestDispatchWithRetry_ZeroExitConsecutiveHoldsConsumeCapAndFail(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(30 * time.Minute)

	fr := runner.NewFake() // always exits zero, never writes an outcome line
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Error("want failed (cap exhausted), got true")
	}
	if len(fr.RunCalls) != 4 {
		t.Errorf("RunCalls: got %d, want 4", len(fr.RunCalls))
	}
	if len(sleeps) != 3 {
		t.Errorf("sleep calls: got %d, want 3 (one per hold before cap)", len(sleeps))
	}
}

// Issue #565's safety guard: Dispatch does not re-dispatch a zero-exit,
// no-outcome box that classifies as transient when OpenPRForIssue reports an
// open PR for the branch, because the box's work already landed and a retry
// would duplicate it. The Result passes through unchanged so settle's own PR
// lookup routes it.
func TestDispatchWithRetry_ZeroExitTransientSkipsRetryWhenPRExists(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(2 * time.Hour)

	fr := runner.NewFake() // always exits zero, never writes an outcome line
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	cfg := retryConfig(3, 0, 0)
	cfg.OpenPRForIssue = func(string) (forge.OpenPR, error) { return forge.OpenPR{Found: true}, nil }
	d := newTestDispatch(t, cfg, fr, drv, fakeClock(fixedNow, &sleeps))

	result := d.Run()

	if !result.ok() {
		t.Error("want succeeded (zero exit passthrough), got false")
	}
	if result.result.Resolved.Found {
		t.Error("want OutcomeFound=false")
	}
	if result.result.Classification.Reason != driver.RateLimit {
		t.Errorf("Classification: got %+v, want RateLimit passthrough", result.result.Classification)
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls: got %d, want 1 (no re-dispatch when a PR already exists)", len(fr.RunCalls))
	}
	if len(sleeps) != 0 {
		t.Errorf("sleep calls: got %d, want 0 (no hold when a PR already exists)", len(sleeps))
	}
}

// A 429 during a fix pass holds until reset instead of burning a fix attempt,
// because the retry policy applies to Fix as it does to Run (issue #441).
func TestDispatchWithRetry_AppliesToFixToo(t *testing.T) {
	fixedNow := time.Unix(1_000_000, 0).UTC()
	resetAt := fixedNow.Add(1 * time.Hour)

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.RateLimit, ResetAt: &resetAt}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(fixedNow, &sleeps))
	writeOutcomeOnFinalCall(fr, []error{boxErr, nil}, nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok"))

	result := d.Fix(1, "ci failure detail")

	if !result.ok() {
		t.Error("want succeeded (fix succeeded after hold), got false")
	}
	if len(fr.RunCalls) != 2 {
		t.Errorf("RunCalls: got %d, want 2 (initial fix attempt + hold re-dispatch)", len(fr.RunCalls))
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep calls: got %d, want 1 (held instead of burning the fix attempt)", len(sleeps))
	}
	if sleeps[0] != 1*time.Hour {
		t.Errorf("sleep duration: got %v, want 1h (hold until reset)", sleeps[0])
	}
}

// When the box's outbox holds a manifest.json written by a prior orchestrator
// run, a successful dispatch parses it into Result.Passes (issue #2983).
func TestDispatchWithRetry_ParsesPassManifestFromOutbox(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok")

	want := []passmanifest.Entry{
		{Pass: 1, Kind: "implement", OutcomeFound: false},
		{Pass: 2, Kind: "land", OutcomeFound: true},
	}
	manifestPath := filepath.Join(OutboxDirFor(d.pwd, d.number), "manifest.json")
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
		t.Fatal(err)
	}
	passmanifest.Write(manifestPath, want)

	result := d.Run()

	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want a successful, found outcome; got: %+v", result)
	}
	if !reflect.DeepEqual(result.result.Passes, want) {
		t.Errorf("Passes: got %+v, want %+v", result.result.Passes, want)
	}
}

// The pass-blind degrade contract (issue #2983 AC2): when no manifest.json
// lands in the outbox, the ordinary case for every other test here,
// Result.Passes is nil and every other field behaves as it did before Passes
// existed.
func TestDispatchWithRetry_MissingPassManifestDegradesToNil(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok")

	result := d.Run()

	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want a successful, found outcome; got: %+v", result)
	}
	if len(result.result.Passes) != 0 {
		t.Errorf("Passes: got %+v, want nil/empty (no manifest ever written)", result.result.Passes)
	}
	if result.result.ParseErr != nil {
		t.Errorf("ParseErr: got %v, want nil (a missing manifest must never surface as a parse error)", result.result.ParseErr)
	}
}

// captureStderr runs fn with os.Stderr swapped for a pipe and returns
// whatever fn wrote to it.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	fn()
	w.Close()
	os.Stderr = old
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	return string(captured)
}

// A quarantinePriorRunLogs run elsewhere in the fleet can rename a still-live
// attempt's log to "<path>.prior-run.N" while this Box is writing it (issue
// #3886): the canonical path goes missing mid-run, so Settle must find the
// file the Box actually wrote by identity, not by name, and restore it.
func TestDispatchWithRetry_LogRenamedMidRunRestoresCanonicalPath(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=done")

	logPath := d.logPath()
	moved := logPath + ".prior-run.2"
	fr.RunFunc = func(runner.Box) error {
		return os.Rename(logPath, moved)
	}

	var result Disposition
	stderr := captureStderr(t, func() { result = d.Run() })

	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want a successful, found outcome; got: %+v", result)
	}
	if result.result.Resolved.Outcome.Status != "ready" {
		t.Errorf("Outcome.Status: got %q, want %q", result.result.Resolved.Outcome.Status, "ready")
	}
	if !strings.Contains(stderr, logPath) || !strings.Contains(stderr, moved) {
		t.Errorf("stderr must name both %q and %q, got: %s", logPath, moved, stderr)
	}
	if !fileExists(logPath) {
		t.Error("want canonical log path restored on disk")
	}
	if fileExists(moved) {
		t.Error("want the moved-aside path gone after restore")
	}

	attempts := AllAttemptLogPaths(d.pwd, d.number)
	count := 0
	for _, pl := range attempts {
		if pl.Path == logPath {
			count++
		}
	}
	if count != 1 {
		t.Errorf("AllAttemptLogPaths must contain the canonical log exactly once, got %d: %+v", count, attempts)
	}

	lp := LogPaths(d.pwd, d.number)
	count = 0
	for _, pl := range lp {
		if pl.Path == logPath {
			count++
		}
	}
	if count != 1 {
		t.Errorf("LogPaths must contain the canonical log exactly once, got %d: %+v", count, lp)
	}
}

// If the canonical path is occupied by something else by the time Settle
// looks -- another process already recreated it -- restoring by rename would
// clobber that file, so this settles from the moved-aside copy instead and
// leaves both files in place.
func TestDispatchWithRetry_LogRenamedMidRunAndCanonicalReoccupiedSettlesFromMoved(t *testing.T) {
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=done")

	logPath := d.logPath()
	moved := logPath + ".prior-run.2"
	fr.RunFunc = func(runner.Box) error {
		if err := os.Rename(logPath, moved); err != nil {
			return err
		}
		return os.WriteFile(logPath, nil, 0o644)
	}

	var result Disposition
	stderr := captureStderr(t, func() { result = d.Run() })

	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want a successful, found outcome; got: %+v", result)
	}
	if result.result.Resolved.Outcome.Status != "ready" {
		t.Errorf("Outcome.Status: got %q, want %q", result.result.Resolved.Outcome.Status, "ready")
	}
	if !strings.Contains(stderr, logPath) || !strings.Contains(stderr, moved) {
		t.Errorf("stderr must name both %q and %q, got: %s", logPath, moved, stderr)
	}
	if !fileExists(logPath) {
		t.Error("want the reoccupied canonical path left alone")
	}
	if !fileExists(moved) {
		t.Error("want the moved-aside path left in place, not consumed")
	}
	if info, err := os.Stat(logPath); err != nil || info.Size() != 0 {
		t.Errorf("want the canonical path still the empty reoccupying file, size err=%v", err)
	}
}

// A log genuinely gone (removed, not renamed -- the Box's log dir vanished
// outright) must settle exactly as it did before #3886: no outcome found, no
// "moved" diagnostic, since reclaimAttemptLog has nothing on disk to point at.
func TestDispatchWithRetry_LogRemovedMidRunBehavesAsBefore(t *testing.T) {
	fr := runner.NewFake()
	classified := false
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		classified = true
		return driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	logPath := d.logPath()
	fr.RunFunc = func(runner.Box) error {
		if err := os.Remove(logPath); err != nil {
			return err
		}
		return boxErr
	}

	var result Disposition
	stderr := captureStderr(t, func() { result = d.Run() })

	if result.ok() {
		t.Errorf("want failed, got true: %+v", result)
	}
	if result.result.Resolved.Found {
		t.Errorf("want no outcome found, got: %+v", result.result.Resolved)
	}
	if !classified {
		t.Error("want classification to run when the log truly has nothing to reclaim")
	}
	if strings.Contains(stderr, "moved mid-run") {
		t.Errorf("must not print a moved diagnostic for a genuinely removed log, got: %s", stderr)
	}
}

// A pre-dispatch failure whose errno no retry can clear fails on first
// occurrence, without consuming the transient cap or sleeping; transient errnos
// keep the backoff-and-retry path up to Policy.Max (issue #5451).
func TestDispatchWithRetry_PreDispatchErrno(t *testing.T) {
	const policyMax = 3
	const permanentLine, capLine = "pre-dispatch failed permanently", "pre-dispatch retry cap exhausted"
	cases := []struct {
		name       string
		errno      syscall.Errno
		wantSleeps int
		wantCalls  int
		wantLine   string
	}{
		{"ENAMETOOLONG is permanent", syscall.ENAMETOOLONG, 0, 1, permanentLine},
		{"ELOOP is permanent", syscall.ELOOP, 0, 1, permanentLine},
		{"EIO is transient", syscall.EIO, policyMax, policyMax + 1, capLine},
		{"ESTALE is transient", syscall.ESTALE, policyMax, policyMax + 1, capLine},
		{"EACCES is transient", syscall.EACCES, policyMax, policyMax + 1, capLine},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sleeps []time.Duration
			d := newTestDispatch(t, retryConfig(policyMax, 5, 0), runner.NewFake(), fakeDriver{}, fakeClock(time.Now(), &sleeps))
			calls := 0
			once := func(bool) error {
				calls++
				return preDispatchErr{err: fmt.Errorf("rotate stale log: %w",
					&fs.PathError{Op: "stat", Path: "x", Err: tc.errno})}
			}

			var disp Disposition
			out := testutil.CaptureStdout(t, func() { disp = d.dispatchWithRetry(d.logPath(), once) })

			if disp.kind != dispositionFailed {
				t.Fatalf("disposition kind = %v, want failed", disp.kind)
			}
			if !errors.Is(disp.result.Err, tc.errno) {
				t.Errorf("Result.Err = %v, want it to wrap %v", disp.result.Err, tc.errno)
			}
			if len(sleeps) != tc.wantSleeps {
				t.Errorf("Sleep calls = %d, want %d", len(sleeps), tc.wantSleeps)
			}
			if calls != tc.wantCalls {
				t.Errorf("once calls = %d, want %d", calls, tc.wantCalls)
			}
			if !strings.Contains(out, tc.wantLine) {
				t.Errorf("stdout = %q, want it to contain %q", out, tc.wantLine)
			}
		})
	}
}

const oomLine = "==> spindrift: memory limit 5g, 2 processes killed by the out-of-memory killer\n"

func oomKill() runner.OOMKill { return runner.OOMKill{Kills: 2, MemoryMax: 5 << 30} }

func terminalDriver() fakeDriver {
	return fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Terminal, Reason: driver.TaskFailed}, nil
	}}
}

// A Box that fails after the kernel OOM-killed a process records the kill on
// the Failed Result and in its Pass log, without changing the error.
func TestDispatchWithRetry_OOMKilledFailedExitSetsResultOOMKill(t *testing.T) {
	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		box.OnOOMKill(oomKill())
		return &runner.RunError{ExitCode: 137, Msg: "box died"}
	}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, terminalDriver(), fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Fatal("want failed")
	}
	got := result.result.OOMKill
	if got == nil || *got != oomKill() {
		t.Errorf("Result.OOMKill: got %v, want %+v", got, oomKill())
	}
	if !result.result.KilledBySignal {
		t.Error("KilledBySignal: want true (exit 137 unchanged)")
	}
	log, err := os.ReadFile(d.logPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), oomLine); n != 1 {
		t.Errorf("Pass log has the OOM line %d times, want 1; log:\n%s", n, log)
	}
}

// A clean exit with a genuine outcome settles as it would without the kill;
// the kill shows only in the Pass log.
func TestDispatchWithRetry_OOMKilledCleanExitWithOutcomeStillSucceeds(t *testing.T) {
	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		box.OnOOMKill(oomKill())
		return nil
	}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, terminalDriver(), fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=done")

	result := d.Run()

	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want succeeded with the printed outcome, got ok=%v found=%v", result.ok(), result.result.Resolved.Found)
	}
	if result.result.OOMKill != nil {
		t.Errorf("Result.OOMKill: got %+v, want nil on a Succeeded result", result.result.OOMKill)
	}
	log, err := os.ReadFile(d.logPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), oomLine); n != 1 {
		t.Errorf("Pass log has the OOM line %d times, want 1; log:\n%s", n, log)
	}
}

// A failed exit that printed a genuine outcome settles on it despite a kill.
func TestDispatchWithRetry_OOMKilledFailedExitWithOutcomeStillSucceeds(t *testing.T) {
	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		box.OnOOMKill(oomKill())
		return boxErr
	}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, terminalDriver(), fakeClock(time.Time{}, &sleeps))
	fr.WriteToOutput = nonceLine(d, "SPINDRIFT_OUTCOME issue=1 landing=agent/issue-1 status=ready note=done")

	result := d.Run()

	if !result.ok() || !result.result.Resolved.Found {
		t.Fatalf("want succeeded with the printed outcome, got ok=%v found=%v", result.ok(), result.result.Resolved.Found)
	}
	if result.result.OOMKill != nil {
		t.Errorf("Result.OOMKill: got %+v, want nil on a Succeeded result", result.result.OOMKill)
	}
}

// A Box that was never OOM-killed leaves no line and no Result.OOMKill.
func TestDispatchWithRetry_NoOOMKillLeavesNoTrace(t *testing.T) {
	fr := runner.NewFake()
	fr.RunFunc = func(runner.Box) error { return &runner.RunError{ExitCode: 1} }
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, terminalDriver(), fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Fatal("want failed")
	}
	if result.result.OOMKill != nil {
		t.Errorf("Result.OOMKill: got %+v, want nil", result.result.OOMKill)
	}
	log, _ := os.ReadFile(d.logPath())
	if strings.Contains(string(log), "out-of-memory") {
		t.Errorf("Pass log mentions an OOM kill without one:\n%s", log)
	}
}

// A classify error after a kill still records the kill.
func TestDispatchWithRetry_OOMKilledClassifyErrorSetsResultOOMKill(t *testing.T) {
	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		box.OnOOMKill(oomKill())
		return &runner.RunError{ExitCode: 137}
	}
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, errors.New("unreadable log")
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Fatal("want failed")
	}
	if got := result.result.OOMKill; got == nil || *got != oomKill() {
		t.Errorf("Result.OOMKill: got %v, want %+v", got, oomKill())
	}
}

// A runner error that is not a *runner.RunError (a lost pasta exit status) still
// carries the kill onto the Failed Result.
func TestDispatchWithRetry_OOMKilledPlainErrorSetsResultOOMKill(t *testing.T) {
	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		box.OnOOMKill(oomKill())
		return errors.New("pasta lost its exit status")
	}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, terminalDriver(), fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Fatal("want failed")
	}
	if got := result.result.OOMKill; got == nil || *got != oomKill() {
		t.Errorf("Result.OOMKill: got %v, want %+v", got, oomKill())
	}
}

// Exhausting the transient retry cap settles on the last attempt, so its kill
// survives even though its log classified as transient.
func TestDispatchWithRetry_OOMKilledTransientCapExhaustedSetsResultOOMKill(t *testing.T) {
	fr := runner.NewFake()
	calls := 0
	fr.RunFunc = func(box runner.Box) error {
		calls++
		if calls == 2 {
			box.OnOOMKill(oomKill())
		}
		return &runner.RunError{ExitCode: 137}
	}
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{Class: driver.Transient, Reason: driver.Overloaded}, nil
	}}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(1, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))

	result := d.Run()

	if result.ok() {
		t.Fatal("want failed (cap exhausted)")
	}
	if calls != 2 {
		t.Fatalf("Run calls = %d, want 2", calls)
	}
	if got := result.result.OOMKill; got == nil || *got != oomKill() {
		t.Errorf("Result.OOMKill: got %v, want %+v", got, oomKill())
	}
}
