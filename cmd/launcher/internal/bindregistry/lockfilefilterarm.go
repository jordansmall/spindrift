package bindregistry

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"spindrift.dev/launcher/internal/ecosystem"
)

// lockfileFilterName is the git filter driver, config section and
// info/attributes value that mark the Box's lockfile filter.
const lockfileFilterName = "spindrift-lockfile"

// LockfileFilterSkippedWarning is the warning clause for a lockfile filter that
// stays unarmed with nothing of it left behind.
const LockfileFilterSkippedWarning = "the registry proxy lockfile filter is skipped, lockfile URLs stay as committed"

// ArmLockfileFilter arms the lockfile clean/smudge filter on every tracked
// identity lockfile of rows (yarn v1; berry never matches), so the working
// tree names the Forwarder while git records the real upstream URLs. It lives
// only in the clone's private git config and info/attributes, never a tracked
// file, and is "required" so a filter failure fails the git command. Arming
// rewrites the working-tree files in place and refreshes the index; it never
// checks out, so uncommitted content survives. Nothing happens unless the gate
// is ready and the manifest yields a mapping. On any failure it disarms what
// it armed and warns that the filter is skipped; the caller carries on with the
// filter unarmed. filterBin is run as
// `filterBin lockfile-filter <clean|smudge> <map>`.
func ArmLockfileFilter(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate, filterBin string) {
	if gate.outcome != gateReady || len(lockfileFilterPairs(gate.manifest.Routes, gate.port)) == 0 {
		return
	}
	err := armLockfileFilter(stdout, workDir, rows, gate, filterBin)
	if err == nil {
		return
	}
	fmt.Fprintln(stdout, "registry binding: arm lockfile filter:", err)
	if DisarmLockfileFilter(workDir, stdout) {
		fmt.Fprintln(stdout, "==> WARNING: the registry proxy lockfile filter is skipped and its revert failed, the lockfile may still name the Forwarder")
		return
	}
	fmt.Fprintln(stdout, "==> WARNING: "+LockfileFilterSkippedWarning)
}

