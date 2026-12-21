package bwrap

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

func prereq(t *testing.T, cfg runner.Config, art inputdoc.BwrapArtifacts, knobs map[string]string, name string) runner.Prerequisite {
	t.Helper()
	for _, p := range Prerequisites(cfg, art, runnertest.Lookup(knobs)) {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no prerequisite named %q", name)
	return runner.Prerequisite{}
}

// stubValidators swaps the three seams and restores them on cleanup. It also
// passes the runtime-start probe, so a render never starts a real sandbox.
func stubValidators(t *testing.T, overlay, pasta func() error, cgroup func([]string) error) {
	t.Helper()
	o, p, c, s := validateOverlayFn, validatePastaFn, validateCgroupDelegationFn, validateRuntimeStartFn
	t.Cleanup(func() {
		validateOverlayFn, validatePastaFn, validateCgroupDelegationFn, validateRuntimeStartFn = o, p, c, s
	})
	validateRuntimeStartFn = func() error { return nil }
	if overlay != nil {
		validateOverlayFn = overlay
	}
	if pasta != nil {
		validatePastaFn = pasta
	}
	if cgroup != nil {
		validateCgroupDelegationFn = cgroup
	}
}

// render runs cfg's prerequisites through the doctor adapter and returns the
// rendered report.
func render(cfg runner.Config, art inputdoc.BwrapArtifacts) string {
	var checks []doctor.Check
	for _, p := range Prerequisites(cfg, art, runnertest.Lookup(nil)) {
		checks = append(checks, doctor.PrerequisiteCheck(p))
	}
	var buf bytes.Buffer
	doctor.NewReporter(&buf, true).Results(doctor.RunChecks(checks))
	return buf.String()
}

func TestStrategyDeclaresPrerequisites(t *testing.T) {
	if got := Strategy.PrerequisitesFor(runner.Config{}, inputdoc.Artifacts{}, runnertest.Lookup(nil)); len(got) != 5 {
		t.Errorf("Strategy.PrerequisitesFor returned %d rows, want 5", len(got))
	}
}

func TestPrerequisites_ReturnsRowsInOrder(t *testing.T) {
	got := Prerequisites(runner.Config{}, inputdoc.BwrapArtifacts{}, runnertest.Lookup(nil))
	want := []string{"runtime", "bwrap-overlay-support", "bwrap-network-isolation", runner.CgroupDelegationPrerequisiteName, runner.RuntimeStartPrerequisiteName}
	if len(got) != len(want) {
		t.Fatalf("returned %d rows, want %d", len(got), len(want))
	}
	for i, name := range want {
		if got[i].Name != name {
			t.Errorf("[%d].Name = %q, want %q", i, got[i].Name, name)
		}
	}
}

// Reporter.Results prints Remedy alongside a failure, so a row with no Remedy
// leaves an operator with only the bare error text.
func TestPrerequisites_RemedyNonEmpty(t *testing.T) {
	for _, p := range Prerequisites(runner.Config{}, inputdoc.BwrapArtifacts{}, runnertest.Lookup(nil)) {
		if p.Remedy == "" {
			t.Errorf("prerequisite %q has empty Remedy", p.Name)
		}
	}
}

// Required exactly when NixStoreWritable && NixConfigFile != "", the same
// AND-gate the overlay flags render under in bwrap.go.
func TestPrerequisites_OverlayRequired(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writable bool
		conf     string
		want     bool
	}{
		{"both set", true, "/nix/store/example/nix.conf", true},
		{"neither set", false, "", false},
		// Pins the "&&" half against a mutant that drops the NixConfigFile conjunct.
		{"writable without config file", true, "", false},
		{"config file without writable", false, "/nix/store/example/nix.conf", false},
	} {
		got := prereq(t, runner.Config{}, overlayArt(tc.writable, tc.conf), nil, "bwrap-overlay-support")
		if got.Required != tc.want {
			t.Errorf("%s: Required = %v, want %v", tc.name, got.Required, tc.want)
		}
	}
}

