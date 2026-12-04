// Package lockeddir creates and sweeps per-process dirs under a shared root
// that a SIGKILLed launcher would otherwise leak. Each dir root/<prefix>XXXX
// has a flock'd root/<prefix>XXXX.lock beside it (not inside: the dir may be
// a Box mount), held for the owner's life; a held lock marks a live owner
// whose dir must survive.
package lockeddir

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"spindrift.dev/launcher/internal/flock"
)

const lockSuffix = ".lock"

// LockPath is the lock file that guards dir.
func LockPath(dir string) string { return dir + lockSuffix }

func dirOf(lockPath string) string { return strings.TrimSuffix(lockPath, lockSuffix) }

// maxLockAttempts bounds the retries when a concurrent sweep unlinks the
// fresh lock before our flock, a sweeper briefly holds it (ErrHeld; the lock
// file is then left for that sweeper to remove), or a legacy lockless dir
// already holds the fresh name.
const maxLockAttempts = 3

// raceWindowHook runs between a lock file's open and its flock, in both
// Create and sweepIfStale, so a test can race the other side. No-op in
// production.
var raceWindowHook = func(lockPath string) {}

// Create creates root/<prefix>XXXX.lock, flocks it, and only then creates the
// sibling 0700 dir, so a sweep never sees a dir whose owner holds no lock. The
// caller holds the returned fd for the life of the dir and ends it with Release.
func Create(root, prefix string) (*os.File, string, error) {
	for range maxLockAttempts {
		f, err := os.CreateTemp(root, prefix+"*"+lockSuffix)
		if err != nil {
			return nil, "", err
		}
		path := f.Name()
		raceWindowHook(path)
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
		dir := dirOf(path)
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
	return nil, "", fmt.Errorf("create %s lock in %s: swept by a concurrent launcher across %d attempts", strings.TrimSuffix(prefix, "-"), root, maxLockAttempts)
}

// Release removes dir, then its lock file, then drops the lock. The lock is
// held until last so a sweep cannot race a half-removed dir.
func Release(lock *os.File, dir string) {
	_ = os.RemoveAll(dir)
	_ = os.Remove(LockPath(dir))
	_ = lock.Close()
}

// Sweep removes <prefix>* dirs under root whose lock no process holds. what
// names one such dir in messages (e.g. "credentials dir"). mtime cannot date a
// dir (a live owner may have made it long ago), so a dir with no lock file,
// from before locks existed, is noted and left. Failures warn and never fail
// the launch.
func Sweep(root, prefix, what string, stderr io.Writer) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "warning: scanning %s for stale %ss: %v\n", root, what, err)
		}
		return
	}
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		names[e.Name()] = true
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		path := filepath.Join(root, name)
		switch {
		case strings.HasSuffix(name, lockSuffix):
			if e.Type().IsRegular() {
				sweepIfStale(path, what, stderr)
			}
		case e.IsDir() && !names[LockPath(name)]:
			fmt.Fprintf(stderr, "note: skipped %s with no lock file (remove it by hand if orphaned): %s\n", what, path)
		}
	}
}

// sweepIfStale removes the dir and then the lock file at lockPath when the
// lock is free and still names lockPath. A held lock (a live owner) or a
// replaced file (a racing launcher's fresh lock) keeps the dir.
func sweepIfStale(lockPath, what string, stderr io.Writer) {
	f, err := os.Open(lockPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "warning: opening %s: %v\n", lockPath, err)
		}
		return
	}
	defer func() { _ = f.Close() }()
	raceWindowHook(lockPath)
	if err := flock.TryExclusive(f); err != nil {
		if !errors.Is(err, flock.ErrHeld) {
			fmt.Fprintf(stderr, "warning: locking %s: %v\n", lockPath, err)
		}
		return
	}
	if !flock.FDMatchesPath(f, lockPath) {
		return
	}
	dir := dirOf(lockPath)
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(stderr, "warning: removing stale %s %s: %v\n", what, dir, err)
		return
	}
	if err := os.Remove(lockPath); err != nil {
		fmt.Fprintf(stderr, "warning: removing %s: %v\n", lockPath, err)
	}
}
