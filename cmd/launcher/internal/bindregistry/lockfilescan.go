package bindregistry

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"spindrift.dev/launcher/internal/ecosystem"
)

// LockfileHit is one git-tracked lockfile pinning the run's Forwarder URL, a
// stale pin left by a prior run or a manual edit (issue #3199).
type LockfileHit struct {
	Path       string // repo-relative
	Ecosystem  string
	MatchedURL string
}

// ScanLockfilesForForwarder reports every git-tracked lockfile under repoDir
// whose working-tree content or HEAD blob contains the literal
// "127.0.0.1:<port>". The HEAD blob is what bundle-out ships: with the
// lockfile filter armed the working tree names the Forwarder by design, and
// once disarmed it can read clean while HEAD still carries a stale pin. It
// matches by basename across every tracked path, since lockfiles nest in
// workspace members and nested Go modules. One hit per path; hits come in
// Strategies order, then path order. Only the HEAD tip is read: a pin fixed by
// a later commit still ships in the bundle history, and a staged `git rm`
// leaves ls-files while HEAD still holds the pin; neither is flagged.
func ScanLockfilesForForwarder(repoDir string, port int, rows []ecosystem.Strategy) ([]LockfileHit, error) {
	needle := fmt.Sprintf("127.0.0.1:%d", port)

	paths, err := trackedPaths(repoDir)
	if err != nil {
		return nil, err
	}

	rowPaths := make([][]string, len(rows))
	var candidates []string
	seen := map[string]bool{}
	for i, row := range rows {
		names := make(map[string]bool, len(row.LockfileNames))
		for _, name := range row.LockfileNames {
			names[name] = true
		}
		for _, path := range paths {
			if !names[filepath.Base(path)] {
				continue
			}
			rowPaths[i] = append(rowPaths[i], path)
			if !seen[path] {
				seen[path] = true
				candidates = append(candidates, path)
			}
		}
	}
	headPinned, err := headBlobsContaining(repoDir, candidates, needle)
	if err != nil {
		return nil, err
	}

	var hits []LockfileHit
	for i, row := range rows {
		for _, path := range rowPaths[i] {
			pinned := headPinned[path]
			content, err := os.ReadFile(filepath.Join(repoDir, path))
			switch {
			case err == nil:
				pinned = pinned || strings.Contains(string(content), needle)
			case os.IsNotExist(err):
				// Tracked but absent from the working tree (deleted,
				// sparse checkout); only the HEAD blob can still pin it.
			default:
				return nil, err
			}

			if pinned {
				hits = append(hits, LockfileHit{
					Path:       path,
					Ecosystem:  row.Name,
					MatchedURL: needle,
				})
			}
		}
	}

	return hits, nil
}

// headBlobsContaining returns the paths whose HEAD blob contains needle, read
// through one `git cat-file --batch`. A path absent from HEAD (or a repo with
// no HEAD commit yet) has no blob and is not an error. A path containing a
// newline cannot be named on --batch's line input, so it is skipped.
func headBlobsContaining(repoDir string, paths []string, needle string) (map[string]bool, error) {
	var asked []string
	for _, p := range paths {
		if !strings.ContainsRune(p, '\n') {
			asked = append(asked, p)
		}
	}
	found := map[string]bool{}
	if len(asked) == 0 {
		return found, nil
	}

	cmd := exec.Command("git", "-C", repoDir, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// Feed requests concurrently so a full stdout pipe cannot stall the writes.
	writeErr := make(chan error, 1)
	go func() {
		w := bufio.NewWriter(stdin)
		var err error
		for _, p := range asked {
			if _, err = fmt.Fprintf(w, "HEAD:%s\n", p); err != nil {
				break
			}
		}
		if err == nil {
			err = w.Flush()
		}
		if cerr := stdin.Close(); err == nil {
			err = cerr
		}
		writeErr <- err
	}()

	r := bufio.NewReader(stdout)
	readErr := readBatchBlobs(r, asked, needle, found)
	_, drainErr := io.Copy(io.Discard, r)
	waitErr := cmd.Wait()
	wErr := <-writeErr
	for _, err := range []error{readErr, waitErr, wErr, drainErr} {
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

// readBatchBlobs consumes one `git cat-file --batch` reply per path from r and
// records in found each blob containing needle.
func readBatchBlobs(r *bufio.Reader, paths []string, needle string, found map[string]bool) error {
	for _, p := range paths {
		header, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		// Present: "<sha> <type> <size>". Absent: "<input> missing",
		// where the input may itself contain spaces.
		fields := strings.Fields(header)
		if len(fields) > 0 && fields[len(fields)-1] == "missing" {
			continue
		}
		if len(fields) != 3 {
			return fmt.Errorf("git cat-file --batch: unexpected reply %q", strings.TrimSpace(header))
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return fmt.Errorf("git cat-file --batch: bad size in reply %q: %w", strings.TrimSpace(header), err)
		}
		content := make([]byte, size+1) // trailing LF after the content
		if _, err := io.ReadFull(r, content); err != nil {
			return err
		}
		if fields[1] == "blob" && strings.Contains(string(content), needle) {
			found[p] = true
		}
	}
	return nil
}

// trackedPaths returns every git-tracked path under repoDir, repo-relative.
// -z keeps the output NUL-separated, since a tracked path can contain a
// newline. Empty output means an empty repo, not an error.
func trackedPaths(repoDir string) ([]string, error) {
	cmd := exec.Command("git", "-C", repoDir, "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	raw := strings.Split(string(out), "\x00")
	paths := make([]string, 0, len(raw))
	for _, p := range raw {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}