// Required whenever the plan runs pasta: unless NetworkMode is "host" or
// "none", and also for host when BWRAP_UNSHARE_NET forces isolation. An unset
// mode is the isolate-by-default case.
func TestPrerequisites_NetworkIsolationRequired(t *testing.T) {
	for _, tc := range []struct {
		mode    runner.NetworkMode
		unshare bool
		want    bool
	}{
		{"", false, true},
		{runner.NetworkModeOpen, false, true},
		{runner.NetworkModeNoHostLoopback, false, true},
		{runner.NetworkModeHost, false, false},
		{runner.NetworkModeNone, false, false},
		{runner.NetworkModeHost, true, true},
	} {
		knobs := map[string]string{"BWRAP_UNSHARE_NET": ""}
		if tc.unshare {
			knobs["BWRAP_UNSHARE_NET"] = "1"
		}
		got := prereq(t, runner.Config{NetworkMode: tc.mode}, inputdoc.BwrapArtifacts{}, knobs, "bwrap-network-isolation")
		if got.Required != tc.want {
			t.Errorf("NetworkMode=%q BWRAP_UNSHARE_NET=%v: Required = %v, want %v", tc.mode, tc.unshare, got.Required, tc.want)
		}
	}
}

// ADR 0042 says no cgroup delegation warns and continues, so no config
// permutation makes this row Required.
func TestPrerequisites_CgroupDelegationNeverRequired(t *testing.T) {
	for _, cfg := range []runner.Config{
		{},
		{PidsLimit: "256", MemoryLimit: "1g", NetworkMode: runner.NetworkModeOpen},
	} {
		if prereq(t, cfg, overlayArt(true, "x"), nil, "bwrap-cgroup-delegation").Required {
			t.Errorf("cgroup delegation Required for %+v", cfg)
		}
	}
}

// Issue #2671 AC2: an operator must tell a blocking gap from a degrading one
// straight from spindrift doctor's output, so an Advisory failure renders as
// "advisory:" and a Required one as "MISSING:". Stubbing the validators keeps
// the failures deterministic instead of depending on host kernel state.
func TestPrerequisites_RenderTiers(t *testing.T) {
	fail := func() error { return errors.New("boom") }
	advisoryCfg := runner.Config{NetworkMode: runner.NetworkModeHost}
	requiredCfg := runner.Config{NetworkMode: runner.NetworkModeOpen}
	requiredArt := overlayArt(true, "/nix/store/example/nix.conf")
	stubValidators(t, fail, fail, func([]string) error { return errors.New("boom") })

	adv := render(advisoryCfg, inputdoc.BwrapArtifacts{})
	for _, name := range []string{"bwrap-overlay-support", "bwrap-network-isolation", "bwrap-cgroup-delegation"} {
		if !strings.Contains(adv, "advisory: "+name) || strings.Contains(adv, "MISSING: "+name) {
			t.Errorf("want advisory framing only for %s, got:\n%s", name, adv)
		}
	}

	req := render(requiredCfg, requiredArt)
	for _, name := range []string{"bwrap-overlay-support", "bwrap-network-isolation"} {
		if !strings.Contains(req, "MISSING: "+name) || strings.Contains(req, "advisory: "+name) {
			t.Errorf("want MISSING framing only for %s, got:\n%s", name, req)
		}
	}
	if !strings.Contains(req, "advisory: bwrap-cgroup-delegation") {
		t.Errorf("cgroup delegation must stay advisory, got:\n%s", req)
	}
}

// Issue #2671 AC1's present side: a passing row renders "ok: <name>".
func TestPrerequisites_RenderOkWhenPassing(t *testing.T) {
	stubValidators(t,
		func() error { return nil },
		func() error { return nil },
		func([]string) error { return nil })
	out := render(runner.Config{}, inputdoc.BwrapArtifacts{})
	for _, name := range []string{"bwrap-overlay-support", "bwrap-network-isolation", runner.CgroupDelegationPrerequisiteName, runner.RuntimeStartPrerequisiteName} {
		if !strings.Contains(out, "ok: "+name) {
			t.Errorf("want ok: framing for %s, got:\n%s", name, out)
		}
	}
}

// Telling an operator to unset nixStoreWritable when it is already unset is
// nonsensical, so the hint appears only while the row is Required.
func TestPrerequisites_OverlayRemedyHint(t *testing.T) {
	adv := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, "bwrap-overlay-support")
	if strings.Contains(adv.Remedy, "unset nixStoreWritable") {
		t.Errorf("Advisory Remedy should not tell operator to unset nixStoreWritable, got: %s", adv.Remedy)
	}
	req := prereq(t, runner.Config{}, overlayArt(true, "/nix/store/example/nix.conf"), nil, "bwrap-overlay-support")
	if !strings.Contains(req.Remedy, "unset nixStoreWritable") {
		t.Errorf("Required Remedy should tell operator to unset nixStoreWritable, got: %s", req.Remedy)
	}
}

