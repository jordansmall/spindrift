package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/flock"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/tokenfile"
)

// piModelsTokenRefresh is how often a `_CMD`-sourced PI_MODELS_TOKEN is
// re-resolved: the token lives 60 minutes, same reasoning as
// connectorCredentialRefresh.
const piModelsTokenRefresh = 30 * time.Minute

// piModelsTokenRetry is the wait after a failed refresh and the floor between
// successive failed attempts (fixed, no backoff): a failure at minute 30
// retries at about 35, 40, ... 55 (each wait runs from the end of the previous
// attempt), so the last attempt still lands before a 60-minute token expires.
const piModelsTokenRetry = 5 * time.Minute

// piModelsTokenFile is the file name inside the mounted credentials dir.
const piModelsTokenFile = "pi-models-token"

// startPiModelsToken keeps value (PI_MODELS_TOKEN, refreshed by cmd when set)
// current in a per-process dir under pwd's .spindrift/credentials, which every
// Box mounts at /credentials. With no value it creates nothing and returns an
// empty dir. The returned release stops the refresher and removes the dir; it
// is always safe to call.
//
// The dir is per process so concurrent daemon children in one pwd do not
// collide. It is 0755 inside a 0700 root: rootless podman remaps the Box uid
// and needs o+rx, while the root keeps other host users out.
//
// A SIGKILLed launcher skips release and leaves its token on disk, so every
// start first sweeps stale run dirs. Each dir this launcher creates has a
// flock'd run-*.lock beside it (not inside: the dir is the Box's /credentials),
// held for the run's life; a held lock marks a live sibling whose dir must
// survive. A flock failure other than contention (e.g. ENOLCK on a filesystem
// without lock support) fails the launch when a token is set.
func startPiModelsToken(pwd, value, cmd string, every, retry time.Duration, stderr io.Writer) (dir string, release func(), err error) {
	const env = "PI_MODELS_TOKEN"
	root := hostpaths.CredentialRoot(pwd)
	if value == "" {
		sweepStaleRunDirs(root, stderr)
		return "", func() {}, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", nil, err
	}
	sweepStaleRunDirs(root, stderr)
	lock, dir, err := createLockedRunDir(root)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		_ = os.RemoveAll(dir)
		_ = os.Remove(runLockPath(dir))
		_ = lock.Close()
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		cleanup()
		return "", nil, err
	}
	stop, err := tokenfile.Start(tokenfile.Options{
		Dir:   dir,
		Name:  piModelsTokenFile,
		Value: value,
		Env:   env,
		Cmd:   cmd,
		Run:   secretCmdRunner,
		Every: every,
		Retry: retry,
		OnRefreshError: func(err error) {
			fmt.Fprintf(stderr, "warning: refreshing %s failed, keeping the last value: %v\n", env, err)
		},
	})
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, func() {
		stop()
		cleanup()
	}, nil
}

const runLockSuffix = ".lock"

func runLockPath(dir string) string { return dir + runLockSuffix }

func runDirOf(lockPath string) string { return strings.TrimSuffix(lockPath, runLockSuffix) }

// maxRunLockAttempts bounds the retries when a concurrent sweep unlinks the
// fresh lock before our flock, a sweeper briefly holds it (ErrHeld; the lock
// file is then left for that sweeper to remove), or a legacy lockless dir
// already holds the fresh name.
const maxRunLockAttempts = 3

// runLockRaceWindowHook runs between a lock file's open and its flock, in both
// createLockedRunDir and sweepRunIfStale, so a test can race the other side.
// No-op in production.
var runLockRaceWindowHook = func(lockPath string) {}

// createLockedRunDir creates root/run-XXXX.lock, flocks it, and only then
// creates the sibling dir, so a sweep never sees a dir whose owner holds no
// lock. The caller holds the returned fd for the life of the run.
func createLockedRunDir(root string) (*os.File, string, error) {
	for range maxRunLockAttempts {
		f, err := os.CreateTemp(root, "run-*"+runLockSuffix)
		if err != nil {
			return nil, "", err
		}
		path := f.Name()
		runLockRaceWindowHook(path)
		if err := flock.TryExclusive(f); err != nil {
			_ = f.Close()
			if errors.Is(err, flock.ErrHeld) {
				continue
			}
			_ = os.Remove(path)
			return nil, "", fmt.Errorf("lock %s: %w", path, err)
		}
		if !flock.FDMatchesPath(f, path) {
			_ = f.Close()
			continue
		}
		dir := runDirOf(path)
		if err := os.Mkdir(dir, 0o700); err != nil {
			_ = os.Remove(path)
			_ = f.Close()
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return nil, "", fmt.Errorf("create %s: %w", dir, err)
		}
		return f, dir, nil
	}
	return nil, "", fmt.Errorf("create run lock in %s: swept by a concurrent launcher across %d attempts", root, maxRunLockAttempts)
}

// sweepStaleRunDirs removes run dirs under root whose lock no process holds.
// mtime cannot date a dir (a literal token is written once, possibly long ago),
// so a dir with no lock file, from before locks existed, is noted and left.
// Failures warn and never fail the launch.
func sweepStaleRunDirs(root string, stderr io.Writer) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "warning: scanning %s for stale credentials dirs: %v\n", root, err)
		}
		return
	}
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		names[e.Name()] = true
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "run-") {
			continue
		}
		path := filepath.Join(root, name)
		switch {
		case strings.HasSuffix(name, runLockSuffix):
			if e.Type().IsRegular() {
				sweepRunIfStale(path, stderr)
			}
		case e.IsDir() && !names[runLockPath(name)]:
			fmt.Fprintf(stderr, "note: skipped credentials dir with no lock file (remove it by hand if orphaned): %s\n", path)
		}
	}
}

// sweepRunIfStale removes the run dir and then the lock file at lockPath when
// the lock is free and still names lockPath. A held lock (a live run) or a
// replaced file (a racing launcher's fresh lock) keeps the dir.
func sweepRunIfStale(lockPath string, stderr io.Writer) {
	f, err := os.Open(lockPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "warning: opening %s: %v\n", lockPath, err)
		}
		return
	}
	defer func() { _ = f.Close() }()
	runLockRaceWindowHook(lockPath)
	if err := flock.TryExclusive(f); err != nil {
		if !errors.Is(err, flock.ErrHeld) {
			fmt.Fprintf(stderr, "warning: locking %s: %v\n", lockPath, err)
		}
		return
	}
	if !flock.FDMatchesPath(f, lockPath) {
		return
	}
	dir := runDirOf(lockPath)
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(stderr, "warning: removing stale credentials dir %s: %v\n", dir, err)
		return
	}
	if err := os.Remove(lockPath); err != nil {
		fmt.Fprintf(stderr, "warning: removing %s: %v\n", lockPath, err)
	}
}