func armLockfileFilter(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate, filterBin string) error {
	armed, armedBy, err := FilterLockfiles(stdout, workDir, rows)
	if err != nil {
		return err
	}
	if len(armed) == 0 {
		return nil
	}

	gitDir, err := gitRevParse(workDir, "--absolute-git-dir")
	if err != nil {
		return err
	}
	mapPath := filepath.Join(gitDir, LockfileFilterMapName)
	if err := WriteLockfileFilterMap(mapPath, gate.manifest.Routes, gate.port); err != nil {
		return err
	}
	// git runs these through sh -c from the worktree root.
	command := func(direction LockfileFilterDirection) string {
		return shellQuote(filterBin) + " lockfile-filter " + string(direction) + " " + shellQuote(mapPath)
	}
	for _, kv := range [][2]string{
		{string(LockfileFilterClean), command(LockfileFilterClean)},
		{string(LockfileFilterSmudge), command(LockfileFilterSmudge)},
		{"required", "true"},
	} {
		if err := gitRun(workDir, "config", "--local", "filter."+lockfileFilterName+"."+kv[0], kv[1]); err != nil {
			return err
		}
	}
	attrsPath, err := attributesPath(workDir)
	if err != nil {
		return err
	}
	if err := appendFilterAttributes(attrsPath, armed); err != nil {
		return err
	}
	for _, p := range armed {
		if err := rewriteThroughFilter(LockfileFilterSmudge, mapPath, filepath.Join(workDir, p)); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	if err := refreshIndex(workDir, armed); err != nil {
		return err
	}
	for _, p := range armed {
		fmt.Fprintln(stdout, "==> "+armedBy[p]+" lockfile "+p+" armed with the registry proxy lockfile filter — the working tree names the local Forwarder ("+ecosystem.RouteLocalURL("", gate.port)+"), git records the real upstream URLs")
	}
	return nil
}

// FilterLockfiles selects the tracked identity lockfiles of rows that the
// filter covers, each once, and the name of the first row that claimed it. A
// lockfile whose path git attributes cannot name safely is skipped with a
// warning to stdout.
func FilterLockfiles(stdout io.Writer, workDir string, rows []ecosystem.Strategy) (paths []string, rowOf map[string]string, err error) {
	tracked, err := trackedPaths(workDir)
	if err != nil {
		return nil, nil, err
	}
	rowOf = map[string]string{}
	for _, row := range rows {
		if row.IdentityLockfile == nil {
			continue
		}
		found, err := identityLockfilesAmong(workDir, tracked, row)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range found {
			if slices.Contains(paths, p) {
				continue
			}
			if !attributePatternSafe(p) {
				fmt.Fprintln(stdout, "==> WARNING: lockfile "+p+" has a path git attributes cannot name safely — the registry proxy lockfile filter is skipped for it, its URLs stay as committed")
				continue
			}
			paths = append(paths, p)
			rowOf[p] = row.Name
		}
	}
	return paths, rowOf, nil
}

// DisarmLockfileFilter undoes ArmLockfileFilter: each armed working-tree
// lockfile gets the clean mapping in place, then the attributes entries, the
// filter config and the mapping file go, and the index is refreshed.
// Uncommitted lockfile edits survive with real URLs. It is idempotent and a
// no-op when nothing is armed, and reports whether anything failed after
// narrating each failure to w. A failure keeps the mapping file for diagnosis.
func DisarmLockfileFilter(workDir string, w io.Writer) (failed bool) {
	fail := func(err error) {
		fmt.Fprintln(w, "registry binding: revert lockfile filter:", err)
		failed = true
	}
	attrsPath, err := attributesPath(workDir)
	if err != nil {
		fail(err)
		return
	}
	gitDir, err := gitRevParse(workDir, "--absolute-git-dir")
	if err != nil {
		fail(err)
		return
	}
	mapPath := filepath.Join(gitDir, LockfileFilterMapName)
	removeMap := func() {
		if err := os.Remove(mapPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fail(err)
		}
	}

	paths, kept, err := splitFilterAttributes(attrsPath)
	if err != nil {
		fail(err)
		return
	}
	configured, err := gitConfigHas(workDir, "--get-regexp", `^filter\.`+lockfileFilterName+`\.`)
	if err != nil {
		fail(err)
		return
	}
	if len(paths) == 0 && !configured {
		removeMap()
		return
	}

	for _, p := range paths {
		if err := rewriteThroughFilter(LockfileFilterClean, mapPath, filepath.Join(workDir, p)); err != nil {
			fail(fmt.Errorf("%s: %w", p, err))
		}
	}
	if len(paths) > 0 {
		if err := writeOrRemoveAttributes(attrsPath, kept); err != nil {
			fail(err)
		}
	}
	if configured {
		if err := gitRun(workDir, "config", "--local", "--remove-section", "filter."+lockfileFilterName); err != nil {
			fail(err)
		}
	}
	if err := refreshIndex(workDir, paths); err != nil {
		fail(err)
	}
	if !failed {
		removeMap()
	}
	return failed
}

// attributePatternSafe reports whether p can sit in an info/attributes line as
// an unquoted pattern: no whitespace, glob metacharacters, quoting or escapes.
func attributePatternSafe(p string) bool {
	return !strings.ContainsAny(p, " \t\r\n*?[]\\\"") && !strings.HasPrefix(p, "!") && !strings.HasPrefix(p, "#")
}

func filterAttributeLine(p string) string {
	return "/" + p + " filter=" + lockfileFilterName
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func gitRevParse(workDir string, args ...string) (string, error) {
	out, err := gitOut(workDir, append([]string{"rev-parse"}, args...)...)
	return strings.TrimSpace(out), err
}

// attributesPath is the clone's info/attributes, which git reads without any
// tracked file and which a linked worktree shares via the common directory.
func attributesPath(workDir string) (string, error) {
	p, err := gitRevParse(workDir, "--git-path", "info/attributes")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workDir, p)
	}
	return p, nil
}