// Telling an operator to pass --network-mode host when it already is host is
// nonsensical, so the hint appears only while the row is Required.
func TestPrerequisites_NetworkIsolationRemedyHint(t *testing.T) {
	adv := prereq(t, runner.Config{NetworkMode: runner.NetworkModeHost}, inputdoc.BwrapArtifacts{}, nil, "bwrap-network-isolation")
	if strings.Contains(adv.Remedy, "pass --network-mode host") {
		t.Errorf("Advisory Remedy should not tell operator to pass --network-mode host, got: %s", adv.Remedy)
	}
	req := prereq(t, runner.Config{NetworkMode: runner.NetworkModeOpen}, inputdoc.BwrapArtifacts{}, nil, "bwrap-network-isolation")
	if !strings.Contains(req.Remedy, "pass --network-mode host") {
		t.Errorf("Required Remedy should tell operator to pass --network-mode host, got: %s", req.Remedy)
	}
	// The probe also fails when pasta is installed but its namespace is
	// unusable, so the fixed remedy must not tell the operator to install it
	// (issue #5983).
	if strings.Contains(req.Remedy, "install pasta") {
		t.Errorf("Required Remedy should not tell operator to install pasta, got: %s", req.Remedy)
	}
}

// Connector sandboxes carry fixed memory and pids caps whatever the Box's
// limits are, so the row asks for both controllers even when the config needs
// fewer (issue #7935).
func TestPrerequisites_CgroupDelegationPassesSandboxControllers(t *testing.T) {
	for name, cfg := range map[string]runner.Config{
		"no limits": {},
		"pids only": {PidsLimit: "256"},
		"both":      {PidsLimit: "256", MemoryLimit: "1g"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			stubValidators(t, nil, nil, func(controllers []string) error {
				got = controllers
				return nil
			})
			row := prereq(t, cfg, inputdoc.BwrapArtifacts{}, nil, "bwrap-cgroup-delegation")
			if _, err := row.Probe(); err != nil {
				t.Fatalf("Probe() = %v, want nil", err)
			}
			if want := []string{"memory", "pids"}; !reflect.DeepEqual(got, want) {
				t.Errorf("controllers = %v, want %v", got, want)
			}
		})
	}
}

// The real probe on a systemd user-session tree: a host whose delegation root
// lacks memory or pids fails with a message naming the Connector sandbox caps
// even when the Box's own limits need neither, and the dogfood shape passes.
// The stat fake reports a control file only when the probe dir's parent
// delegates that controller, as cgroupfs does.
func TestPrerequisites_CgroupDelegationSandboxCaps(t *testing.T) {
	for _, tc := range []struct {
		name, controllers string
		wantErr           bool
	}{
		{"pids only", "pids", true},
		{"memory only", "memory", true},
		{"dogfood", "cpu io memory pids", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubValidators(t, nil, nil, ValidateCgroupDelegation)
			systemdUserSessionFixture(t, tc.controllers)
			origStat := statCgroupControllerFile
			t.Cleanup(func() { statCgroupControllerFile = origStat })
			statCgroupControllerFile = func(path string) (os.FileInfo, error) {
				parent := filepath.Dir(filepath.Dir(path))
				delegated, err := os.ReadFile(filepath.Join(parent, "cgroup.subtree_control"))
				if err != nil {
					return nil, err
				}
				ctrl := strings.TrimSuffix(filepath.Base(path), ".max")
				for _, c := range strings.Fields(string(delegated)) {
					if c == ctrl {
						return nil, nil
					}
				}
				return nil, os.ErrNotExist
			}
			row := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, "bwrap-cgroup-delegation")
			_, err := row.Probe()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("Probe() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Probe() = nil, want an error")
			}
			want := fmt.Sprintf("%s processes, %s memory", runner.SandboxPidsLimit, runner.SandboxMemoryLimit)
			if !strings.Contains(err.Error(), "Connector sandbox") || !strings.Contains(err.Error(), want) {
				t.Errorf("Probe() = %v, want it to name the Connector sandbox caps (%s)", err, want)
			}
		})
	}
}

