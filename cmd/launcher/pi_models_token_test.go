package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/flock"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/lockeddir"
)

func TestStartPiModelsToken_RefreshesFile(t *testing.T) {
	var calls atomic.Int32
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "mint-token" {
			t.Errorf("runner got %q, want mint-token", cmd)
		}
		return "token-" + strconv.Itoa(int(calls.Add(1))), nil
	}

	dir, release, err := startPiModelsToken(t.TempDir(), "initial", "mint-token", 10*time.Millisecond, time.Millisecond, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, piModelsTokenFile)
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "initial" {
		t.Fatalf("initial file = %q, %v; want %q (no second _CMD run)", got, err, "initial")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ = os.ReadFile(file)
		if strings.HasPrefix(string(got), "token-") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("file never refreshed; last %q", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
	release()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir %s survives release: %v", dir, err)
	}
	if _, err := os.Stat(lockeddir.LockPath(dir)); !os.IsNotExist(err) {
		t.Errorf("lock %s survives release: %v", lockeddir.LockPath(dir), err)
	}
}

// seedRun makes the on-disk shape a crashed launcher leaves behind: the run
// dir holding a token, with its lock file beside it when withLock is set.
func seedRun(t *testing.T, root, name string, withLock bool) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, piModelsTokenFile), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if withLock {
		if err := os.WriteFile(lockeddir.LockPath(dir), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func seedCredentialRoot(t *testing.T, pwd string) string {
	t.Helper()
	root := hostpaths.CredentialRoot(pwd)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestStartPiModelsToken_SweepsStaleRun(t *testing.T) {
	pwd := t.TempDir()
	stale := seedRun(t, seedCredentialRoot(t, pwd), "run-stale", true)

	_, release, err := startPiModelsToken(pwd, "tok", "", time.Hour, time.Minute, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if pathExists(stale) || pathExists(lockeddir.LockPath(stale)) {
		t.Errorf("stale run %s (or its lock) survives the sweep", stale)
	}
}

func TestStartPiModelsToken_KeepsLiveSiblingRun(t *testing.T) {
	pwd := t.TempDir()
	first, releaseFirst, err := startPiModelsToken(pwd, "tok", "", time.Hour, time.Minute, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseFirst()
	_, releaseSecond, err := startPiModelsToken(pwd, "tok", "", time.Hour, time.Minute, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseSecond()
	if !pathExists(filepath.Join(first, piModelsTokenFile)) || !pathExists(lockeddir.LockPath(first)) {
		t.Errorf("live sibling run %s was swept", first)
	}
}

func TestStartPiModelsToken_SweepKeepsRunLockedByAnotherFD(t *testing.T) {
	root := seedCredentialRoot(t, t.TempDir())
	live := seedRun(t, root, "run-live", true)
	f, err := os.Open(lockeddir.LockPath(live))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := flock.TryExclusive(f); err != nil {
		t.Fatal(err)
	}
	lockeddir.Sweep(root, runPrefix, "credentials dir", io.Discard)
	if !pathExists(live) || !pathExists(lockeddir.LockPath(live)) {
		t.Errorf("run %s with a held lock was swept", live)
	}
}

func TestStartPiModelsToken_SweepNotesLegacyDir(t *testing.T) {
	root := seedCredentialRoot(t, t.TempDir())
	legacy := seedRun(t, root, "run-legacy", false)
	var stderr strings.Builder
	lockeddir.Sweep(root, runPrefix, "credentials dir", &stderr)
	if !pathExists(legacy) {
		t.Errorf("legacy dir %s without a lock was removed", legacy)
	}
	if !strings.Contains(stderr.String(), legacy) {
		t.Errorf("stderr %q does not name %s", stderr.String(), legacy)
	}
}

func TestStartPiModelsToken_UnsetSweepsExistingRoot(t *testing.T) {
	pwd := t.TempDir()
	stale := seedRun(t, seedCredentialRoot(t, pwd), "run-stale", true)
	dir, release, err := startPiModelsToken(pwd, "", "", time.Hour, time.Minute, io.Discard)
	if err != nil || dir != "" {
		t.Fatalf("dir=%q err=%v, want empty", dir, err)
	}
	release()
	if pathExists(stale) || pathExists(lockeddir.LockPath(stale)) {
		t.Errorf("stale run %s survives an unset-value start", stale)
	}
}

func TestStartPiModelsToken_UnsetCreatesNothing(t *testing.T) {
	pwd := t.TempDir()
	dir, release, err := startPiModelsToken(pwd, "", "", time.Hour, time.Minute, io.Discard)
	if err != nil || dir != "" {
		t.Fatalf("dir=%q err=%v, want empty", dir, err)
	}
	release()
	if _, err := os.Stat(filepath.Join(pwd, ".spindrift")); !os.IsNotExist(err) {
		t.Errorf(".spindrift created: %v", err)
	}
}

// The PI_MODELS_TOKEN schema doc hand-copies the refresh and retry cadences.
func TestPiModelsTokenDocPinsCadences(t *testing.T) {
	var doc string
	for _, k := range inputdoc.SecretKnobs {
		if k.Env == "PI_MODELS_TOKEN" {
			doc = k.Doc
		}
	}
	if doc == "" {
		t.Fatal("PI_MODELS_TOKEN not found in inputdoc.SecretKnobs")
	}
	for _, d := range []time.Duration{piModelsTokenRefresh, piModelsTokenRetry} {
		want := fmt.Sprintf("every %d minutes", int(d.Minutes()))
		if !strings.Contains(doc, want) {
			t.Errorf("PI_MODELS_TOKEN doc lacks %q; update lib/env-schema.nix's PI_MODELS_TOKEN doc and docs/reference.md, then run `nix run .#regen`", want)
		}
	}
}

func TestStartPiModelsToken_UnremovableStaleDirOnlyWarns(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	pwd := t.TempDir()
	root := seedCredentialRoot(t, pwd)
	stuck := seedRun(t, root, "run-stuck", true)
	gone := seedRun(t, root, "run-gone", true)
	if err := os.Chmod(stuck, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) })

	var stderr strings.Builder
	dir, release, err := startPiModelsToken(pwd, "tok", "", time.Hour, time.Minute, &stderr)
	if err != nil || dir == "" {
		t.Fatalf("dir=%q err=%v, want a dir and no error", dir, err)
	}
	defer release()
	if !strings.Contains(stderr.String(), stuck) {
		t.Errorf("stderr %q does not name %s", stderr.String(), stuck)
	}
	if pathExists(gone) || pathExists(lockeddir.LockPath(gone)) {
		t.Errorf("stale run %s survives; one unremovable dir must not stop the sweep", gone)
	}
}
