package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/inputdoc"
)

// The full configErr/runErr to exit-code mapping for `spindrift doctor`
// (issue #2569): configErr always wins with 2, as do runErrs wrapping
// errLaunchGateConfigInvalid (issue #2942);
// 0 for a clean run, 3 for doctor.ErrConnectivity, 4 for
// doctor.ErrRequiredLabelsMissing, 1 for anything else.
func TestDoctorExitCodeFor(t *testing.T) {
	cases := []struct {
		name      string
		configErr error
		runErr    error
		want      int
	}{
		{"configErr set", errors.New("bad config"), nil, 2},
		{"nil, nil", nil, nil, 0},
		{"ErrConnectivity", nil, fmt.Errorf("%w: boom", doctor.ErrConnectivity), 3},
		{"ErrRequiredLabelsMissing", nil, fmt.Errorf("%w: boom", doctor.ErrRequiredLabelsMissing), 4},
		{"errLaunchGateConfigInvalid runErr", nil, fmt.Errorf("%w: boom", errLaunchGateConfigInvalid), 2},
		// Exit 1 is deliberately unreachable from a real doctorReport call
		// after #2569 and #2942: doctor.Run's probes and the read-only
		// capability and network-mode gates classify every real
		// runErr, leaving exit 1 for a programming error. This
		// pure-translator row is the only coverage it can get.
		{"other error", nil, errors.New("boom"), 1},
		{"configErr and runErr both set", errors.New("bad config"), fmt.Errorf("%w: boom", doctor.ErrConnectivity), 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := doctorExitCodeFor(tc.configErr, tc.runErr); got != tc.want {
				t.Errorf("doctorExitCodeFor(%v, %v) = %d, want %d", tc.configErr, tc.runErr, got, tc.want)
			}
		})
	}
}

// Issue #2569's configErr class through the real validateConfig(c) path, not
// a hand-injected error: a config missing MERGE_MODE exits 2 and explains why
// on stderr, but runDoctor still runs and writes its full ok/MISSING report
// to stdout.
func TestDoctorReport_ConfigErr_ExitsTwoAndStillRunsDoctor(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.MergeMode = "bogus"

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 2 {
		t.Errorf("want exit 2, got %d", got)
	}
	if !strings.Contains(stderr.String(), "MERGE_MODE") {
		t.Errorf("want stderr to name the MERGE_MODE problem, got %q", stderr.String())
	}
	if stdout.String() == "" {
		t.Error("want stdout to still carry doctor's own report, got empty")
	}
	if !strings.Contains(stdout.String(), "issue tracker confirmed") {
		t.Errorf("want stdout to still report the issue-tracker check, got %q", stdout.String())
	}
}

