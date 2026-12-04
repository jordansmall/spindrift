package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shadowReplayFixture(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("SPINDRIFT_CONNECTOR_FIXTURES_DIR")
	if dir == "" {
		t.Skip("SPINDRIFT_CONNECTOR_FIXTURES_DIR is unset; it names the dir holding the fixture Connector .wasm files")
	}
	return filepath.Join(dir, "driver.wasm")
}

// Every Driver is a Connector now, so none has a native Strategy to compare
// against and shadow-replay refuses each by name.
func TestShadowReplayVerb_UsageErrors(t *testing.T) {
	wasm := shadowReplayFixture(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no driver", []string{"--connector", wasm}, "--driver"},
		{"claude has no native Strategy", []string{"--driver", "claude", "--connector", wasm}, "no native Strategy"},
		{"opencode has no native Strategy", []string{"--driver", "opencode", "--connector", wasm}, "no native Strategy"},
		{"pi has no native Strategy", []string{"--driver", "pi", "--connector", wasm}, "no native Strategy"},
		{"unknown flag", []string{"--driver", "opencode", "--bogus"}, "--bogus"},
		{"two dirs", []string{"--driver", "opencode", "--connector", wasm, "a", "b"}, "one"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := cmdShadowReplay(nil, tc.args, &stdout, &stderr); code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want it to mention %q", stderr.String(), tc.want)
			}
		})
	}
}
