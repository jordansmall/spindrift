package seamtest

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/signalwire"
)

// runPodman points the fake at cfg, runs it once with args and returns its
// exit status and streams.
func runPodman(t *testing.T, cfg PodmanConfig, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return runOCIFake(t, "podman", cfg, args...)
}

func TestPodmanImageExists(t *testing.T) {
	for _, sub := range []string{"exists", "inspect"} {
		for _, present := range []bool{true, false} {
			rec := filepath.Join(t.TempDir(), "rec")
			code, _, _ := runPodman(t, PodmanConfig{Record: rec, ImagePresent: present}, "image", sub, "img")
			want := 1
			if present {
				want = 0
			}
			if code != want {
				t.Errorf("image %s present=%v: exit %d; want %d", sub, present, code, want)
			}
		}
	}
}

func TestPodmanOutcomeGainsRunNonce(t *testing.T) {
	line := "SPINDRIFT_OUTCOME issue=1 status=done\n"
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), Runs: []PodmanRun{
		{Outcome: line},
		{Outcome: "SPINDRIFT_OUTCOME issue=1 nonce=own\n"},
		{Outcome: line},
	}}
	_, out, _ := runPodman(t, cfg, "run", "-e", "A=b", "-e", "RUN_NONCE=abc", "img")
	if want := "SPINDRIFT_OUTCOME issue=1 status=done nonce=abc\n"; out != want {
		t.Errorf("out = %q; want %q", out, want)
	}
	_, out, _ = runPodman(t, cfg, "run", "-e", "RUN_NONCE=abc", "img")
	if out != cfg.Runs[1].Outcome {
		t.Errorf("own nonce rewritten: %q", out)
	}
	_, out, _ = runPodman(t, cfg, "run", "img")
	if out != line {
		t.Errorf("no RUN_NONCE in argv: out = %q; want verbatim", out)
	}
}

func TestPodmanRunsIndexedPerInvocation(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := PodmanConfig{Record: rec, Runs: []PodmanRun{
		{Exit: 0, Outcome: "SPINDRIFT_OUTCOME issue=1 status=done\n"},
		{Exit: 3},
	}}
	code, out, _ := runPodman(t, cfg, "run", "--name", "a")
	if code != 0 || out != cfg.Runs[0].Outcome {
		t.Errorf("run 0: exit %d, out %q", code, out)
	}
	// A non-run invocation between runs must not advance the index.
	if code, _, _ = runPodman(t, cfg, "rm", "-f", "a"); code != 0 {
		t.Errorf("rm: exit %d; want 0", code)
	}
	if code, out, _ = runPodman(t, cfg, "run", "--name", "b"); code != 3 || out != "" {
		t.Errorf("run 1: exit %d, out %q", code, out)
	}
	if code, out, _ = runPodman(t, cfg, "run", "--name", "c"); code != 0 || out != "" {
		t.Errorf("run past Runs: exit %d, out %q; want zero value", code, out)
	}
	want := [][]string{{"run", "--name", "a"}, {"rm", "-f", "a"}, {"run", "--name", "b"}, {"run", "--name", "c"}}
	if got := ReadRecord(t, rec); !reflect.DeepEqual(got, want) {
		t.Errorf("record = %v; want %v", got, want)
	}
}

func TestPodmanDefaults(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	for _, args := range [][]string{{"load", "-i", "x"}, {"tag", "a", "b"}, {"ps"}, {"machine", "inspect"}, {}} {
		if code, out, _ := runPodman(t, PodmanConfig{Record: rec}, args...); code != 0 || out != "" {
			t.Errorf("%v: exit %d, out %q; want 0, empty", args, code, out)
		}
	}
	// Container liveness probe: no such container.
	if code, _, _ := runPodman(t, PodmanConfig{Record: rec}, "inspect", "--format={{json .}}", "c"); code != 1 {
		t.Errorf("inspect: exit %d; want 1", code)
	}
}

