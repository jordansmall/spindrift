package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/driverkit"
)

// failingFilter forwards the stream through its first newline, then fails
// closed like a guest filter that trapped: that error and every later one is
// the same, and nothing more reaches w. Cutting at a byte rather than a write
// keeps the test independent of how the pipe chunks the stream.
type failingFilter struct {
	w      io.Writer
	err    error
	failed bool
}

func (f *failingFilter) Write(p []byte) (int, error) {
	if f.failed {
		return 0, f.err
	}
	i := bytes.IndexByte(p, '\n')
	if i < 0 {
		return f.w.Write(p)
	}
	f.failed = true
	if n, err := f.w.Write(p[:i+1]); err != nil {
		return n, err
	}
	return i + 1, f.err
}

func (f *failingFilter) Flush() error {
	if f.failed {
		return f.err
	}
	return nil
}

// A primary Driver has no native filter to fall back on: a filter failure
// mid-Pass fails the Pass with the filter's own error, and the Pass log stops
// where the filter did.
func TestRunFailsThePassWhenAPrimaryDriversFilterFailsMidPass(t *testing.T) {
	filterErr := errors.Join(connectorhost.ErrCall, connectorhost.ErrTrap)
	drivers := driver.NewSet(filteringOpencode())
	drivers.UsePrimary("opencode", func() (driverkit.Strategy, error) {
		s, ok := drivers.NativeStrategy("opencode")
		if !ok {
			t.Fatal("the Set has no native opencode Strategy to wrap")
		}
		s.NewStreamFilter = func(w io.Writer) driverkit.StreamFilter { return &failingFilter{w: w, err: filterErr} }
		return s, nil
	})

	cfg := fixtureConfig(t, "opencode", "first\nsecond\n", "")
	cfg.drivers = drivers
	var out bytes.Buffer
	rc, err := run(cfg, &out)
	if !errors.Is(err, connectorhost.ErrCall) || !errors.Is(err, connectorhost.ErrTrap) {
		t.Fatalf("run = (%d, %v), want the filter's ErrCall and ErrTrap", rc, err)
	}
	log, rerr := os.ReadFile(cfg.logPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if got := string(log); got != "first\n" {
		t.Errorf("Pass log = %q, want only what the filter passed before it failed", got)
	}
	if strings.Contains(out.String(), "second") {
		t.Errorf("stdout = %q, want nothing after the failure", out.String())
	}
}

// passthroughFilter forwards every byte, so a filtering Driver's Pass log
// equals its stdout.
type passthroughFilter struct{ io.Writer }

func (passthroughFilter) Flush() error { return nil }

// filteringOpencode is fakeOpencode with a stream filter.
func filteringOpencode() driverkit.Strategy {
	s := fakeOpencode()
	s.NewStreamFilter = func(w io.Writer) driverkit.StreamFilter { return passthroughFilter{w} }
	return s
}
