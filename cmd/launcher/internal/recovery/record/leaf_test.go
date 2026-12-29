package record

import (
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The Daemon reads Eligible from this package; the Daemon binary must not gain
// settle or forge through it.
func TestLeafImportsNeitherSettleNorForge(t *testing.T) {
	t.Parallel()
	pkg := reflect.TypeOf(Record{}).PkgPath()
	module := strings.TrimSuffix(pkg, "/internal/recovery/record")
	out, err := exec.Command("go", "list", "-deps", pkg).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("go list -deps %s: %v\n%s", pkg, err, ee.Stderr)
		}
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, pkg) {
		t.Fatalf("go list -deps %s did not list the package itself: %v", pkg, deps)
	}
	for _, banned := range []string{"settle", "forge"} {
		root := module + "/internal/" + banned
		for _, d := range deps {
			if d == root || strings.HasPrefix(d, root+"/") {
				t.Errorf("leaf closure reaches %s", d)
			}
		}
	}
}
