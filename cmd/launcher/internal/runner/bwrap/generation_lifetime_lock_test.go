package bwrap

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

const lifetimeTag = "/nix/store/abc123-agent-closure"
const lifetimeGen = "abc123-agent-closure"

// writeNixConf returns the path of an empty nix.conf, which switches a
// launcher onto the nix-in-box path.
func writeNixConf(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "nix.conf")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// newLauncher builds a launcher for lifetimeGen over pwd, with nixConf as its
// nix.conf when non-empty, and closes it at cleanup.
func newLauncher(t *testing.T, pwd, nixConf string) *bwrapAdapter {
	t.Helper()
	art := inputdoc.BwrapArtifacts{ImageTag: inputdoc.ValueOf(lifetimeTag)}
	if nixConf != "" {
		art.NixConfigFile = inputdoc.ValueOf(nixConf)
	}
	r, err := New(runner.Config{}, art, runnertest.Lookup(nil), pwd)
	if err != nil {
		t.Fatal(err)
	}
	a := r.(*bwrapAdapter)
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// newLifetimeLauncher seeds lifetimeGen's snapshot under pwd's snapshot root
// and builds a launcher over it.
func newLifetimeLauncher(t *testing.T, pwd string) (*bwrapAdapter, string) {
	t.Helper()
	dir := NixVarSnapshotDir(pwd, lifetimeGen)
	seedSnapshot(t, versionedDBPath(dir), "gen")
	return newLauncher(t, pwd, ""), dir
}

// seedFlatAndVersioned seeds lifetimeGen with a versioned snapshot and a
// pre-#6072 flat one, which New retires when nix-in-box is on.
func seedFlatAndVersioned(t *testing.T, pwd string) string {
	t.Helper()
	dir := NixVarSnapshotDir(pwd, lifetimeGen)
	seedSnapshot(t, versionedDBPath(dir), "gen")
	seedSnapshotDir(t, flatSnapshotPath(dir), "flat")
	return dir
}

// primeForRun gives a New-built adapter the fields Run needs that a real
// launcher takes from its image artifacts, and points it at a nix.conf so Run
// takes the nix-in-box path.
func primeForRun(t *testing.T, a *bwrapAdapter) {
	t.Helper()
	a.agentFiles, a.agentEnv, a.bakedPrefetch, a.nixConfigFile = "/fake/agent", "/fake/env", "echo ok", writeNixConf(t)
}

// assertReclaim runs a newer build's reclaim over pwd and checks dir survived
// (kept) or was removed.
func assertReclaim(t *testing.T, pwd, dir, what string, kept bool) {
	t.Helper()
	if err := reclaimStaleSnapshots(NixVarSnapshotRoot(pwd), NixGCRootsRoot(pwd), "newer-gen"); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(dir)
	if kept && err != nil {
		t.Fatalf("%s Stat = %v, want it kept", what, err)
	}
	if !kept && !os.IsNotExist(err) {
		t.Errorf("%s Stat = %v, want removed", what, err)
	}
}

func exclusiveLockBlocked(t *testing.T, dir string) bool {
	t.Helper()
	lf, err := os.OpenFile(SnapshotLockPath(dir), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	return syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
}

// A launcher holds its generation's shared lock for its whole life, not only
// while a Box runs, so a newer build's reclaim cannot take the snapshot from
// under the launcher's next Box.
func TestNew_HoldsGenerationLockBetweenBoxesUntilClose(t *testing.T) {
	pwd := t.TempDir()
	a, dir := newLifetimeLauncher(t, pwd)

	if !exclusiveLockBlocked(t, dir) {
		t.Fatal("generation lock free after New, want it held")
	}
	assertReclaim(t, pwd, dir, "held generation", true)

	// A real Box through Run takes and drops its own per-Box lock; that must
	// not drop the launcher's lifetime hold.
	primeForRun(t, a)
	done, _ := runFakeBoxOn(t, a, "agent-issue-between", "v1", func() (string, error) { return "1", nil })
	killFakeBox(t, a, done, "agent-issue-between")
	assertReclaim(t, pwd, dir, "generation after a Box", true)

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
	assertReclaim(t, pwd, dir, "closed launcher's generation", false)
}

// A fresh checkout has no snapshot root yet: New creates nothing, and holds
// no lock.
func TestNew_AbsentSnapshotRootCreatesNothing(t *testing.T) {
	pwd := t.TempDir()
	a := newLauncher(t, pwd, "")
	if _, err := os.Stat(filepath.Join(pwd, ".spindrift")); !os.IsNotExist(err) {
		t.Errorf(".spindrift Stat = %v, want absent", err)
	}
	if a.generationLock != nil {
		t.Error("generationLock held with no snapshot root")
	}
}

// The first cold start on a fresh checkout creates the root, so EnsureReady
// takes the lifetime lock once it exists.
func TestBwrapRunEnsureReady_ColdTakesGenerationLifetimeLock(t *testing.T) {
	runnertest.InstallImageBuildPipe(t)
	nixOnlyExec(t, "fresh", 0)
	f := newReadyFixture(t)
	f.a.generation = f.a.prepare.nixVarGeneration
	f.a.nixVarSnapshotDir = f.a.prepare.nixVarSnapshotDir
	f.a.nixVarSnapshotRoot = f.a.prepare.nixVarSnapshotRoot
	t.Cleanup(func() { _ = f.a.Close() })

	if err := f.a.EnsureReady(); err != nil {
		t.Fatal(err)
	}
	if !exclusiveLockBlocked(t, f.a.prepare.nixVarSnapshotDir) {
		t.Error("generation lock free after cold EnsureReady, want it held")
	}
}

// TestHelperLifetimeLauncher is the child of the killed-launcher test, not a
// test of its own: it constructs a launcher over SPINDRIFT_TEST_LIFETIME_PWD,
// reports it holds the lock, then blocks until killed.
func TestHelperLifetimeLauncher(t *testing.T) {
	pwd := os.Getenv("SPINDRIFT_TEST_LIFETIME_PWD")
	if pwd == "" {
		t.Skip("helper process only")
	}
	newLauncher(t, pwd, "")
	_, _ = os.Stdout.WriteString("holding\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startHoldingHelper re-execs this test binary into the named helper test with
// env and extra fds, and returns once the helper prints "holding". The helper
// must print it and then block reading stdin; cleanup closes stdin and kills it.
func startHoldingHelper(t *testing.T, helper string, env []string, extra ...*os.File) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+helper+"$")
	cmd.Env = append(os.Environ(), env...)
	cmd.ExtraFiles = extra
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	// Proves the child is alive, and so still holds its lock.
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "holding\n" {
		t.Fatalf("%s did not start holding: %q, %v; stderr: %s", helper, line, err, stderr.String())
	}
	return cmd
}

// Process death releases the flock: a killed launcher needs no cleanup path
// for a newer build to reclaim its generation.
func TestNew_KilledLauncherReleasesGenerationLock(t *testing.T) {
	pwd := t.TempDir()
	dir := NixVarSnapshotDir(pwd, lifetimeGen)
	seedSnapshot(t, versionedDBPath(dir), "gen")

	cmd := startHoldingHelper(t, "TestHelperLifetimeLauncher", []string{"SPINDRIFT_TEST_LIFETIME_PWD=" + pwd})
	assertReclaim(t, pwd, dir, "generation held by a live launcher", true)

	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	assertReclaim(t, pwd, dir, "killed launcher's generation", false)
}

// With nix-in-box on, New retires the generation's pre-#6072 flat snapshot
// before taking the life lock, which the retire's exclusive flock would
// otherwise find held (issue #6100).
func TestNew_RetiresFlatSnapshotThenHoldsGenerationLock(t *testing.T) {
	stubHostVersion(t, func() (string, error) { return "1", nil })
	pwd := t.TempDir()
	dir := seedFlatAndVersioned(t, pwd)
	newLauncher(t, pwd, writeNixConf(t))

	assertExists(t, flatSnapshotPath(dir), false)
	if !exclusiveLockBlocked(t, dir) {
		t.Fatal("generation lock free after New, want it held")
	}
}

// A retire that fails at New (a sibling's Box holds the generation) must not
// leave the launcher's own lifetime lock behind: it would block every later
// retire in this process, and with it every Box.
func TestNew_RetireBlockedBySiblingTakesNoLifetimeLockUntilRetired(t *testing.T) {
	stubHostVersion(t, func() (string, error) { return "1", nil })
	pwd := t.TempDir()
	dir := seedFlatAndVersioned(t, pwd)
	sibling := lockShared(t, SnapshotLockPath(dir))
	a := newLauncher(t, pwd, writeNixConf(t))

	if a.generationLock != nil {
		t.Fatal("lifetime lock taken while the flat snapshot could not be retired")
	}
	assertExists(t, flatSnapshotPath(dir), true)

	sibling.Close()
	primeForRun(t, a)
	done, _ := runFakeBoxOn(t, a, "agent-issue-retry", "v1", func() (string, error) { return "1", nil })
	killFakeBox(t, a, done, "agent-issue-retry")
	assertExists(t, flatSnapshotPath(dir), false)
	if a.generationLock == nil || !exclusiveLockBlocked(t, dir) {
		t.Fatal("lifetime lock not taken by Run once the flat snapshot was retired")
	}
}

const swappedClosure = "/nix/store/def456-agent-closure"

// newSwappedLauncher builds a launcher over lifetimeGen (A) and seeds a second
// generation (B) a store-closure hot-swap would prepare; it returns both dirs.
func newSwappedLauncher(t *testing.T, pwd string) (a *bwrapAdapter, dirA, dirB string) {
	t.Helper()
	a, dirA = newLifetimeLauncher(t, pwd)
	dirB = NixVarSnapshotDir(pwd, ClosureGeneration(swappedClosure))
	seedSnapshot(t, versionedDBPath(dirB), "gen")
	return a, dirA, dirB
}

// After a store-closure hot-swap the lifetime hold follows the Boxes to the
// swapped generation: a newer build's reclaim must keep it between Boxes and
// no longer find the baked generation pinned.
func TestHoldAgentGeneration_MovesHoldToSwappedGeneration(t *testing.T) {
	pwd := t.TempDir()
	a, dirA, dirB := newSwappedLauncher(t, pwd)

	gen := runner.NewAgentGeneration(swappedClosure)
	a.HoldAgentGeneration(&gen)

	if !exclusiveLockBlocked(t, dirB) {
		t.Error("swapped generation lock free after HoldAgentGeneration, want it held")
	}
	if exclusiveLockBlocked(t, dirA) {
		t.Error("baked generation lock still held after the swap, want it released")
	}
	assertReclaim(t, pwd, dirB, "swapped generation", true)
	assertReclaim(t, pwd, dirA, "baked generation", false)

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	assertReclaim(t, pwd, dirB, "closed launcher's swapped generation", false)
}

// A nil generation restores the baked one, as Factory.SetAgentGeneration(nil)
// does for Boxes; repeating the current generation keeps the same lock.
func TestHoldAgentGeneration_NilRestoresBakedAndSameIsNoop(t *testing.T) {
	pwd := t.TempDir()
	a, dirA, dirB := newSwappedLauncher(t, pwd)

	gen := runner.NewAgentGeneration(swappedClosure)
	a.HoldAgentGeneration(&gen)
	held := a.generationLock
	a.HoldAgentGeneration(&gen)
	if a.generationLock != held {
		t.Error("repeated HoldAgentGeneration replaced the lock, want a no-op")
	}

	a.HoldAgentGeneration(nil)
	if !exclusiveLockBlocked(t, dirA) {
		t.Error("baked generation lock free after nil, want it held")
	}
	if exclusiveLockBlocked(t, dirB) {
		t.Error("swapped generation lock still held after nil, want it released")
	}
}

// A swapped generation whose flat snapshot a sibling's Box still holds defers
// its hold, yet the baked lock is dropped at once. Run's retry must land on the
// held generation, not the dispatching Box's.
func TestHoldAgentGeneration_DeferredBehindFlatSnapshotLandsOnSwappedGenerationInRun(t *testing.T) {
	stubHostVersion(t, func() (string, error) { return "1", nil })
	pwd := t.TempDir()
	dirA := NixVarSnapshotDir(pwd, lifetimeGen)
	seedSnapshot(t, versionedDBPath(dirA), "gen")
	a := newLauncher(t, pwd, writeNixConf(t))
	dirB := NixVarSnapshotDir(pwd, ClosureGeneration(swappedClosure))
	seedSnapshot(t, versionedDBPath(dirB), "gen")
	seedSnapshotDir(t, flatSnapshotPath(dirB), "flat")
	sibling := lockShared(t, SnapshotLockPath(dirB))

	gen := runner.NewAgentGeneration(swappedClosure)
	a.HoldAgentGeneration(&gen)

	if a.generationLock != nil {
		t.Fatal("lifetime lock taken while the swapped flat snapshot could not be retired")
	}
	assertExists(t, flatSnapshotPath(dirB), true)
	if exclusiveLockBlocked(t, dirA) {
		t.Error("baked generation lock still held while the swapped hold is deferred")
	}

	sibling.Close()
	primeForRun(t, a)
	done, _ := runFakeBoxOn(t, a, "agent-issue-deferred", "v1", func() (string, error) { return "1", nil })
	killFakeBox(t, a, done, "agent-issue-deferred")
	assertExists(t, flatSnapshotPath(dirB), false)
	if a.generationLock == nil || !exclusiveLockBlocked(t, dirB) {
		t.Error("swapped generation not held by Run once its flat snapshot was retired")
	}
	if exclusiveLockBlocked(t, dirA) {
		t.Error("baked generation held after Run, want only the swapped one")
	}
	assertReclaim(t, pwd, dirB, "swapped generation", true)
	assertReclaim(t, pwd, dirA, "baked generation", false)
}
