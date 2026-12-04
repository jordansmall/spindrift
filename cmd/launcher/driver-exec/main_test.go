package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/bundle"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/driverrows"
	"spindrift.dev/launcher/internal/driver/drivertest"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/promptassembly"
)

// TestMain points defaultHeartbeatLog off /tmp: a handoff without a
// HeartbeatLog would otherwise write the Box's /tmp/heartbeat.log, which a
// macOS Nix host shares across builds.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "driver-exec-test")
	if err != nil {
		panic(err)
	}
	defaultHeartbeatLog = filepath.Join(dir, "heartbeat.log")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// writeHandoffFile builds the -handoff-file fixture (issue #2975 slice 3).
func writeHandoffFile(t *testing.T, h promptassembly.Handoff) string {
	t.Helper()
	if h.DriverRowsFile == "" {
		h.DriverRowsFile = drivertest.HostedRowsFile(t, bundle.Drivers()) // the Box always hands driver-exec its rows file
	}
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("marshal handoff: %v", err)
	}
	path := filepath.Join(t.TempDir(), "handoff.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// claudeArgvShape mirrors the argv shape lib/drivers/claude.nix declares, as
// assemble-prompt would put it in Handoff.ArgvShape.
var claudeArgvShape = promptassembly.ArgvShape{
	PromptStyle: "flag",
	PromptFlag:  "-p",
	ModelFlag:   "--model",
	AgentsFlag:  "--agents",
	EffortFlag:  "--effort",
	Order:       []string{"prompt", "model", "agents", "session", "driverFlags", "effort"},
}

// opencodeArgvShape mirrors the argv shape lib/drivers/opencode.nix declares.
var opencodeArgvShape = promptassembly.ArgvShape{
	PromptStyle:    "positional",
	ModelFlag:      "-m",
	ModelOmitEmpty: true,
	EffortFlag:     "--variant",
	Order:          []string{"driverFlags", "model", "effort", "session", "prompt"},
}

// TestMainRunHandoffFileReproducesClaudeShape pins issue #2975 slice 3: the
// handoff's ArgvShape, not driver-exec, decides the driver's argv shape.
func TestMainRunHandoffFileReproducesClaudeShape(t *testing.T) {
	dir := t.TempDir()
	callLog := filepath.Join(dir, "calls.log")
	driverBin := writeFakeDriver(t, dir, "fake-driver", "echo \"$@\" >> "+callLog+"\nexit 0\n")

	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("implement the thing"), 0o600); err != nil {
		t.Fatal(err)
	}
	agentsFile := filepath.Join(dir, "agents.json")
	if err := os.WriteFile(agentsFile, []byte(`{"scout":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		PromptFile: promptFile,
		AgentsFile: agentsFile,
		DriverBin:  driverBin,
		ArgvShape:  claudeArgvShape,
	})

	argv := []string{
		"-handoff-file", handoffPath,
		"-log-path", filepath.Join(dir, "stream.log"),
	}

	var stdout, stderr bytes.Buffer
	rc := mainRun(argv, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
	}

	calls, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read callLog: %v", err)
	}
	got := strings.TrimSpace(string(calls))
	fields := strings.Fields(got)
	if len(fields) == 0 || fields[0] != "-p" {
		t.Errorf("driver argv = %q, want it to start with \"-p\" (claude's promptFlag)", got)
	}
	if !strings.Contains(got, "--agents") {
		t.Errorf("driver argv = %q, want it to contain \"--agents\" (claude's agentsFlag)", got)
	}
}

// TestMainRunRoleAwareModelEffort pins the reviewer-role override semantics
// (issue #2975 slice 3) plus the fallback and partial-override cases proving
// the two guards act independently (slice 6).
func TestMainRunRoleAwareModelEffort(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("do it"), 0o600); err != nil {
		t.Fatal(err)
	}

	handoff := promptassembly.Handoff{
		PromptFile:   promptFile,
		Model:        "opus",
		Effort:       "high",
		ReviewModel:  "sonnet",
		ReviewEffort: "low",
		ArgvShape:    claudeArgvShape,
	}

	cases := []struct {
		name         string
		role         string
		reviewModel  string
		reviewEffort string
		wantModel    string
		wantEffort   string
	}{
		{"implementor", "", handoff.ReviewModel, handoff.ReviewEffort, "opus", "high"},
		{"reviewer", driverkit.ReviewerRole, handoff.ReviewModel, handoff.ReviewEffort, "sonnet", "low"},
		// With both review overrides empty the fallback to Model/Effort is
		// role-independent (issue #2975 slice 6).
		{"reviewer-no-review-overrides", driverkit.ReviewerRole, "", "", "opus", "high"},
		{"reviewer-model-only", driverkit.ReviewerRole, handoff.ReviewModel, "", "sonnet", "high"},
		{"reviewer-effort-only", driverkit.ReviewerRole, "", handoff.ReviewEffort, "opus", "low"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			callLog := filepath.Join(dir, tc.name+"-calls.log")
			driverBin := writeFakeDriver(t, dir, "fake-driver-"+tc.name, "echo \"$@\" >> "+callLog+"\nexit 0\n")
			h := handoff
			h.DriverBin = driverBin
			h.ReviewModel = tc.reviewModel
			h.ReviewEffort = tc.reviewEffort
			handoffPath := writeHandoffFile(t, h)

			argv := []string{
				"-handoff-file", handoffPath,
				"-log-path", filepath.Join(dir, tc.name+"-stream.log"),
			}
			if tc.role != "" {
				argv = append(argv, "-top-level-role", tc.role)
			}

			var stdout, stderr bytes.Buffer
			rc := mainRun(argv, &stdout, &stderr)
			if rc != 0 {
				t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
			}

			calls, err := os.ReadFile(callLog)
			if err != nil {
				t.Fatalf("read callLog: %v", err)
			}
			got := strings.TrimSpace(string(calls))
			if !strings.Contains(got, "--model "+tc.wantModel) {
				t.Errorf("driver argv = %q, want it to contain \"--model %s\"", got, tc.wantModel)
			}
			if !strings.Contains(got, "--effort "+tc.wantEffort) {
				t.Errorf("driver argv = %q, want it to contain \"--effort %s\"", got, tc.wantEffort)
			}
		})
	}
}

// TestMainRunAnnouncesPassModel pins issue #6270: the pass's resolved model and
// effort reach stdout as a pass_model op, never the per-pass log (a log line
// would defeat run.go's empty-log check for a Driver that never started).
func TestMainRunAnnouncesPassModel(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("do it"), 0o600); err != nil {
		t.Fatal(err)
	}
	driverBin := writeFakeDriver(t, dir, "fake-driver", "exit 0\n")

	op := func(model, effort string) string {
		return hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassModel, Model: model, Effort: effort})
	}
	cases := []struct {
		name   string
		role   string
		model  string
		effort string
		want   string
	}{
		{"no-model", "", "", "", ""},
		{"implementor", "", "opus", "high", op("opus", "high")},
		{"reviewer", driverkit.ReviewerRole, "opus", "high", op("sonnet", "low")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logPath := filepath.Join(dir, tc.name+"-stream.log")
			handoffPath := writeHandoffFile(t, promptassembly.Handoff{
				PromptFile:   promptFile,
				DriverBin:    driverBin,
				Model:        tc.model,
				Effort:       tc.effort,
				ReviewModel:  "sonnet",
				ReviewEffort: "low",
				ArgvShape:    claudeArgvShape,
			})
			argv := []string{"-handoff-file", handoffPath, "-log-path", logPath}
			if tc.role != "" {
				argv = append(argv, "-top-level-role", tc.role)
			}
			var stdout, stderr bytes.Buffer
			if rc := mainRun(argv, &stdout, &stderr); rc != 0 {
				t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
			}
			if got := stdout.String(); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
			if log, err := os.ReadFile(logPath); err != nil || strings.Contains(string(log), "pass_model") {
				t.Errorf("log = %q (err %v), want no pass_model op", log, err)
			}
		})
	}
}

// TestMainRunReviewerEffortOpencodeShape pins issue #5350's driver-exec half:
// the reviewer role carries ReviewEffort through opencode's `--variant`.
func TestMainRunReviewerEffortOpencodeShape(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("do it"), 0o600); err != nil {
		t.Fatal(err)
	}
	callLog := filepath.Join(dir, "calls.log")
	driverBin := writeFakeDriver(t, dir, "fake-driver", "echo \"$@\" >> "+callLog+"\nexit 0\n")

	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		PromptFile:   promptFile,
		DriverBin:    driverBin,
		Model:        "anthropic/opus",
		Effort:       "high",
		ReviewModel:  "anthropic/sonnet",
		ReviewEffort: "low",
		ArgvShape:    opencodeArgvShape,
	})

	var stdout, stderr bytes.Buffer
	rc := mainRun([]string{
		"-handoff-file", handoffPath,
		"-log-path", filepath.Join(dir, "stream.log"),
		"-top-level-role", driverkit.ReviewerRole,
	}, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
	}
	calls, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read callLog: %v", err)
	}
	got := strings.TrimSpace(string(calls))
	for _, want := range []string{"-m anthropic/sonnet", "--variant low"} {
		if !strings.Contains(got, want) {
			t.Errorf("driver argv = %q, want it to contain %q", got, want)
		}
	}
}

// TestMainRunPromptFileFallsBackToHandoff pins issue #2975 slice 3:
// -prompt-file still overrides the handoff, but is not required when the
// handoff carries a PromptFile.
func TestMainRunPromptFileFallsBackToHandoff(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("do it"), 0o600); err != nil {
		t.Fatal(err)
	}
	driverBin := writeFakeDriver(t, dir, "fake-driver", "exit 0\n")

	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		PromptFile: promptFile,
		DriverBin:  driverBin,
		ArgvShape:  claudeArgvShape,
	})

	argv := []string{
		"-handoff-file", handoffPath,
		"-log-path", filepath.Join(dir, "stream.log"),
	}

	var stdout, stderr bytes.Buffer
	rc := mainRun(argv, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
	}
}

// TestMainRunPromptFileRequiredWhenBothEmpty pins that the handoff fallback
// did not drop the original "-prompt-file is required" error.
func TestMainRunPromptFileRequiredWhenBothEmpty(t *testing.T) {
	dir := t.TempDir()
	driverBin := writeFakeDriver(t, dir, "fake-driver", "exit 0\n")

	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		DriverBin: driverBin,
		ArgvShape: claudeArgvShape,
	})

	argv := []string{
		"-handoff-file", handoffPath,
		"-log-path", filepath.Join(dir, "stream.log"),
	}

	var stdout, stderr bytes.Buffer
	rc := mainRun(argv, &stdout, &stderr)
	if rc != 1 {
		t.Fatalf("mainRun exit code = %d, want 1", rc)
	}
	if !strings.Contains(stderr.String(), "-prompt-file is required") {
		t.Errorf("stderr = %q, want it to mention \"-prompt-file is required\"", stderr.String())
	}
}

// TestResolveExitAppliesOpencodeErrorEvent pins issue #2263: opencode exits 0
// after a mid-run error, so driver-exec must apply the Driver's ResolveExit
// result after run returns.
func TestResolveExitAppliesOpencodeErrorEvent(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "stream.log")
	if err := os.WriteFile(logPath, []byte(`{"type":"error","error":"boom"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := testDrivers(t).New("opencode")
	if err != nil {
		t.Fatalf("New(opencode): %v", err)
	}

	if got := resolveExit(d, 0, logPath); got != 1 {
		t.Errorf("resolveExit = %d, want 1 (error event behind exit 0)", got)
	}
	if got := resolveExit(d, 7, logPath); got != 7 {
		t.Errorf("resolveExit = %d, want 7 (non-zero rc kept)", got)
	}
}

// TestResolveExitLeavesClaudeExitCodeUntouched pins the no-op case: claude's
// ResolveExit trusts the child rc, so resolveExit must not change it.
func TestResolveExitLeavesClaudeExitCodeUntouched(t *testing.T) {
	d, err := testDrivers(t).New("claude")
	if err != nil {
		t.Fatalf("New(claude): %v", err)
	}

	got := resolveExit(d, 7, filepath.Join(t.TempDir(), "does-not-exist.log"))
	if got != 7 {
		t.Errorf("resolveExit = %d, want 7 (claude's own rc, untouched)", got)
	}
}

// errResolveDriver is a Driver whose ResolveExit always fails.
type errResolveDriver struct{ driver.Driver }

func (errResolveDriver) ResolveExit(string, int) (int, error) {
	return 99, errors.New("resolve failed")
}

// A ResolveExit error must degrade to the child's own rc, not mask a possibly
// successful run behind the resolution failure.
func TestResolveExitDegradesToRCOnDriverError(t *testing.T) {
	for _, rc := range []int{0, 3} {
		if got := resolveExit(errResolveDriver{}, rc, "unused.log"); got != rc {
			t.Errorf("resolveExit(rc=%d) = %d, want the original rc", rc, got)
		}
	}
}

// A handoff without a HeartbeatLog still gets the coarse heartbeat at
// /tmp/heartbeat.log, the path a human tails inside the Box (issue #183).
// The run writes defaultHeartbeatLog, which TestMain points off /tmp.
func TestMainRunHeartbeatLogDefaultsToTmp(t *testing.T) {
	if boxHeartbeatLog != "/tmp/heartbeat.log" {
		t.Fatalf("boxHeartbeatLog = %q, want /tmp/heartbeat.log", boxHeartbeatLog)
	}
	defaultLog := defaultHeartbeatLog
	if defaultLog == boxHeartbeatLog {
		t.Fatal("TestMain must point defaultHeartbeatLog off the shared /tmp")
	}
	os.Remove(defaultLog)
	t.Cleanup(func() { os.Remove(defaultLog) })

	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("do it"), 0o600); err != nil {
		t.Fatal(err)
	}
	driverBin := writeFakeDriver(t, dir, "fake-driver", `printf '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"main.go"}}]}}\n{"type":"result","num_turns":1}\n'`)
	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		PromptFile: promptFile,
		DriverBin:  driverBin,
		Issue:      "7",
		ArgvShape:  claudeArgvShape,
	})

	var stdout, stderr bytes.Buffer
	if rc := mainRun([]string{"-handoff-file", handoffPath, "-log-path", filepath.Join(dir, "stream.log")}, &stdout, &stderr); rc != 0 {
		t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
	}
	got, err := os.ReadFile(defaultLog)
	if err != nil {
		t.Fatalf("read %s: %v", defaultLog, err)
	}
	if !bytes.Contains(got, []byte("#7")) {
		t.Errorf("heartbeat missing issue prefix: %q", got)
	}
}

