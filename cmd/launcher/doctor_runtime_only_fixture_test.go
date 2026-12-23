package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/golden"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

// doctorRuntimeOnlyFixture is the Runtime-only result's producer-written
// fixture (ADR 0074). Its lines are the real entry passing, with the cgroup
// row failing as an advisory, and failing at runtime-start, then one document
// over synthetic Results that carries every outcome the bwrap entry cannot
// reach. A reader outside this module tests against it instead of importing the
// writer. `nix run .#regen-goldens` rewrites it.
const doctorRuntimeOnlyFixture = "../../contracts/doctor-runtime-only/records.jsonl"

// failProbe makes the named prerequisite's probe return err, on top of
// hermeticRunnerRows's pinned rows.
func failProbe(t *testing.T, kind, name string, err error) {
	t.Helper()
	inner := lookupRunnerStrategy
	t.Cleanup(func() { lookupRunnerStrategy = inner })
	lookupRunnerStrategy = func(k string) (runner.Strategy, error) {
		s, lerr := inner(k)
		if lerr != nil || k != kind {
			return s, lerr
		}
		wrapped := s
		wrapped.Prerequisites = func(cfg runner.Config, art inputdoc.Artifacts, l runner.KnobLookup) []runner.Prerequisite {
			ps := s.PrerequisitesFor(cfg, art, l)
			for i := range ps {
				if ps[i].Name == name {
					ps[i].Probe = func() (any, error) { return nil, err }
				}
			}
			return ps
		}
		return wrapped, nil
	}
}

// everyOutcomeDoc is one document through the real writer holding a row per
// outcome, because pending and unsupported are unreachable through the bwrap
// entry.
func everyOutcomeDoc() doctor.RuntimeResult {
	row := func(name string, err error) doctor.Result {
		return doctor.Result{Check: doctor.Check{Name: name, Tier: doctor.Required, Remedy: "fix " + name}, Err: err}
	}
	passing := row("passing", nil)
	passing.Check.SuccessMsg = func(any) string { return "passing: detail" }
	return doctor.RuntimeResultOf([]doctor.Result{
		passing,
		row("failing", errors.New("failing broke")),
		row("degraded", fmt.Errorf("degraded broke: %w", doctor.ErrDegraded)),
		row("pending", fmt.Errorf("pending broke: %w", doctor.ErrPending)),
		row("unsupported", fmt.Errorf("unsupported broke: %w", backendkit.ErrUnsupported)),
	})
}

// TestDoctorRuntimeOnlyResultFixture drives the real entry through a passing,
// an advisory and a failing runtime, appends one every-outcome document, and
// holds the output equal to the committed fixture. The bwrap rows are pinned by
// hermeticRunnerRows, so no row reads the host.
func TestDoctorRuntimeOnlyResultFixture(t *testing.T) {
	var stdout strings.Builder
	for _, tc := range []struct {
		name        string
		call        runnertest.Call
		failRow     string
		wantExit    exitcode.RuntimeCheck
		wantRow     string
		wantOutcome doctor.Outcome
	}{
		{"passing", runnertest.Call{}, "", exitcode.RuntimeCheckPassed, "runtime-start", doctor.OutcomePass},
		{"advisory", runnertest.Call{}, runner.CgroupDelegationPrerequisiteName, exitcode.RuntimeCheckPassed, runner.CgroupDelegationPrerequisiteName, doctor.OutcomeAdvisory},
		{"failing", failingRuntimeCall, "", exitcode.RuntimeCheckFailed, "runtime-start", doctor.OutcomeFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hermeticRunnerRows(t, runner.KindBwrap)
			if tc.failRow != "" {
				failProbe(t, runner.KindBwrap, tc.failRow, errors.New("controller memory is not delegated"))
			}
			runnertest.PinFakeCLI(t, "bwrap", tc.call)
			var out strings.Builder
			got := doctorRuntimeOnlyReport(runtimeOnlyConfig(runner.KindBwrap, "bwrap"), doctorOptions{}, &out)
			if got != int(tc.wantExit) {
				t.Fatalf("exit = %d, want %d; stdout:\n%s", got, tc.wantExit, out.String())
			}
			row := runtimeOnlyRow(t, runtimeOnlyDoc(t, out.String()), tc.wantRow)
			if row.Outcome != tc.wantOutcome || (tc.wantOutcome != doctor.OutcomePass && (row.Output == "" || row.Remedy == "")) {
				t.Fatalf("want a %s %s row with output and remedy, got %+v", tc.wantRow, tc.wantOutcome, row)
			}
			stdout.WriteString(out.String())
		})
	}
	if t.Failed() {
		return
	}
	if err := doctor.WriteRuntimeResult(&stdout, everyOutcomeDoc()); err != nil {
		t.Fatal(err)
	}

	path, err := filepath.Abs(doctorRuntimeOnlyFixture)
	if err != nil {
		t.Fatal(err)
	}
	if golden.Update() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := golden.CompareOrUpdateText(path, []byte(stdout.String()), golden.Update()); err != nil {
		t.Errorf("%v (UPDATE_GOLDENS=1 regenerates)", err)
	}
}

// TestDoctorRuntimeOnlyResultFixture_CoversEveryOutcome holds the committed
// fixture's row outcomes equal to doctor.RuntimeOutcomes, so an outcome added
// to the writer without a fixture row, or a renamed one, fails here; the
// golden compare alone would not notice a rename the fixture never printed.
func TestDoctorRuntimeOnlyResultFixture_CoversEveryOutcome(t *testing.T) {
	data, err := os.ReadFile(doctorRuntimeOnlyFixture)
	if err != nil {
		t.Fatalf("%v (UPDATE_GOLDENS=1 regenerates)", err)
	}
	seen := map[doctor.Outcome]bool{}
	for i, line := range slices.Collect(strings.Lines(string(data))) {
		var doc doctor.RuntimeResult
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		for _, r := range doc.Rows {
			seen[r.Outcome] = true
		}
	}
	for _, o := range doctor.RuntimeOutcomes() {
		if !seen[o] {
			t.Errorf("fixture has no %q row", o)
		}
		delete(seen, o)
	}
	for o := range seen {
		t.Errorf("fixture row outcome %q is not in doctor.RuntimeOutcomes", o)
	}
}