func TestPodmanConfigError(t *testing.T) {
	t.Setenv(configEnv("podman"), "")
	t.Chdir(t.TempDir())
	var out, errb bytes.Buffer
	if code := podmanFake("podman", []string{"run"}, &out, &errb); code != fakeConfigExit || errb.Len() == 0 {
		t.Errorf("exit %d, stderr %q; want %d and a message", code, errb.String(), fakeConfigExit)
	}
}

func runOCIFake(t *testing.T, tool string, cfg PodmanConfig, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	for k, v := range WriteFakeConfig(t, tool, cfg) {
		t.Setenv(k, v)
	}
	var out, errb bytes.Buffer
	code = podmanFake(tool, args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestDockerFakeRegisteredAndReadsOwnConfig(t *testing.T) {
	if _, ok := fakes["docker"]; !ok {
		t.Fatal("no docker fake registered")
	}
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := PodmanConfig{Record: rec, ImagePresent: true, Runs: []PodmanRun{{Exit: 4, Outcome: "SPINDRIFT_OUTCOME issue=1 status=done\n"}}}
	if code, _, _ := runOCIFake(t, "docker", cfg, "image", "inspect", "img"); code != 0 {
		t.Errorf("image inspect: exit %d; want 0", code)
	}
	code, out, _ := runOCIFake(t, "docker", cfg, "run", "-e", "RUN_NONCE=n1", "img")
	if want := "SPINDRIFT_OUTCOME issue=1 status=done nonce=n1\n"; code != 4 || out != want {
		t.Errorf("run: exit %d, out %q; want 4, %q", code, out, want)
	}
	if got := ReadRecord(t, rec); len(got) != 2 {
		t.Errorf("record = %v; want 2 argvs", got)
	}
}

func TestDockerFakeIgnoresPodmanConfig(t *testing.T) {
	t.Setenv(configEnv("docker"), "")
	for k, v := range WriteFakeConfig(t, "podman", PodmanConfig{Record: filepath.Join(t.TempDir(), "rec")}) {
		t.Setenv(k, v)
	}
	t.Chdir(t.TempDir())
	var out, errb bytes.Buffer
	if code := podmanFake("docker", []string{"run"}, &out, &errb); code != fakeConfigExit {
		t.Errorf("exit %d; want %d (docker config unset)", code, fakeConfigExit)
	}
}

func TestPodmanIntentsRelayAsNoncedIssueIntentLines(t *testing.T) {
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), Runs: []PodmanRun{{
		Intents: []string{`{"title":"t"}`},
		Outcome: "SPINDRIFT_OUTCOME issue=1 status=ready\n",
	}}}
	_, out, _ := runPodman(t, cfg, "run", "-e", "RUN_NONCE=abc", "img")
	want := "SPINDRIFT_ISSUE_INTENT abc " + base64.StdEncoding.EncodeToString([]byte(`{"title":"t"}`)) +
		"\nSPINDRIFT_OUTCOME issue=1 status=ready nonce=abc\n"
	if out != want {
		t.Errorf("out = %q; want %q", out, want)
	}
}

// TestPodmanThreadDispositionsReachTheOutcomeScan pins that the scripted
// dispositions are the log-carrier lines the launcher's scan turns into
// Result.ThreadDispositions (latest per target wins, first-arrival order).
func TestPodmanThreadDispositionsReachTheOutcomeScan(t *testing.T) {
	a1 := signalwire.ThreadReply{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "fixed"}
	b := signalwire.ThreadReply{TargetID: "S", TargetKind: signalwire.TargetSummary, Disposition: signalwire.DispositionNoResponseNeeded}
	a2 := signalwire.ThreadReply{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined, Body: "out of scope"}
	run := PodmanRun{
		ThreadDispositions: []signalwire.ThreadReply{a1, b, a2},
		Outcome:            "SPINDRIFT_OUTCOME issue=1 status=ready\n",
	}
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), Runs: []PodmanRun{run, run}}
	_, out, _ := runPodman(t, cfg, "run", "-e", "RUN_NONCE=abc", "img")
	log := filepath.Join(t.TempDir(), "box.log")
	if err := os.WriteFile(log, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	got, rej, err := outcome.ThreadRepliesInLog(log, "abc", nil)
	if err != nil || rej.Total() != 0 {
		t.Fatalf("scan: err %v, rejections %+v", err, rej)
	}
	if want := []signalwire.ThreadReply{a2, b}; !reflect.DeepEqual(got, want) {
		t.Errorf("dispositions = %+v; want %+v", got, want)
	}
	// Without RUN_NONCE the launcher would reject the lines as unverified.
	if _, out, _ = runPodman(t, cfg, "run", "img"); strings.Contains(out, "SPINDRIFT_THREAD_REPLY") {
		t.Errorf("no RUN_NONCE: out = %q; want no thread-reply lines", out)
	}
}