// A distinguishable sentinel per validator catches two rows wired to the same
// or a swapped validator (issue #2671 AC1/AC5). Launch returns a gate Probe's
// error verbatim, but the cgroup row wraps its validator's error (issue
// #7935), so only that row matches with errors.Is.
func TestPrerequisites_ProbeWiring(t *testing.T) {
	overlayErr := errors.New("distinguishable overlay sentinel")
	pastaErr := errors.New("distinguishable pasta sentinel")
	cgroupErr := errors.New("distinguishable cgroup sentinel")
	stubValidators(t,
		func() error { return overlayErr },
		func() error { return pastaErr },
		func([]string) error { return cgroupErr })

	for name, want := range map[string]error{
		"bwrap-overlay-support":   overlayErr,
		"bwrap-network-isolation": pastaErr,
		"bwrap-cgroup-delegation": cgroupErr,
	} {
		_, err := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, name).Probe()
		if name == "bwrap-cgroup-delegation" {
			if !errors.Is(err, want) {
				t.Errorf("%s Probe() = %v, want it to wrap %v", name, err, want)
			}
		} else if err != want {
			t.Errorf("%s Probe() = %v, want %v", name, err, want)
		}
	}
}

// pinPATH points PATH at a temp dir that holds an executable "pasta" or
// nothing, so the real ValidatePasta does not depend on the runner's PATH. The
// fake pasta stands in for one whose namespace is usable.
func pinPATH(t *testing.T, pastaPresent bool) {
	t.Helper()
	dir := t.TempDir()
	if pastaPresent {
		if err := os.WriteFile(filepath.Join(dir, "pasta"), []byte("#!/bin/sh\necho "+netnsProbeOK+"\n"), 0o755); err != nil {
			t.Fatalf("write fake pasta: %v", err)
		}
	}
	t.Setenv("PATH", dir)
}

// Issue #2666: the isolate-by-default NETWORK_MODE needs pasta on PATH, and the
// real Probe surfaces ValidatePasta's actionable error.
func TestPrerequisites_NetworkIsolationRealProbe(t *testing.T) {
	cfg := runner.Config{NetworkMode: runner.NetworkModeOpen}

	pinPATH(t, false)
	_, err := prereq(t, cfg, inputdoc.BwrapArtifacts{}, nil, "bwrap-network-isolation").Probe()
	if err == nil || !strings.Contains(err.Error(), "pasta") {
		t.Errorf("Probe() = %v, want an error mentioning pasta when it is absent", err)
	}

	pinPATH(t, true)
	if _, err := prereq(t, cfg, inputdoc.BwrapArtifacts{}, nil, "bwrap-network-isolation").Probe(); err != nil {
		t.Errorf("Probe() = %v, want nil when pasta is on PATH", err)
	}
}

func TestPrerequisites_LaunchStages(t *testing.T) {
	want := map[string]runner.Launch{
		"runtime":                 runner.LaunchWithConfig,
		"bwrap-overlay-support":   runner.LaunchGate,
		"bwrap-network-isolation": runner.LaunchGate,
		"bwrap-cgroup-delegation": runner.DoctorOnly,
	}
	for _, p := range Prerequisites(runner.Config{}, inputdoc.BwrapArtifacts{}, runnertest.Lookup(nil)) {
		if p.Launch != want[p.Name] {
			t.Errorf("%s Launch = %v, want %v", p.Name, p.Launch, want[p.Name])
		}
	}
}

// Launch checks pasta before overlay while doctor reports overlay first; a host
// failing both must see the pasta error, as it did before the gates moved onto
// the Strategy.
func TestPrerequisites_LaunchChecksPastaBeforeOverlay(t *testing.T) {
	errOverlay, errPasta := errors.New("overlay failed"), errors.New("pasta failed")
	stubValidators(t, func() error { return errOverlay }, func() error { return errPasta }, nil)
	cfg := runner.Config{}
	art := overlayArt(true, "/nix/store/example/nix.conf")
	if !cfg.BwrapNetwork(false).Pasta {
		t.Fatal("zero NetworkMode no longer runs pasta; pick a mode that does")
	}
	var got error
	for _, p := range runner.LaunchGates(Prerequisites(cfg, art, runnertest.Lookup(nil)), runner.LaunchGate) {
		if _, err := p.Probe(); err != nil {
			got = err
			break
		}
	}
	if got != errPasta {
		t.Errorf("first launch-gate error = %v, want %v", got, errPasta)
	}
}