// AC2's "names each failed check": two simultaneously broken required knobs
// must both appear in the stderr summary, not just the first one a fail-fast
// gate would have stopped at.
func TestDoctorReport_ConfigInvalid_NamesEveryBrokenKnob(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.MergeMode = "bogus"
	c.GitUserName = ""

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 2 {
		t.Errorf("want exit 2, got %d", got)
	}
	if !strings.Contains(stderr.String(), "MERGE_MODE") {
		t.Errorf("want stderr to name the MERGE_MODE problem, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "--user-name") {
		t.Errorf("want stderr to also name the --user-name problem, got %q", stderr.String())
	}
}

// Pins a regression: gating cmdDoctor on the full validate(c), which includes
// the runtime prerequisite as Required, turned an advisory-only "runtime not
// ready" finding into an exit-2 failure. A config
// whose only problem is an unresolvable RUNTIME value must still exit 0.
func TestDoctorReport_RuntimeNotReady_StaysAdvisory(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.runtime = "not-a-real-runtime-binary"

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 0 {
		t.Errorf("want exit 0 (runtime readiness is advisory), got %d; stderr: %q", got, stderr.String())
	}
	if stderr.String() != "" {
		t.Errorf("want stderr empty, got %q", stderr.String())
	}
}

// Issue #2569's ErrConnectivity class: a validateConfig(c)-clean config whose
// issue-tracker probe fails with forge.ErrAuthFailure, which doctor.Run wraps
// in doctor.ErrConnectivity, exits 3 and explains the failure on stderr.
func TestDoctorReport_ErrConnectivity_ExitsThree(t *testing.T) {
	f := forge.NewFake()
	f.ProbeErr = forge.ErrAuthFailure

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(minimalValidConfig(), f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 3 {
		t.Errorf("want exit 3, got %d", got)
	}
	if stderr.String() == "" {
		t.Error("want stderr to contain the failure explanation, got empty")
	}
}

// Issue #2569's ErrRequiredLabelsMissing class: a validateConfig(c)-clean
// config with missing work labels, declined interactively, exits 4 and names
// the missing labels on stderr.
func TestDoctorReport_ErrRequiredLabelsMissing_ExitsFour(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // three missing

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader("n\n"), doctorOptions{interactive: true, verbose: true})

	if got != 4 {
		t.Errorf("want exit 4, got %d", got)
	}
	if !strings.Contains(stderr.String(), "agent-in-progress") {
		t.Errorf("want stderr to name the missing label(s), got %q", stderr.String())
	}
}

// configErr's exit-code precedence over runErr (issue #2569) through a
// scenario where both are genuinely non-nil at once, proving the precedence is
// reachable end to end and not just true of the doctorExitCodeFor table test,
// and that neither explanation is dropped from stderr.
func TestDoctorReport_ConfigAndRunBothBroken_ConfigErrWinsExitCodeButBothReport(t *testing.T) {
	f := forge.NewFake()
	f.ProbeErr = forge.ErrAuthFailure

	c := minimalValidConfig()
	c.MergeMode = "bogus"

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 2 {
		t.Errorf("want exit 2 (configErr wins), got %d", got)
	}
	if !strings.Contains(stderr.String(), "MERGE_MODE") {
		t.Errorf("want stderr to contain the configErr explanation, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), forge.ErrAuthFailure.Error()) || !strings.Contains(stderr.String(), "GH_TOKEN") {
		t.Errorf("want stderr to also contain the runErr explanation, got %q", stderr.String())
	}
}

// Issue #2569's healthy class: a validateConfig(c)-clean config with every
// doctor check passing exits 0 with an entirely empty stderr, since no
// failure means no failure explanation at all.
func TestDoctorReport_Healthy_ExitsZeroStderrEmpty(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 0 {
		t.Errorf("want exit 0, got %d", got)
	}
	if stderr.String() != "" {
		t.Errorf("want stderr empty, got %q", stderr.String())
	}
}

// Issue #3920: --butler is opt-in, so the same otherwise-healthy config
// (BUTLER_CHORES unset) exits 0 without the flag but exits 2 with it, since
// resolveButlerSettings rejects an empty BUTLER_CHORES via chore.ErrNoChores.
func TestDoctorReport_Butler_OptInValidatesButlerConfig(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"

	var stdoutNoButler, stderrNoButler bytes.Buffer
	if got := doctorReport(doctorReadContext(c, f), &stdoutNoButler, &stderrNoButler, strings.NewReader(""), doctorOptions{interactive: false, verbose: true}); got != 0 {
		t.Errorf("without --butler: want exit 0, got %d; stderr: %q", got, stderrNoButler.String())
	}
	if stderrNoButler.String() != "" {
		t.Errorf("without --butler: want stderr empty, got %q", stderrNoButler.String())
	}

	var stdoutButler, stderrButler bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdoutButler, &stderrButler, strings.NewReader(""), doctorOptions{interactive: false, verbose: true, selected: []string{butlerDoctorFlag}})
	if got != 2 {
		t.Errorf("with --butler: want exit 2, got %d; stderr: %q", got, stderrButler.String())
	}
	if !strings.Contains(stderrButler.String(), "butler") {
		t.Errorf("with --butler: want stderr to name the butler config problem, got %q", stderrButler.String())
	}
	if stdoutButler.String() == "" {
		t.Error("with --butler: want stdout to still carry doctor's own report (issue #2559), got empty")
	}
}

// Issue #6343: doctor --butler refuses a tracker that cannot file issues
// host-side, through the same resolveButlerSettings chain.
func TestDoctorReport_Butler_TrackerCannotFileExitsConfigInvalid(t *testing.T) {
	setKnob(t, "FILER_MODEL", "claude-haiku-4-5-20251001")
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = append([]string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}, doctor.LedgerLabelNames()...)
	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.CodeForge = "github"
	c.ButlerChores = "bugs"
	c.ButlerClaimTimeout = "15m"
	c.setRowKnob("BUTLER_TUNING_COOLDOWN", inputdoc.SchemaDefault("BUTLER_TUNING_COOLDOWN"))

	rc := doctorReadContext(c, f)
	rc.capabilities = forge.ResolveCapabilities(f, f, backend.Descriptor{}, backend.Descriptor{})
	var stdout, stderr bytes.Buffer
	got := doctorReport(rc, &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true, selected: []string{butlerDoctorFlag}})
	if got != 2 || !strings.Contains(stderr.String(), "host-side issue filing") {
		t.Errorf("want exit 2 naming host-side issue filing, got %d; stderr: %q", got, stderr.String())
	}
}