func TestPodmanRunFailsWhenAFixtureCannotBeCopied(t *testing.T) {
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), Runs: []PodmanRun{
		{Files: map[string]string{filepath.Join(t.TempDir(), "dst"): filepath.Join(t.TempDir(), "missing")}},
	}}
	code, _, stderr := runPodman(t, cfg, "run", "img")
	if code == 0 {
		t.Errorf("exit = 0, want non-zero for an uncopyable fixture")
	}
	if !strings.Contains(stderr, "box fake: copy") {
		t.Errorf("stderr = %q, want the copy error", stderr)
	}
}

// sandboxArgv is the isolation argv the OCI runner renders for a Connector
// sandbox, written out here so a drift in either side fails a test.
func sandboxArgv(extra ...string) []string {
	args := []string{"run", "-i", "--rm", "--name", runner.ConnectorSandboxPrefix + "1", "--network=none",
		"--cap-drop=all", "--security-opt=no-new-privileges", "--read-only", "--pull=never", "--pids-limit=128", "--memory=512m"}
	return append(append(args, extra...), fakeImageID)
}

func TestPodmanSandboxRunRefusesWeakenedIsolation(t *testing.T) {
	for name, argv := range map[string][]string{
		"tty":           sandboxArgv("-t"),
		"tty long":      sandboxArgv("--tty"),
		"tty merged":    append([]string{"run", "-it"}, sandboxArgv()[2:]...),
		"env":           sandboxArgv("-e", "A=b"),
		"env long":      sandboxArgv("--env=A=b"),
		"env file":      sandboxArgv("--env-file", "f"),
		"volume":        sandboxArgv("-v", "/a:/b"),
		"mount":         sandboxArgv("--mount", "type=bind"),
		"tmpfs":         sandboxArgv("--tmpfs", "/tmp"),
		"add-host":      sandboxArgv("--add-host", "h:1.2.3.4"),
		"privileged":    sandboxArgv("--privileged"),
		"cap-add":       sandboxArgv("--cap-add=NET_ADMIN"),
		"network":       sandboxArgv("--network=host"),
		"no -i":         slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "-i" }),
		"no --rm":       slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "--rm" }),
		"no none":       slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "--network=none" }),
		"no ro":         slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "--read-only" }),
		"no caps":       slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "--cap-drop=all" }),
		"no nnp":        slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "--security-opt=no-new-privileges" }),
		"no pull=never": slices.DeleteFunc(sandboxArgv(), func(a string) bool { return a == "--pull=never" }),
		"image by tag":  append(sandboxArgv()[:len(sandboxArgv())-1], "spindrift-connector-sandbox:x"),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), ConnectorHost: "/nonexistent/host"}
			code, out, stderr := runPodman(t, cfg, argv...)
			if code == 0 || out != "" || !strings.Contains(stderr, "isolation") {
				t.Errorf("exit %d, stdout %q, stderr %q; want a non-zero exit and an isolation message", code, out, stderr)
			}
		})
	}
}

func TestPodmanSandboxRunCanBeRefused(t *testing.T) {
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), ConnectorHost: "/nonexistent/host",
		RefuseSandbox: "Error: cannot start the sandbox"}
	code, out, stderr := runPodman(t, cfg, sandboxArgv()...)
	if code != 125 || out != "" || !strings.Contains(stderr, "cannot start the sandbox") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 125 and the scripted message", code, out, stderr)
	}
}

