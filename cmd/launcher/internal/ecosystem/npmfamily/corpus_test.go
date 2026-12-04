package npmfamily_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/npmfamily"
	"spindrift.dev/launcher/internal/ecosystemtest"
	"spindrift.dev/launcher/internal/registryvocab"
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
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		t.Run(name, func(t *testing.T) {
			row, ok := strategyRow(name)
			if !ok {
				t.Fatalf("testdata/corpus/%s matches no registered Strategy", name)
			}
			ecosystemtest.Run(t, row, filepath.Join("testdata", "corpus", name), strategyRow)
		})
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

// TestCorpus_EveryInTreeRowDerivesAPath guards the Strategies against a Strategy whose
// in-tree config parses but derives no path, which would leave the proxy
// refusing every request that ecosystem makes, or one whose subtree admits no
// path beneath itself. Strategies with an empty InTreeConfigPath derive nothing by
// design and are excluded.
func TestCorpus_EveryInTreeRowDerivesAPath(t *testing.T) {
	for _, row := range strategies {
		if row.InTreeConfigPath == "" {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			found := false
			goldens, err := filepath.Glob(filepath.Join("testdata", "corpus", row.Name, "*", "pathset.golden.json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range goldens {
				raw, err := os.ReadFile(g)
				if err != nil {
					t.Fatal(err)
				}
				var doc struct {
					Derived []struct {
						Subtrees []struct {
							Ecosystem string `json:"ecosystem"`
							Path      string `json:"path"`
						}
					} `json:"derived"`
				}
				if err := json.Unmarshal(raw, &doc); err != nil {
					t.Fatalf("%s: %v", g, err)
				}
				for _, d := range doc.Derived {
					roots := make(registryvocab.PathSet, len(d.Subtrees))
					for i, s := range d.Subtrees {
						roots[i] = s.Path
					}
					for _, s := range d.Subtrees {
						if s.Ecosystem != row.Name {
							continue
						}
						found = true
						if !roots.Admits(s.Path + "/config.json") {
							t.Errorf("%s: derived %s subtree %q does not admit a path under itself", g, row.Name, s.Path)
						}
					}
				}
			}
			if !found {
				t.Errorf("no corpus case under testdata/corpus/%s derives a %s subtree", row.Name, row.Name)
			}
		})
	}
}

// A name added to a Strategy's LockfileNames without a case holding that file under
// the Strategy's corpus directory would go unclassified and unscanned, since each
// stage replays only what a case's repo/ holds.
func TestCorpus_EveryLockfileNameHasACase(t *testing.T) {
	for _, row := range strategies {
		for _, lockfile := range row.LockfileNames {
			t.Run(row.Name+"/"+lockfile, func(t *testing.T) {
				matches, err := filepath.Glob(filepath.Join("testdata", "corpus", row.Name, "*", "repo", lockfile))
				if err != nil {
					t.Fatal(err)
				}
				if len(matches) == 0 {
					t.Errorf("no corpus case under testdata/corpus/%s holds repo/%s", row.Name, lockfile)
				}
			})
		}
	}
}

// The lockfile scan's golden is empty unless a lockfile names the Forwarder, so
// a Strategy whose cases all leave it empty proves nothing about the scan reaching
// that Strategy.
func TestCorpus_EveryLockfileRowHasAScanHit(t *testing.T) {
	for _, row := range strategies {
		if len(row.LockfileNames) == 0 {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			goldens, err := filepath.Glob(filepath.Join("testdata", "corpus", row.Name, "*", "lockfile-scan.golden.txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range goldens {
				info, err := os.Stat(g)
				if err != nil {
					t.Fatal(err)
				}
				if info.Size() > 0 {
					return
				}
			}
			t.Errorf("no corpus case under testdata/corpus/%s has a non-empty lockfile-scan.golden.txt", row.Name)
		})
	}
}

// The binding golden carries an env-ref placeholder only when the production
// hook fires, so a Strategy whose cases all omit it proves nothing about
// the hook reaching the corpus.
func TestCorpus_EveryEnvRefPlaceholderRowHasAPlaceholderCase(t *testing.T) {
	for _, row := range strategies {
		if row.EnvRefPlaceholders == nil {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			goldens, err := filepath.Glob(filepath.Join("testdata", "corpus", row.Name, "*", "binding.golden.json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range goldens {
				raw, err := os.ReadFile(g)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(raw, []byte(`"Value": "`+ecosystem.InertPlaceholder+`"`)) {
					return
				}
			}
			t.Errorf("no corpus case under testdata/corpus/%s has an InertPlaceholder export in binding.golden.json", row.Name)
		})
	}
}

// The lockfile filter golden is empty unless a tracked identity lockfile names
// a routed host, so a Strategy declaring IdentityLockfile whose cases all leave
// it empty proves nothing about the filter reaching that Strategy.
func TestCorpus_EveryIdentityLockfileRowHasAFilterCase(t *testing.T) {
	for _, row := range strategies {
		if row.IdentityLockfile == nil {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			goldens, err := filepath.Glob(filepath.Join("testdata", "corpus", row.Name, "*", "lockfile-filter.golden.txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range goldens {
				raw, err := os.ReadFile(g)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(raw, []byte("http://127.0.0.1:")) {
					return
				}
			}
			t.Errorf("no corpus case under testdata/corpus/%s has a lockfile-filter.golden.txt naming a Forwarder URL", row.Name)
		})
	}
}

// strategies lists the family in the Bundle's order, since Strategy order is the
// precedence this package's tests lean on.
var strategies = []ecosystem.Strategy{npmfamily.Npm, npmfamily.Yarn, npmfamily.Pnpm}