// Issue #3920: doctor --butler folds resolveButlerSettings's whole chain
// (butlerPreflight, BUTLER_EVERY, BUTLER_CLAIM_TIMEOUT, DAEMON_AWAKE_WINDOW)
// into configErr, so each guard must reach exit 2 through doctorReport. The
// "healthy" row proves the baseline clears every guard, so each failing row
// fails for its own reason. The DRIVER=opencode row drives config.driver
// through resolveAgentPresenceSignals and must still clear the Filer guard
// (issue #5330), so re-gating the Filer on the Driver shows up here.
func TestDoctorReport_Butler_MisconfigExitsConfigInvalid(t *testing.T) {
	newHealthyConfig := func(t *testing.T) config {
		t.Helper()
		setKnob(t, "FILER_MODEL", "claude-haiku-4-5-20251001")
		c := minimalValidConfig()
		c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
			"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
		c.CodeForge = "github" // ledger-capable (the Strategy's NewLedger != nil)
		c.ButlerChores = "bugs"
		c.ButlerClaimTimeout = "15m" // parseButlerClaimTimeout rejects "" outright
		c.setRowKnob("BUTLER_TUNING_COOLDOWN", inputdoc.SchemaDefault("BUTLER_TUNING_COOLDOWN"))
		return c
	}

	cases := []struct {
		name    string
		mutate  func(t *testing.T, c *config)
		wantErr string // substring expected on stderr; "" means want exit 0
	}{
		{
			name:    "healthy baseline",
			mutate:  func(t *testing.T, c *config) {},
			wantErr: "",
		},
		{
			name: "no filer provisioned",
			mutate: func(t *testing.T, c *config) {
				setKnob(t, "FILER_MODEL", "")
			},
			wantErr: "needs a provisioned Filer",
		},
		{
			name: "DRIVER=opencode provisions a filer from FILER_MODEL",
			mutate: func(t *testing.T, c *config) {
				c.driver = "opencode"
			},
			wantErr: "",
		},
		{
			name: "non-ledger CODE_FORGE",
			mutate: func(t *testing.T, c *config) {
				c.CodeForge = "git"
			},
			wantErr: "cannot host a butler Ledger",
		},
		{
			name: "malformed BUTLER_CHORE_CLASSES",
			mutate: func(t *testing.T, c *config) {
				c.ButlerChoreClasses = "bugs" // missing "=chore" pairing
			},
			wantErr: "BUTLER_CHORE_CLASSES",
		},
		{
			name: "patch rung off ignores a malformed BUTLER_PATCH_CLASSES",
			mutate: func(t *testing.T, c *config) {
				c.ButlerPatchClasses = "bugs" // missing "=chore" pairing; BUTLER_MAX_PATCHES_PER_DAY stays 0
			},
			wantErr: "",
		},
		{
			name: "patch class outside the promotion classes rejected",
			mutate: func(t *testing.T, c *config) {
				c.ButlerChoreClasses = "bugs=error-handling"
				c.ButlerPatchClasses = "bugs=resource-leak"
				c.ButlerMaxPatchesPerDay = 1
			},
			wantErr: "BUTLER_PATCH_CLASSES",
		},
		{
			name: "patch class entry for a not-enabled chore rejected",
			mutate: func(t *testing.T, c *config) {
				c.ButlerChoreClasses = "bugs=error-handling"
				c.ButlerPatchClasses = "docs-drift=stale-reference"
				c.ButlerMaxPatchesPerDay = 1
			},
			wantErr: "BUTLER_PATCH_CLASSES",
		},
		{
			name: "sweep cap above day cap",
			mutate: func(t *testing.T, c *config) {
				c.ButlerMaxFindingsPerSweep = 6
				c.ButlerMaxFindingsPerDay = 5
			},
			wantErr: "exceeds",
		},
		{
			name: "malformed BUTLER_EVERY",
			mutate: func(t *testing.T, c *config) {
				c.ButlerEvery = "not-a-duration"
			},
			wantErr: "BUTLER_EVERY",
		},
		{
			name: "malformed BUTLER_CLAIM_TIMEOUT",
			mutate: func(t *testing.T, c *config) {
				c.ButlerClaimTimeout = "not-a-duration"
			},
			wantErr: "BUTLER_CLAIM_TIMEOUT",
		},
		{
			name: "malformed BUTLER_TUNING_COOLDOWN",
			mutate: func(t *testing.T, c *config) {
				c.setRowKnob("BUTLER_TUNING_COOLDOWN", "-1h")
			},
			wantErr: "BUTLER_TUNING_COOLDOWN",
		},
		{
			name: "malformed DAEMON_AWAKE_WINDOW",
			mutate: func(t *testing.T, c *config) {
				c.DaemonAwakeWindow = "not-a-window"
			},
			wantErr: "DAEMON_AWAKE_WINDOW",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = append([]string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete", "agent-review-finding"}, doctor.LedgerLabelNames()...)

			c := newHealthyConfig(t)
			tc.mutate(t, &c)

			var stdout, stderr bytes.Buffer
			got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true, selected: []string{butlerDoctorFlag}})

			if tc.wantErr == "" {
				if got != 0 {
					t.Errorf("want exit 0, got %d; stderr: %q", got, stderr.String())
				}
				return
			}
			if got != 2 {
				t.Errorf("want exit 2, got %d; stderr: %q", got, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("want stderr to contain %q, got %q", tc.wantErr, stderr.String())
			}
		})
	}
}

