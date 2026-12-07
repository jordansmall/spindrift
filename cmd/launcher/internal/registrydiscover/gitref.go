package registrydiscover

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"spindrift.dev/launcher/internal/ecosystem"
)

// MaterializeRef writes ref's committed ecosystem config files into a throwaway
// directory read as a checkout. Committed content serves both the bare
// Accumulation repo (ADR 0033) and a non-bare one, whose uncommitted state must
// never leak in. cleanup is always non-nil and a no-op on the error return,
// so defer it at once.
//
// A NestedConfigs row also gets its committed subdirectory configs, one per
// directory, written at their real subpaths. A nested symlink is skipped
// outright, as the working-tree path never reads one below the root.
//
// An in-tree symlink resolves to its target, as in a checkout. These skip like
// a missing file: a directory at the config path (Extract hard-errors on it in
// a checkout, but a snapshot has no failing read, only nothing to declare), an
// absolute or out-of-tree symlink (a snapshot must never read the host file it
// names), and a dangling link.
func MaterializeRef(repoDir, ref string, rows []ecosystem.Strategy) (dir string, cleanup func(), err error) {
	dir, _, cleanup, err = materialize(repoDir, ref, rows)
	return dir, cleanup, err
}

// materialize is MaterializeRef that also returns the nested config paths it
// wrote, since the snapshot dir is no git work tree to list them from.
func materialize(repoDir, ref string, rows []ecosystem.Strategy) (dir string, nested []string, cleanup func(), err error) {
	noop := func() {}

	if err := ResolveRef(repoDir, ref); err != nil {
		return "", nil, noop, err
	}

	// Walking the same Strategies Extract walks keeps the file sets in step.
	type candidate struct {
		path   string
		row    int
		nested bool
	}
	var cands []candidate
	var stdin bytes.Buffer
	for i, row := range rows {
		for _, path := range row.ConfigPaths() {
			cands = append(cands, candidate{path, i, false})
			fmt.Fprintf(&stdin, "%s:%s\n", ref, path)
		}
	}
	var tree []string
	if slices.ContainsFunc(rows, func(r ecosystem.Strategy) bool { return r.NestedConfigs }) {
		var terr error
		if tree, terr = listTreeFiles(repoDir, ref); terr != nil {
			return "", nil, noop, terr
		}
	}
	for i, row := range rows {
		for _, path := range row.NestedConfigPaths(tree) {
			cands = append(cands, candidate{path, i, true})
			fmt.Fprintf(&stdin, "%s:%s\n", ref, path)
		}
	}

	// --follow-symlinks is what resolves in-tree links, and what reports an
	// out-of-tree one as a "symlink" reply rather than following it.
	cmd := exec.Command("git", "-C", repoDir, "cat-file", "--batch", "--follow-symlinks")
	cmd.Stdin = &stdin
	out, cerr := cmd.Output()
	if cerr != nil {
		return "", nil, noop, fmt.Errorf("read config files at ref %q in repo %q: %w", ref, repoDir, cerr)
	}
	blobs, perr := parseCatFileBatch(out, len(cands))
	if perr != nil {
		return "", nil, noop, fmt.Errorf("read config files at ref %q in repo %q: %w", ref, repoDir, perr)
	}

	tmp, err := os.MkdirTemp("", "registrydiscover-gitref-")
	if err != nil {
		return "", nil, noop, fmt.Errorf("create snapshot dir for ref %q in repo %q: %w", ref, repoDir, err)
	}
	cleanup = func() { os.RemoveAll(tmp) }

	// Only a row's first present root spelling is written: on a case-insensitive
	// filesystem a second spelling would clobber the one Extract must read.
	// NestedConfigPaths already picks per directory what the row reads (one
	// spelling, or every spelling for an EveryConfigPath row), so nested
	// candidates are all written; an EveryConfigPath row's root spellings are
	// all read too.
	done := make(map[int]bool)
	for i, c := range cands {
		if blobs[i] == nil || (!c.nested && done[c.row] && !rows[c.row].EveryConfigPath) {
			continue
		}
		if c.nested {
			nested = append(nested, c.path)
		} else {
			done[c.row] = true
		}
		dest := filepath.Join(tmp, c.path)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			cleanup()
			return "", nil, noop, fmt.Errorf("materialize snapshot dir for %q: %w", c.path, err)
		}
		if err := os.WriteFile(dest, blobs[i], 0o644); err != nil {
			cleanup()
			return "", nil, noop, fmt.Errorf("materialize snapshot file %q: %w", c.path, err)
		}
	}

	return tmp, nested, cleanup, nil
}

