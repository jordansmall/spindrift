package main

import (
	"errors"
	"strings"
	"testing"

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

func TestDoctorRuntimeOnlyReport_PassesAgainstFakeRuntime(t *testing.T) {
	hermeticRunnerRows(t, runner.KindBwrap)
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	var out strings.Builder
	got := doctorRuntimeOnlyReport(runtimeOnlyConfig(runner.KindBwrap, "bwrap"), doctorOptions{verbose: true}, &out)
	if got != int(exitcode.RuntimeCheckPassed) {
		t.Fatalf("exit = %d, want %d; stdout:\n%s", got, exitcode.RuntimeCheckPassed, out.String())
	}
	if !strings.Contains(out.String(), "ok: runtime-start") {
		t.Errorf("runtime-start row missing from stdout:\n%s", out.String())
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
	for _, want := range []string{
		"MISSING: runtime-start",
		"fake-runtime stdout: user namespaces are barred",
		"fake-runtime stderr: setting up uid map: Permission denied",
		"  remedy: ",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, out.String())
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
	orig := lookupRunnerStrategy
	t.Cleanup(func() { lookupRunnerStrategy = orig })
	lookupRunnerStrategy = func(k string) (runner.Strategy, error) {
		if k == runner.KindBwrap {
			return real, nil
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

func TestDoctorRuntimeOnlyReport_LaunchGateRowsAreInformational(t *testing.T) {
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	stubRunnerRows(t, runner.Prerequisite{
		Name:     "bwrap-network-isolation",
		Launch:   runner.LaunchGate,
		Required: true,
		Probe:    func() (any, error) { return nil, errors.New("no pasta") },
	})
	var out strings.Builder
	if got := doctorRuntimeOnlyReport(runtimeOnlyConfig(runner.KindBwrap, "bwrap"), doctorOptions{}, &out); got != int(exitcode.RuntimeCheckPassed) {
		t.Errorf("exit = %d, want pass; stdout:\n%s", got, out.String())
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