// Issue #2942 AC4: runDoctor's call site reads the package-level gateRegistry
// var it is handed rather than some other fixed set, which
// launchgates_test.go's TestWalkGateRegistry_StopsAtFirstFailure cannot prove.
// The test swaps that var for a substitute and drives it through runDoctor
// itself, not a direct walkGateRegistry call.
func TestDoctorGateRegistryReport_FailingGate_ErrorPropagatesAndPriorGatesReport(t *testing.T) {
	wantErr := errors.New("second gate failed")
	original := gateRegistry
	gateRegistry = []launchGate{
		{Name: "first", Check: func(config, forge.Capabilities, io.Writer) error { return nil }},
		{Name: "second", Check: func(config, forge.Capabilities, io.Writer) error { return wantErr }},
	}
	defer func() { gateRegistry = original }()

	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"

	var buf bytes.Buffer
	_, report := doctorCheckSets(c)
	err := runDoctor(f, f, forge.Capabilities{}, c, doctor.NewReporter(&buf, true), &buf, strings.NewReader(""), false, false, report)

	if !errors.Is(err, wantErr) {
		t.Fatalf("runDoctor() error = %v, want %v", err, wantErr)
	}
	if !strings.Contains(buf.String(), "ok: first") {
		t.Errorf("runDoctor() output = %q, want it to report the passing first gate before the failure", buf.String())
	}
	if strings.Contains(buf.String(), "ok: second") {
		t.Errorf("runDoctor() output = %q, want it to NOT report the failing second gate as ok", buf.String())
	}
	if !strings.Contains(buf.String(), "MISSING: second: "+wantErr.Error()) {
		t.Errorf("runDoctor() output = %q, want it to report the failing second gate's MISSING line", buf.String())
	}
}

// Pins runDoctor's call site to collectAll=true, walkSplitGateRegistry's
// trailing argument (issue #2942): with two non-Network gates broken at once,
// doctor must enumerate both MISSING lines rather than stopping at the first,
// matching docs/reference.md's exit-2 rule that a configuration problem names
// every simultaneously-broken required knob.
func TestDoctorGateRegistryReport_CollectAll_ReportsEveryFailingNonNetworkGate(t *testing.T) {
	firstErr := errors.New("first gate failed")
	secondErr := errors.New("second gate failed")
	original := gateRegistry
	gateRegistry = []launchGate{
		{Name: "first", Check: func(config, forge.Capabilities, io.Writer) error { return firstErr }},
		{Name: "second", Check: func(config, forge.Capabilities, io.Writer) error { return secondErr }},
		{Name: "third", Check: func(config, forge.Capabilities, io.Writer) error { return nil }},
	}
	defer func() { gateRegistry = original }()

	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"

	var buf bytes.Buffer
	_, report := doctorCheckSets(c)
	_ = runDoctor(f, f, forge.Capabilities{}, c, doctor.NewReporter(&buf, true), &buf, strings.NewReader(""), false, false, report)

	if !strings.Contains(buf.String(), "MISSING: first: "+firstErr.Error()) {
		t.Errorf("runDoctor() output = %q, want it to report the first failing gate's MISSING line", buf.String())
	}
	if !strings.Contains(buf.String(), "MISSING: second: "+secondErr.Error()) {
		t.Errorf("runDoctor() output = %q, want it to also report the second failing gate's MISSING line (collectAll must not stop at the first failure)", buf.String())
	}
}

// Regression test for the gap issue #2942 closes: doctor used to report only
// the connector write gate, so a relay-incapable CODE_FORGE with read-only access (a
// forge with no bundle-relay implementation) passed doctor clean even though it fails
// the same gate at dispatch. checkReadOnlyCapabilityGate wraps
// errLaunchGateConfigInvalid, so the exit is 2, not the internal-error 1.
func TestDoctorReport_ReadOnlyCapabilityGate_GitCodeForge_ExitsTwoAndNamesBundleRelay(t *testing.T) {
	withRelayIncapableGit(t)
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.CodeForge = "git"
	c.setRowKnob("CODE_FORGE_REMOTE_URL", "https://example.com/repo.git")
	c.BoxForgeAndIssueAccess = "read-only"

	var stdout, stderr bytes.Buffer
	got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true})

	if got != 2 {
		t.Errorf("want exit 2 (checkReadOnlyCapabilityGate wraps errLaunchGateConfigInvalid), got %d; stderr: %q", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "bundle-relay") {
		t.Errorf("want stderr to name the read-only-capability gate's bundle-relay message, got %q", stderr.String())
	}
}

