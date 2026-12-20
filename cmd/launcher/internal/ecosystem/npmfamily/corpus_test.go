package npmfamily_test

import (
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/npmfamily"
	"spindrift.dev/launcher/internal/ecosystemtest"
)

// TestCorpus replays each corpus directory through the ecosystemtest kit
// (issues #5654, #5655): one subtest per directory, one per case beneath it.
// It walks testdata/corpus rather than naming Strategies, so a directory added there
// is replayed without a second edit here.
func TestCorpus(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("testdata", "corpus"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			row, ok := strategyRow(name)
			if !ok {
				t.Fatalf("testdata/corpus/%s matches no registered Strategy", name)
			}
			ecosystemtest.Run(t, row, filepath.Join("testdata", "corpus", name), strategyRow)
		})
	}
	// A deleted directory would otherwise drop that Strategy's guards and replay unseen.
	for _, row := range strategies {
		if !seen[row.Name] {
			t.Errorf("no testdata/corpus/%s for Strategy %s", row.Name, row.Name)
		}
	}
}

func strategyRow(name string) (ecosystem.Strategy, bool) {
	for _, row := range strategies {
		if row.Name == name {
			return row, true
		}
	}
	return ecosystem.Strategy{}, false
}

// strategies lists the family in the Bundle's order, since Strategy order is the
// precedence this package's tests lean on.
var strategies = []ecosystem.Strategy{npmfamily.Npm, npmfamily.Yarn, npmfamily.Pnpm}
