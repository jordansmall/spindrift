package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/gitplumbing"
	"spindrift.dev/launcher/internal/gitexec"
)

// gitOutputWaitDelay bounds Cmd.WaitDelay for the git calls that capture output
// directly (Merge's local merge and Rebase's local rebase). A hook's
// grandchild can hold the output pipe open after git exits, and a killed git's
// child can hold it past the context deadline; without WaitDelay, Run blocks
// until that child exits. ErrWaitDelay means git itself exited 0.
const gitOutputWaitDelay = time.Second

// gitClient is the push-only Code Forge adapter for a plain git remote
// (self-hosted git, gitea, GitLab-without-MRs, a bare server repo). It has no
// PR or CI concept, so it implements forge.CodeForge only, never PRForge, and
// Merge/Rebase land code by pushing directly to the remote.
type gitClient struct {
	// remoteURL never carries userinfo: newGitClient splits it into cred, which
	// Rebase's and RelayBundle's force pushes present out of band
	// (gitexec.Credential.Apply); both run outside remote.
	remoteURL  string
	cred       gitexec.Credential
	baseBranch string
	userName   string
	userEmail  string
	// remote runs every clone, fetch, push and ls-remote but the force pushes
	// above; built after the options apply, since WithCredential replaces cred.
	remote gitexec.Remote
	// timeout bounds each local git subprocess and the force push, not a whole
	// Merge or Rebase, so a sequence of calls can take a small multiple of it
	// in the worst case.
	timeout time.Duration
}

// Option configures optional gitClient behavior.
type Option func(*gitClient)

// WithCredential sets the credential presented to the remote, for a caller
// that holds the token apart from the URL. It overrides any credential
// newGitClient split out of a userinfo-bearing URL.
func WithCredential(cred gitexec.Credential) Option {
	return func(g *gitClient) { g.cred = cred }
}

// NewGitClient returns a forge.CodeForge backed by a plain git remote URL.
// baseBranch is the target branch Merge pushes onto for MERGE_MODE=immediate.
// userName and userEmail set the commit identity on Merge's throwaway clone,
// because ambient host git config may be unset on a bare CI runner and a merge
// commit needs a committer.
func NewGitClient(remoteURL, baseBranch, userName, userEmail string, opts ...Option) forge.CodeForge {
	return newGitClient(remoteURL, baseBranch, userName, userEmail, gitexec.CloneTimeout, opts...)
}

// newGitClient is NewGitClient with the per-subprocess bound exposed, so a test
// can shrink it.
func newGitClient(remoteURL, baseBranch, userName, userEmail string, timeout time.Duration, opts ...Option) *gitClient {
	cleanURL, cred := gitexec.SplitCredential(remoteURL)
	g := &gitClient{
		remoteURL:  cleanURL,
		cred:       cred,
		baseBranch: baseBranch,
		userName:   userName,
		userEmail:  userEmail,
		timeout:    timeout,
	}
	for _, opt := range opts {
		opt(g)
	}
	g.remote = gitexec.NewRemote("git", cleanURL, g.cred, timeout)
	return g
}

// validateGitRef rejects a ref git would parse as an option. Merge and Rebase
// take branch names from the Box's untrusted SPINDRIFT_OUTCOME line, so without
// this check a value like "--upload-pack=<cmd>" runs arbitrary commands on the
// launcher host via git fetch or git checkout.
func validateGitRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return fmt.Errorf("invalid git ref %q", ref)
	}
	return nil
}

// cloneToTemp clones the remote into a fresh temp directory and returns a helper
// that runs git -C <dir> <args...> for local steps, plus a cleanup func the
// caller must defer. op names the clone in its error.
func cloneToTemp(remote gitexec.Remote, op, prefix string) (dir string, gitIn func(ctx context.Context, args ...string) *exec.Cmd, cleanup func(), err error) {
	dir, err = os.MkdirTemp("", prefix)
	if err != nil {
		return "", nil, nil, fmt.Errorf("mkdtemp: %w", err)
	}
	cleanup = func() { os.RemoveAll(dir) }

	if err := remote.Clone(op, dir, gitexec.ClonePlain); err != nil {
		cleanup()
		return "", nil, nil, err
	}
	gitIn = func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", gitexec.GuardedArgs(dir, args...)...)
	}
	return dir, gitIn, cleanup, nil
}

