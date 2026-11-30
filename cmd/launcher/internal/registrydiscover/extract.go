// Package registrydiscover extracts registry declarations from a Target repo's
// own committed config files, the ones named by the Strategies'
// ConfigPaths (ADR 0044/0045), so `spindrift registry discover` can
// propose a routes file instead of an operator transcribing hosts by hand.
package registrydiscover

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"spindrift.dev/launcher/internal/ecosystem"
)

// Extract owns every bit of I/O and stamping that a Strategy's ConfigParser hook
// must not do itself. rows is a parameter so a caller can pass a fake Strategy
// rather than mutate a global. Order is deterministic: Strategy order, then
// root file before nested ones (sorted by path), then declaration order within
// a file (cargo's TOML map has no source order, so its parser sorts by name).
func Extract(repoDir string, rows []ecosystem.Strategy) ([]ecosystem.Declaration, []ecosystem.Note, error) {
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
			break
		}
		if row.NestedConfigs {
			nested, err := nestedConfigs(repoDir, row)
			if err != nil {
				return nil, nil, err
			}
			files = append(files, nested...)
		}

		for _, path := range files {
			routed, note, err := extractFile(repoDir, path, row)
			if err != nil {
				return nil, nil, err
			}
			if note != nil {
				notes = append(notes, *note)
				continue
			}
			declared = append(declared, routed...)
		}
	}

	return declared, notes, nil
}

// extractFile reads, parses, and stamps one config file. A file that routes
// nothing returns a Note instead; Skipped separates "named nothing" from "named
// registries, none usable".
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
	for i := range decls {
		decls[i].Ecosystem = row.Name
		decls[i].ConfigPath = path
		if decls[i].Public {
			public = append(public, decls[i])
		} else {
			routed = append(routed, decls[i])
		}
	}
	if len(routed) == 0 {
		return nil, &ecosystem.Note{ConfigPath: path, Ecosystem: row.Name, Skipped: namedAny, Public: public}, nil
	}
	return routed, nil, nil
}

// nestedConfigs lists row's subdirectory configs under repoDir. Only regular
// files count: a symlink, in-tree or not, could name a file outside the
// checkout, and the root probe's follow-symlinks read is not extended below it.
// .git holds objects and hooks, never a committed config.
func nestedConfigs(repoDir string, row ecosystem.Strategy) ([]string, error) {
	var candidates []string
	err := filepath.WalkDir(repoDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(repoDir, p)
		if err != nil {
			return err
		}
		candidates = append(candidates, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("registrydiscover: walking %s: %w", repoDir, err)
	}
	return row.NestedConfigPaths(candidates), nil
}
