package bwrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
	"spindrift.dev/launcher/internal/runner/runnertest/contract"
)

const sandboxConnectorHost = "/nix/store/aaa-connector-host"

func sandboxAdapter(t *testing.T) *bwrapAdapter {
	t.Helper()
	art := inputdoc.BwrapArtifacts{
		ImageTag:         inputdoc.ValueOf("spindrift:test"),
		ConnectorHost:    inputdoc.ValueOf(sandboxConnectorHost),
		ConnectorHostDrv: inputdoc.ValueOf("/nix/store/aaa-connector-host.drv"),
	}
	r, err := New(runner.Config{}, art, runnertest.Lookup(nil), t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r.(*bwrapAdapter)
}

func TestSandboxRenderingContract(t *testing.T) {
	contract.BwrapSandboxRender(t, sandboxAdapter(t).buildSandboxArgs(), sandboxConnectorHost)
}

// hostModeArg makes the test binary serve the Connector host protocol instead
// of running tests (see TestMain), standing in for connector-host inside bwrap.
// An argument, not an env var, because the sandbox's bwrap gets no environment.
const hostModeArg = "-spindrift-test-connector-host"

func serveHostMode() {
	if err := connectorhost.ServeSessions(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "connector-host:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// startableSandbox is an adapter that can start a sandbox: a connector-host
// dir and a syscall filter on disk, with execCommand and the cgroup tree
// stubbed so child stands in for bwrap. It returns the argv execCommand saw.
func startableSandbox(t *testing.T, child func(args []string) *exec.Cmd) (*bwrapAdapter, *[][]string) {
	t.Helper()
	var calls [][]string
	stubCgroupSeams(t, func() (string, error) { return "", nil }, func(_ string, args ...string) *exec.Cmd {
		calls = append(calls, args)
		return child(args)
	})
	a := sandboxAdapter(t)
	a.connectorHost = t.TempDir()
	a.syscallFilterPath = filepath.Join(t.TempDir(), "filter.bpf")
	if err := os.WriteFile(a.syscallFilterPath, []byte("filter"), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, &calls
}

type bwrapSandboxHarness struct{}

func (bwrapSandboxHarness) Sandbox(t *testing.T, name string) runner.Runner {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, _ := startableSandbox(t, func([]string) *exec.Cmd { return exec.Command(self, hostModeArg) })
	t.Cleanup(func() { _ = a.Kill(name) })
	return a
}

// Fresh is a second adapter over the same cgroup tree: it tracks no process.
func (bwrapSandboxHarness) Fresh(t *testing.T) runner.Runner { return sandboxAdapter(t) }

func TestBwrap_ConnectorSandboxOrphan(t *testing.T) {
	contract.SandboxOrphan(t, bwrapSandboxHarness{})
}

func TestBwrap_ConnectorSandboxLifecycle(t *testing.T) {
	contract.SandboxLifecycle(t, bwrapSandboxHarness{})
}

func TestStartConnectorSandbox_FailsClosedWithoutIsolation(t *testing.T) {
	name := runner.ConnectorSandboxPrefix + "closed"
	for label, mutate := range map[string]func(a *bwrapAdapter){
		"no connector-host in the document": func(a *bwrapAdapter) { a.connectorHost = "" },
		"host absent and no drv": func(a *bwrapAdapter) {
			a.connectorHost = filepath.Join(a.connectorHost, "absent")
			a.connectorHostDrv = ""
		},
		"no syscall filter":         func(a *bwrapAdapter) { a.syscallFilterPath = "" },
		"unopenable syscall filter": func(a *bwrapAdapter) { a.syscallFilterPath += ".missing" },
	} {
		t.Run(label, func(t *testing.T) {
			a, calls := startableSandbox(t, func([]string) *exec.Cmd { return exec.Command("true") })
			mutate(a)
			if _, err := a.StartConnectorSandbox(name); err == nil {
				t.Fatal("StartConnectorSandbox = nil error, want it to fail closed")
			}
			if len(*calls) != 0 {
				t.Errorf("launched %v although it cannot isolate", *calls)
			}
			if a.tracked(name) {
				t.Error("failed start left the name tracked")
			}
		})
	}
}

func TestStartConnectorSandbox_ArgvAndFilterFD(t *testing.T) {
	var cmd *exec.Cmd
	a, calls := startableSandbox(t, func([]string) *exec.Cmd {
		cmd = exec.Command("cat")
		return cmd
	})
	// A Box's pasta egress must never reach the sandbox.
	a.network = runner.BwrapNetwork{Isolate: true, Pasta: true}
	sb, err := a.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "argv")
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	_ = sb.Stdin.Close()
	if err := sb.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	// A tmp dir is not cgroupfs, so CLONE_INTO_CGROUP is refused and Start retries.
	if len(*calls) == 0 || slices.ContainsFunc(*calls, func(c []string) bool { return !slices.Equal(c, a.buildSandboxArgs()) }) {
		t.Fatalf("execCommand calls = %v, want only bwrap calls with buildSandboxArgs", *calls)
	}
	if v := runner.BwrapSandboxViolations((*calls)[0], a.connectorHost); len(v) != 0 {
		t.Errorf("argv violates the sandbox policy: %v", v)
	}
	if len(cmd.ExtraFiles) != 1 || cmd.ExtraFiles[0].Name() != a.syscallFilterPath {
		t.Errorf("ExtraFiles = %v, want the syscall filter on fd 3", cmd.ExtraFiles)
	}
	if len(cmd.Env) != 0 || cmd.Env == nil {
		t.Errorf("Env = %v, want an empty, non-nil environment", cmd.Env)
	}
}

// A Kill landing while the sandbox provisions makes handOff SIGKILL the new
// process; the caller must get ErrKilled, not a dead sandbox with a nil error.
func TestStartConnectorSandbox_KillDuringProvisioningReturnsErrKilled(t *testing.T) {
	const name = runner.ConnectorSandboxPrefix + "killed"
	var a *bwrapAdapter
	a, _ = startableSandbox(t, func([]string) *exec.Cmd {
		if err := a.Kill(name); err != nil {
			t.Errorf("Kill: %v", err)
		}
		return exec.Command("cat")
	})
	sb, err := a.StartConnectorSandbox(name)
	if !errors.Is(err, runner.ErrKilled) {
		t.Fatalf("StartConnectorSandbox = %v, want runner.ErrKilled", err)
	}
	if sb.Wait != nil || sb.Stdin != nil {
		t.Errorf("sandbox = %+v, want the zero value", sb)
	}
	if a.tracked(name) {
		t.Error("a killed StartConnectorSandbox left a tracked process")
	}
	a.mu.Lock()
	_, leaked := a.provisioning[name]
	a.mu.Unlock()
	if leaked {
		t.Error("provisioning entry survived the killed StartConnectorSandbox")
	}
}

// A denied user namespace makes bwrap exit at once: the caller must see EOF on
// stdout and bwrap's message, never a hang.
func TestStartConnectorSandbox_ImmediateExitSurfacesStderr(t *testing.T) {
	const msg = "bwrap: No permissions to creating new namespace"
	a, _ := startableSandbox(t, func([]string) *exec.Cmd {
		return exec.Command("sh", "-c", "echo '"+msg+"' >&2; exit 1")
	})
	sb, err := a.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "denied")
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := io.ReadAll(sb.Stdout); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("reading stdout: %v, want a clean EOF", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("stdout did not reach EOF after bwrap exited")
	}
	if err := sb.Wait(); err == nil {
		t.Error("Wait = nil, want bwrap's exit status")
	}
	if got := sb.Stderr(); !strings.Contains(got, msg) {
		t.Errorf("Stderr = %q, want it to carry %q", got, msg)
	}
	if a.tracked(runner.ConnectorSandboxPrefix + "denied") {
		t.Error("exited sandbox still tracked")
	}
}

// An absent connector-host is realized from its drv first, and a failed build
// starts nothing.
func TestStartConnectorSandbox_RealizesAbsentHost(t *testing.T) {
	a, calls := startableSandbox(t, func([]string) *exec.Cmd { return exec.Command("false") })
	a.connectorHost = filepath.Join(a.connectorHost, "absent")
	a.connectorHostDrv = "/nix/store/aaa-connector-host.drv"
	if _, err := a.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "realize"); err == nil {
		t.Fatal("StartConnectorSandbox = nil error, want the failed build")
	}
	want := []string{"build", a.connectorHostDrv + "^*", "--no-link"}
	if len(*calls) == 0 || slices.ContainsFunc(*calls, func(c []string) bool { return !slices.Equal(c, want) }) {
		t.Errorf("execCommand calls = %v, want only %v", *calls, want)
	}
}

// The sandbox's cgroup carries the fixed Connector-sandbox caps, never the
// Box's PIDS_LIMIT / MEMORY_LIMIT.
func TestStartConnectorSandbox_CgroupUsesFixedCaps(t *testing.T) {
	a, _ := startableSandbox(t, func([]string) *exec.Cmd { return exec.Command("cat") })
	a.pidsLimit, a.memoryLimit = "9999", "64g"
	name := runner.ConnectorSandboxPrefix + "caps"
	sb, err := a.StartConnectorSandbox(name)
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	// Wait removes the cgroup dir, so read the limits while it is live.
	dir := filepath.Join(cgroupFSRoot, "spindrift-"+name)
	pids, _ := os.ReadFile(filepath.Join(dir, "pids.max"))
	mem, _ := os.ReadFile(filepath.Join(dir, "memory.max"))
	_ = sb.Stdin.Close()
	if err := sb.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if string(pids) != "128" {
		t.Errorf("pids.max = %q, want 128", pids)
	}
	if string(mem) != "536870912" {
		t.Errorf("memory.max = %q, want 536870912 (512 MiB)", mem)
	}
}

// The anchor is chosen from the controllers the sandbox's fixed caps write,
// not the adapter's Box limits: an adapter hosting Connectors has none, and
// fewer-controller Box limits must not move the sandbox off the delegation
// root either. With no qualifying ancestor it degrades under the launcher's
// own cgroup (ADR 0042), still tracked.
func TestStartConnectorSandbox_AnchorFollowsFixedCaps(t *testing.T) {
	tests := []struct {
		name        string
		controllers string
		pidsLimit   string
		underAnchor bool
	}{
		{name: "no Box limits", controllers: "memory pids", underAnchor: true},
		{name: "pids-only Box limits", controllers: "memory pids", pidsLimit: "256", underAnchor: true},
		{name: "no ancestor qualifies", controllers: "", underAnchor: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _ := startableSandbox(t, func([]string) *exec.Cmd { return exec.Command("cat") })
			anchor, scope := systemdUserSessionFixture(t, tt.controllers)
			writeSubtreeControl(t, scope, "")
			a.pidsLimit, a.memoryLimit = tt.pidsLimit, ""
			name := runner.ConnectorSandboxPrefix + "anchor"
			var sb runner.ConnectorSandbox
			var err error
			runnertest.CaptureStdoutDuring(t, func() { sb, err = a.StartConnectorSandbox(name) })
			if err != nil {
				t.Fatalf("StartConnectorSandbox: %v", err)
			}
			parent := scope
			if tt.underAnchor {
				parent = anchor
			}
			dir := filepath.Join(parent, "spindrift-"+name)
			pids, _ := os.ReadFile(filepath.Join(dir, "pids.max"))
			mem, _ := os.ReadFile(filepath.Join(dir, "memory.max"))
			_, statErr := os.Stat(dir)
			_ = sb.Stdin.Close()
			if err := sb.Wait(); err != nil {
				t.Fatalf("Wait: %v", err)
			}
			if statErr != nil {
				t.Errorf("sandbox cgroup %s not created: %v", dir, statErr)
			}
			if tt.underAnchor && (string(pids) != "128" || string(mem) != "536870912") {
				t.Errorf("limits under %s = pids %q mem %q, want 128 and 536870912", dir, pids, mem)
			}
		})
	}
}