// The exit-2 half of issue #2886: a Consumer whose driver credentials are
// unset sees the driver-credentials row's own Remedy on stderr, not just its
// error text. stdout is not the proof here, since doctorReport prints
// configErr alone to stderr and an operator reading only that must still be
// told how to fix it.
func TestDoctorReport_ConfigErr_CarriesFailingRowRemedy(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.ClaudeOAuthToken, c.AnthropicAPIKey = "", ""

	wantRemedy := checkByName(t, doctorExtraChecks(c), "driver-credentials").Remedy

	var stdout, stderr bytes.Buffer
	if got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: true}); got != 2 {
		t.Errorf("want exit 2, got %d", got)
	}
	if !strings.Contains(stderr.String(), wantRemedy) {
		t.Errorf("want stderr to carry the driver-credentials remedy %q, got %q", wantRemedy, stderr.String())
	}
}

// requiredLabels names only what the selected kinds and the work kind's own
// relay need: the butler patch label waits on a nonzero daily cap and a
// tracker/forge pair that can land patches, and the review-finding label on a
// read-only work Box with a provisioned Filer. A tracker with no label
// registry (local, jira) never gets an extra Required label (issue #4400).
func TestRequiredLabels(t *testing.T) {
	setKnob(t, "FILER_MODEL", "test-model")
	cf := forge.NewFake()
	githubDesc, _ := backend.ByName("github")
	patchCaps := forge.Capabilities{
		BranchPusher: fakeBranchPusher{}, DraftPRCreator: fakeDraftPRCreator{}, IssueLabeler: fakeIssueLabeler{},
		PRForge: cf.PRForgeFake, BranchDeleter: cf,
		ForgeDescriptor: githubDesc, TrackerDescriptor: githubDesc,
	}
	mk := func(tracker, driver string, patches int, caps forge.Capabilities, chores ...string) readContext {
		var c config
		c.ButlerChores = strings.Join(chores, " ")
		c.IssueTracker = tracker
		c.driver = driver
		c.ButlerMaxPatchesPerDay = patches
		return readContext{config: c, codeForge: cf, capabilities: caps}
	}
	for _, tc := range []struct {
		name string
		opts doctorOptions
		rc   readContext
		want []string
	}{
		{"no flags", doctorOptions{}, mk("github", "", 0, patchCaps), []string{"agent-review-finding"}},
		{"read-only with filer", doctorOptions{}, mk("github", "claude", 0, patchCaps), []string{"agent-review-finding"}},
		{"read-only with filer, opencode", doctorOptions{}, mk("github", "opencode", 0, patchCaps), []string{"agent-review-finding"}},
		{"security", doctorOptions{selected: []string{"--security"}}, mk("github", "", 0, patchCaps), []string{"agent-security-finding", "agent-review-finding"}},
		{"security leaves the butler's labels out", doctorOptions{selected: []string{"--security"}}, mk("github", "", 2, patchCaps, "bugs"), []string{"agent-security-finding", "agent-review-finding"}},
		{"butler leaves the security label out", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 0, patchCaps), []string{"agent-butler-finding", "agent-review-finding"}},
		{"butler and security", doctorOptions{selected: []string{butlerDoctorFlag, "--security"}}, mk("github", "", 0, patchCaps), []string{"agent-butler-finding", "agent-security-finding", "agent-review-finding"}},
		{"butler, patches off", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 0, patchCaps), []string{"agent-butler-finding", "agent-review-finding"}},
		{"butler, patches on", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 2, patchCaps), []string{"agent-butler-finding", "agent-butler-patch", "agent-review-finding"}},
		{"butler, patches on but no patch forge", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 2, forge.Capabilities{}), []string{"agent-butler-finding", "agent-review-finding"}},
		{"research", doctorOptions{selected: []string{researchDoctorFlag}}, mk("github", "", 0, patchCaps), append(doctor.ResearchLabelNames(), "agent-review-finding")},
		{"research, custom verdicts", doctorOptions{selected: []string{researchDoctorFlag}}, func() readContext {
			rc := mk("github", "", 0, patchCaps)
			rc.config.ResearchVerdicts = `[{"verdict":"go","label":"research-go"},{"verdict":"nogo","label":"research-nogo"}]`
			return rc
		}(), []string{"agent-research", "agent-research-in-progress", "agent-research-failed", "research-go", "research-nogo", "agent-research-finding", "agent-review-finding"}},
		{"butler patches on", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "claude", 1, patchCaps), []string{"agent-butler-finding", "agent-butler-patch", "agent-review-finding"}},
		{"forgejo keeps butler label", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("forgejo", "", 0, patchCaps), []string{"agent-butler-finding", "agent-review-finding"}},
		{"local, butler with tuning and research", doctorOptions{selected: []string{butlerDoctorFlag, researchDoctorFlag}}, mk("local", "claude", 2, patchCaps, "tuning"), nil},
		{"jira, butler with tuning and research", doctorOptions{selected: []string{butlerDoctorFlag, researchDoctorFlag}}, mk("jira", "claude", 2, patchCaps, "tuning"), nil},
		{"butler, tuning enabled", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 0, patchCaps, "bugs", "tuning"), []string{"agent-butler-finding", "agent-tuning-finding", "agent-review-finding"}},
		{"butler, tuning enabled on forgejo", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("forgejo", "", 0, patchCaps, "tuning"), []string{"agent-butler-finding", "agent-tuning-finding", "agent-review-finding"}},
		{"butler, tuning listed twice", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 0, patchCaps, "tuning", "tuning"), []string{"agent-butler-finding", "agent-tuning-finding", "agent-review-finding"}},
		{"butler, tuning not enabled", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "", 0, patchCaps, "bugs"), []string{"agent-butler-finding", "agent-review-finding"}},
		{"butler, tuning enabled, patches on", doctorOptions{selected: []string{butlerDoctorFlag}}, mk("github", "claude", 1, patchCaps, "tuning"), []string{"agent-butler-finding", "agent-butler-patch", "agent-tuning-finding", "agent-review-finding"}},
		{"tuning enabled without --butler", doctorOptions{}, mk("github", "", 0, patchCaps, "tuning"), []string{"agent-review-finding"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := requiredLabels(tc.opts, tc.rc); !slices.Equal(got, tc.want) {
				t.Errorf("requiredLabels() = %v, want %v", got, tc.want)
			}
		})
	}
}

