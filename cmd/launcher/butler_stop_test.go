package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// stopButlerLaunchContext is a Butler-kind launchContext over a local Ledger
// repo whose one due Chore "bugs" runs fr.
func stopButlerLaunchContext(t *testing.T, repo string, fr *runner.Fake) *launchContext {
	t.Helper()
	fc := forge.NewFake()
	fc.PostIssueURL = "https://example.com/issues/9301"
	return &launchContext{
		config: config{Knobs: butlerTestSchemaConfig("bugs", "local", map[string]string{
			"CODE_FORGE_ACCUMULATION_REPO_DIR": repo,
		}, func(sc *inputdoc.Knobs) { sc.ButlerChoreClasses = "bugs=error-handling" }), workLabel: "agent-go", dispatchKind: dispatchkind.Butler},
		factory:      testFactory(t, t.TempDir(), fr),
		issueTracker: fc.AsIssueFiler(),
		capabilities: forge.Capabilities{HostPostedIssueFiler: testHostFiler(t)},
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
		cleanup:      func() {},
	}
}

// stopSecurityLaunchContext is a Security-kind launchContext over one
// scripted alert, so an unsignalled run would claim and launch a Box.
func stopSecurityLaunchContext(t *testing.T, repo string, fr *runner.Fake) *launchContext {
	t.Helper()
	fc := forge.NewFake()
	fc.SetSecurityAlerts(forge.SecurityAlert{
		ID: "7", Kind: forge.AlertKindCode, Severity: "high", CreatedAt: time.Now().Add(-time.Minute),
		URL:  "https://forge.test/o/r/security/code-scanning/7",
		Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "query built from user input"},
	})
	lc := securityLaunchContext(t, repo, "code")
	lc.factory = testFactoryOfKind(t, t.TempDir(), fr, dispatchkind.Security)
	lc.issueTracker = fc.AsIssueFiler()
	lc.capabilities = fakeCapabilities(fc)
	lc.merge = settle.NewFake()
	lc.terminated = terminate.NewRegistry()
	return lc
}

// A stop that fired before the verb reached its Box exits 7 on both verbs
// with no claim in the Ledger and no error line: the operator asked for it.
func TestCmdButler_StopBeforeBoxExitsSignalledStopWithNoClaim(t *testing.T) {
	cases := []struct {
		name   string
		build  func(t *testing.T, repo string, fr *runner.Fake) *launchContext
		source string
	}{
		{"butler", stopButlerLaunchContext, "bugs"},
		{"security", stopSecurityLaunchContext, "code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setKnob(t, "FILER_MODEL", "test-model")
			withStubbedSignals(t, true, false)
			repo := ledgertest.NewRepo(t)
			fr := runner.NewFake()
			fr.RunFunc = func(runner.Box) error {
				t.Error("a Box ran after the stop had fired")
				return nil
			}
			var stderr bytes.Buffer
			code := cmdButler(tc.build(t, repo, fr), tc.source, &stderr)
			if code != int(exitcode.SignalledStop) {
				t.Errorf("code = %d, want %d (stderr: %s)", code, int(exitcode.SignalledStop), stderr.String())
			}
			if strings.TrimSpace(stderr.String()) != "" {
				t.Errorf("stderr = %q, want none: a requested stop is not an error", stderr.String())
			}
			assertNoButlerLedgerClaims(t, repo)
		})
	}
}

// A stop that coincides with a setup failure still exits 7, not ConfigInvalid:
// the early returns before Sweep apply the same override dispatch does (#3522).
func TestCmdButler_StopWinsOverSetupError(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(lc *launchContext) string
	}{
		{"unresolvable settings", func(*launchContext) string { return "no-such-unit" }},
		{"no dispatch kind", func(lc *launchContext) string { lc.config.dispatchKind = nil; return "bugs" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setKnob(t, "FILER_MODEL", "test-model")
			withStubbedSignals(t, true, false)
			lc := stopButlerLaunchContext(t, ledgertest.NewRepo(t), runner.NewFake())
			unit := tc.mutate(lc)
			var stderr bytes.Buffer
			code := cmdButler(lc, unit, &stderr)
			if code != int(exitcode.SignalledStop) {
				t.Errorf("code = %d, want %d (stderr: %s)", code, int(exitcode.SignalledStop), stderr.String())
			}
		})
	}
}

// A stop arriving while the Box runs kills it through the factory and exits 7,
// on both verbs.
func TestCmdButler_StopDuringBoxKillsTheBoxAndExitsSignalledStop(t *testing.T) {
	cases := []struct {
		name   string
		build  func(t *testing.T, repo string, fr *runner.Fake) *launchContext
		source string
	}{
		{"butler", stopButlerLaunchContext, "bugs"},
		{"security", stopSecurityLaunchContext, "code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setKnob(t, "FILER_MODEL", "test-model")
			stopCh := make(chan struct{})
			orig := installStopSignal
			installStopSignal = func() (<-chan struct{}, <-chan struct{}, func()) {
				return stopCh, nil, func() {}
			}
			t.Cleanup(func() { installStopSignal = orig })

			released := make(chan struct{})
			t.Cleanup(func() { close(released) })
			fr := runner.NewFake()
			fr.RunFunc = func(runner.Box) error {
				close(stopCh)
				<-released // the fake abandons this goroutine once Kill lands
				return nil
			}
			var stderr bytes.Buffer
			code := cmdButler(tc.build(t, ledgertest.NewRepo(t), fr), tc.source, &stderr)
			if code != int(exitcode.SignalledStop) {
				t.Errorf("code = %d, want %d (stderr: %s)", code, int(exitcode.SignalledStop), stderr.String())
			}
			if len(fr.KillCalls) != 1 {
				t.Errorf("KillCalls = %v, want one kill of the unit's Box", fr.KillCalls)
			}
		})
	}
}
