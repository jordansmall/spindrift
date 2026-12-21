package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
)

func TestDoctorFlagArgs_RequireFlags(t *testing.T) {
	opts, bad, ok := doctorFlagArgs([]string{"--require-runtime", "--require-cgroup-delegation"})
	if !ok || bad != "" || !opts.requireRuntime || !opts.requireCgroupDelegation {
		t.Errorf("doctorFlagArgs(both) = (%+v, %q, %v), want both require flags set", opts, bad, ok)
	}
	opts, _, _ = doctorFlagArgs(nil)
	if opts.requireRuntime || opts.requireCgroupDelegation {
		t.Errorf("doctorFlagArgs(nil) = %+v, want neither require flag set", opts)
	}
}

// requireRows installs a stub runner family whose search-path, runtime-start
// and cgroup rows fail with the given errors, declared the way the real
// families declare them: the search-path row Required, the other two advisory.
func requireRows(t *testing.T, runtimeErr, startErr, cgroupErr error) config {
	t.Helper()
	probe := func(err error) func() (any, error) { return func() (any, error) { return nil, err } }
	stub := runner.Strategy{
		Name: stubFamily,
		Prerequisites: func(runner.Config, inputdoc.Artifacts, runner.KnobLookup) []runner.Prerequisite {
			return []runner.Prerequisite{
				{Name: runner.RuntimePrerequisiteName, Launch: runner.LaunchWithConfig, Required: true, Remedy: "install the runtime", Probe: probe(runtimeErr)},
				{Name: runner.CgroupDelegationPrerequisiteName, Launch: runner.DoctorOnly, Remedy: "delegate a cgroup", Probe: probe(cgroupErr)},
				{Name: runner.RuntimeStartPrerequisiteName, Launch: runner.DoctorOnly, Remedy: "fix the start", Probe: probe(startErr)},
			}
		},
	}
	orig := lookupRunnerStrategy
	t.Cleanup(func() { lookupRunnerStrategy = orig })
	lookupRunnerStrategy = func(kind string) (runner.Strategy, error) {
		if kind == stubFamily {
			return stub, nil
		}
		return orig(kind)
	}
	c := stubFamilyConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	return c
}

func TestDoctorReport_RequireFlagsPromoteAdvisoryRows(t *testing.T) {
	boom := errors.New("not ready")
	for _, tc := range []struct {
		name                            string
		runtimeErr, startErr, cgroupErr error
		opts                            doctorOptions
		wantExit                        int
		wantOut, wantStderr             string
		notOut                          string
	}{
		{name: "failing rows without flags stay advisory", runtimeErr: boom, startErr: boom, cgroupErr: boom,
			wantExit: 0, wantOut: "does not fail this check"},
		{name: "require-runtime fails a runtime-start failure", startErr: boom,
			opts: doctorOptions{requireRuntime: true}, wantExit: 2,
			wantOut: "runtime-start: not ready", wantStderr: "fix the start"},
		{name: "require-runtime fails a search-path failure", runtimeErr: boom,
			opts: doctorOptions{requireRuntime: true}, wantExit: 2,
			wantOut: "runtime: not ready", wantStderr: "set RUNTIME", notOut: "not ready — does not fail this check"},
		{name: "require-cgroup-delegation fails a cgroup failure", cgroupErr: boom,
			opts: doctorOptions{requireCgroupDelegation: true}, wantExit: 2,
			wantOut: "bwrap-cgroup-delegation: not ready", wantStderr: "delegate a cgroup"},
		{name: "require-runtime leaves a cgroup failure advisory", cgroupErr: boom,
			opts: doctorOptions{requireRuntime: true}, wantExit: 0},
		{name: "require-cgroup-delegation leaves a runtime failure advisory", runtimeErr: boom, startErr: boom,
			opts: doctorOptions{requireCgroupDelegation: true}, wantExit: 0},
		{name: "passing rows with both flags", opts: doctorOptions{requireRuntime: true, requireCgroupDelegation: true}, wantExit: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := requireRows(t, tc.runtimeErr, tc.startErr, tc.cgroupErr)
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
			tc.opts.verbose = true
			var stdout, stderr bytes.Buffer
			got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), tc.opts)
			if got != tc.wantExit {
				t.Errorf("exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", got, tc.wantExit, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.wantOut) {
				t.Errorf("stdout lacks %q:\n%s", tc.wantOut, stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr lacks %q:\n%s", tc.wantStderr, stderr.String())
			}
			if tc.notOut != "" && strings.Contains(stdout.String(), tc.notOut) {
				t.Errorf("stdout contains %q:\n%s", tc.notOut, stdout.String())
			}
		})
	}
}