// A second ledger-keyed kind's finding label is Required exactly when its own
// preflight flag is selected: no list to edit, just a row.
func TestRequiredLabels_SecondLedgerKind(t *testing.T) {
	second := *dispatchkind.Butler
	second.Name = "second"
	second.FindingLabel = "agent-second-finding"
	second.PatchLabel = ""
	second.Preflight = dispatchkind.PreflightWhenDrawn("--second")
	second.Enablement = dispatchkind.EnabledAlways
	saved := doctorKinds
	t.Cleanup(func() { doctorKinds = saved })
	doctorKinds = append(slices.Clone(dispatchkind.All), &second)

	var c config
	c.IssueTracker = "github"
	rc := readContext{config: c, codeForge: forge.NewFake()}
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"second flag", []string{"--second"}, []string{"agent-second-finding"}},
		{"butler flag alone", []string{butlerDoctorFlag}, []string{"agent-butler-finding"}},
		{"no flag", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, badArg, ok := doctorFlagArgs(tc.args)
			if !ok || badArg != "" {
				t.Fatalf("doctorFlagArgs(%v) = badArg %q, ok %v; want accepted", tc.args, badArg, ok)
			}
			got := requiredLabels(opts, rc)
			if !slices.Equal(got, tc.want) {
				t.Errorf("requiredLabels() = %v, want %v", got, tc.want)
			}
		})
	}
}

// Issue #5460: a tracker with no label registry never fails doctor on missing
// labels, however empty the fake's list.
func TestDoctorReport_NoLabelRegistryTracker_SkipsLabelCheck(t *testing.T) {
	for _, tracker := range []string{"jira", "local"} {
		t.Run(tracker, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"

			c := minimalValidConfig()
			c.IssueTracker = tracker
			if tracker == "jira" {
				c.setRowKnob("JIRA_BASE_URL", "https://example.atlassian.net")
				c.setRowKnob("JIRA_PROJECT_KEY", "PROJ")
				c.setRowKnob("JIRA_TOKEN", "tok")
			}
			c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
				"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"

			// Quiet is what the daemon preflight runs; the skip row is a
			// Success row, so only verbose prints it.
			for _, verbose := range []bool{false, true} {
				var stdout, stderr bytes.Buffer
				got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{interactive: false, verbose: verbose})

				if got != 0 {
					t.Errorf("verbose=%v: want exit 0, got %d; stderr=%q", verbose, got, stderr.String())
				}
				if skipped := strings.Contains(stdout.String(), "label check skipped"); skipped != verbose {
					t.Errorf("verbose=%v: skip row printed = %v, want %v; stdout=%q", verbose, skipped, verbose, stdout.String())
				}
			}
		})
	}
}

// The host applies the catalog row's label and settle holds merges on it, so
// doctor must register it.
func TestTuningChoreLabel_IsInLedgerLabelNames(t *testing.T) {
	label := chore.FindingLabel("tuning")
	if label == "" || !slices.Contains(doctor.LedgerLabelNames(), label) {
		t.Errorf("chore.FindingLabel(tuning) = %q, not in LedgerLabelNames() = %v", label, doctor.LedgerLabelNames())
	}
}

