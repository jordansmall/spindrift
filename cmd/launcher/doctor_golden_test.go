package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
)

// TestRunDoctor_HealthyReport_Golden pins the full, in-order text
// `spindrift doctor --verbose` writes for an all-green run. The fixture fixes
// every machine-dependent row and passes no extraChecks, whose probes read
// the real environment.
func TestRunDoctor_HealthyReport_Golden(t *testing.T) {
	f, c := healthyGoldenFixture()

	var buf bytes.Buffer
	if err := runDoctor(f, f, forge.Capabilities{}, c, doctor.NewReporter(&buf, true), &buf, strings.NewReader(""), false, false, nil); err != nil {
		t.Fatalf("runDoctor() unexpected error: %v", err)
	}

	want, err := os.ReadFile("testdata/golden/doctor-healthy-report.txt")
	if err != nil {
		t.Fatalf("reading golden file: %v", err)
	}

	if got := buf.String(); got != string(want) {
		t.Errorf("runDoctor() output does not match testdata/golden/doctor-healthy-report.txt\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// TestRunDoctor_ReadOnlyGitHub_Golden and TestRunDoctor_ReadOnlyForgejo_Golden
// pin the verbose report for a read-only deployment, which carries no Box
// token row.
func TestRunDoctor_ReadOnlyGitHub_Golden(t *testing.T) {
	f, c := healthyGoldenFixture()
	c.BoxForgeAndIssueAccess = "read-only"
	c.CodeForge = "github"
	c.IssueTracker = "github"
	c.GhToken = "launcher-gh-tok"

	assertDoctorGolden(t, f, c, "testdata/golden/doctor-readonly-github-report.txt")
}

func TestRunDoctor_ReadOnlyForgejo_Golden(t *testing.T) {
	f, c := healthyGoldenFixture()
	c.BoxForgeAndIssueAccess = "read-only"
	c.CodeForge = "forgejo"
	c.IssueTracker = "forgejo"
	c.setRowKnob("FORGEJO_BASE_URL", "https://codeberg.org")
	c.setRowKnob("FORGEJO_TOKEN", "launcher-fj-tok")

	assertDoctorGolden(t, f, c, "testdata/golden/doctor-readonly-forgejo-report.txt")
}

// TestRunDoctor_AutoMerge_Golden pins the healthy report under MERGE_MODE=auto:
// the healthy golden plus the auto-merge gate's row, last in gateRegistry. It
// reuses that golden because testdata is byte-budgeted
// (nix/checks/testdata-budget.nix).
func TestRunDoctor_AutoMerge_Golden(t *testing.T) {
	f, c := healthyGoldenFixture()
	c.MergeMode = "auto"
	f.AutoMergeAllowed = true

	healthy, err := os.ReadFile("testdata/golden/doctor-healthy-report.txt")
	if err != nil {
		t.Fatalf("reading golden file: %v", err)
	}
	if strings.Contains(string(healthy), "auto-merge") {
		t.Fatalf("doctor-healthy-report.txt carries an auto-merge row; MERGE_MODE=manual must not")
	}
	if got, want := doctorGoldenOutput(t, f, capsFor(f, f), c), string(healthy)+"ok: auto-merge\n"; got != want {
		t.Errorf("runDoctor() under MERGE_MODE=auto\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func assertDoctorGolden(t *testing.T, f *forge.Fake, c config, goldenPath string) {
	t.Helper()
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("reading golden file: %v", err)
	}
	if got := doctorGoldenOutput(t, f, forge.Capabilities{}, c); got != string(want) {
		t.Errorf("runDoctor() output does not match %s\n--- got ---\n%s\n--- want ---\n%s", goldenPath, got, want)
	}
}

// doctorGoldenOutput runs runDoctor through a verbose Reporter and returns the
// report text.
func doctorGoldenOutput(t *testing.T, f *forge.Fake, caps forge.Capabilities, c config) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runDoctor(f, f, caps, c, doctor.NewReporter(&buf, true), &buf, strings.NewReader(""), false, false, nil); err != nil {
		t.Fatalf("runDoctor() unexpected error: %v", err)
	}
	return buf.String()
}

// TestRunDoctor_HealthyReport_Quiet_PrintsNothing is the golden test's quiet
// sibling: the identical all-green fixture through a quiet
// Reporter prints nothing, since every row is an ok: success row.
func TestRunDoctor_HealthyReport_Quiet_PrintsNothing(t *testing.T) {
	f, c := healthyGoldenFixture()

	var buf bytes.Buffer
	if err := runDoctor(f, f, forge.Capabilities{}, c, doctor.NewReporter(&buf, false), &buf, strings.NewReader(""), false, false, nil); err != nil {
		t.Fatalf("runDoctor() unexpected error: %v", err)
	}
	if got := buf.String(); got != "" {
		t.Errorf("runDoctor() quiet output = %q, want none", got)
	}
}

// healthyGoldenFixture builds the all-green forge.Fake and config the golden
// test and its quiet sibling both run runDoctor against, so the two stay in
// lockstep on what "healthy" means.
func healthyGoldenFixture() (*forge.Fake, config) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.SetBranchProtected("main", true)

	c := minimalValidConfig()
	c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
		"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
	c.BaseBranch = "main"
	c.runtime = ""

	f.Labels = append([]string{c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel},
		doctor.AdvisoryLabelNames()...)

	return f, c
}