// listTreeFiles returns the repo-relative path of every regular committed file
// at ref, leaving out symlinks (mode 120000) and submodules.
func listTreeFiles(repoDir, ref string) ([]string, error) {
	// "--" keeps a ref that starts with "-" from reading as an option.
	out, err := exec.Command("git", "-C", repoDir, "ls-tree", "-r", "-z", "--full-tree", "--", ref+"^{tree}").Output()
	if err != nil {
		return nil, fmt.Errorf("list files at ref %q in repo %q: %w", ref, repoDir, err)
	}
	var paths []string
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta) // "<mode> <type> <oid>"
		if len(f) != 3 || f[1] != "blob" || f[0] == "120000" {
			continue
		}
		// A newline would split the cat-file stdin line, desyncing its replies.
		if strings.Contains(path, "\n") {
			continue
		}
		// A crafted tree can list "../x", which cat-file would die on.
		if slices.ContainsFunc(strings.Split(path, "/"), func(c string) bool { return c == ".." || c == "." }) {
			continue
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// parseCatFileBatch splits n `git cat-file --batch --follow-symlinks` replies,
// returning each blob's content and nil for every other reply.
func parseCatFileBatch(out []byte, n int) ([][]byte, error) {
	r := bufio.NewReader(bytes.NewReader(out))
	blobs := make([][]byte, n)
	for i := range blobs {
		header, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("cat-file reply %d: %w", i, err)
		}
		// "<oid> <type> <size>" precedes an object; "<kind> <size>" precedes
		// a dangling/loop/notdir/out-of-tree symlink's path; "<object>
		// missing|ambiguous" carries nothing. <object> is the stdin ref:path,
		// which can hold whitespace ("HEAD@{1 day ago}"), so match the suffix.
		if strings.HasSuffix(header, " missing\n") || strings.HasSuffix(header, " ambiguous\n") {
			continue
		}
		fields := strings.Fields(header)
		if len(fields) != 2 && len(fields) != 3 {
			return nil, fmt.Errorf("cat-file reply %d: unrecognized header %q", i, header)
		}
		size, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			return nil, fmt.Errorf("cat-file reply %d: unrecognized header %q", i, header)
		}
		// +1 for the LF git appends after every payload.
		payload := make([]byte, size+1)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, fmt.Errorf("cat-file reply %d: %w", i, err)
		}
		if len(fields) == 3 && fields[1] == "blob" {
			blobs[i] = payload[:size]
		}
	}
	return blobs, nil
}

// ResolveRef confirms ref resolves to a tree in repoDir without materializing
// anything. It reports a broken repoDir or missing ref as itself, not as
// every config file being absent.
func ResolveRef(repoDir, ref string) error {
	// `git -C ""` is a documented no-op, so an empty repoDir would silently
	// resolve ref against whatever repo the process cwd sits in.
	if repoDir == "" {
		return fmt.Errorf("resolve ref %q: no repo dir given", ref)
	}
	if out, verr := exec.Command("git", "-C", repoDir, "rev-parse", "--verify", ref+"^{tree}").CombinedOutput(); verr != nil {
		return fmt.Errorf("resolve ref %q in repo %q: %w: %s", ref, repoDir, verr, out)
	}
	return nil
}

// UncoveredHostsFromGitRef is UncoveredHosts for a ref inside a git repo
// rather than a checkout on disk, so the result reflects what ref has committed
// and nothing an uncommitted or divergent working tree might contribute.
func UncoveredHostsFromGitRef(repoDir, ref string, covered []string, rows []ecosystem.Strategy) ([]string, error) {
	declared, _, err := ExtractFromGitRef(repoDir, ref, rows)
	if err != nil {
		return nil, err
	}
	return uncoveredHosts(declared, covered), nil
}

// ExtractFromGitRef is Extract for a ref: it materializes the committed
// configs and reads them with the nested paths the snapshot wrote, since a
// snapshot dir is no work tree for Extract to ask git about.
func ExtractFromGitRef(repoDir, ref string, rows []ecosystem.Strategy) ([]ecosystem.Declaration, []ecosystem.Note, error) {
	dir, nested, cleanup, err := materialize(repoDir, ref, rows)
	defer cleanup()
	if err != nil {
		return nil, nil, err
	}
	return extract(dir, rows, nested)
}