// The daemon's auto-recover kind is on only where the forge is OutboxRelayCapable;
// doctor reports which side this configuration is on, and why, as a plain ok:
// row — off is a normal configuration, never a warning.
func TestRunDoctor_ReportsRecoverKind(t *testing.T) {
	tests := []struct {
		name, codeForge string
		want            string
	}{
		{"github is on", "github",
			"ok: recover kind: on — CODE_FORGE=github relays the Box's outbox bundle\n"},
		{"forgejo is on", "forgejo",
			"ok: recover kind: on — CODE_FORGE=forgejo relays the Box's outbox bundle\n"},
		{"local is off", "local",
			"ok: recover kind: off — CODE_FORGE=local is not a pull-request forge; run `spindrift recover <n>` by hand\n"},
		{"git is off", "git",
			"ok: recover kind: off — CODE_FORGE=git is not a pull-request forge; run `spindrift recover <n>` by hand\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
			c := minimalValidConfig()
			c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
				"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
			c.CodeForge, c.MaxRecoverAttempts = tc.codeForge, 3

			var buf bytes.Buffer
			// The error is ignored: only the printed row matters here.
			_ = runDoctor(f, f, forge.Capabilities{}, c, doctor.NewReporter(&buf, true), &buf, strings.NewReader(""), false, false, nil)
			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("runDoctor() output = %q, want it to contain %q", buf.String(), tc.want)
			}
		})
	}
}

// The unregistered error is itself the config finding when validation turns up
// nothing, so an unbuildable config never prints a nil error or exits 0.
func TestDoctorUnbuildableReport_UnregisteredErrorStandsInForCleanValidation(t *testing.T) {
	setFullyLocalEnv(t)
	rc, err := newReadContext(nil, nil, false)
	if err != nil {
		t.Fatalf("newReadContext: %v", err)
	}
	unregistered := &unregisteredBackendError{msg: `ISSUE_TRACKER="bogus" is not valid`}

	var stderr bytes.Buffer
	got := doctorUnbuildableReport(rc, unregistered, &stderr, doctorOptions{})

	if got != 2 {
		t.Errorf("doctorUnbuildableReport = %d, want 2; stderr: %q", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), unregistered.msg) || strings.Contains(stderr.String(), "%!s") {
		t.Errorf("stderr = %q, want the unregistered message and no nil formatting", stderr.String())
	}
}

// An unregistered ISSUE_TRACKER or CODE_FORGE cannot build adapters, but doctor
// still reports it as a config finding (exit 2, issue #2569) alongside every
// other broken knob rather than as the bare unclassified exit 1.
func TestCmdDoctor_UnregisteredBackend_ExitsTwoWithFullConfigReport(t *testing.T) {
	for _, tc := range []struct{ env, value string }{
		{"ISSUE_TRACKER", "bogus"},
		{"CODE_FORGE", "gitlab"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			setFullyLocalEnv(t)
			setKnob(t, tc.env, tc.value)
			setKnob(t, "MERGE_MODE", "bogus")

			var stdout, stderr bytes.Buffer
			got := cmdDoctor(nil, doctorOptions{}, &stdout, &stderr)

			if got != 2 {
				t.Errorf("cmdDoctor = %d, want 2; stderr: %q", got, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.env) {
				t.Errorf("stderr should name %s, got %q", tc.env, stderr.String())
			}
			if !strings.Contains(stderr.String(), "MERGE_MODE") {
				t.Errorf("stderr should also carry the other config findings, got %q", stderr.String())
			}
		})
	}
}

func TestKindForDoctorFlag(t *testing.T) {
	if got := kindForDoctorFlag(butlerDoctorFlag).FindingLabel; got != "agent-butler-finding" {
		t.Errorf("kindForDoctorFlag(%q).FindingLabel = %q, want agent-butler-finding", butlerDoctorFlag, got)
	}
	for _, flag := range []string{butlerDoctorFlag, researchDoctorFlag, "--security"} {
		if got := kindForDoctorFlag(flag).Preflight.Flag(true); got != flag {
			t.Errorf("kindForDoctorFlag(%q) resolved a row declaring %q", flag, got)
		}
	}
	for _, flag := range []string{"--no-such-flag", ""} {
		if got := kindForDoctorFlag(flag); got != nil {
			t.Errorf("kindForDoctorFlag(%q) = %v, want nil", flag, got.Name)
		}
	}
}

// A registered forge Connector row relays the outbox like a first-party
// pull-request forge, so doctor reports the recover kind on.
func TestRunDoctor_ReportsRecoverKindForThirdPartyForge(t *testing.T) {
	withRows(t, backendrows.Row{Name: "fixture", Module: "m", Axes: []string{"forge"}})
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.CodeForge, c.MaxRecoverAttempts = "fixture", 3

	var buf bytes.Buffer
	_ = runDoctor(f, f, forge.Capabilities{}, c, doctor.NewReporter(&buf, true), &buf, strings.NewReader(""), false, false, nil)
	want := "ok: recover kind: on — CODE_FORGE=fixture relays the Box's outbox bundle\n"
	if !strings.Contains(buf.String(), want) {
		t.Errorf("runDoctor() output = %q, want it to contain %q", buf.String(), want)
	}
}

