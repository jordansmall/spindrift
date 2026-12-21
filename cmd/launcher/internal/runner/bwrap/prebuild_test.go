package bwrap

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
	"spindrift.dev/launcher/internal/testutil"
)

const (
	prebuildFakeRev = "0123456789abcdef0123456789abcdef01234567"
	prebuildShort   = "0123456"
	prebuildDrv     = "/nix/store/aaa-checks-inbox.drv"
)

// prebuildFake answers the pre-build's host commands: `git rev-parse` prints
// prebuildFakeRev, `nix path-info --derivation` prints prebuildDrv and
// `nix-store --query --references` prints refs. The pre-build `nix build`
// fails when failBuild is set.
func prebuildFake(failBuild bool, refs ...string) func(string, []string) *exec.Cmd {
	return func(name string, args []string) *exec.Cmd {
		switch {
		case name == "git" && slices.Contains(args, "rev-parse"):
			return exec.Command("printf", "%s\n", prebuildFakeRev)
		case name == "nix" && slices.Contains(args, "path-info"):
			return exec.Command("printf", "%s\n", prebuildDrv)
		case name == "nix-store":
			return exec.Command("printf", "%s\n", strings.Join(refs, "\n"))
		case failBuild && isPrebuildBuild(append([]string{name}, args...)):
			return exec.Command("sh", "-c", "echo boom >&2; exit 1")
		}
		return nil
	}
}

// isPrebuildBuild matches the pre-build's `nix build` by its `<drv>^*`
// installable on the pre-built derivation; the realise builds root other drvs.
func isPrebuildBuild(c []string) bool {
	return c[0] == "nix" && slices.Contains(c, "build") && slices.Contains(c, prebuildDrv+"^*")
}

// warnsAndSkipsPrebuild runs EnsureReady and fails unless it degrades: a nil
// error, a runner warning and no pre-build `nix build`. It returns the stdout.
func warnsAndSkipsPrebuild(t *testing.T, a *bwrapBuildAdapter, calls *[][]string) string {
	t.Helper()
	var err error
	out := runnertest.CaptureStdoutDuring(t, func() { err = a.EnsureReady() })
	if err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if !strings.Contains(out, "warning:") {
		t.Errorf("output %q lacks a warning", out)
	}
	if callIndex(*calls, isPrebuildBuild) >= 0 {
		t.Errorf("calls %v: pre-build ran, want it skipped", *calls)
	}
	return out
}

func hostCalls(calls [][]string) [][]string {
	var out [][]string
	for _, c := range calls {
		if c[0] == "git" || c[0] == "nix-store" || isPrebuildBuild(c) || slices.Contains(c, "path-info") {
			out = append(out, c)
		}
	}
	return out
}

func prebuildAdapter(t *testing.T, generation, revision string) (*bwrapBuildAdapter, string) {
	t.Helper()
	a, pwd := rootedAdapter(t, generation)
	testutil.GitRun(t, pwd, "init")
	a.hostPrebuild = "checks-inbox"
	a.revision = revision
	return a, pwd
}

func callIndex(calls [][]string, pred func([]string) bool) int {
	return slices.IndexFunc(calls, pred)
}