// TestMainRunRoutesVerbs pins issue #6439: every verb reaches its own handler
// through mainRun's switch, and a verb word given only as a flag value does not.
func TestMainRunRoutesVerbs(t *testing.T) {
	cases := []struct {
		name       string
		argv       []string
		wantRC     int
		wantStdout string
		wantStderr string
		wantAbsent string
	}{
		{
			name:       "assemble-prompt",
			argv:       []string{"assemble-prompt"},
			wantRC:     1,
			wantStdout: "driver-exec assemble-prompt: -registry, -validate-markers-registry, -prompt-output, -agents-json-output, and -handoff-output are all required",
		},
		{
			name:       "bind-registry is no longer a verb",
			argv:       []string{"bind-registry"},
			wantRC:     1,
			wantStderr: "-handoff-file is required",
			wantAbsent: "bind-registry:",
		},
		{
			name:       "probe-registry-socket",
			argv:       []string{"probe-registry-socket"},
			wantRC:     1,
			wantStdout: "driver-exec probe-registry-socket: -path is required",
		},
		{
			name:       "probe-registry-tcp",
			argv:       []string{"probe-registry-tcp"},
			wantRC:     1,
			wantStdout: "driver-exec probe-registry-tcp: -host is required",
		},
		{
			name:       "forward-registry-tcp",
			argv:       []string{"forward-registry-tcp"},
			wantRC:     1,
			wantStdout: "driver-exec forward-registry-tcp: -listen-port is required",
		},
		{
			name:       "verb name as a flag value falls through to the Driver path",
			argv:       []string{"--work-dir", "bind-registry"},
			wantRC:     2,
			wantStderr: "-work-dir",
			wantAbsent: "bind-registry:",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			rc := mainRun(tc.argv, &stdout, &stderr)
			if rc != tc.wantRC {
				t.Errorf("mainRun(%q) rc = %d, want %d", tc.argv, rc, tc.wantRC)
			}
			if tc.wantStdout != "" && !strings.Contains(stdout.String(), tc.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tc.wantStdout)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tc.wantStderr)
			}
			if tc.wantAbsent != "" && strings.Contains(stdout.String()+stderr.String(), tc.wantAbsent) {
				t.Errorf("output %q%q must not contain %q", stdout.String(), stderr.String(), tc.wantAbsent)
			}
		})
	}
}