// Each probe outcome reaches the row's Probe through the validatePastaFn seam
// with the real validatePastaWith behind it.
func TestPrerequisites_NetworkIsolationProbeOutcomes(t *testing.T) {
	notFound := func(string) (string, error) { return "", errors.New("not found") }
	tests := []struct {
		name    string
		look    func(string) (string, error)
		script  string
		wantErr string
	}{
		{"usable namespace", lookPathOK, "echo " + netnsProbeOK, ""},
		{"pasta missing", notFound, "exit 0", "pasta not found on PATH"},
		{"namespace unconfigured", lookPathOK, "echo '" + netnsProbeMarker + " no IPv4 default route via an UP interface'", "unusable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var name string
			var args []string
			run := fakeRun(tt.script, &name, &args)
			stubValidators(t, nil, func() error { return validatePastaWith(tt.look, run, pastaFlags()) }, nil)
			row := prereq(t, runner.Config{NetworkMode: runner.NetworkModeOpen}, inputdoc.BwrapArtifacts{}, nil, "bwrap-network-isolation")
			_, err := row.Probe()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Probe() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Probe() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

// overlayArt builds the bwrap artifacts the overlay gate reads.
func overlayArt(writable bool, conf string) inputdoc.BwrapArtifacts {
	a := inputdoc.BwrapArtifacts{NixStoreWritable: inputdoc.FlagOf(writable)}
	if conf != "" {
		a.NixConfigFile = inputdoc.ValueOf(conf)
	}
	return a
}

func TestPrerequisites_RuntimeStartAdvisoryDoctorOnly(t *testing.T) {
	for _, cfg := range []runner.Config{
		{},
		{PidsLimit: "256", MemoryLimit: "1g", NetworkMode: runner.NetworkModeOpen},
	} {
		p := prereq(t, cfg, overlayArt(true, "x"), nil, runner.RuntimeStartPrerequisiteName)
		if p.Required || p.Launch != runner.DoctorOnly {
			t.Errorf("runtime-start for %+v = Required %v Launch %v, want advisory DoctorOnly", cfg, p.Required, p.Launch)
		}
	}
}

func TestRuntimeStartProbe_StartsTrivialSandboxWithBoxFlags(t *testing.T) {
	dir := runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{})
	if _, err := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, runner.RuntimeStartPrerequisiteName).Probe(); err != nil {
		t.Fatalf("Probe() = %v, want nil", err)
	}
	want := []string{
		"--ro-bind", "/", "/",
		"--unshare-user", "--uid", "1000", "--gid", "1000",
		"--unshare-pid", "--unshare-ipc", "--unshare-uts", "--die-with-parent",
		"--", "true",
	}
	if got := runnertest.ReadCall(t, dir, 0); !reflect.DeepEqual(got, want) {
		t.Errorf("bwrap argv = %q, want %q", got, want)
	}
}

func TestRuntimeStartProbe_FailureCarriesCombinedOutputVerbatim(t *testing.T) {
	runnertest.PinFakeCLI(t, "bwrap", runnertest.Call{Exit: 1, Stdout: "out line\n", Stderr: "bwrap: setting up uid map: Permission denied\n"})
	_, err := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, runner.RuntimeStartPrerequisiteName).Probe()
	if err == nil {
		t.Fatal("Probe() = nil, want the failure")
	}
	for _, want := range []string{"bwrap --ro-bind / /", "out line", "bwrap: setting up uid map: Permission denied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Probe() = %q, missing %q", err, want)
		}
	}
}

func TestRuntimeStartProbe_MissingBwrapFailsCleanly(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, runner.RuntimeStartPrerequisiteName).Probe()
	if err == nil || !strings.Contains(err.Error(), "executable file not found") {
		t.Errorf("Probe() = %v, want the exec not-found error", err)
	}
}

func TestRuntimeStartRemedy_NamesAppArmorWhenRestricted(t *testing.T) {
	for _, tc := range []struct {
		sysctl string
		err    error
		want   bool
	}{
		{"1\n", nil, true},
		{"0\n", nil, false},
		{"", os.ErrNotExist, false},
	} {
		t.Run(fmt.Sprintf("sysctl=%q err=%v", tc.sysctl, tc.err), func(t *testing.T) {
			orig := readAppArmorRestrictUserns
			t.Cleanup(func() { readAppArmorRestrictUserns = orig })
			readAppArmorRestrictUserns = func() ([]byte, error) { return []byte(tc.sysctl), tc.err }
			remedy := prereq(t, runner.Config{}, inputdoc.BwrapArtifacts{}, nil, runner.RuntimeStartPrerequisiteName).Remedy
			if got := strings.Contains(remedy, "apparmor_restrict_unprivileged_userns"); got != tc.want {
				t.Errorf("remedy %q names AppArmor = %v, want %v", remedy, got, tc.want)
			}
			if remedy == "" {
				t.Error("empty remedy")
			}
		})
	}
}
