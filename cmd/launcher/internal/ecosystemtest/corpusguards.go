package ecosystemtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registryvocab"
)

// guard checks that a Strategy's corpus exercises a field the Strategy declares.
// Each stage replays only what a case holds, so a field no case reaches goes
// unproven; a guard applies only to a Strategy declaring the field it checks.
type guard struct {
	name    string
	applies func(row ecosystem.Strategy) bool
	check   func(row ecosystem.Strategy, corpusDir string) []error
}

var guards = []guard{
	{
		// A Strategy whose config parses but derives no path would leave
		// the proxy refusing every request that ecosystem makes, and one whose
		// subtree admits no path beneath itself is as dead. A Strategy with no
		// config path derives nothing by design.
		name:    "DerivesAPath",
		applies: func(row ecosystem.Strategy) bool { return len(row.ConfigPaths()) > 0 },
		check:   checkDerivesAPath,
	},
	{
		// A LockfileNames entry no case holds would go unclassified and unscanned.
		name:    "EveryLockfileNameHasACase",
		applies: func(row ecosystem.Strategy) bool { return len(row.LockfileNames) > 0 },
		check:   checkEveryLockfileNameHasACase,
	},
	{
		// The scan's golden is empty unless a lockfile names the Forwarder, so
		// all-empty goldens prove nothing about the scan reaching this Strategy.
		name:    "HasALockfileScanHit",
		applies: func(row ecosystem.Strategy) bool { return len(row.LockfileNames) > 0 },
		check: func(row ecosystem.Strategy, dir string) []error {
			return checkSomeGolden(dir, "lockfile-scan.golden.txt", "is non-empty",
				func(raw []byte) bool { return len(raw) > 0 })
		},
	},
	{
		// The binding golden carries an env-ref placeholder only when the
		// production hook fires.
		name:    "HasAPlaceholderCase",
		applies: func(row ecosystem.Strategy) bool { return row.EnvRefPlaceholders != nil },
		check: func(row ecosystem.Strategy, dir string) []error {
			return checkSomeGolden(dir, "binding.golden.json", "has an InertPlaceholder export",
				func(raw []byte) bool {
					return bytes.Contains(raw, []byte(`"Value": "`+ecosystem.InertPlaceholder+`"`))
				})
		},
	},
	{
		// The filter golden is empty unless a tracked identity lockfile names a
		// routed host.
		name:    "HasAFilterCase",
		applies: func(row ecosystem.Strategy) bool { return row.IdentityLockfile != nil },
		check: func(row ecosystem.Strategy, dir string) []error {
			return checkSomeGolden(dir, "lockfile-filter.golden.txt", "names a Forwarder URL",
				func(raw []byte) bool { return bytes.Contains(raw, []byte("http://127.0.0.1:")) })
		},
	},
}

// runGuards runs each applicable guard as a subtest of t.
func runGuards(t *testing.T, row ecosystem.Strategy, corpusDir string) {
	t.Helper()
	for _, g := range guards {
		if !g.applies(row) {
			continue
		}
		t.Run("guard/"+g.name, func(t *testing.T) {
			for _, err := range g.check(row, corpusDir) {
				t.Error(err)
			}
		})
	}
}

func checkDerivesAPath(row ecosystem.Strategy, corpusDir string) []error {
	goldens, err := filepath.Glob(filepath.Join(corpusDir, "*", "pathset.golden.json"))
	if err != nil {
		return []error{err}
	}
	var errs []error
	found := false
	for _, g := range goldens {
		raw, err := os.ReadFile(g)
		if err != nil {
			return []error{err}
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
			return []error{fmt.Errorf("%s: %w", g, err)}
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
				if !roots.Admits(s.Path + "/probe") {
					errs = append(errs, fmt.Errorf("%s: derived %s subtree %q does not admit a path under itself", g, row.Name, s.Path))
				}
			}
		}
	}
	if !found {
		errs = append(errs, fmt.Errorf("no corpus case under %s derives a %s subtree", corpusDir, row.Name))
	}
	return errs
}

func checkEveryLockfileNameHasACase(row ecosystem.Strategy, corpusDir string) []error {
	var errs []error
	for _, lockfile := range row.LockfileNames {
		matches, err := filepath.Glob(filepath.Join(corpusDir, "*", "repo", lockfile))
		if err != nil {
			return []error{err}
		}
		if len(matches) == 0 {
			errs = append(errs, fmt.Errorf("no corpus case under %s holds repo/%s", corpusDir, lockfile))
		}
	}
	return errs
}

// checkSomeGolden fails unless some case's golden file satisfies ok; what
// describes the satisfying content in the failure message.
func checkSomeGolden(corpusDir, golden, what string, ok func(raw []byte) bool) []error {
	goldens, err := filepath.Glob(filepath.Join(corpusDir, "*", golden))
	if err != nil {
		return []error{err}
	}
	for _, g := range goldens {
		raw, err := os.ReadFile(g)
		if err != nil {
			return []error{err}
		}
		if ok(raw) {
			return nil
		}
	}
	return []error{fmt.Errorf("no corpus case under %s has a %s that %s", corpusDir, golden, what)}
}
