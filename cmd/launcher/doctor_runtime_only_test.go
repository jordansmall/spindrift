package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsetup"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

// runtimeOnlyConfig is a bare config: no repo, tracker or credential, only the
// runner fields the Runtime-only report reads.
func runtimeOnlyConfig(kind, rt string) config {
	return config{runnerKind: kind, runtime: rt}
}

// runtimeOnlyDoc decodes the one JSON document the Runtime-only form writes.
func runtimeOnlyDoc(t *testing.T, out string) doctor.RuntimeResult {
	t.Helper()
	var doc doctor.RuntimeResult
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	return doc
}

func runtimeOnlyRow(t *testing.T, doc doctor.RuntimeResult, name string) doctor.RuntimeRow {
	t.Helper()
	for _, r := range doc.Rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("row %q missing from %+v", name, doc.Rows)
	return doctor.RuntimeRow{}
}

func TestDoctorRuntimeOnlyReport_PassesAgainstFakeRuntime(t *testing.T) {
	hermeticRunnerRows(t, runner.KindBwrap)
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	var out strings.Builder
	got := doctorRuntimeOnlyReport(runtimeOnlyConfig(runner.KindBwrap, "bwrap"), doctorOptions{}, &out)
	if got != int(exitcode.RuntimeCheckPassed) {
		t.Fatalf("exit = %d, want %d; stdout:\n%s", got, exitcode.RuntimeCheckPassed, out.String())
	}
	doc := runtimeOnlyDoc(t, out.String())
	if !doc.Pass || doc.V != doctor.RuntimeResultVersion {
		t.Errorf("doc = %+v, want pass at v%d", doc, doctor.RuntimeResultVersion)
	}
	if row := runtimeOnlyRow(t, doc, "runtime-start"); row.Outcome != doctor.OutcomePass {
		t.Errorf("runtime-start = %+v, want pass listed even without --verbose", row)
	}
}

func TestDoctorRuntimeOnlyReport_FailingRuntimeStartFailsWithOutputAndRemedy(t *testing.T) {
	hermeticRunnerRows(t, runner.KindBwrap)
	runnertest.PinFakeCLI(t, "bwrap", failingRuntimeCall)
	var out strings.Builder
	got := doctorRuntimeOnlyReport(runtimeOnlyConfig(runner.KindBwrap, "bwrap"), doctorOptions{}, &out)
	if got != int(exitcode.RuntimeCheckFailed) {
		t.Fatalf("exit = %d, want %d; stdout:\n%s", got, exitcode.RuntimeCheckFailed, out.String())
	}
	doc := runtimeOnlyDoc(t, out.String())
	if doc.Pass {
		t.Error("pass = true, want false")
	}
	row := runtimeOnlyRow(t, doc, "runtime-start")
	if row.Outcome != doctor.OutcomeFail || row.Remedy == "" {
		t.Errorf("runtime-start = %+v, want a fail row with a remedy", row)
	}
	for _, want := range []string{
		"fake-runtime stdout: user namespaces are barred",
		"fake-runtime stderr: setting up uid map: Permission denied",
	} {
		if !strings.Contains(row.Output, want) {
			t.Errorf("output lacks %q:\n%s", want, row.Output)
		}
	}
}

// stubRunnerRows installs a bwrap-kind Strategy whose rows are exactly ps.
func stubRunnerRows(t *testing.T, ps ...runner.Prerequisite) {
	t.Helper()
	real, err := runner.Lookup(runner.KindBwrap)
	if err != nil {
		t.Fatal(err)
	}
	real.Prerequisites = func(runner.Config, inputdoc.Artifacts, runner.KnobLookup) []runner.Prerequisite { return ps }
	pinRunnerStrategy(t, runner.KindBwrap, real)
}

// pinRunnerStrategy makes lookupRunnerStrategy return s for kind until the test
// ends.
func pinRunnerStrategy(t *testing.T, kind string, s runner.Strategy) {
	t.Helper()
	orig := lookupRunnerStrategy
	t.Cleanup(func() { lookupRunnerStrategy = orig })
	lookupRunnerStrategy = func(k string) (runner.Strategy, error) {
		if k == kind {
			return s, nil
		}
		return orig(k)
	}
}

func TestDoctorRuntimeOnlyReport_CgroupDelegationFailsOnlyWhenRequired(t *testing.T) {
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	stubRunnerRows(t, runner.Prerequisite{
		Name:   runner.CgroupDelegationPrerequisiteName,
		Launch: runner.DoctorOnly,
		Probe:  func() (any, error) { return nil, errors.New("no delegated cgroup") },
	})
	c := runtimeOnlyConfig(runner.KindBwrap, "bwrap")
	for _, tc := range []struct {
		name string
		opts doctorOptions
		want exitcode.RuntimeCheck
	}{
		{"without the flag", doctorOptions{}, exitcode.RuntimeCheckPassed},
		{"with --require-cgroup-delegation", doctorOptions{requireCgroupDelegation: true}, exitcode.RuntimeCheckFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			if got := doctorRuntimeOnlyReport(c, tc.opts, &out); got != int(tc.want) {
				t.Errorf("exit = %d, want %d; stdout:\n%s", got, tc.want, out.String())
			}
		})
	}
}