// TestMainRunRefusesThirdPartyHandoffDriverRows pins, for an inline unmarked
// row and the rows file the Nix renders for the fixture Driver Connector (a
// third-party row, so unmarked), that driver-exec loads no Connector the
// batteries flake does not ship: selecting it exits non-zero naming the
// refusal, and the fixture Driver never runs.
func TestMainRunRefusesThirdPartyHandoffDriverRows(t *testing.T) {
	t.Run("inline row", func(t *testing.T) {
		rows := filepath.Join(t.TempDir(), "rows.json")
		writeTestFile(t, rows, `[{"name":"fixture","module":"/m/fixture.wasm"}]`)
		refusesDriverRows(t, rows)
	})
	t.Run("rendered by Nix", func(t *testing.T) {
		rows := os.Getenv("SPINDRIFT_FIXTURE_DRIVER_ROWS_FILE")
		if rows == "" {
			t.Skip("SPINDRIFT_FIXTURE_DRIVER_ROWS_FILE is unset")
		}
		refusesDriverRows(t, rows)
	})
}

// refusesDriverRows runs driver-exec selecting the Driver "fixture" from the
// rows file and requires the not-first-party refusal before anything runs.
func refusesDriverRows(t *testing.T, rows string) {
	t.Helper()
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(promptFile, []byte("run the fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		PromptFile:     promptFile,
		Driver:         "fixture",
		DriverRowsFile: rows,
		DriverBin:      writeFakeDriver(t, dir, "fake-driver", "exit 0\n"),
		ArgvShape:      claudeArgvShape,
	})
	logPath := filepath.Join(dir, "stream.log")
	var stdout, stderr bytes.Buffer
	rc := mainRun([]string{"-handoff-file", handoffPath, "-log-path", logPath}, &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("mainRun exit code = 0, want a refusal of the unmarked fixture row")
	}
	if want := driverrows.ErrNotFirstParty.Error(); !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stream log Stat = %v, want it absent: the refused Driver must not run", err)
	}
}

