package dispatchrecord

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// churnWithinWindow reports the share of the lines merge added that git blame
// --first-parent no longer credits to it at end. churn is nil when the lines
// cannot be told; that answer is permanent, so the merge still matures.
func churnWithinWindow(clone, merge, tip string, end time.Time) (churn *float64, matured bool, err error) {
	hasParent, err := hasFirstParent(clone, merge)
	if err != nil {
		return nil, false, err
	}
	if !hasParent {
		return nil, true, nil
	}
	added, total, err := addedLines(clone, merge)
	if err != nil {
		return nil, false, err
	}
	if total == 0 {
		return nil, true, nil
	}

	out, err := runGit(clone, "", "rev-list", "-1", "--first-parent", "--until="+strconv.FormatInt(end.Unix(), 10), tip)
	if err != nil {
		return nil, false, err
	}
	state := strings.TrimSpace(out)
	if state == "" {
		return nil, true, nil
	}
	firstParentLine, err := runGit(clone, "", "rev-list", "--first-parent", state, "^"+merge+"^1")
	if err != nil {
		return nil, false, err
	}
	if !slices.Contains(strings.Fields(firstParentLine), merge) {
		return nil, true, nil
	}

	// The rename diff is exhaustive and costs deletions times additions, so it
	// runs only once an added path is no longer a file at state.
	var renames map[string]string
	scanned := false
	surviving := 0
	for path, n := range added {
		blob, err := isBlobAt(clone, state, path)
		if err != nil {
			return nil, false, err
		}
		blamed := path
		if !blob {
			if !scanned {
				if renames, err = findLaterRenames(clone, merge, state); err != nil {
					return nil, false, err
				}
				scanned = true
			}
			moved, ok := renames[path]
			if !ok {
				continue
			}
			// Without -B or -C, git pairs a rename only between files, so the
			// destination needs no blob check of its own.
			blamed = moved
		}
		kept, err := survivingLines(clone, state, blamed, merge)
		if err != nil {
			return nil, false, err
		}
		// Blame's rename detection can disagree with numstat's, so a path never
		// keeps more lines than the merge added there.
		surviving += min(kept, n)
	}
	v := float64(total-surviving) / float64(total)
	return &v, true, nil
}

// addedLines sums the lines merge added over its first parent per path, and in
// total. Binary files have no line count and are skipped. Submodule pointers
// are skipped too: numstat counts a gitlink as one line, but its commit is not
// in the clone, so blame could never credit it. Renames are detected (-M, not
// the user's diff.renames) so a moved file's unchanged lines are not "added".
func addedLines(clone, merge string) (map[string]int, int, error) {
	out, err := runGit(clone, "", "diff", "--numstat", "--ignore-submodules", "-M", "-l0", "-z", merge+"^1", merge)
	if err != nil {
		return nil, 0, err
	}
	added := map[string]int{}
	total := 0
	tokens := strings.Split(out, "\x00")
	for i := 0; i < len(tokens); i++ {
		entry := tokens[i]
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "\t", 3)
		if len(parts) != 3 {
			return nil, 0, fmt.Errorf("dispatchrecord: numstat entry %q", entry)
		}
		path := parts[2]
		if path == "" {
			// A rename's path field is empty; the old and new paths follow as
			// their own NUL-separated tokens.
			if i+2 >= len(tokens) {
				return nil, 0, fmt.Errorf("dispatchrecord: numstat rename entry %q", entry)
			}
			path = tokens[i+2]
			i += 2
		}
		if parts[0] == "-" {
			continue
		}
		n, err := strconv.Atoi(parts[0])
		if err != nil {
			return nil, 0, fmt.Errorf("dispatchrecord: numstat entry %q: %w", entry, err)
		}
		if n > 0 {
			added[path] = n
			total += n
		}
	}
	return added, total, nil
}

// findLaterRenames is laterRenames, swapped by tests to count its calls; a test
// that swaps it must not run in parallel.
var findLaterRenames = laterRenames

// laterRenames maps each path merge..state renamed away to where it went, so a
// moved file's lines are blamed at their new path. The rename limit stays
// unbounded (-l0) on purpose: past a limit git skips inexact pairing with exit
// 0 and only a stderr warning, so renames would vanish and churn inflate.
func laterRenames(clone, merge, state string) (map[string]string, error) {
	out, err := runGit(clone, "", "diff", "-M", "-l0", "-z", "--name-status", "--diff-filter=R", merge, state)
	if err != nil {
		return nil, err
	}
	renames := map[string]string{}
	tokens := strings.Split(out, "\x00")
	for i := 0; i+2 < len(tokens); i += 3 {
		if !strings.HasPrefix(tokens[i], "R") {
			return nil, fmt.Errorf("dispatchrecord: name-status entry %q", tokens[i])
		}
		renames[tokens[i+1]] = tokens[i+2]
	}
	return renames, nil
}

// isBlobAt reports whether path is a regular file (a blob) at state. A path
// absent at state, or no longer a file there, is not.
func isBlobAt(clone, state, path string) (bool, error) {
	// cat-file -e exits 128 for a missing path, the same as for a corrupt store,
	// so an ls-tree that lists nothing is the only unambiguous "absent". A path
	// replaced by a directory or submodule is listed too, but blame cannot read it.
	listed, err := runGit(clone, "", "ls-tree", "-z", state, "--", path)
	if err != nil {
		return false, err
	}
	isBlob := false
	for _, entry := range strings.Split(listed, "\x00") {
		// Each entry is "<mode> <type> <object>\t<path>".
		meta, entryPath, ok := strings.Cut(entry, "\t")
		if ok && entryPath == path {
			fields := strings.Fields(meta)
			isBlob = len(fields) == 3 && fields[1] == "blob"
		}
	}
	return isBlob, nil
}

// survivingLines counts the lines of path, a blob at state, that first-parent
// blame credits to merge.
func survivingLines(clone, state, path, merge string) (int, error) {
	out, err := runGit(clone, "", "blame", "--first-parent", "--porcelain", state, "--", path)
	if err != nil {
		return 0, err
	}
	// Porcelain gives each line a "<sha> <orig> <final>" header and then the
	// line itself behind a tab, so a line is counted against the latest header.
	n := 0
	var sha string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "\t") {
			if sha == merge {
				n++
			}
		} else if f := firstField(line); fullSHA.MatchString(f) {
			sha = f
		}
	}
	return n, nil
}

func firstField(line string) string {
	f, _, _ := strings.Cut(line, " ")
	return f
}

// hasFirstParent reports whether merge has a first parent in the clone; a
// shallow clone's boundary commit looks parentless.
func hasFirstParent(clone, merge string) (bool, error) {
	return gitTest(clone, "rev-parse", "--verify", "--quiet", merge+"^1^{commit}")
}
