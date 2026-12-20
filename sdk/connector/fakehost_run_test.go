//go:build !wasip1

package connector

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

type runFunc func() int

func (f runFunc) Run() int { return f() }

const runRoutesJSON = `[{"method":"GET","host":"forge.example.com","path":"/api"}]`

// setFlag sets a testing flag for one test and restores its prior value, since
// the SDK's own run may carry -run or -skip.
func setFlag(t *testing.T, name, val string) {
	t.Helper()
	f := flag.Lookup(name)
	if f == nil {
		t.Fatalf("flag %s is not registered", name)
	}
	old := f.Value.String()
	if err := flag.Set(name, val); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := flag.Set(name, old); err != nil {
			t.Errorf("restore %s: %v", name, err)
		}
	})
}

func clearFilterFlags(t *testing.T) {
	t.Helper()
	for _, n := range []string{"test.run", "test.skip", "test.list"} {
		setFlag(t, n, "")
	}
}

func TestRunWithFakeHostFailsFullRunWithUnusedRoute(t *testing.T) {
	clearFilterFlags(t)
	t.Setenv(RoutesEnv, runRoutesJSON)
	var host *FakeHost
	var stderr bytes.Buffer
	code := runWithFakeHost(runFunc(func() int { return 0 }), &stderr, &host, "demo", "", "")
	if code == 0 {
		t.Errorf("code = 0, want non-zero for an unused Route")
	}
	if got := stderr.String(); !strings.Contains(got, "declared Route never exercised") || !strings.Contains(got, "forge.example.com") {
		t.Errorf("stderr = %q, want it to name the unused Route", got)
	}
}

func TestRunWithFakeHostSkipsUnusedCheckOnFilteredRun(t *testing.T) {
	for _, name := range []string{"test.run", "test.skip", "test.list"} {
		t.Run(name, func(t *testing.T) {
			clearFilterFlags(t)
			setFlag(t, name, "X")
			t.Setenv(RoutesEnv, runRoutesJSON)
			var host *FakeHost
			var stderr bytes.Buffer
			if code := runWithFakeHost(runFunc(func() int { return 0 }), &stderr, &host, "demo", "", ""); code != 0 {
				t.Errorf("code = %d, want 0", code)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestRunWithFakeHostKeepsFailedRunCode(t *testing.T) {
	clearFilterFlags(t)
	t.Setenv(RoutesEnv, runRoutesJSON)
	var host *FakeHost
	var stderr bytes.Buffer
	if code := runWithFakeHost(runFunc(func() int { return 3 }), &stderr, &host, "demo", "", ""); code != 3 {
		t.Errorf("code = %d, want 3", code)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty: a failed run does not judge Routes", stderr.String())
	}
}

func TestRunWithFakeHostWithoutRoutesHintsAndSkipsRun(t *testing.T) {
	clearFilterFlags(t)
	t.Setenv(RoutesEnv, "")
	var host *FakeHost
	var stderr bytes.Buffer
	ran := false
	code := runWithFakeHost(runFunc(func() int { ran = true; return 0 }), &stderr, &host, "demo", "", "")
	if code != 1 || ran {
		t.Errorf("code = %d, ran = %v, want 1 and not run", code, ran)
	}
	got := stderr.String()
	for _, want := range []string{
		RoutesEnv + " is not set",
		"connectors/demo",
		RoutesEnv + "=$(nix eval --json --file routes.nix) go test ./...",
		"nix run .#connector-dev -- demo flake check",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr = %q, want it to contain %q", got, want)
		}
	}
}

func TestRunWithFakeHostUnresolvableRoutesSkipsExportHint(t *testing.T) {
	clearFilterFlags(t)
	t.Setenv(RoutesEnv, `[{"method":"GET","host":"{base}","path":"/api"}]`)
	var host *FakeHost
	var stderr bytes.Buffer
	if code := runWithFakeHost(runFunc(func() int { return 0 }), &stderr, &host, "demo", "http://forge.example.com", ""); code != 1 {
		t.Errorf("code = %d, want 1", code)
	}
	if got := stderr.String(); !strings.Contains(got, "bare https URL") || strings.Contains(got, "flake check") {
		t.Errorf("stderr = %q, want the resolve error without the export hint: the table is set", got)
	}
}

func TestRunWithFakeHostSetsHostBeforeRun(t *testing.T) {
	clearFilterFlags(t)
	t.Setenv(RoutesEnv, runRoutesJSON)
	var host *FakeHost
	var seen *FakeHost
	runWithFakeHost(runFunc(func() int { seen = host; return 0 }), &bytes.Buffer{}, &host, "demo", "", "")
	if seen == nil {
		t.Error("host was nil when Run executed")
	}
}