// failRealRow installs the real bwrap rows with only the named row's Probe
// failing and every other row's passing, so the host's pasta, overlay and
// cgroups never decide the result and Required stays what the launch gate
// computes for the config.
func failRealRow(t *testing.T, name string) {
	t.Helper()
	real, err := runner.Lookup(runner.KindBwrap)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := real
	wrapped.Prerequisites = func(cfg runner.Config, art inputdoc.Artifacts, l runner.KnobLookup) []runner.Prerequisite {
		ps := real.PrerequisitesFor(cfg, art, l)
		for i := range ps {
			switch ps[i].Name {
			case name:
				ps[i].Probe = func() (any, error) { return nil, errors.New("probe failed: " + name) }
			case runner.RuntimePrerequisiteName, runner.RuntimeStartPrerequisiteName:
			default:
				ps[i].Probe = func() (any, error) { return nil, nil }
			}
		}
		return ps
	}
	pinRunnerStrategy(t, runner.KindBwrap, wrapped)
}

func TestDoctorRuntimeOnlyReport_LaunchGateRowsCountWhenTheBoxNeedsThem(t *testing.T) {
	writableStore := &inputdoc.BwrapArtifacts{
		NixStoreWritable: inputdoc.FlagOf(true),
		NixConfigFile:    inputdoc.ValueOf("/fake/nix.conf"),
	}
	for _, tc := range []struct {
		name       string
		row        string
		mode       runner.NetworkMode
		bwrap      *inputdoc.BwrapArtifacts
		wantFail   bool
		wantRemedy string
	}{
		{"pasta under the default network mode", "bwrap-network-isolation", "", nil, true, ", or pass --network-mode host"},
		{"pasta under network mode open", "bwrap-network-isolation", runner.NetworkModeOpen, nil, true, ", or pass --network-mode host"},
		{"pasta under network mode host", "bwrap-network-isolation", runner.NetworkModeHost, nil, false, ""},
		{"overlay with a writable store", "bwrap-overlay-support", runner.NetworkModeHost, writableStore, true, "unset nixStoreWritable, or "},
		{"overlay without a writable store", "bwrap-overlay-support", runner.NetworkModeHost, nil, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
			failRealRow(t, tc.row)
			c := runtimeOnlyConfig(runner.KindBwrap, "bwrap")
			c.NetworkMode = string(tc.mode)
			c.artifacts = inputdoc.Artifacts{Bwrap: tc.bwrap}
			var out strings.Builder
			got := doctorRuntimeOnlyReport(c, doctorOptions{}, &out)
			if !tc.wantFail {
				if got != int(exitcode.RuntimeCheckPassed) {
					t.Errorf("exit = %d, want pass; stdout:\n%s", got, out.String())
				}
				return
			}
			if got != int(exitcode.RuntimeCheckFailed) {
				t.Fatalf("exit = %d, want fail; stdout:\n%s", got, out.String())
			}
			row := runtimeOnlyRow(t, runtimeOnlyDoc(t, out.String()), tc.row)
			if row.Outcome != doctor.OutcomeFail || !strings.Contains(row.Output, "probe failed: "+tc.row) || !strings.Contains(row.Remedy, tc.wantRemedy) {
				t.Errorf("%s = %+v, want a fail row with the probe's output and a remedy containing %q", tc.row, row, tc.wantRemedy)
			}
		})
	}
}

func TestDoctorRuntimeOnlyReport_NeverPassesVacuously(t *testing.T) {
	for _, tc := range []struct{ name, kind, rt string }{
		{"empty RUNTIME", runner.KindBwrap, ""},
		{"unregistered RUNNER_KIND", "no-such-runner", "echo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			if got := doctorRuntimeOnlyReport(runtimeOnlyConfig(tc.kind, tc.rt), doctorOptions{}, &out); got != int(exitcode.RuntimeCheckFailed) {
				t.Errorf("exit = %d, want fail; stdout:\n%s", got, out.String())
			}
		})
	}
}

func TestDoctorFlagArgs_RuntimeOnly(t *testing.T) {
	opts, bad, ok := doctorFlagArgs([]string{"--runtime-only", "--require-cgroup-delegation", "--verbose"})
	if !ok || bad != "" || !opts.runtimeOnly || !opts.requireCgroupDelegation || !opts.verbose {
		t.Errorf("doctorFlagArgs = (%+v, %q, %v), want runtimeOnly with both companions", opts, bad, ok)
	}
	for _, kindFlag := range []string{butlerDoctorFlag, researchDoctorFlag, "--security"} {
		if _, bad, ok := doctorFlagArgs([]string{"--runtime-only", kindFlag}); ok || bad != kindFlag {
			t.Errorf("--runtime-only %s = (%q, %v), want usage error naming %s", kindFlag, bad, ok, kindFlag)
		}
	}
}

