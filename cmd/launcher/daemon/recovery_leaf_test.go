package main

import (
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/recovery/record"
)

// The root recovery package will import settle (issue #8639), so the Daemon
// must take records and Eligible only from the leaf.
func TestDaemonReachesRecoveryOnlyThroughTheLeaf(t *testing.T) {
	t.Parallel()
	leaf := reflect.TypeOf(record.Record{}).PkgPath()
	root := strings.TrimSuffix(leaf, "/record")
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("go list -deps .: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("go list -deps .: %v", err)
	}
	deps := strings.Fields(string(out))
	reached := false
	for _, d := range deps {
		if d == leaf {
			reached = true
		}
		inRecovery := d == root || strings.HasPrefix(d, root+"/")
		inLeaf := d == leaf || strings.HasPrefix(d, leaf+"/")
		if inRecovery && !inLeaf {
			t.Errorf("daemon closure reaches %s; only %s is allowed", d, leaf)
		}
	}
	if !reached {
		t.Fatalf("go list -deps . did not list %s: %v", leaf, deps)
	}
}
