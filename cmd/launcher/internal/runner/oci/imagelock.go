package oci

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// imageLockDir is a seam so tests redirect the lock off the shared temp dir.
var imageLockDir = os.TempDir

// imageLock is a held cross-process advisory lock on realizing one image tag
// on this host. It blocks rather than failing fast: a losing child waits out
// however long the winner's realize, load and re-tag take (issue #3632).
type imageLock struct {
	path string
	file *os.File
}

// imageLockFilePrefix and imageLockFileSuffix name the per-image lock file. It
// is never unlinked on Release, which would race a waiter holding an fd on the
// old inode.
const (
	imageLockFilePrefix = "spindrift-image-"
	imageLockFileSuffix = ".lock"
)

// imageLockPath returns the lock file for image on this host. It hashes image
// rather than sanitizing it: a reference carries "/" and ":" and can outrun the
// 255-byte filename limit.
func imageLockPath(image string) string {
	sum := sha256.Sum256([]byte(image))
	h := hex.EncodeToString(sum[:])[:16]
	return filepath.Join(imageLockDir(), imageLockFilePrefix+h+imageLockFileSuffix)
}

// flockRetry runs flock(2) with how, retrying the EINTR that Go's SIGURG
// goroutine preemption can raise. Any other error, EWOULDBLOCK included, is
// returned unchanged.
func flockRetry(fd, how int) error {
	for {
		err := syscall.Flock(fd, how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// acquireImageLock serializes concurrent Dispatch children that would each
// realize, load and re-tag the same absent image. It blocks without timeout;
// onWait, if non-nil, runs once before blocking.
func acquireImageLock(image string, onWait func()) (*imageLock, error) {
	path := imageLockPath(image)

	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open image lock file %s: %w", path, err)
	}

	fd := int(file.Fd())

	if err := flockRetry(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = file.Close()
			return nil, fmt.Errorf("probe image lock %s (lock file %s): %w", image, path, err)
		}
		if onWait != nil {
			onWait()
		}
		if err := flockRetry(fd, syscall.LOCK_EX); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("acquire image lock %s (lock file %s): %w", image, path, err)
		}
	}

	return &imageLock{path: path, file: file}, nil
}

// Release unlocks and closes the lock file. Call it exactly once; there is
// no finalizer. The file itself is left in place — see imageLockFilePrefix.
func (l *imageLock) Release() error {
	if err := flockRetry(int(l.file.Fd()), syscall.LOCK_UN); err != nil {
		_ = l.file.Close()
		return fmt.Errorf("unlock image lock file %s: %w", l.path, err)
	}
	return l.file.Close()
}
