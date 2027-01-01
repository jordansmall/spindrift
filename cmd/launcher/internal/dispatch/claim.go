package dispatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/flock"
)

// ErrIssueClaimed reports that another Dispatch, in this process or another
// sharing the working dir, already holds the issue's claim (issue #3885).
var ErrIssueClaimed = errors.New("dispatch: issue already claimed by another process")

// issueClaimPath never matches AllAttemptLogPaths' names, so quarantine cannot
// rename it out from under its holder.
func issueClaimPath(pwd, number string) string {
	return filepath.Join(HostLogDirFor(pwd), "issue-"+number+".lock")
}

// ClaimIssue takes a non-blocking advisory flock on number's claim file under
// pwd, returning ErrIssueClaimed if another holder has it. The kernel drops
// the flock when the fd closes, so a crashed launcher leaves no stale claim.
// Go opens the file O_CLOEXEC, so a podman/bwrap child never inherits the fd
// and cannot hold the claim past this process's life.
func ClaimIssue(pwd, number string) (release func(), err error) {
	dir := HostLogDirFor(pwd)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir claim dir %s: %w", dir, err)
	}

	path := issueClaimPath(pwd, number)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open claim file %s: %w", path, err)
	}

	if err := flock.TryExclusive(file); err != nil {
		_ = file.Close()
		if errors.Is(err, flock.ErrHeld) {
			return nil, ErrIssueClaimed
		}
		return nil, fmt.Errorf("flock claim file %s: %w", path, err)
	}

	// Left in place on release, as checkoutLockFileName is
	// (internal/daemon/lock.go): closing the fd is what drops the lock.
	return func() { _ = file.Close() }, nil
}

// IssueLockHeld reports whether a live run holds number's claim, by taking the
// lock and dropping it at once. It writes no marker, so a free lock reads as
// free even when a dead launcher left its marker behind.
func IssueLockHeld(pwd, number string) (bool, error) {
	release, err := ClaimIssue(pwd, number)
	if errors.Is(err, ErrIssueClaimed) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	release()
	return false, nil
}

// issueClaimMarkerPath sits beside the lock and, like it, never matches
// AllAttemptLogPaths' names. A marker with a free lock means the launcher
// holding the claim died before settling.
func issueClaimMarkerPath(pwd, number string) string {
	return filepath.Join(HostLogDirFor(pwd), "issue-"+number+".claim")
}

// ClaimMarkerPresent reports whether a claim marker exists for number. The
// marker path is keyed by number alone, so any kind's marker counts.
func ClaimMarkerPresent(pwd, number string) (bool, error) {
	_, err := os.Stat(issueClaimMarkerPath(pwd, number))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat claim marker: %w", err)
	}
	return true, nil
}

// ClaimMarkerTime reads the claim time stamped into number's marker. A marker
// without one reads as the zero time.
func ClaimMarkerTime(pwd, number string) (time.Time, error) {
	b, err := os.ReadFile(issueClaimMarkerPath(pwd, number))
	if err != nil {
		return time.Time{}, fmt.Errorf("read claim marker: %w", err)
	}
	var m claimMarker
	if err := json.Unmarshal(b, &m); err != nil {
		return time.Time{}, fmt.Errorf("parse claim marker: %w", err)
	}
	if m.ClaimTime == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, m.ClaimTime)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse claim time %q: %w", m.ClaimTime, err)
	}
	return t, nil
}

type claimMarker struct {
	Kind      string `json:"kind"`
	RecordID  string `json:"record_id"`
	ClaimTime string `json:"claim_time"`
}

// Claim is a held per-issue lock plus the marker written under it.
type Claim struct {
	number      string
	recordID    string
	claimTime   time.Time
	markerPath  string
	releaseLock func()
	once        sync.Once
}

// Claim takes number's per-issue lock and, holding it, stamps the claim time
// and Record ID and writes the claim marker. It returns ErrIssueClaimed,
// leaving the holder's marker untouched, when another holder has the lock.
func (f *Factory) Claim(number string) (*Claim, error) {
	releaseLock, err := ClaimIssue(f.pwd, number)
	if err != nil {
		return nil, err
	}
	now := f.clock.Now()
	c := &Claim{
		number:      number,
		recordID:    dispatchrecord.RecordID(f.cfg.kindName(), number, now),
		claimTime:   now,
		markerPath:  issueClaimMarkerPath(f.pwd, number),
		releaseLock: releaseLock,
	}
	m := claimMarker{Kind: f.cfg.kindName(), RecordID: c.recordID, ClaimTime: now.UTC().Format(time.RFC3339Nano)}
	if err := writeClaimMarker(c.markerPath, m); err != nil {
		releaseLock()
		return nil, err
	}
	return c, nil
}

// Release removes the marker and then drops the lock: the reverse order could
// leave a marker with a free lock, which reads as a dead launcher.
func (c *Claim) Release() {
	c.once.Do(func() {
		_ = os.Remove(c.markerPath)
		c.releaseLock()
	})
}

// writeClaimMarker renames a temp file into place so a reader never sees a
// half-written marker. The temp name matches no AllAttemptLogPaths pattern.
func writeClaimMarker(path string, m claimMarker) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create claim marker temp: %w", err)
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write claim marker %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("rename claim marker %s: %w", path, err)
	}
	return nil
}