// runtimeOnlyMainRun drives mainRun as `doctor --runtime-only` against a fake
// bwrap, with every credential path armed to leave a marker file and the
// Connector runtime stubbed to fail the test if built.
func runtimeOnlyMainRun(t *testing.T, argv []string) (code int, marker string, stdout, stderr string) {
	t.Helper()
	hermeticRunnerRows(t, runner.KindBwrap)
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	setRunner(t, "bwrap", runner.KindBwrap)

	marker = filepath.Join(t.TempDir(), "secret-cmd-ran")
	leaveMarker := "touch " + marker + "; echo secret"
	t.Setenv("SECRET_CMD", leaveMarker)
	t.Setenv("GH_TOKEN_CMD", leaveMarker)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")

	prev := newConnectorRuntime
	t.Cleanup(func() { newConnectorRuntime = prev })
	newConnectorRuntime = func(connectorsetup.Input, connectorsetup.Options) (*connectorruntime.Runtime, error) {
		t.Error("newConnectorRuntime called: the Runtime-only form builds no Connector runtime")
		return nil, errors.New("unexpected")
	}

	var out, errb bytes.Buffer
	code = mainRunT(t, argv, &out, &errb)
	return code, marker, out.String(), errb.String()
}

func TestMainRun_DoctorRuntimeOnly_NeedsNoCredentialAndRunsNoSecretCommand(t *testing.T) {
	code, marker, stdout, stderr := runtimeOnlyMainRun(t, []string{"doctor", "--runtime-only"})
	if code != int(exitcode.RuntimeCheckPassed) {
		t.Fatalf("exit = %d, want %d; stdout:\n%s\nstderr:\n%s", code, exitcode.RuntimeCheckPassed, stdout, stderr)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a secret command ran under --runtime-only")
	}
	if doc := runtimeOnlyDoc(t, stdout); !doc.Pass {
		t.Errorf("doc = %+v, want pass", doc)
	}
}

func TestMainRun_DoctorRuntimeOnly_RejectsUnknownArg(t *testing.T) {
	code, _, _, stderr := runtimeOnlyMainRun(t, []string{"doctor", "--runtime-only", "extra"})
	if code != int(exitcode.RuntimeCheckFailed) {
		t.Errorf("exit = %d, want %d", code, exitcode.RuntimeCheckFailed)
	}
	if !strings.Contains(stderr, "unrecognized argument: extra") {
		t.Errorf("stderr lacks the unrecognized-argument line:\n%s", stderr)
	}
}

// The form's exit says only whether the runner rows passed, so a failure before
// any row ran folds into RuntimeCheckFailed where plain doctor keeps its own
// config-invalid code.
func TestMainRun_DoctorRuntimeOnly_PreVerbFailureExitsRuntimeCheckFailed(t *testing.T) {
	t.Setenv("MAX_JOBS", "5")
	for _, tc := range []struct {
		argv []string
		want int
	}{
		{[]string{"doctor", "--runtime-only"}, int(exitcode.RuntimeCheckFailed)},
		{[]string{"doctor"}, int(exitcode.DoctorConfigInvalid)},
	} {
		var stdout, stderr bytes.Buffer
		if got := mainRunT(t, tc.argv, &stdout, &stderr); got != tc.want {
			t.Errorf("mainRun(%v) = %d, want %d", tc.argv, got, tc.want)
		}
	}
}

func TestRuntimeOnlyDoctor(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"doctor", "--runtime-only"}, true},
		{[]string{"--input", "x", "doctor", "--runtime-only"}, true},
		{[]string{"doctor", "--verbose", "--runtime-only"}, true},
		{[]string{"doctor"}, false},
		{[]string{"dispatch", "--runtime-only"}, false},
		{[]string{"--runtime-only"}, false},
	} {
		if got := runtimeOnlyDoctor(tc.args); got != tc.want {
			t.Errorf("runtimeOnlyDoctor(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write refused") }

func TestDoctorRuntimeOnlyReport_FailsWhenTheResultCannotBeWritten(t *testing.T) {
	hermeticRunnerRows(t, runner.KindBwrap)
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	got := doctorRuntimeOnlyReport(runtimeOnlyConfig(runner.KindBwrap, "bwrap"), doctorOptions{}, failingWriter{})
	if got != int(exitcode.RuntimeCheckFailed) {
		t.Fatalf("exit = %d, want %d on a passing runtime whose result cannot be written", got, exitcode.RuntimeCheckFailed)
	}
}
