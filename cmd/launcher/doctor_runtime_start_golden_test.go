package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/golden"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/bwrap"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

// failingRuntimeCall is a runtime CLI that refuses to start a sandbox, with
// distinct stdout and stderr so the goldens prove both streams reach the
// operator verbatim. A Shell snippet rather than Stdout/Stderr, because
// runnertest.Call double-quotes those and a "\n" in them stays a literal
// backslash-n.
var failingRuntimeCall = runnertest.Call{
	Shell: `printf 'fake-runtime stdout: user namespaces are barred\n'; printf 'fake-runtime stderr: setting up uid map: Permission denied\n' >&2; exit 1`,
}

// hermeticRunnerRows installs the real, registered family under lookupRunnerStrategy
// with every row but the search-path and runtime-start ones swapped for a
// passing probe. The rest (bwrap overlay, pasta, cgroup delegation, podman
// machine memory) read this host's kernel, cgroups and VM, which a golden
// cannot pin; each keeps its name and tier so the report's shape stays real.
// The bwrap runtime-start remedy reads the host's AppArmor sysctl, so it is
// pinned to the generic text.
func hermeticRunnerRows(t *testing.T, kind string) {
	t.Helper()
	real, err := runner.Lookup(kind)
	if err != nil {
		t.Fatalf("runner.Lookup(%q): %v", kind, err)
	}
	wrapped := real
	wrapped.Prerequisites = func(cfg runner.Config, art inputdoc.Artifacts, l runner.KnobLookup) []runner.Prerequisite {
		ps := real.PrerequisitesFor(cfg, art, l)
		for i := range ps {
			if kind == runner.KindBwrap && ps[i].Name == runner.RuntimeStartPrerequisiteName {
				ps[i].Remedy = bwrap.RuntimeStartRemedy
			}
			if ps[i].Name != runner.RuntimePrerequisiteName && ps[i].Name != runner.RuntimeStartPrerequisiteName {
				ps[i].Probe = func() (any, error) { return nil, nil }
			}
		}
		return ps
	}
	orig := lookupRunnerStrategy
	t.Cleanup(func() { lookupRunnerStrategy = orig })
	lookupRunnerStrategy = func(k string) (runner.Strategy, error) {
		if k == kind {
			return wrapped, nil
		}
		return orig(k)
	}
}

var (
	reportRow       = regexp.MustCompile(`^(ok|advisory|MISSING): `)
	runtimeFocusRow = regexp.MustCompile(`^(ok|advisory|MISSING): (runtime|bwrap-cgroup-delegation)\b`)
)

// focusRuntimeRows keeps only the stdout rows these goldens are about, each
// with its continuation lines (the probe's output and the "  remedy:" line).
// The rest of the verbose report is pinned by the doctor goldens, and
// repeating it per flag per runtime blows the testdata budget.
func focusRuntimeRows(stdout string) string {
	var sb strings.Builder
	keep := false
	for _, line := range strings.SplitAfter(stdout, "\n") {
		if reportRow.MatchString(line) {
			keep = runtimeFocusRow.MatchString(line)
		}
		if keep {
			sb.WriteString(line)
		}
	}
	return sb.String()
}

// TestDoctorReport_RuntimeStart_Golden pins doctor's exit code, stderr and the
// runtime, runtime-start and cgroup-delegation rows
// for each runtime, passing and failing against a fake
// runtime CLI, with no flag and with each require flag. The family, its
// prerequisite rows and its probe argv are the real ones; only the CLI on PATH
// is fake, so a fake that answers every argv alike stands in for `bwrap ...`,
// `podman unshare true` and `<cli> info` alike.
func TestDoctorReport_RuntimeStart_Golden(t *testing.T) {
	// podman's probe argv depends on whether it runs its own user namespace
	// (oci's rootlessPodmanFn), which this test cannot reach, so its goldens
	// split on the same condition.
	podmanMode := "rootful"
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		podmanMode = "rootless"
	}
	for _, rt := range []struct{ name, kind, runtime, binary string }{
		{"bwrap", runner.KindBwrap, "bwrap", "bwrap"},
		{"podman-" + podmanMode, runner.KindOCI, "podman", "podman"},
		{"docker", runner.KindOCI, "docker", "docker"},
		{"rancher", runner.KindOCI, "rancher", "nerdctl"},
	} {
		for _, outcome := range []struct {
			name string
			call runnertest.Call
		}{
			{"passing", runnertest.Call{}},
			{"failing", failingRuntimeCall},
		} {
			t.Run(rt.name+"/"+outcome.name, func(t *testing.T) {
				hermeticRunnerRows(t, rt.kind)
				runnertest.PinFakeCLI(t, rt.binary, outcome.call)

				var sb strings.Builder
				for _, flags := range []struct {
					label string
					opts  doctorOptions
				}{
					{"no flag", doctorOptions{}},
					{requireRuntimeDoctorFlag, doctorOptions{requireRuntime: true}},
					{requireCgroupDelegationDoctorFlag, doctorOptions{requireCgroupDelegation: true}},
				} {
					f, c := healthyGoldenFixture()
					c.runnerKind, c.runtime = rt.kind, rt.runtime
					flags.opts.verbose = true
					var stdout, stderr bytes.Buffer
					exit := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), flags.opts)
					fmt.Fprintf(&sb, "=== %s\nexit: %d\n--- stdout ---\n%s--- stderr ---\n%s\n", flags.label, exit, focusRuntimeRows(stdout.String()), stderr.String())
				}

				path := filepath.Join("testdata", "golden", fmt.Sprintf("doctor-runtime-start-%s-%s.txt", rt.name, outcome.name))
				if err := golden.CompareOrUpdateText(path, []byte(sb.String()), golden.Update()); err != nil {
					t.Error(err)
				}
			})
		}
	}
}
