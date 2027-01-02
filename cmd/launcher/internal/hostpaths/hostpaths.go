// Package hostpaths holds the host-side `<pwd>/.spindrift` layout. It is a
// leaf so the daemon can compute outbox and log paths without importing
// internal/dispatch's heavy graph; dispatch re-exports these.
package hostpaths

import "path/filepath"

// OutboxRoot is the directory holding every Dispatch key's outbox.
func OutboxRoot(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "outbox")
}

// OutboxDir is key's writable outbox directory.
func OutboxDir(pwd, key string) string {
	return filepath.Join(OutboxRoot(pwd), key)
}

// MirrorRoot is the directory holding each Pass's host-fetched pass-* mirror
// and the pass-*.lock beside it.
func MirrorRoot(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "mirror")
}

// ScratchMirrorRoot is the .spindrift root itself, where the mirror-* scratch
// mirrors sit.
func ScratchMirrorRoot(pwd string) string {
	return filepath.Join(pwd, ".spindrift")
}

// CredentialRoot is the directory holding each launcher process's credential
// dir, the host side of the Box's /credentials mount.
func CredentialRoot(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "credentials")
}

// LogDir is the host-side log directory.
func LogDir(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "logs")
}

// LateMergeSweepLock is the lock-and-stamp file throttling the late-merge
// sweep. It sits beside, not inside, the log directory so log quarantine and
// rotation never touch it.
func LateMergeSweepLock(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "late-merge-sweep.lock")
}

// LateMergeSweepSuccess holds the RFC3339 time of the last late-merge sweep
// that ran to completion. Unlike LateMergeSweepLock's claim-time stamp, a
// failed or rate-limited sweep never advances it.
func LateMergeSweepSuccess(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "late-merge-sweep.success")
}

// RootOfLogDir is the inverse of LogDir: the pwd whose LogDir is dir, with ok
// false when dir is no root's log directory.
func RootOfLogDir(dir string) (root string, ok bool) {
	dir = filepath.Clean(dir)
	root = filepath.Dir(filepath.Dir(dir))
	return root, LogDir(root) == dir
}

// DispatchRecordsDB is the host-side SQLite store of Dispatch Records.
func DispatchRecordsDB(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "dispatch-records.db")
}