// remoteStep reports a failed Remote operation as "git <step>: <raw error>",
// the text the forge reported before it ran network git through gitexec.Remote.
func remoteStep(err error, step string) error {
	var re *gitexec.RemoteError
	if !errors.As(err, &re) {
		return err
	}
	return fmt.Errorf("git %s: %w", step, re.Err)
}

// cloneErr reports a failed clone as "git clone <url>: <cause>", where cause
// carries the credential hint but not git's output. A nil err passes through
// as nil.
func (g *gitClient) cloneErr(err error) error {
	var re *gitexec.RemoteError
	if !errors.As(err, &re) {
		return err
	}
	return fmt.Errorf("git clone %s: %w", gitexec.RedactURLCredentials(g.remoteURL), re.Cause())
}

// runGit runs a local git step against gitIn's clone via gitexec.RunBounded,
// which bounds it by g.timeout and reports a timeout distinctly from any other failure.
func (g *gitClient) runGit(gitIn func(ctx context.Context, args ...string) *exec.Cmd, args ...string) error {
	_, err := gitexec.RunBounded(g.timeout, func(ctx context.Context) *exec.Cmd {
		return gitIn(ctx, args...)
	})
	// ErrWaitDelay means git exited 0 with a descendant still holding the pipe.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// setCommitIdentity keeps Merge and Rebase off ambient host git config, which
// may be unset on a bare CI runner.
func (g *gitClient) setCommitIdentity(gitIn func(ctx context.Context, args ...string) *exec.Cmd) error {
	if err := g.runGit(gitIn, "config", "user.name", g.userName); err != nil {
		return err
	}
	if err := g.runGit(gitIn, "config", "user.email", g.userEmail); err != nil {
		return err
	}
	return nil
}

// Merge lands branch onto baseBranch by cloning the remote, merging branch in,
// and pushing the result. It returns forge.ErrMergeConflict when the merge
// cannot complete automatically, so callers retry via Rebase as they do for
// the github adapter.
func (g *gitClient) Merge(branch string) error {
	if err := validateGitRef(branch); err != nil {
		return err
	}
	dir, gitIn, cleanup, err := cloneToTemp(g.remote, "merge", "spindrift-git-forge-merge-*")
	if err != nil {
		return g.cloneErr(err)
	}
	defer cleanup()

	if err := g.setCommitIdentity(gitIn); err != nil {
		return err
	}
	if err := g.runGit(gitIn, "checkout", g.baseBranch); err != nil {
		return err
	}
	if err := g.remote.Fetch("merge", dir, branch, gitexec.FetchPlain); err != nil {
		return remoteStep(err, "fetch origin "+branch)
	}

	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	defer cancel()
	var out bytes.Buffer
	mergeCmd := gitIn(ctx, "merge", "--no-ff", "FETCH_HEAD")
	mergeCmd.Stdout = &out
	mergeCmd.Stderr = &out
	mergeCmd.WaitDelay = gitOutputWaitDelay
	if err := mergeCmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		// A fresh context: the merge's own may already have expired. A failed
		// probe falls through to the wrapped error, which keeps git's output.
		checkCtx, checkCancel := context.WithTimeout(context.Background(), g.timeout)
		conflicted, _ := gitplumbing.HasUnmergedPaths(checkCtx, dir)
		checkCancel()
		_ = g.runGit(gitIn, "merge", "--abort")
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("git merge %s: timed out after %s: %w", branch, g.timeout, ctx.Err())
		}
		if conflicted {
			return forge.ErrMergeConflict
		}
		return fmt.Errorf("git merge %s: %w: %s", branch, err, gitexec.RedactURLCredentials(strings.TrimSpace(out.String())))
	}
	if err := g.remote.Push("merge", dir, "HEAD:"+g.baseBranch); err != nil {
		return remoteStep(err, "push origin HEAD:"+g.baseBranch)
	}
	return nil
}