func TestPodmanSandboxRunNeedsAHostPath(t *testing.T) {
	code, _, stderr := runPodman(t, PodmanConfig{Record: filepath.Join(t.TempDir(), "rec")}, sandboxArgv()...)
	if code != fakeConfigExit || !strings.Contains(stderr, "connector_host") {
		t.Errorf("exit %d, stderr %q; want %d naming connector_host", code, stderr, fakeConfigExit)
	}
}

func TestPodmanSandboxRunsDoNotConsumeTheBoxScript(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := PodmanConfig{Record: rec, ConnectorHost: "/nonexistent/host", RefuseSandbox: "no",
		Runs: []PodmanRun{{Exit: 3}}}
	runPodman(t, cfg, sandboxArgv()...)
	if code, _, _ := runPodman(t, cfg, "run", "--name", "box"); code != 3 {
		t.Errorf("first Box run exit %d; want the scripted 3", code)
	}
}

func TestUsePodmanPutsTheFakeOnPATH(t *testing.T) {
	rec := UsePodman(t, PodmanConfig{ImagePresent: true, RefuseSandbox: "no"})
	if err := exec.Command("podman", "image", "exists", "img").Run(); err != nil {
		t.Fatalf("podman image exists: %v", err)
	}
	if got := ReadRecord(t, rec); len(got) != 1 || got[0][0] != "image" {
		t.Errorf("record = %v; want the one image call", got)
	}
}

func TestPodmanRunningContainersAreListedAndInspectable(t *testing.T) {
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), Running: []string{"a", "b"}}
	if code, out, _ := runPodman(t, cfg, "ps", "--filter", "status=running", "--format", "{{.Names}}"); code != 0 || out != "a\nb\n" {
		t.Errorf("ps: exit %d, out %q; want 0, the running names", code, out)
	}
	code, out, _ := runPodman(t, cfg, "inspect", "--format={{json .}}", "b")
	if code != 0 || !strings.Contains(out, `"ID":"id-b"`) || !strings.Contains(out, `"running"`) {
		t.Errorf("inspect running: exit %d, out %q", code, out)
	}
	if code, _, _ := runPodman(t, cfg, "inspect", "--format={{json .}}", "c"); code != 1 {
		t.Errorf("inspect other: exit %d; want 1", code)
	}
}

func TestPodmanRunHoldsUntilReleased(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "release")
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), Runs: []PodmanRun{{Outcome: "SPINDRIFT_OUTCOME issue=1 status=done\n", HoldUntil: hold}}}
	done := make(chan string)
	go func() {
		_, out, _ := runPodman(t, cfg, "run", "--name", "a")
		done <- out
	}()
	select {
	case out := <-done:
		t.Fatalf("run finished before its release: %q", out)
	case <-time.After(200 * time.Millisecond):
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out := <-done; out != cfg.Runs[0].Outcome {
		t.Errorf("released run printed %q; want its outcome", out)
	}
}

func TestPodmanRecordsNamedBoxEnv(t *testing.T) {
	envRec := filepath.Join(t.TempDir(), "env")
	cfg := PodmanConfig{Record: filepath.Join(t.TempDir(), "rec"), EnvKeys: []string{"SEEN", "ABSENT"}, EnvRecord: envRec}
	t.Setenv("SEEN", "line1\nline2")
	t.Setenv("OTHER", "x")
	runPodman(t, cfg, "ps")
	if _, err := os.Stat(envRec); err == nil {
		t.Errorf("a non-run invocation recorded env")
	}
	if code, _, _ := runPodman(t, cfg, "run", "img"); code != 0 {
		t.Fatalf("run: exit %d", code)
	}
	b, err := os.ReadFile(envRec)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"SEEN":"line1\nline2"}` + "\n"; string(b) != want {
		t.Errorf("env record = %q; want %q", b, want)
	}
}