// An empty leftover dir under an earlier anchor must not hide the live cgroup
// of the same name, or Kill would signal nothing and the orphan reap would
// report a sandbox it never stopped.
func TestKillCgroup_TargetsLiveDirNotEmptyLeftover(t *testing.T) {
	origRoot := cgroupFSRoot
	t.Cleanup(func() { cgroupFSRoot = origRoot })
	cgroupFSRoot = t.TempDir()
	stale := filepath.Join(cgroupFSRoot, "a-anchor", "spindrift-orphan")
	live := filepath.Join(cgroupFSRoot, "b-anchor", "spindrift-orphan")
	for _, dir := range []string{stale, live} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// cgroup.kill must pre-exist: killCgroup opens it without O_CREATE.
		if err := os.WriteFile(filepath.Join(dir, "cgroup.kill"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(live, "cgroup.procs"), []byte("4242\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := (&bwrapAdapter{}).Kill("orphan"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(live, "cgroup.kill")); string(got) != "1" {
		t.Errorf("live cgroup.kill = %q, want 1", got)
	}
	if got, _ := os.ReadFile(filepath.Join(stale, "cgroup.kill")); len(got) != 0 {
		t.Errorf("empty leftover cgroup.kill = %q, want untouched", got)
	}
}

// fakeCgroup creates a live per-Box cgroup dir (one pid in cgroup.procs) for
// name under anchor beneath cgroupFSRoot and returns its path.
func fakeCgroup(t *testing.T, anchor, name string) string {
	t.Helper()
	dir := filepath.Join(cgroupFSRoot, anchor, "spindrift-"+name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// cgroup.kill must pre-exist: killCgroup opens it without O_CREATE.
	for file, body := range map[string]string{"cgroup.kill": "", "cgroup.procs": "4242\n"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A Box a previous Launcher started has no tracked process, so Kill must reach
// it through its cgroup, as the OCI runners kill by name.
func TestKill_UntrackedBoxNameKillsItsCgroup(t *testing.T) {
	origRoot := cgroupFSRoot
	t.Cleanup(func() { cgroupFSRoot = origRoot })
	cgroupFSRoot = t.TempDir()
	dir := fakeCgroup(t, "anchor", "agent-issue-42")

	if err := (&bwrapAdapter{}).Kill("agent-issue-42"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "cgroup.kill")); string(got) != "1" {
		t.Errorf("cgroup.kill = %q, want 1", got)
	}
}

// Two Consumers on one host run the same issue number under different Box
// names (issue #7378), so Killing one must leave the other's cgroup live.
func TestKill_SameIssueUnderTwoCheckoutsLeavesTheOtherLive(t *testing.T) {
	origRoot := cgroupFSRoot
	t.Cleanup(func() { cgroupFSRoot = origRoot })
	cgroupFSRoot = t.TempDir()
	const nameA, nameB = "agent-aaaaaaaaaaaa-issue-42", "agent-bbbbbbbbbbbb-issue-42"
	// Each Box sits under its own launcher anchor, as two Consumers' launchers
	// would leave them.
	dirA := fakeCgroup(t, "anchor-a", nameA)
	dirB := fakeCgroup(t, "anchor-b", nameB)

	a := &bwrapAdapter{}
	if !a.IsRunning(nameA) || !a.IsRunning(nameB) {
		t.Fatalf("IsRunning(A)=%v IsRunning(B)=%v, want both true", a.IsRunning(nameA), a.IsRunning(nameB))
	}
	if err := a.Kill(nameA); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dirA, "cgroup.kill")); string(got) != "1" {
		t.Errorf("killed Box's cgroup.kill = %q, want 1", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dirB, "cgroup.kill")); len(got) != 0 {
		t.Errorf("other Box's cgroup.kill = %q, want untouched", got)
	}
	if !a.IsRunning(nameB) {
		t.Error("IsRunning(B) = false after Kill(A), want true")
	}
}

// sandboxWithBusyCgroup starts a sandbox whose child exits at once, then
// leaves its cgroup populated: a sentinel file makes rmdir fail until the
// returned release clears it and flips cgroup.events to "populated 0", the way
// the kernel does once the PID namespace is torn down.
func sandboxWithBusyCgroup(t *testing.T, name string) (sb runner.ConnectorSandbox, release func()) {
	t.Helper()
	a, _ := startableSandbox(t, func([]string) *exec.Cmd { return exec.Command("true") })
	sb, err := a.StartConnectorSandbox(name)
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	dir, err := cgroupDirForName(name, CgroupControllers(runner.SandboxMemoryLimit, runner.SandboxPidsLimit))
	if err != nil {
		t.Fatal(err)
	}
	events, sentinel := filepath.Join(dir, "cgroup.events"), filepath.Join(dir, "busy")
	for path, body := range map[string]string{events: "populated 1\nfrozen 0\n", sentinel: ""} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sb, func() {
		_ = os.Remove(sentinel)
		_ = os.WriteFile(events, []byte("populated 0\nfrozen 0\n"), 0o644)
	}
}

// bwrap being reaped does not mean the kernel is done with the sandbox's PID
// namespace: removal must wait for the cgroup to empty, not rmdir into EBUSY.
func TestStartConnectorSandbox_WaitsForCgroupToEmptyBeforeRemoval(t *testing.T) {
	name := runner.ConnectorSandboxPrefix + "draining"
	sb, release := sandboxWithBusyCgroup(t, name)
	_ = sb.Stdin.Close()
	time.AfterFunc(50*time.Millisecond, release)

	out := runnertest.CaptureStdoutDuring(t, func() {
		if err := sb.Wait(); err != nil {
			t.Errorf("Wait: %v", err)
		}
	})
	if strings.Contains(out, "could not remove cgroup") {
		t.Errorf("output = %q, want no removal warning once the cgroup emptied", out)
	}
	if entries, _ := os.ReadDir(cgroupFSRoot); len(entries) != 0 {
		t.Errorf("cgroup tree = %v, want the sandbox's dir removed", entries)
	}
}

// A cgroup that never empties must not hang Wait: it warns once and leaves the
// dir for a later launcher's sweep.
func TestStartConnectorSandbox_BusyCgroupWarnsOnceAndWaitReturns(t *testing.T) {
	origBound, origPoll := cgroupEmptyBound, cgroupEmptyPoll
	t.Cleanup(func() { cgroupEmptyBound, cgroupEmptyPoll = origBound, origPoll })
	cgroupEmptyBound, cgroupEmptyPoll = 100*time.Millisecond, 5*time.Millisecond

	sb, _ := sandboxWithBusyCgroup(t, runner.ConnectorSandboxPrefix+"stuck")
	_ = sb.Stdin.Close()

	start := time.Now()
	out := runnertest.CaptureStdoutDuring(t, func() { _ = sb.Wait() })
	if took := time.Since(start); took > time.Second {
		t.Errorf("Wait took %v, want it bounded", took)
	}
	if n := strings.Count(out, "could not remove cgroup"); n != 1 {
		t.Errorf("removal warnings = %d in %q, want exactly 1", n, out)
	}
	if entries, _ := os.ReadDir(cgroupFSRoot); len(entries) != 1 {
		t.Errorf("cgroup tree = %v, want the busy dir left behind", entries)
	}
}

// bwrapSandboxPrepareHarness runs the Strategy hook over a connector-host store
// path that a stubbed `nix build` creates.
type bwrapSandboxPrepareHarness struct{}

func (bwrapSandboxPrepareHarness) Unready(t *testing.T) (func() error, func() bool) {
	host := filepath.Join(t.TempDir(), "connector-host")
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(name string, args ...string) *exec.Cmd {
		if slices.Contains(args, "--out-link") {
			return exec.Command("true") // GC-root registration, asserted by its own test
		}
		if name != "nix" || !slices.Contains(args, "/nix/store/aaa-connector-host.drv^*") {
			t.Errorf("execCommand(%s %v), want a nix build of the connector-host drv", name, args)
		}
		return exec.Command("mkdir", "-p", host)
	}
	art := inputdoc.BwrapArtifacts{
		ImageTag:         inputdoc.ValueOf("spindrift:test"),
		ConnectorHost:    inputdoc.ValueOf(host),
		ConnectorHostDrv: inputdoc.ValueOf("/nix/store/aaa-connector-host.drv"),
	}
	prepare := func() error {
		return Strategy.EnsureConnectorSandbox(runner.Config{}, inputdoc.Artifacts{Bwrap: &art}, runnertest.Lookup(nil), t.TempDir())
	}
	ready := func() bool { _, err := os.Stat(host); return err == nil }
	return prepare, ready
}

func TestBwrap_EnsureConnectorSandbox(t *testing.T) {
	contract.SandboxPrepare(t, bwrapSandboxPrepareHarness{})
}

func TestEnsureConnectorSandbox_FailsWithoutHostOrDrv(t *testing.T) {
	for label, art := range map[string]inputdoc.BwrapArtifacts{
		"no connector-host in the document": {},
		"host absent and no drv":            {ConnectorHost: inputdoc.ValueOf(filepath.Join(t.TempDir(), "absent"))},
	} {
		t.Run(label, func(t *testing.T) {
			err := Strategy.EnsureConnectorSandbox(runner.Config{}, inputdoc.Artifacts{Bwrap: &art}, runnertest.Lookup(nil), t.TempDir())
			if err == nil {
				t.Fatal("EnsureConnectorSandbox = nil, want an error")
			}
		})
	}
}

// bwrapSandboxNoBuildHarness starts the sandbox with NoBuild over an absent
// connector-host; any nix build is recorded.
type bwrapSandboxNoBuildHarness struct{}

func (bwrapSandboxNoBuildHarness) Unbuilt(t *testing.T) (func() error, func() bool) {
	host := filepath.Join(t.TempDir(), "connector-host")
	var realized bool
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(string, ...string) *exec.Cmd {
		realized = true
		return exec.Command("true")
	}
	art := inputdoc.BwrapArtifacts{
		ImageTag:         inputdoc.ValueOf("spindrift:test"),
		SyscallFilter:    inputdoc.ValueOf(filepath.Join(t.TempDir(), "seccomp.bpf")),
		ConnectorHost:    inputdoc.ValueOf(host),
		ConnectorHostDrv: inputdoc.ValueOf("/nix/store/aaa-connector-host.drv"),
	}
	start := func() error {
		r, err := New(runner.Config{NoBuild: true}, art, runnertest.Lookup(nil), t.TempDir())
		if err != nil {
			return err
		}
		_, err = r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "nobuild")
		return err
	}
	return start, func() bool { return realized }
}

func TestBwrap_SandboxNoBuild(t *testing.T) {
	contract.SandboxNoBuild(t, bwrapSandboxNoBuildHarness{})
}

// The hook roots connector-host under the generation's GC-root dir, beside but
// not over the Box's artifact-<i> links, so a host GC between `build` and a
// --no-build run cannot collect it.
func TestEnsureConnectorSandbox_RootsConnectorHost(t *testing.T) {
	host := filepath.Join(t.TempDir(), "connector-host")
	calls := stubExecWith(t, func(name string, args []string) *exec.Cmd {
		if slices.Contains(args, "--no-link") {
			return exec.Command("mkdir", "-p", host)
		}
		return nil
	})
	art := inputdoc.BwrapArtifacts{
		ImageTag:         inputdoc.ValueOf("spindrift:test"),
		ConnectorHost:    inputdoc.ValueOf(host),
		ConnectorHostDrv: inputdoc.ValueOf("/nix/store/aaa-connector-host.drv"),
	}
	pwd := t.TempDir()
	if err := Strategy.EnsureConnectorSandbox(runner.Config{}, inputdoc.Artifacts{Bwrap: &art}, runnertest.Lookup(nil), pwd); err != nil {
		t.Fatalf("EnsureConnectorSandbox: %v", err)
	}
	genDir := filepath.Join(NixGCRootsRoot(pwd), ClosureGeneration("spindrift:test"))
	want := [][]string{{"nix", "build", "--out-link", filepath.Join(genDir, "connector-host"), "--", host}}
	if got := outLinkCalls(*calls); !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("out-link calls = %v, want %v", got, want)
	}
}

