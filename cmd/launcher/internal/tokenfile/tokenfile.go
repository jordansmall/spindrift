// Package tokenfile keeps a short-lived secret current in a file the Box
// reads per request, so a long-running session never sends an expired token.
package tokenfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"spindrift.dev/launcher/internal/secretcmd"
)

// Options configures Start.
type Options struct {
	Dir   string // directory the Box mounts; must already exist
	Name  string // file name inside Dir
	Value string // already-resolved initial secret
	Env   string // knob name, passed to secretcmd.Resolve
	Cmd   string // refresh command; empty means write Value once
	Run   func(string) (string, error)
	Every time.Duration
	Retry time.Duration // wait after a failed refresh, in place of Every
	// OnRefreshError receives each failed refresh (the last value is kept).
	// Required when Cmd is set; the error must stay free of secret values.
	OnRefreshError func(error)
}

// Start writes o.Value (already resolved: running Cmd here would mint a second
// credential) to o.Dir/o.Name and refreshes it with o.Cmd. stop never waits for
// a hung command, and nothing is written once it returns. The file is 0644 for
// rootless podman's remapped uid, and is replaced by same-dir rename.
func Start(o Options) (stop func(), err error) {
	if o.Cmd != "" && o.OnRefreshError == nil {
		return nil, errors.New("tokenfile: Cmd needs OnRefreshError")
	}
	if o.Cmd != "" && o.Every <= 0 {
		return nil, errors.New("tokenfile: Cmd needs a positive Every")
	}
	if o.Cmd != "" && (o.Retry <= 0 || o.Retry >= o.Every) {
		return nil, errors.New("tokenfile: Cmd needs a positive Retry shorter than Every")
	}
	path := filepath.Join(o.Dir, o.Name)
	if err := write(o.Dir, path, o.Value); err != nil {
		return nil, err
	}
	if o.Cmd == "" {
		return func() {}, nil
	}
	var (
		mu     sync.Mutex // guards closed; done is closed only while mu is held
		closed bool
		done   = make(chan struct{})
	)
	// commit runs fn only while the refresher is still live.
	commit := func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			fn()
		}
	}
	go func() {
		t := time.NewTimer(o.Every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				// A fire can win the select against a closed done; don't mint
				// a token after stop.
				select {
				case <-done:
					return
				default:
				}
				v, err := secretcmd.Resolve(o.Env, o.Cmd, o.Run)
				commit(func() {
					if err == nil {
						err = write(o.Dir, path, v)
					}
					if err != nil {
						o.OnRefreshError(err)
					}
				})
				// After stop, commit skips fn, so err may be nil; the loop exits
				// at the next select either way.
				if err != nil {
					t.Reset(o.Retry)
				} else {
					t.Reset(o.Every)
				}
			}
		}
	}()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			closed = true
			close(done)
		}
	}, nil
}

func write(dir, path, value string) error {
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.WriteString(value)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
