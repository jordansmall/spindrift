package lockeddir

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/flock"
)

const testPrefix = "run-"

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// seedDir makes the on-disk shape a crashed launcher leaves behind: the dir
// holding a file, with its lock file beside it when withLock is set.
func seedDir(t *testing.T, root, name string, withLock bool) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "payload"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if withLock {
		if err := os.WriteFile(LockPath(dir), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// setRaceWindowHook installs hook for the test's life.
func setRaceWindowHook(t *testing.T, hook func(lockPath string)) {
	t.Helper()
	orig := raceWindowHook
	t.Cleanup(func() { raceWindowHook = orig })
	raceWindowHook = hook
}

func TestCreate_RetriesWhenLockUnlinkedBeforeFlock(t *testing.T) {
	root := t.TempDir()
	calls := 0
	setRaceWindowHook(t, func(lockPath string) {
		if calls++; calls == 1 {
			if err := os.Remove(lockPath); err != nil {
				t.Error(err)
			}
		}
	})
	f, dir, err := Create(root, testPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if calls != 2 {
		t.Errorf("hook calls = %d, want 2 (one retry)", calls)
	}
	if !flock.FDMatchesPath(f, LockPath(dir)) {
		t.Fatalf("held fd does not name %s%s", dir, lockSuffix)
	}
	probe, err := os.Open(LockPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := flock.TryExclusive(probe); !errors.Is(err, flock.ErrHeld) {
		t.Errorf("fresh fd on the returned lock: err = %v, want ErrHeld", err)
	}
}

func TestCreate_RetriesWhenSweeperHoldsLock(t *testing.T) {
	root := t.TempDir()
	var heldPath string
	setRaceWindowHook(t, func(lockPath string) {
		if heldPath != "" {
			return
		}
		heldPath = lockPath
		sweeper, err := os.Open(lockPath)
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { _ = sweeper.Close() })
		if err := flock.TryExclusive(sweeper); err != nil {
			t.Error(err)
		}
	})
	f, dir, err := Create(root, testPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := LockPath(dir); got == heldPath {
		t.Errorf("returned the lock %s a sweeper holds", got)
	}
	if !pathExists(heldPath) {
		t.Errorf("sweeper's lock %s removed; it is left for the sweeper", heldPath)
	}
}

func TestCreate_RetriesWhenLegacyDirTakesTheName(t *testing.T) {
	root := t.TempDir()
	var legacy string
	setRaceWindowHook(t, func(lockPath string) {
		if legacy != "" {
			return
		}
		legacy = dirOf(lockPath)
		if err := os.Mkdir(legacy, 0o700); err != nil {
			t.Error(err)
		}
	})
	f, dir, err := Create(root, testPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if dir == legacy {
		t.Errorf("returned the pre-existing dir %s", legacy)
	}
	if !pathExists(legacy) {
		t.Errorf("pre-existing dir %s removed", legacy)
	}
	if pathExists(LockPath(legacy)) {
		t.Errorf("lock %s left beside the pre-existing dir", LockPath(legacy))
	}
}

func TestCreate_GivesUpAfterMaxAttempts(t *testing.T) {
	root := t.TempDir()
	setRaceWindowHook(t, func(lockPath string) {
		if err := os.Remove(lockPath); err != nil {
			t.Error(err)
		}
	})
	f, _, err := Create(root, testPrefix)
	if err == nil {
		_ = f.Close()
		t.Fatal("err = nil, want attempts exhausted")
	}
	if want := fmt.Sprintf("%d attempts", maxLockAttempts); !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to mention %q", err, want)
	}
	if want := "create run lock in "; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to mention %q", err, want)
	}
	entries, rerr := os.ReadDir(root)
	if rerr != nil || len(entries) != 0 {
		t.Errorf("root = %v, %v; want empty", entries, rerr)
	}
}

func TestSweep_KeepsRunWhoseLockWasReplaced(t *testing.T) {
	root := t.TempDir()
	run := seedDir(t, root, "run-raced", true)
	setRaceWindowHook(t, func(lockPath string) {
		if err := os.Remove(lockPath); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	Sweep(root, testPrefix, "scratch dir", io.Discard)
	if !pathExists(filepath.Join(run, "payload")) || !pathExists(LockPath(run)) {
		t.Errorf("run %s swept although its lock file was replaced", run)
	}
}

func TestSweep_RemovesOrphanKeepsOtherPrefixes(t *testing.T) {
	root := t.TempDir()
	orphan := seedDir(t, root, "run-orphan", true)
	other := seedDir(t, root, "pass-orphan", true)
	Sweep(root, testPrefix, "scratch dir", io.Discard)
	if pathExists(orphan) || pathExists(LockPath(orphan)) {
		t.Errorf("orphan %s (or its lock) survives the sweep", orphan)
	}
	if !pathExists(other) || !pathExists(LockPath(other)) {
		t.Errorf("%s with another prefix was swept", other)
	}
}

func TestSweep_KeepsDirLockedByAnotherFD(t *testing.T) {
	root := t.TempDir()
	live := seedDir(t, root, "run-live", true)
	f, err := os.Open(LockPath(live))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := flock.TryExclusive(f); err != nil {
		t.Fatal(err)
	}
	Sweep(root, testPrefix, "scratch dir", io.Discard)
	if !pathExists(live) || !pathExists(LockPath(live)) {
		t.Errorf("dir %s with a held lock was swept", live)
	}
}

func TestSweep_UnremovableDirOnlyWarns(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	stuck := seedDir(t, root, "run-stuck", true)
	gone := seedDir(t, root, "run-gone", true)
	if err := os.Chmod(stuck, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) })

	var stderr strings.Builder
	Sweep(root, testPrefix, "scratch dir", &stderr)
	if !strings.Contains(stderr.String(), stuck) {
		t.Errorf("stderr %q does not name %s", stderr.String(), stuck)
	}
	if pathExists(gone) || pathExists(LockPath(gone)) {
		t.Errorf("stale dir %s survives; one unremovable dir must not stop the sweep", gone)
	}
}

func TestSweep_LegacyDirKeptWithNamedNote(t *testing.T) {
	root := t.TempDir()
	legacy := seedDir(t, root, "run-legacy", false)
	var stderr strings.Builder
	Sweep(root, testPrefix, "scratch dir", &stderr)
	if !pathExists(legacy) {
		t.Errorf("legacy dir %s without a lock was removed", legacy)
	}
	if want := "note: skipped scratch dir with no lock file"; !strings.Contains(stderr.String(), want) || !strings.Contains(stderr.String(), legacy) {
		t.Errorf("stderr %q lacks %q naming %s", stderr.String(), want, legacy)
	}
}

func TestCreate_ThenReleaseRemovesDirAndLock(t *testing.T) {
	root := t.TempDir()
	f, dir, err := Create(root, testPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(dir), testPrefix) {
		t.Errorf("dir %s lacks prefix %q", dir, testPrefix)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("dir stat = %v, %v; want 0700", fi, err)
	}
	Release(f, dir)
	if pathExists(dir) || pathExists(LockPath(dir)) {
		t.Errorf("%s or its lock survives Release", dir)
	}
}