// TestMainRunLoadsFirstPartyMarkedDriverRow pins the positive side: the fixture
// Driver Connector, once its row carries the first-party mark, is loaded and
// run through driver-exec.
func TestMainRunLoadsFirstPartyMarkedDriverRow(t *testing.T) {
	fixtures := os.Getenv("SPINDRIFT_CONNECTOR_FIXTURES_DIR")
	if fixtures == "" {
		t.Skip("SPINDRIFT_CONNECTOR_FIXTURES_DIR is unset")
	}
	dir := t.TempDir()
	b, err := json.Marshal([]map[string]any{{
		"name":       "fixture",
		"module":     filepath.Join(fixtures, "driver.wasm"),
		"firstParty": true,
		"credentials": []map[string]any{
			{"env": []string{"FIXTURE_KEY"}, "modelPrefix": "fx/", "remedy": "set FIXTURE_KEY"},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rows := filepath.Join(dir, "rows.json")
	writeTestFile(t, rows, string(b))
	promptFile := filepath.Join(dir, "prompt.txt")
	writeTestFile(t, promptFile, "run the fixture")
	handoffPath := writeHandoffFile(t, promptassembly.Handoff{
		PromptFile:     promptFile,
		Driver:         "fixture",
		DriverRowsFile: rows,
		DriverBin:      writeFakeDriver(t, dir, "fake-driver", "exit 0\n"),
		ArgvShape:      claudeArgvShape,
	})
	var stdout, stderr bytes.Buffer
	rc := mainRun([]string{"-handoff-file", handoffPath, "-log-path", filepath.Join(dir, "stream.log")}, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("mainRun exit code = %d, want 0 (stderr: %q)", rc, stderr.String())
	}
}

// TestMainRunUnmarkedRowDoesNotBlockOtherDriver pins that an unmarked third-party
// row only refuses its own Driver: the run selecting native opencode still runs.
func TestMainRunUnmarkedRowDoesNotBlockOtherDriver(t *testing.T) {
	rc, _ := runOpencode(t, `[{"name":"outsider","module":"/m/outsider.wasm"}]`, 3)
	if rc != 3 {
		t.Errorf("exit code = %d, want the native opencode's 3", rc)
	}
}

// TestMainRunAppliesFirstPartyClaudeRowFromNix pins that the claude row the
// Nix renders for the batteries claude Connector carries the first-party mark,
// so driver-exec applies it (claude has no native Strategy) rather than
// refusing it.
func TestMainRunAppliesFirstPartyClaudeRowFromNix(t *testing.T) {
	rows := os.Getenv("SPINDRIFT_FIXTURE_CLAUDE_ROWS_FILE")
	if rows == "" {
		t.Skip("SPINDRIFT_FIXTURE_CLAUDE_ROWS_FILE is unset")
	}
	b, err := os.ReadFile(rows)
	if err != nil {
		t.Fatal(err)
	}
	rc, _ := runDriver(t, "claude", string(b), `{"type":"system","subtype":"init"}`, 3)
	if rc != 3 {
		t.Errorf("exit code = %d, want the Connector's resolved 3", rc)
	}
}

// runOpencode drives mainRun for the opencode Driver over a fake CLI exiting rc,
// with rows (empty for none) as the handoff's Driver rows file, and returns the
// exit code and stdout.
func runOpencode(t *testing.T, rows string, rc int) (int, string) {
	t.Helper()
	return runDriver(t, "opencode", rows, `{"type":"system","subtype":"init"}`, rc)
}

// runDriver is runOpencode for the named Driver, whose fake CLI writes
// logLine and exits rc.
func runDriver(t *testing.T, name, rows, logLine string, rc int) (int, string) {
	t.Helper()
	var stdout bytes.Buffer
	got := runDriverTo(t, name, rows, logLine, rc, &stdout)
	return got, stdout.String()
}

// runDriverTo is runDriver writing stdout to the given writer.
func runDriverTo(t *testing.T, name, rows, logLine string, rc int, stdout io.Writer) int {
	rc, _ = runDriverLog(t, name, rows, logLine, rc, stdout, &bytes.Buffer{})
	return rc
}

// runDriverLog is runDriverTo with the stderr writer given and the
// Pass log path returned. An opencode run gets the fake native opencode unless
// the test already installed its own.
func runDriverLog(t *testing.T, name, rows, logLine string, rc int, stdout, stderr io.Writer) (int, string) {
	t.Helper()
	if name == "opencode" && len(nativeDrivers()) == 0 {
		useNativeDrivers(t, fakeOpencode())
	}
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompt.txt")
	writeTestFile(t, promptFile, "run the task")
	h := promptassembly.Handoff{
		PromptFile: promptFile,
		Driver:     name,
		DriverBin:  writeFakeDriver(t, dir, "fake-driver", `printf '%s\n' '`+logLine+`'; exit `+strconv.Itoa(rc)+"\n"),
		ArgvShape:  claudeArgvShape,
	}
	if rows != "" {
		h.DriverRowsFile = filepath.Join(dir, "rows.json")
		writeTestFile(t, h.DriverRowsFile, rows)
	}
	logPath := filepath.Join(dir, "stream.log")
	return mainRun([]string{"-handoff-file", writeHandoffFile(t, h), "-log-path", logPath}, stdout, stderr), logPath
}