// countingAlertReader counts the security-alert reads doctor makes.
type countingAlertReader struct {
	forge.SecurityAlertReader
	calls []string
}

func (r *countingAlertReader) SecurityAlerts(kind string) ([]forge.SecurityAlert, error) {
	r.calls = append(r.calls, kind)
	return r.SecurityAlertReader.SecurityAlerts(kind)
}

// Each enabled Security source is probed once through the forge's alert reader
// and gets a row that never moves the exit code: the Daemon's preflight halts
// on a blocking row, and one source's refusal must not stop the Daemon (the
// sweep refuses the source itself). The host's own words name no forge product.
func TestDoctorReport_SecuritySourceRow(t *testing.T) {
	const connectorMsg = `grant the "Dependabot alerts" permission; code scanning is off for GitHub`
	for _, tc := range []struct {
		name    string
		sources string
		refuse  connectorhost.Class
		want    []string
		noRow   bool
	}{
		{name: "healthy read", sources: "dependency", want: []string{"ok: security-source dependency"}},
		{name: "scanner not enabled", sources: "dependency", refuse: connectorhost.NotEnabled,
			want: []string{"advisory: security-source dependency: " + connectorMsg, "remedy: the Security source reports nothing due until the scanner is on"}},
		{name: "permission denied", sources: "dependency", refuse: connectorhost.PermissionDenied,
			want: []string{"pending: security-source dependency: the sweep refuses this Security source: " + connectorMsg}},
		{name: "other failure", sources: "dependency", refuse: connectorhost.Transient,
			want: []string{"advisory: security-source dependency: " + connectorMsg}},
		{name: "no source enabled", sources: "", noRow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
			if tc.refuse != "" {
				f.SetSecurityAlertsRefusalFor("", tc.refuse, connectorMsg)
			}
			c := minimalValidConfig()
			c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
				"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
			c.SecuritySources = tc.sources
			rc := doctorReadContext(c, f)
			reader := &countingAlertReader{SecurityAlertReader: rc.capabilities.SecurityAlertReader}
			rc.capabilities.SecurityAlertReader = reader

			var stdout, stderr bytes.Buffer
			if got := doctorReport(rc, &stdout, &stderr, strings.NewReader(""), doctorOptions{verbose: true}); got != 0 {
				t.Fatalf("exit = %d, want 0 (the row is advisory); stderr: %q", got, stderr.String())
			}
			out := stdout.String()
			if tc.noRow {
				if len(reader.calls) != 0 || strings.Contains(out, "security-source") {
					t.Errorf("no source enabled: calls = %v, output %q; want no probe and no row", reader.calls, out)
				}
				return
			}
			if !slices.Equal(reader.calls, []string{forge.AlertKindDependency}) {
				t.Errorf("reads = %v, want one dependency read", reader.calls)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			host := strings.ReplaceAll(out, connectorMsg, "")
			for _, product := range []string{"GitHub", "Dependabot", "code scanning", "CodeQL"} {
				if strings.Contains(host, product) {
					t.Errorf("host-authored text names %q:\n%s", product, host)
				}
			}
		})
	}
}

// A quiet run (no --verbose, so the Daemon's preflight) still prints a
// permission refusal, which the operator must act on, and still exits 0.
func TestDoctorReport_SecuritySourcePermissionDeniedPrintsQuiet(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	f.SetSecurityAlertsRefusalFor("", connectorhost.PermissionDenied, "grant the alerts permission")
	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.SecuritySources = "dependency"

	var stdout, stderr bytes.Buffer
	if got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{}); got != 0 {
		t.Fatalf("exit = %d, want 0; stderr: %q", got, stderr.String())
	}
	if !strings.Contains(stdout.String(), "security-source dependency: the sweep refuses this Security source: grant the alerts permission") {
		t.Errorf("quiet output lacks the refusal row:\n%s", stdout.String())
	}
}

// A forge with no security-alert reader cannot serve any source: say so in an
// advisory row rather than skip silently.
func TestDoctorReport_SecuritySourceWithoutReader(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.SecuritySources = "dependency"
	rc := doctorReadContext(c, f)
	rc.capabilities.SecurityAlertReader = nil

	var stdout, stderr bytes.Buffer
	if got := doctorReport(rc, &stdout, &stderr, strings.NewReader(""), doctorOptions{verbose: true}); got != 0 {
		t.Fatalf("exit = %d, want 0; stderr: %q", got, stderr.String())
	}
	if !strings.Contains(stdout.String(), "advisory: security-source dependency: the forge serves no security-alert read") {
		t.Errorf("output lacks the no-reader row:\n%s", stdout.String())
	}
}
