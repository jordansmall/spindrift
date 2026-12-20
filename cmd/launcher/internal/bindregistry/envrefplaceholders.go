package bindregistry

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/ecosystem"
)

// readRegularFile reads path only if it is a regular file, following symlinks.
// Anything else is absent, not an error: a directory, fifo or device errors,
// hangs, or exhausts memory when read (issue #2933), and a repo-controlled
// symlink loop (ELOOP) must not fail the best-effort bind.
func readRegularFile(path string) (content []byte, ok bool, err error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, nil
	}
	content, err = os.ReadFile(path)
	return content, err == nil, err
}

func identityLockfilesAmong(repoDir string, tracked []string, row ecosystem.Strategy) ([]string, error) {
	var found []string
	for _, path := range tracked {
		if !slices.Contains(row.LockfileNames, filepath.Base(path)) {
			continue
		}
		// Absent covers tracked-but-missing (deleted, sparse checkout).
		content, ok, err := readRegularFile(filepath.Join(repoDir, path))
		if err != nil {
			return nil, err
		}
		if ok && row.IdentityLockfile(content) {
			found = append(found, path)
		}
	}
	return found, nil
}

// EnvRefPlaceholderExports returns an InertPlaceholder export for every env
// var the row's tracked EnvRefPlaceholders config references, as its Refs hook
// reports them, that lookupEnv reports unset. It is nil unless the row
// declares EnvRefPlaceholders and the config is tracked; a row that also
// declares IdentityLockfile additionally needs a tracked identity lockfile. A
// name set to the empty string counts as set, since box's Setenv would
// overwrite it.
func EnvRefPlaceholderExports(repoDir string, row ecosystem.Strategy, lookupEnv func(string) (string, bool)) ([]ecosystem.EnvExport, error) {
	if row.EnvRefPlaceholders == nil {
		return nil, nil
	}
	tracked, err := trackedPaths(repoDir)
	if err != nil {
		return nil, err
	}
	exports, _, err := envRefPlaceholders(repoDir, tracked, row, lookupEnv)
	return exports, err
}

// envRefPlaceholders is EnvRefPlaceholderExports that also returns the
// identity lockfiles that triggered it, for the bind summary (none for a row
// without IdentityLockfile). tracked is the repo's git-tracked paths, listed
// once by the caller.
func envRefPlaceholders(repoDir string, tracked []string, row ecosystem.Strategy, lookupEnv func(string) (string, bool)) ([]ecosystem.EnvExport, []string, error) {
	spec := row.EnvRefPlaceholders
	if spec == nil {
		return nil, nil, nil
	}
	var lockfiles []string
	if row.IdentityLockfile != nil {
		var err error
		lockfiles, err = identityLockfilesAmong(repoDir, tracked, row)
		if err != nil || len(lockfiles) == 0 {
			return nil, nil, err
		}
	}
	if !slices.Contains(tracked, filepath.ToSlash(spec.ConfigPath)) {
		return nil, nil, nil
	}
	raw, ok, err := readRegularFile(filepath.Join(repoDir, spec.ConfigPath))
	if err != nil || !ok {
		return nil, nil, err
	}

	var exports []ecosystem.EnvExport
	for _, name := range spec.Refs(string(raw)) {
		if _, set := lookupEnv(name); !set {
			exports = append(exports, ecosystem.EnvExport{Name: name, Value: ecosystem.InertPlaceholder})
		}
	}
	return exports, lockfiles, nil
}

// envRefPlaceholderExportsForRows appends each row's placeholder exports,
// printing one summary line per row that exports any. A read error is printed
// and reported as !ok. Tracked paths are listed once, and only if a row needs
// them.
func envRefPlaceholderExportsForRows(stdout io.Writer, workDir string, rows []ecosystem.Strategy) ([]ecosystem.EnvExport, bool) {
	var exports []ecosystem.EnvExport
	ok := true
	var tracked []string
	listed := false
	for _, row := range rows {
		if row.EnvRefPlaceholders == nil {
			continue
		}
		if !listed {
			var err error
			if tracked, err = trackedPaths(workDir); err != nil {
				fmt.Fprintf(stdout, "registry binding: read env-ref placeholders: %v\n", err)
				return nil, false
			}
			listed = true
		}
		rowExports, lockfiles, err := envRefPlaceholders(workDir, tracked, row, os.LookupEnv)
		if err != nil {
			fmt.Fprintf(stdout, "registry binding: read %s env-ref placeholders: %v\n", row.Name, err)
			ok = false
			continue
		}
		if len(rowExports) == 0 {
			continue
		}
		trigger := row.Name
		if len(lockfiles) > 0 {
			trigger += " lockfile " + strings.Join(lockfiles, ", ")
		}
		fmt.Fprintln(stdout, "==> exporting inert placeholders for unset "+row.EnvRefPlaceholders.ConfigPath+" variables "+exportNames(rowExports)+" ("+trigger+"); the registry proxy supplies the real credential")
		exports = append(exports, rowExports...)
	}
	return exports, ok
}