// bwrapReadinessHarness leaves Nix in the Box off, so the artifact paths and
// connector-host are all that readiness can see.
type bwrapReadinessHarness struct{}

func (bwrapReadinessHarness) Runner(t *testing.T, boxPresent, sandboxPresent bool) runner.Runner {
	store := t.TempDir()
	return newReadinessRunner(t, inputdoc.BwrapArtifacts{
		ImageTag:      inputdoc.ValueOf("spindrift:test"),
		AgentFiles:    readinessPath(t, store, "agent-files", boxPresent),
		ConnectorHost: readinessPath(t, store, "connector-host", sandboxPresent),
	})
}

func newReadinessRunner(t *testing.T, art inputdoc.BwrapArtifacts) runner.Runner {
	r, err := New(runner.Config{NoBuild: true}, art, runnertest.Lookup(nil), t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r
}

// readinessPath returns a Value naming store/name, creating the file only if
// present.
func readinessPath(t *testing.T, store, name string, present bool) inputdoc.Value {
	p := filepath.Join(store, name)
	if present {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return inputdoc.ValueOf(p)
}

func TestBwrap_Readiness(t *testing.T) {
	contract.Readiness(t, bwrapReadinessHarness{})
}

// TestBwrap_IsReady_NamesEachArtifactPath pins that every artifactPaths()
// entry counts as a Box path: the contract kit toggles only AgentFiles.
func TestBwrap_IsReady_NamesEachArtifactPath(t *testing.T) {
	names := []string{"agent-files", "agent-env", "passwd", "group", "syscall-filter", "nix-config"}
	build := func(t *testing.T, absent string) (inputdoc.BwrapArtifacts, string) {
		store := t.TempDir()
		p := func(name string) inputdoc.Value { return readinessPath(t, store, name, name != absent) }
		art := inputdoc.BwrapArtifacts{
			ImageTag:      inputdoc.ValueOf("spindrift:test"),
			AgentFiles:    p("agent-files"),
			AgentEnv:      p("agent-env"),
			PasswdFile:    p("passwd"),
			GroupFile:     p("group"),
			SyscallFilter: p("syscall-filter"),
			ConnectorHost: p("connector-host"),
		}
		// Left unset unless under test: a set nix-config also demands a
		// nix-in-box snapshot, which this test does not build.
		if absent == "nix-config" {
			art.NixConfigFile = p("nix-config")
		}
		return art, filepath.Join(store, absent)
	}
	for _, name := range names {
		t.Run(name+" absent", func(t *testing.T) {
			art, want := build(t, name)
			err := newReadinessRunner(t, art).IsReady()
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("IsReady() = %v, want an error naming %s", err, want)
			}
		})
	}
	t.Run("all present", func(t *testing.T) {
		art, _ := build(t, "")
		if err := newReadinessRunner(t, art).IsReady(); err != nil {
			t.Errorf("IsReady() = %v, want nil", err)
		}
	})
}