// Rebase rebases branch onto baseBranch and force-pushes it back to the remote.
// It returns forge.ErrMergeConflict only when the rebase stops on a conflict;
// any other failure (e.g. a missing base) is returned as a distinct error.
func (g *gitClient) Rebase(branch string) error {
	if err := validateGitRef(branch); err != nil {
		return err
	}
	dir, gitIn, cleanup, err := cloneToTemp(g.remote, "rebase", "spindrift-git-forge-rebase-*")
	if err != nil {
		return g.cloneErr(err)
	}
	defer cleanup()

	if err := g.setCommitIdentity(gitIn); err != nil {
		return err
	}
	if err := g.runGit(gitIn, "checkout", branch); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	defer cancel()
	var out bytes.Buffer
	rebaseCmd := gitIn(ctx, "rebase", "origin/"+g.baseBranch)
	rebaseCmd.Stdout = &out
	rebaseCmd.Stderr = &out
	rebaseCmd.WaitDelay = gitOutputWaitDelay
	if err := rebaseCmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		// A fresh context: the rebase's own may already have expired. A failed
		// probe falls through to the wrapped error, which keeps git's output.
		checkCtx, checkCancel := context.WithTimeout(context.Background(), g.timeout)
		conflicted, _ := gitplumbing.HasUnmergedPaths(checkCtx, dir)
		checkCancel()
		_ = g.runGit(gitIn, "rebase", "--abort")
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("git rebase origin/%s: timed out after %s: %w", g.baseBranch, g.timeout, ctx.Err())
		}
		if conflicted {
			return forge.ErrMergeConflict
		}
		return fmt.Errorf("git rebase origin/%s: %w: %s", g.baseBranch, err, gitexec.RedactURLCredentials(strings.TrimSpace(out.String())))
	}
	pushCtx, pushCancel := context.WithTimeout(context.Background(), g.timeout)
	defer pushCancel()
	return gitplumbing.GitForcePush(pushCtx, dir, g.cred, g.remoteURL)
}

// BranchExists reports whether branch exists on the remote. Under
// `git ls-remote --exit-code`, exit code 2 means no matching ref rather than a
// failure; any other non-zero exit is a real error. ls-remote patterns
// tail-match and glob, so exit 0 only means some ref matched: the output must
// carry the exact refs/heads/<branch> line.
func (g *gitClient) BranchExists(branch string) (bool, error) {
	if err := validateGitRef(branch); err != nil {
		return false, err
	}
	want := "refs/heads/" + branch
	out, err := g.remote.LsRemote("branch exists", true, want)
	// Remote reads ErrWaitDelay as success, and out can then lose pipe-buffered
	// bytes; that fails closed to "absent", and ls-remote's output here is a
	// single line. out is combined with stderr, but a match is the whole text
	// after the tab, so a stray stderr line never matches.
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if _, ref, ok := strings.Cut(line, "\t"); ok && ref == want {
				return true, nil
			}
		}
		return false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
		return false, nil
	}
	var re *gitexec.RemoteError
	if !errors.As(err, &re) {
		return false, err
	}
	return false, fmt.Errorf("git ls-remote %s: %w", branch, re.Cause())
}

// Probe checks that the configured remote is reachable.
func (g *gitClient) Probe() (string, error) {
	clean := gitexec.RedactURLCredentials(g.remoteURL)
	if _, err := g.remote.LsRemote("probe", false); err != nil {
		var re *gitexec.RemoteError
		if !errors.As(err, &re) {
			return "", fmt.Errorf("%w: %w", forge.ErrRepoNotFound, err)
		}
		if errors.Is(re.Err, context.DeadlineExceeded) {
			return "", fmt.Errorf("%w: timed out after %s: %s", forge.ErrRepoNotFound, g.timeout, clean)
		}
		if explained := g.cred.Explain(re.Err, re.Output, clean); explained != re.Err {
			return "", fmt.Errorf("%w: %w", forge.ErrRepoNotFound, explained)
		}
		return "", fmt.Errorf("%w: %s", forge.ErrRepoNotFound, clean)
	}
	return clean, nil
}
