//go:build integration

package promptassembly

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/testutil/repopath"
)

// Rows render in order, so a fragment's ${VAR} resolves only when VAR's row is
// above it; an unresolved name is left in the prompt verbatim (issue #5300).
// This pins that rule on the production registry, read from the seam fixtures.
func TestFragmentsReferenceOnlyRowsAbove(t *testing.T) {
	reg, err := LoadRegistryFile(seamtest.Path(t, "fragments-registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	prompts := repopath.MergedPromptsDir(t)
	rowOf := map[string]int{}
	for i, row := range reg.Rows {
		rowOf[row.Var] = i
	}
	for i, row := range reg.Rows {
		files := []string{filepath.Join(prompts, "fragments", row.Fragment)}
		if row.Axis != "" {
			files, err = filepath.Glob(filepath.Join(prompts, "fragments", "*", row.Fragment))
			if row.Shared {
				files = append(files, filepath.Join(prompts, "fragments", row.Fragment))
			}
			if err != nil || len(files) == 0 {
				t.Fatalf("axis row %s: no per-backend files found (err=%v)", row.Fragment, err)
			}
		}
		for _, file := range files {
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for v, j := range rowOf {
				if j >= i && strings.Contains(string(body), "${"+v+"}") {
					t.Errorf("%s (row %d) references ${%s}, whose row %d does not render above it", file, i, v, j)
				}
			}
		}
	}
}
