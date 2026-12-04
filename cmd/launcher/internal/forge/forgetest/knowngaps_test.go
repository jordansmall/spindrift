package forgetest

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

type noGapsHarness struct{}

func (noGapsHarness) Tracker() forge.IssueTracker { return nil }
func (noGapsHarness) SeedIssue(forge.Issue)       {}
func (noGapsHarness) FailNativeDeps(string)       {}

type gapHarness struct {
	noGapsHarness
	gaps map[string]string
}

func (h gapHarness) KnownGaps() map[string]string { return h.gaps }

// recorder records what a guard reports; Fatalf exits the goroutine like
// FailNow, so run guards in their own goroutine.
type recorder struct {
	testing.TB
	fatals []string
}

func (r *recorder) Helper() {}
func (r *recorder) Fatalf(format string, args ...any) {
	r.fatals = append(r.fatals, fmt.Sprintf(format, args...))
	runtime.Goexit()
}

func TestKnownGapGuards(t *testing.T) {
	renamed := gapHarness{gaps: map[string]string{"DepsOf/Renamed": "stale"}}
	for _, tc := range []struct {
		name      string
		run       func(*recorder)
		wantFatal string // substring of the one Fatalf
	}{
		{"require rejects a key naming no case",
			func(r *recorder) { requireKnownGapsDeclared(r, renamed) },
			"DepsOf/Renamed"},
		{"require names every stale key",
			func(r *recorder) {
				requireKnownGapsDeclared(r, gapHarness{gaps: map[string]string{
					"Zeta/Gone": "x", "Alpha/Gone": "x", "DepsOf/MissingIssue": "x",
				}})
			},
			`["Alpha/Gone" "Zeta/Gone"]`},
		{"skip rejects an undeclared path",
			func(r *recorder) { skipKnownGap(r, renamed, "DepsOf/Renamed") },
			"DepsOf/Renamed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &recorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				tc.run(r)
			}()
			<-done
			if len(r.fatals) != 1 || !strings.Contains(r.fatals[0], tc.wantFatal) {
				t.Errorf("Fatalf = %q, want one containing %q", r.fatals, tc.wantFatal)
			}
		})
	}
}
