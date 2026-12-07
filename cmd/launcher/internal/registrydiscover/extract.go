// Package registrydiscover extracts registry declarations from a Target repo's
// own committed config files, the ones named by the Strategies'
// ConfigPaths (ADR 0044/0045), so `spindrift registry discover` can
// propose a routes file instead of an operator transcribing hosts by hand.
package registrydiscover

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
)

// Extract owns every bit of I/O and stamping that a Strategy's ConfigParser hook
// must not do itself. rows is a parameter so a caller can pass a fake Strategy
// rather than mutate a global. Order is deterministic: Strategy order, then
// root file(s) before nested ones (sorted by path), then declaration order within
// a file (cargo's TOML map has no source order, so its parser sorts by name).
//
// Nested configs come from the git index, never a filesystem walk, so an
// untracked, ignored, or submodule file cannot widen what discovery reads: the
// same set the in-tree binding binds. Outside a work tree only the root is read.
// A nested symlink is never read (the index drops mode 120000), unlike the
// root probe, which follows an in-tree symlink: a nested link could name a
// file outside the checkout.
func Extract(repoDir string, rows []ecosystem.Strategy) ([]ecosystem.Declaration, []ecosystem.Note, error) {
	var tracked []string
	if slices.ContainsFunc(rows, func(r ecosystem.Strategy) bool { return r.NestedConfigs }) {
		var err error
		if tracked, err = bindregistry.TrackedRegularFiles(repoDir); err != nil {
			return nil, nil, fmt.Errorf("registrydiscover: %w", err)
		}
	}
	return extract(repoDir, rows, tracked)
}

// extract is Extract over an explicit nested candidate list, which a ref
// snapshot supplies itself because its directory is not a git work tree.
func extract(repoDir string, rows []ecosystem.Strategy, nestedCandidates []string) ([]ecosystem.Declaration, []ecosystem.Note, error) {
	var declared []ecosystem.Declaration
	var notes []ecosystem.Note

	for _, row := range rows {
		// A Strategy that gains a path before its parser lands discovers nothing
		// rather than failing the whole scan.
		if len(row.ConfigPaths()) == 0 || row.ConfigParser == nil {
			continue
		}

		var files []string
		for _, path := range row.ConfigPaths() {
			if _, err := os.Stat(filepath.Join(repoDir, path)); err != nil {
				// A missing config file is not an error, and earns no Note either;
				// a directory there fails extractFile's read, as before.
				if os.IsNotExist(err) {
					continue
				}
				return nil, nil, fmt.Errorf("registrydiscover: reading %s: %w", path, err)
			}
			files = append(files, path)
			if !row.EveryConfigPath {
				break
			}
		}
		for _, path := range row.NestedConfigPaths(nestedCandidates) {
			// Tracked but deleted, or swapped for a symlink or directory, in the
			// working tree: nothing to read there, and not worth failing over.
			if info, err := os.Lstat(filepath.Join(repoDir, path)); err == nil && info.Mode().IsRegular() {
				files = append(files, path)
			}
		}

		for _, path := range files {
			routed, note, err := extractFile(repoDir, path, row)
			if err != nil {
				return nil, nil, err
			}
			declared = append(declared, routed...)
			if note != nil {
				notes = append(notes, *note)
			}
		}
	}

	return declared, notes, nil
}

// extractFile reads, parses, and stamps one config file. A file that routes
// nothing returns a Note; Skipped separates "named nothing" from "named
// registries, none usable". A file that routes some declarations but names
// unreadable ones returns both, so a literal URL is never held back by a
// neighbouring one the parser could not read.
func extractFile(repoDir, path string, row ecosystem.Strategy) ([]ecosystem.Declaration, *ecosystem.Note, error) {
	data, err := os.ReadFile(filepath.Join(repoDir, path))
	if err != nil {
		return nil, nil, fmt.Errorf("registrydiscover: reading %s: %w", path, err)
	}
	decls, namedAny, err := row.ConfigParser(string(data))
	if err != nil {
		return nil, nil, fmt.Errorf("registrydiscover: parsing %s: %w", path, err)
	}

	var routed, public []ecosystem.Declaration
	var unreadable []string
	for i := range decls {
		if decls[i].Unreadable != "" {
			unreadable = append(unreadable, decls[i].Unreadable)
			continue
		}
		decls[i].Ecosystem = row.Name
		decls[i].ConfigPath = path
		if decls[i].Public {
			public = append(public, decls[i])
		} else {
			routed = append(routed, decls[i])
		}
	}
	if len(routed) == 0 {
		// An unreadable URL is a registry the file named, whatever namedAny says.
		return nil, &ecosystem.Note{ConfigPath: path, Ecosystem: row.Name, Skipped: namedAny || len(unreadable) > 0, Public: public, Unreadable: unreadable}, nil
	}
	if len(unreadable) > 0 {
		return routed, &ecosystem.Note{ConfigPath: path, Ecosystem: row.Name, Unreadable: unreadable}, nil
	}
	return routed, nil, nil
}
