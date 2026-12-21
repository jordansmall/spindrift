package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/gitexec"
)

// seedTimeout bounds each git step of SeedMirror; a var so a test can shrink it.
var seedTimeout = gitexec.CloneTimeout

// SeedMirror makes dir a bare mirror of every branch on remoteURL, HEAD at
// baseBranch: the per-Pass mirror a read-only Box clones from (issue #6898),
// because that Box holds no credential for the remote. All heads, not just the
// base, so an agent branch already on the remote reaches the Box for branch
// recovery. A userinfo token in remoteURL is presented out of band, never on
// argv or in the mirror's config.
func SeedMirror(remoteURL, baseBranch, dir string) error {
	cleanURL, cred := gitexec.SplitCredential(remoteURL)
	redacted := forge.RedactURLCredentials(cleanURL)

	run := func(step string, args ...string) error {
		out, err := gitexec.RunBounded(seedTimeout, func(ctx context.Context) *exec.Cmd {
			return cred.Apply(exec.CommandContext(ctx, "git", args...), cleanURL)
		})
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("%s: %w", step, err)
			}
			return fmt.Errorf("%s: %w: %s", step, cred.Explain(err, out, redacted), strings.TrimSpace(string(out)))
		}
		return nil
	}

	if _, err := os.Stat(filepath.Join(dir, "HEAD")); os.IsNotExist(err) {
		if err := run("init mirror", "init", "--bare", dir); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("stat mirror %s: %w", dir, err)
	}
	fetch := gitexec.GuardedArgs(dir,
		"fetch", "--prune", "--force", cleanURL, "+refs/heads/*:refs/heads/*")
	if err := run("fetch "+redacted, fetch...); err != nil {
		return err
	}
	if ok, err := gitexec.HasBranch(dir, baseBranch); err != nil {
		return fmt.Errorf("verify base branch %q: %w", baseBranch, err)
	} else if !ok {
		return fmt.Errorf("base branch %q is not on the remote %s", baseBranch, redacted)
	}
	baseRef := "refs/heads/" + baseBranch
	return run("set mirror HEAD", "-C", dir, "symbolic-ref", "HEAD", baseRef)
}