func gitOut(workDir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", workDir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// gitConfigHas reports whether `git config --local <args>` matched anything.
// Exit status 1 is git's "nothing matched"; any other failure is an error.
func gitConfigHas(workDir string, args ...string) (bool, error) {
	err := gitRun(workDir, append([]string{"config", "--local"}, args...)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

func gitRun(workDir string, args ...string) error {
	_, err := gitOut(workDir, args...)
	return err
}

// refreshIndex makes paths' rewritten working-tree files read as clean. It is
// not `git add`: an uncommitted edit must never be staged. git treats a size
// mismatch against the index's stat data as a content change without ever
// running the clean filter, and the filter changes sizes, so each entry is
// first re-fed unchanged (zeroing its recorded size, which makes git compare
// content) before the refresh. -q keeps a genuinely modified file from
// failing the refresh, and --unmerged keeps unmerged entries (a rebase stopped
// on a conflict) from failing it. Entries flagged skip-worktree or
// assume-unchanged are not re-fed: git never compares their working-tree file,
// and re-feeding would drop the flag.
func refreshIndex(workDir string, paths []string) error {
	if len(paths) > 0 {
		staged, err := gitOut(workDir, append([]string{"ls-files", "-s", "-z", "--"}, paths...)...)
		if err != nil {
			return err
		}
		flagged, err := gitOut(workDir, append([]string{"ls-files", "-v", "-z", "--"}, paths...)...)
		if err != nil {
			return err
		}
		skip := map[string]bool{}
		for _, e := range strings.Split(flagged, "\x00") {
			// Tags: lowercase = assume-unchanged, S = skip-worktree.
			if tag, path, ok := strings.Cut(e, " "); ok && (tag == "S" || strings.ToLower(tag) == tag) {
				skip[path] = true
			}
		}
		var entries strings.Builder
		for _, e := range strings.Split(staged, "\x00") {
			if meta, path, ok := strings.Cut(e, "\t"); ok && strings.HasSuffix(meta, " 0") && !skip[path] {
				entries.WriteString(e + "\x00")
			}
		}
		if entries.Len() > 0 {
			cmd := exec.Command("git", "-C", workDir, "update-index", "-z", "--index-info")
			cmd.Stdin = strings.NewReader(entries.String())
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("git update-index --index-info: %w: %s", err, strings.TrimSpace(string(out)))
			}
		}
	}
	return gitRun(workDir, "update-index", "-q", "--unmerged", "--refresh")
}

func appendFilterAttributes(attrsPath string, paths []string) error {
	existing, err := os.ReadFile(attrsPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var add strings.Builder
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		add.WriteString("\n" + attributesNoEOLMarker + "\n")
	}
	for _, p := range paths {
		if !bytes.Contains(existing, []byte(filterAttributeLine(p)+"\n")) {
			add.WriteString(filterAttributeLine(p) + "\n")
		}
	}
	if add.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(attrsPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(attrsPath, append(existing, add.String()...), 0o644)
}

// attributesNoEOLMarker records that arm had to terminate a pre-existing last
// line, so disarm can take that newline back and restore the file exactly.
const attributesNoEOLMarker = "# spindrift-lockfile: previous line had no trailing newline"

// splitFilterAttributes returns the paths of the lines carrying the lockfile
// filter and the remaining content, byte-for-byte as arm found it.
func splitFilterAttributes(attrsPath string) (paths []string, kept string, err error) {
	raw, err := os.ReadFile(attrsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	suffix := " filter=" + lockfileFilterName
	var out strings.Builder
	unterminatedAt := -1
	for _, seg := range strings.SplitAfter(string(raw), "\n") {
		line := strings.TrimSuffix(seg, "\n")
		if p, ok := strings.CutSuffix(line, suffix); ok && strings.HasPrefix(p, "/") {
			paths = append(paths, strings.TrimPrefix(p, "/"))
			continue
		}
		if line == attributesNoEOLMarker {
			unterminatedAt = out.Len()
			continue
		}
		out.WriteString(seg)
	}
	kept = out.String()
	// Lines a user added after our block follow the newline, so only take it
	// back when nothing was kept past the marker.
	if unterminatedAt > 0 && unterminatedAt == len(kept) {
		kept = strings.TrimSuffix(kept, "\n")
	}
	return paths, kept, nil
}

func writeOrRemoveAttributes(attrsPath string, kept string) error {
	if kept == "" {
		return os.Remove(attrsPath)
	}
	return os.WriteFile(attrsPath, []byte(kept), 0o644)
}

// rewriteThroughFilter replaces path's content with the filter's output in
// place, keeping its mode. A path that is gone or no longer a regular file is
// left alone: there is nothing to translate.
func rewriteThroughFilter(direction LockfileFilterDirection, mapPath, path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	in, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err := RunLockfileFilter(direction, mapPath, bytes.NewReader(in), &out); err != nil {
		return err
	}
	if bytes.Equal(in, out.Bytes()) {
		return nil
	}
	return os.WriteFile(path, out.Bytes(), info.Mode().Perm())
}