func TestBwrapBuildEnsureReady_HostPrebuildRootsDerivationAndInputsInOneBuild(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false, "/nix/store/bbb-check-a.drv", "/nix/store/ccc-src", "/nix/store/ddd-check-b.drv"))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}

	genDir := filepath.Join(pwd, ".spindrift", "nix-gcroots", "gen-a")
	want := [][]string{
		{"git", "-C", pwd, "rev-parse", "--verify", prebuildShort + "^{commit}"},
		{"nix", "path-info", "--derivation", "git+file://" + pwd + "?rev=" + prebuildFakeRev + "#checks-inbox"},
		{"nix-store", "--query", "--references", prebuildDrv},
		{"nix", "build", "--keep-going", "--out-link", filepath.Join(genDir, "prebuild"),
			prebuildDrv + "^*", "/nix/store/bbb-check-a.drv^*", "/nix/store/ddd-check-b.drv^*"},
	}
	if got := hostCalls(*calls); !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("pre-build calls = %v, want %v", got, want)
	}

	lastRoot := callIndex(*calls, func(c []string) bool { return slices.Contains(c, "/nix/store/fff-filter.bpf") })
	build := callIndex(*calls, isPrebuildBuild)
	snapshot := callIndex(*calls, func(c []string) bool { return c[0] == "sqlite3" })
	if lastRoot < 0 || snapshot < 0 || !(lastRoot < build && build < snapshot) {
		t.Errorf("order: root registration=%d pre-build=%d snapshot=%d, want root < pre-build < snapshot", lastRoot, build, snapshot)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildRunsUnderGenerationLock(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, _ := prebuildAdapter(t, "gen-a", prebuildShort)
	probed := assertOutLinkHoldsSnapshotLock(t, SnapshotLockPath(a.nixVarSnapshotDir))

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if !*probed || callIndex(*calls, isPrebuildBuild) < 0 {
		t.Fatalf("pre-build out-link call never probed the lock: probed=%v calls=%v", *probed, *calls)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildStripsDirtySuffixFromRevision(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort+"-dirty")

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	want := []string{"git", "-C", pwd, "rev-parse", "--verify", prebuildShort + "^{commit}"}
	if callIndex(*calls, func(c []string) bool { return slices.Equal(c, want) }) < 0 {
		t.Errorf("calls %v lack %v", *calls, want)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildUnusableRevisionWarnsAndRunsNothing(t *testing.T) {
	for _, rev := range []string{"unknown", "", "unknown-dirty", "-x"} {
		t.Run(rev, func(t *testing.T) {
			calls := stubExecWith(t, prebuildFake(false))
			a, _ := prebuildAdapter(t, "gen-a", rev)

			out := warnsAndSkipsPrebuild(t, a, calls)
			if !strings.Contains(out, "checks-inbox") {
				t.Errorf("output %q lacks a warning naming checks-inbox", out)
			}
			if got := hostCalls(*calls); got != nil {
				t.Errorf("host calls %v with revision %q, want none", got, rev)
			}
			if callIndex(*calls, func(c []string) bool { return c[0] == "sqlite3" }) < 0 {
				t.Errorf("calls %v: snapshot not published", *calls)
			}
		})
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildMarkerSkipsRepeatPrebuild(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	if err := a.EnsureReady(); err != nil {
		t.Fatalf("first EnsureReady() = %v, want nil", err)
	}
	marker := filepath.Join(pwd, ".spindrift", "nix-gcroots", "gen-a", "prebuild.rev")
	if got, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(got)) != prebuildFakeRev {
		t.Fatalf("marker = %q, %v; want %s", got, err, prebuildFakeRev)
	}

	*calls = nil
	var err error
	out := runnertest.CaptureStdoutDuring(t, func() { err = a.EnsureReady() })
	if err != nil {
		t.Fatalf("second EnsureReady() = %v, want nil", err)
	}
	if !strings.Contains(out, "already pre-built") {
		t.Errorf("output %q lacks the already-pre-built line", out)
	}
	for _, c := range *calls {
		if isPrebuildBuild(c) || c[0] == "nix-store" || slices.Contains(c, "path-info") {
			t.Errorf("call %v after the marker matched, want no pre-build", c)
		}
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildMarkerForOtherRevRebuilds(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	genDir := filepath.Join(pwd, ".spindrift", "nix-gcroots", "gen-a")
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genDir, "prebuild.rev"), []byte("deadbeef\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if callIndex(*calls, isPrebuildBuild) < 0 {
		t.Errorf("calls %v: no pre-build despite a marker for another rev", *calls)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildRebuildDropsLinksOfEarlierLargerBuild(t *testing.T) {
	stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	genDir := filepath.Join(pwd, ".spindrift", "nix-gcroots", "gen-a")
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(genDir, "prebuild-5")
	if err := os.Symlink("/nix/store/zzz-superseded", stale); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genDir, "prebuild.rev"), []byte("deadbeef\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Errorf("Lstat(%s) = %v, want the superseded link removed so its output is no longer rooted", stale, err)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildFailureWarnsLeavesNoMarkerAndStillSnapshots(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(true))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)

	var err error
	out := runnertest.CaptureStdoutDuring(t, func() { err = a.EnsureReady() })
	if err != nil {
		t.Fatalf("EnsureReady() = %v, want nil: a pre-build failure must degrade", err)
	}
	if !strings.Contains(out, "==> bwrap runner: warning:") || !strings.Contains(out, "checks-inbox") || !strings.Contains(out, "unrooted") {
		t.Errorf("output %q lacks a warning naming checks-inbox and the unrooted outputs", out)
	}
	if _, err := os.Stat(filepath.Join(pwd, ".spindrift", "nix-gcroots", "gen-a", "prebuild.rev")); !os.IsNotExist(err) {
		t.Errorf("marker stat = %v, want not-exist after a failed build", err)
	}
	if callIndex(*calls, func(c []string) bool { return c[0] == "sqlite3" }) < 0 {
		t.Errorf("calls %v: snapshot not published after a failed pre-build", *calls)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildRevParseFailureWarnsWithStderrAndSkipsBuild(t *testing.T) {
	for _, tc := range []struct{ name, sh, wantErr string }{
		{"git fails", "echo 'fatal: bad object' >&2; exit 128", "fatal: bad object"},
		{"empty stdout", "exit 0", "printed no revision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubExecWith(t, func(n string, args []string) *exec.Cmd {
				if n == "git" {
					return exec.Command("sh", "-c", tc.sh)
				}
				return nil
			})
			a, _ := prebuildAdapter(t, "gen-a", prebuildShort)

			out := warnsAndSkipsPrebuild(t, a, calls)
			if !strings.Contains(out, tc.wantErr) || strings.Contains(out, "<nil>") {
				t.Errorf("output %q lacks a warning with %q (and must not print <nil>)", out, tc.wantErr)
			}
		})
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildEvalFailureWarnsWithStderrAndSkipsBuild(t *testing.T) {
	calls := stubExecWith(t, func(n string, args []string) *exec.Cmd {
		if n == "git" {
			return exec.Command("printf", "%s\n", prebuildFakeRev)
		}
		if slices.Contains(args, "path-info") {
			return exec.Command("sh", "-c", "echo 'error: attribute missing' >&2; exit 1")
		}
		return nil
	})
	a, _ := prebuildAdapter(t, "gen-a", prebuildShort)

	out := warnsAndSkipsPrebuild(t, a, calls)
	if !strings.Contains(out, "error: attribute missing") {
		t.Errorf("output %q lacks nix's stderr", out)
	}
}

// An unscoped generation has no per-generation roots dir to reclaim, so the
// outputs are built unrooted rather than leaking a root forever.
func TestBwrapBuildEnsureReady_HostPrebuildUnscopedGenerationUsesNoLinkAndNoMarker(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "", prebuildShort)

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	want := []string{"nix", "build", "--keep-going", "--no-link", prebuildDrv + "^*"}
	if i := callIndex(*calls, isPrebuildBuild); i < 0 || !slices.Equal((*calls)[i], want) {
		t.Errorf("pre-build call = %v, want %v", *calls, want)
	}
	if _, err := os.Stat(filepath.Join(pwd, ".spindrift", "nix-gcroots")); !os.IsNotExist(err) {
		t.Errorf("roots dir stat = %v, want not-exist for an unscoped generation", err)
	}
}

// A plain directory has no revision to pin, so the pre-build is skipped before
// any git or nix call names it.
func TestBwrapBuildEnsureReady_HostPrebuildSkippedOutsideCheckout(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, _ := rootedAdapter(t, "gen-a")
	a.hostPrebuild = "checks-inbox"
	a.revision = prebuildShort

	out := warnsAndSkipsPrebuild(t, a, calls)

	if !strings.Contains(out, "not a git checkout") {
		t.Errorf("output %q does not say the working directory is not a git checkout", out)
	}
	if got := hostCalls(*calls); got != nil {
		t.Errorf("host calls %v outside a checkout, want none", got)
	}
}

// With no git the probe cannot tell a plain directory from a checkout, so the
// pre-build is skipped with a warning that says so rather than "not a checkout".
func TestBwrapBuildEnsureReady_HostPrebuildSkippedWhenGitMissing(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, _ := rootedAdapter(t, "gen-a")
	a.hostPrebuild = "checks-inbox"
	a.revision = prebuildShort
	pathWithoutGit(t)

	out := warnsAndSkipsPrebuild(t, a, calls)

	if !strings.Contains(out, "could not tell whether") {
		t.Errorf("output %q does not say git could not be consulted", out)
	}
}

func TestBwrapBuildEnsureReady_NoHostPrebuildKnobRunsNoPrebuild(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, _ := prebuildAdapter(t, "gen-a", prebuildShort)
	a.hostPrebuild = ""

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if got := hostCalls(*calls); got != nil {
		t.Errorf("host calls %v with the knob empty, want none", got)
	}
}

// Without nix in the Box there is no store DB for the pre-build to protect.
func TestBwrapBuildEnsureReady_NoNixConfigDrvRunsNoPrebuild(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, _ := prebuildAdapter(t, "gen-a", prebuildShort)
	a.nixConfigFileDrv, a.nixConfigFile = "", ""

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if got := hostCalls(*calls); got != nil {
		t.Errorf("host calls %v with nixInBox off, want none", got)
	}
}

func TestBwrapRunEnsureReady_WarmGenerationDoesNotPrebuild(t *testing.T) {
	runnertest.InstallImageBuildPipe(t)
	failExec(t)
	f := newReadyFixture(t)
	f.a.prepare.hostPrebuild = "checks-inbox"
	seedSnapshot(t, f.dbPath, "snapshot")

	if err := f.a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady: %v", err)
	}
}

func TestStrategyConstructors_ReadHostPrebuildKnobAndRevision(t *testing.T) {
	l := runnertest.Lookup(map[string]string{BwrapHostPrebuildEnv: "checks-inbox"})
	cfg := runner.Config{Revision: prebuildShort}
	r, err := Strategy.NewBuild(cfg, inputdoc.Artifacts{}, l, "/pwd")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.(*bwrapBuildAdapter); got.hostPrebuild != "checks-inbox" || got.pwd != "/pwd" || got.revision != prebuildShort {
		t.Errorf("NewBuild adapter hostPrebuild=%q pwd=%q revision=%q, want checks-inbox, /pwd, %s", got.hostPrebuild, got.pwd, got.revision, prebuildShort)
	}
	r, err = Strategy.New(cfg, inputdoc.Artifacts{}, l, "/pwd")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.(*bwrapAdapter).prepare; got.hostPrebuild != "checks-inbox" || got.revision != prebuildShort {
		t.Errorf("New prepare hostPrebuild=%q revision=%q, want checks-inbox and %s", got.hostPrebuild, got.revision, prebuildShort)
	}
}

func holdHostPrebuildLock(t *testing.T, pwd string, how int) *os.File {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(HostPrebuildLockPath(pwd)), 0o755); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(HostPrebuildLockPath(pwd), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lf.Close() })
	if err := syscall.Flock(int(lf.Fd()), how|syscall.LOCK_NB); err != nil {
		t.Fatalf("flock: %v", err)
	}
	return lf
}

func TestBwrapBuildEnsureReady_HostPrebuildSkippedWhileABoxHoldsTheLock(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	holdHostPrebuildLock(t, pwd, syscall.LOCK_SH)

	var err error
	out := runnertest.CaptureStdoutDuring(t, func() { err = a.EnsureReady() })
	if err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if !strings.Contains(out, "skipping the pre-build") {
		t.Errorf("output %q lacks the skip line", out)
	}
	if got := hostCalls(*calls); len(got) != 1 || got[0][0] != "git" {
		t.Errorf("pre-build calls %v while a Box held the lock, want only the rev lookup", got)
	}
	if callIndex(*calls, func(c []string) bool { return c[0] == "sqlite3" }) < 0 {
		t.Errorf("calls %v: snapshot not published", *calls)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildHoldsExclusiveLockDuringBuildAndReleasesAfter(t *testing.T) {
	stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	var probed bool
	inner := execCommand
	execCommand = func(name string, args ...string) *exec.Cmd {
		if isPrebuildBuild(append([]string{name}, args...)) || slices.Contains(args, "path-info") {
			probed = true
			lf, err := os.OpenFile(HostPrebuildLockPath(pwd), os.O_RDWR, 0o644)
			if err != nil {
				t.Errorf("lock file absent during %v: %v", args, err)
			} else {
				defer lf.Close()
				if syscall.Flock(int(lf.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == nil {
					t.Errorf("shared probe succeeded during nix %v: pre-build lock not held exclusively", args)
				}
			}
		}
		return inner(name, args...)
	}

	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if !probed {
		t.Fatal("no nix call probed the lock")
	}
	holdHostPrebuildLock(t, pwd, syscall.LOCK_EX)
}

func TestBwrapBuildEnsureReady_HostPrebuildMarkerHitTakesNoLock(t *testing.T) {
	stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	genDir := filepath.Join(pwd, ".spindrift", "nix-gcroots", "gen-a")
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genDir, "prebuild.rev"), []byte(prebuildFakeRev+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady() = %v, want nil", err)
	}
	if _, err := os.Stat(HostPrebuildLockPath(pwd)); !os.IsNotExist(err) {
		t.Errorf("lock file stat err = %v, want not-exist: a marker hit needs no lock", err)
	}
}

func TestBwrapBuildEnsureReady_HostPrebuildLockOpenFailureSkipsWithWarning(t *testing.T) {
	calls := stubExecWith(t, prebuildFake(false))
	a, pwd := prebuildAdapter(t, "gen-a", prebuildShort)
	if err := os.MkdirAll(HostPrebuildLockPath(pwd), 0o755); err != nil {
		t.Fatal(err)
	}

	out := warnsAndSkipsPrebuild(t, a, calls)
	if !strings.Contains(out, "warning: could not pre-build") {
		t.Errorf("output %q lacks the pre-build warning", out)
	}
}

func runLockAdapter(t *testing.T, nixConfigFile string) (*bwrapAdapter, string) {
	t.Helper()
	pwd := t.TempDir()
	snapshotDir := NixVarSnapshotDir(pwd, "gen-a")
	seedSnapshot(t, snapshotDBPath(snapshotVersionDir(snapshotDir, testHostVersion)), "snapshot")
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(string, ...string) *exec.Cmd { return exec.Command("sleep", "5") }
	return &bwrapAdapter{
		prepare:            bwrapBuildAdapter{pwd: pwd},
		agentFiles:         "/fake/agent",
		agentEnv:           "/fake/env",
		bakedPrefetch:      "echo ok",
		nixConfigFile:      nixConfigFile,
		nixVarSnapshotDir:  snapshotDir,
		nixVarSnapshotRoot: NixVarSnapshotRoot(pwd),
		generation:         "gen-a",
	}, pwd
}

func waitTracked(t *testing.T, a *bwrapAdapter, name string, want bool, within time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if a.tracked(name) == want {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// waitLaunched blocks until Run tracks name's process. A Run that returns first
// fails with its own error; the deadline is only a hang guard, so a loaded CI
// runner slow to reach handOff does not read as a refused launch.
func waitLaunched(t *testing.T, a *bwrapAdapter, name string, done <-chan error) {
	t.Helper()
	deadline := time.After(30 * time.Second)
	for !a.tracked(name) {
		select {
		case err := <-done:
			t.Fatalf("Run(%s) returned %v before launching", name, err)
		case <-deadline:
			t.Fatalf("Run never launched %s", name)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// waitProvisioning blocks until a Run has entered beginProvisioning for name.
func waitProvisioning(t *testing.T, a *bwrapAdapter, name string, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		a.mu.Lock()
		p := a.provisioning[name]
		a.mu.Unlock()
		if p != nil {
			return
		}
	}
	t.Fatalf("Run never began provisioning %s", name)
}

func TestBwrapRun_HoldsSharedHostPrebuildLockForTheBoxLife(t *testing.T) {
	a, pwd := runLockAdapter(t, "/fake/nix.conf")
	done := make(chan error, 1)
	go func() { done <- a.Run(runner.Box{Name: "agent-issue-1", Env: map[string]string{}}) }()
	waitLaunched(t, a, "agent-issue-1", done)

	lf, err := os.OpenFile(HostPrebuildLockPath(pwd), os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("lock file: %v", err)
	}
	defer lf.Close()
	if syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		t.Error("exclusive probe succeeded while the Box ran: the pre-build lock was not held shared")
	}
	if err := a.Kill("agent-issue-1"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	<-done
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("exclusive probe after Run returned = %v, want released", err)
	}
}

// The host DB version probe is ensureRunSnapshot's first act, so its call count
// shows whether Run got past the pre-build lock.
func TestBwrapRun_WaitsForARunningHostPrebuildBeforeLaunching(t *testing.T) {
	a, pwd := runLockAdapter(t, "/fake/nix.conf")
	var probes atomic.Int32
	stubHostVersion(t, func() (string, error) {
		probes.Add(1)
		return testHostVersion, nil
	})
	pre := holdHostPrebuildLock(t, pwd, syscall.LOCK_EX)
	done := make(chan error, 1)
	go func() { done <- a.Run(runner.Box{Name: "agent-issue-2", Env: map[string]string{}}) }()

	if waitTracked(t, a, "agent-issue-2", true, 300*time.Millisecond) {
		t.Fatal("Run launched while a pre-build held the lock exclusively")
	}
	if n := probes.Load(); n != 0 {
		t.Fatalf("host DB version resolved %d times while a pre-build held the lock: the lock must precede ensureRunSnapshot", n)
	}
	if err := syscall.Flock(int(pre.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	waitLaunched(t, a, "agent-issue-2", done)
	if probes.Load() == 0 {
		t.Error("host DB version never resolved after the pre-build released the lock")
	}
	if err := a.Kill("agent-issue-2"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	<-done
}

// Kill of a Box still waiting on the pre-build lock must end the wait: the
// lock stays held, so only the cancel can unblock Run.
func TestBwrapRun_KillWhileWaitingOnHostPrebuildReturnsErrKilled(t *testing.T) {
	a, pwd := runLockAdapter(t, "/fake/nix.conf")
	root := stubCgroupSeams(t, func() (string, error) { return "", nil }, nil)
	a.pidsLimit = "256"
	pre := holdHostPrebuildLock(t, pwd, syscall.LOCK_EX)
	const name = "agent-issue-8021"
	done := make(chan error, 1)
	go func() { done <- a.Run(runner.Box{Name: name, Env: map[string]string{}}) }()

	cgroupDir := filepath.Join(root, "spindrift-"+name)
	waitProvisioning(t, a, name, 2*time.Second)
	if err := a.Kill(name); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, runner.ErrKilled) {
			t.Fatalf("Run = %v, want runner.ErrKilled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run still blocked on the pre-build lock after Kill")
	}
	if err := a.Kill(name); err != nil {
		t.Fatalf("second Kill: %v", err)
	}

	if a.tracked(name) {
		t.Error("a cancelled Run left a tracked process")
	}
	if _, err := os.Stat(cgroupDir); !os.IsNotExist(err) {
		t.Errorf("cgroup dir stat err = %v, want removed", err)
	}
	a.mu.Lock()
	_, leaked := a.provisioning[name]
	a.mu.Unlock()
	if leaked {
		t.Error("provisioning entry survived the cancelled Run")
	}
	if err := syscall.Flock(int(pre.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(HostPrebuildLockPath(pwd), os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("exclusive probe after the cancelled Run = %v, want no shared lock left held", err)
	}
}

// The cancel dies with the provisioning it interrupted, so a relaunch under the
// same name is not pre-cancelled.
func TestBwrapRun_RunAfterACancelledRunLaunches(t *testing.T) {
	a, pwd := runLockAdapter(t, "/fake/nix.conf")
	pre := holdHostPrebuildLock(t, pwd, syscall.LOCK_EX)
	const name = "agent-issue-8021b"
	done := make(chan error, 1)
	go func() { done <- a.Run(runner.Box{Name: name, Env: map[string]string{}}) }()
	waitProvisioning(t, a, name, 2*time.Second)
	if err := a.Kill(name); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, runner.ErrKilled) {
			t.Fatalf("first Run = %v, want runner.ErrKilled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first Run still blocked on the pre-build lock after Kill")
	}
	if err := syscall.Flock(int(pre.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}

	go func() { done <- a.Run(runner.Box{Name: name, Env: map[string]string{}}) }()
	waitLaunched(t, a, name, done)
	if err := a.Kill(name); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	<-done
}

func TestBwrapRun_NixConfigEmptyTakesNoHostPrebuildLock(t *testing.T) {
	a, pwd := runLockAdapter(t, "")
	done := make(chan error, 1)
	go func() { done <- a.Run(runner.Box{Name: "agent-issue-3", Env: map[string]string{}}) }()
	waitLaunched(t, a, "agent-issue-3", done)
	if _, err := os.Stat(HostPrebuildLockPath(pwd)); !os.IsNotExist(err) {
		t.Errorf("lock file stat err = %v, want not-exist with nix out of the Box", err)
	}
	if err := a.Kill("agent-issue-3"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	<-done
}

// A Kill after the lock is taken but before handOff finds neither a tracked
// process nor a waiter on the cancel, so handOff itself must honour it.
func TestBwrapRun_KillBetweenLockAndHandOffReturnsErrKilled(t *testing.T) {
	a, pwd := runLockAdapter(t, "/fake/nix.conf")
	root := stubCgroupSeams(t, func() (string, error) { return "", nil }, nil)
	a.pidsLimit = "256"
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(closeRelease) // a t.Fatalf below must not strand Run in the stubbed probe
	stubHostVersion(t, func() (string, error) {
		close(entered)
		<-release
		return testHostVersion, nil
	})
	const name = "agent-issue-8021-handoff"
	done := make(chan error, 1)
	go func() { done <- a.Run(runner.Box{Name: name, Env: map[string]string{}}) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Run never reached the host DB version probe")
	}
	if err := a.Kill(name); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	closeRelease()
	select {
	case err := <-done:
		if !errors.Is(err, runner.ErrKilled) {
			t.Fatalf("Run = %v, want runner.ErrKilled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept running a Box killed before its handOff")
	}
	if a.tracked(name) {
		t.Error("a killed Run left a tracked process")
	}
	if _, err := os.Stat(filepath.Join(root, "spindrift-"+name)); !os.IsNotExist(err) {
		t.Errorf("cgroup dir stat err = %v, want removed", err)
	}
	a.mu.Lock()
	_, leaked := a.provisioning[name]
	a.mu.Unlock()
	if leaked {
		t.Error("provisioning entry survived the killed Run")
	}
	lf, err := os.OpenFile(HostPrebuildLockPath(pwd), os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("lock file: %v", err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("exclusive probe after Run returned = %v, want released", err)
	}
}

// pathWithoutGit points PATH at a directory holding only the coreutils the
// exec fakes shell out to, so git alone is unresolvable.
func pathWithoutGit(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, tool := range []string{"true", "printf", "sh"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}
