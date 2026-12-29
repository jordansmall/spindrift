package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CloneShape is what a Remote.Clone leaves behind.
type CloneShape int

const (
	// ClonePlain is git's default clone.
	ClonePlain CloneShape = iota
	// CloneAllBranches adds --no-single-branch, stating the all-branches result
	// outright; without --depth it leaves the same refs as ClonePlain.
	CloneAllBranches
)

// FetchShape is what a Remote.Fetch does beyond fetching the refspec.
type FetchShape int

const (
	// FetchPlain is git's default fetch.
	FetchPlain FetchShape = iota
	// FetchPrune mirrors the refspec, deleting local refs the remote dropped.
	FetchPrune
	// FetchShallow fetches the refspec at depth 1.
	FetchShallow
)

// Remote is one network repository a host reads or writes: clone, mirror,
// fetch, ls-remote, push and force push. Every operation runs bounded
// (RunBounded) with the credential applied through the environment, so a
// stalled transport cannot hang the host and a token never reaches argv, the
// URL or a config file, provided the caller's url carries no userinfo. Remote
// offers no way to run an arbitrary command and no unbounded path. An operation
// also ends, its process group killed, when the context given to WithContext
// is cancelled, except RefreshMirror's local branch check, which has no context.
type Remote struct {
	name    string
	url     string
	cred    Credential
	timeout time.Duration
	gitArgs []string
	ctx     context.Context // nil means context.Background()
}

// NewRemote returns a Remote for url. name prefixes its errors (the caller's
// own name, such as "github"); ForcePush errors carry no prefix, and the
// caller adds its own. timeout bounds each operation, and a
// non-positive timeout expires at once rather than meaning unbounded.
func NewRemote(name, url string, cred Credential, timeout time.Duration) Remote {
	return Remote{name: name, url: url, cred: cred, timeout: timeout}
}

// WithGitArgs returns r with leading git options (such as -c key=value) placed
// before every subcommand it runs. The slice is copied.
func (r Remote) WithGitArgs(args ...string) Remote {
	r.gitArgs = append([]string{}, args...)
	return r
}

// WithContext returns r whose operations also end when ctx is cancelled,
// whichever comes first with the timeout. A cancel is reported as the exec
// failure, not as a timeout. RefreshMirror's local HasBranch check is the one
// step ctx does not reach.
func (r Remote) WithContext(ctx context.Context) Remote {
	r.ctx = ctx
	return r
}

func (r Remote) parent() context.Context {
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

// Clone clones the remote into dir, persisting the no-auto-maintenance pins in
// the clone's config (--config applies them during the clone itself). op names
// the step in the error.
func (r Remote) Clone(op, dir string, shape CloneShape) error {
	args := append([]string{"clone"}, NoAutoMaintenance("--config")...)
	if shape == CloneAllBranches {
		args = append(args, "--no-single-branch")
	}
	_, err := r.run(op, "clone", append(args, r.url, dir))
	return err
}

// RefreshMirror makes dir a bare mirror of every branch on the remote, HEAD at
// baseBranch, initialising dir first when it holds no repository and pruning
// branches the remote has dropped. Its errors name the failing step alone, with
// no name/op prefix. The fetch pins auto gc and maintenance off at command
// scope (-c), so nothing is persisted into the mirror's config.
func (r Remote) RefreshMirror(dir, baseBranch string) error {
	redacted := RedactURLCredentials(r.url)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); os.IsNotExist(err) {
		if err := runLocalStep(r.parent(), r.timeout, "init mirror", "init", "--bare", dir); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("stat mirror %s: %w", dir, err)
	}
	if err := r.fetch("refresh mirror", dir, []string{"--prune", "--force"}, "+refs/heads/*:refs/heads/*"); err != nil {
		var re *RemoteError
		if !errors.As(err, &re) {
			return err
		}
		return fmt.Errorf("fetch %s: %w", redacted, re.Detail())
	}
	if ok, err := HasBranch(dir, baseBranch); err != nil {
		return fmt.Errorf("verify base branch %q: %w", baseBranch, err)
	} else if !ok {
		msg := fmt.Sprintf("base branch %q is not on the remote %s", baseBranch, redacted)
		if def := r.defaultBranch(); def != "" {
			msg += fmt.Sprintf(", whose default branch is %q", def)
		}
		return errors.New(msg)
	}
	return runLocalStep(r.parent(), r.timeout, "set mirror HEAD", "-C", dir, "symbolic-ref", "HEAD", "refs/heads/"+baseBranch)
}

// defaultBranch is the branch the remote's HEAD points at, or "" when it
// cannot be read: it only decorates an error, so a failure here must not mask it.
func (r Remote) defaultBranch() string {
	out, err := r.run("read default branch", "ls-remote", []string{"ls-remote", "--symref", r.url, "HEAD"})
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if name, _, found := strings.Cut(ref, "\t"); found {
				return name
			}
		}
	}
	return ""
}

// Fetch runs git fetch of refspec from the remote in dir, leaving FETCH_HEAD.
func (r Remote) Fetch(op, dir, refspec string, shape FetchShape) error {
	var flags []string
	switch shape {
	case FetchPrune:
		flags = []string{"--prune"}
	case FetchShallow:
		flags = []string{"--depth=1"}
	}
	return r.fetch(op, dir, flags, refspec)
}

func (r Remote) fetch(op, dir string, flags []string, refspecs ...string) error {
	args := append(append([]string{"fetch"}, flags...), r.url)
	_, err := r.run(op, "fetch", GuardedArgs(dir, append(args, refspecs...)...))
	return err
}

// Push runs git push of refspecs to the remote from dir. It is never forced.
func (r Remote) Push(op, dir string, refspecs ...string) error {
	_, err := r.run(op, "push", GuardedArgs(dir, append([]string{"push", r.url}, refspecs...)...))
	return err
}

// PushLease pushes src to ref on the remote from dir, accepted only while the
// remote's ref still holds old ("" meaning absent), so a concurrent writer's
// move makes it fail rather than be overwritten.
func (r Remote) PushLease(op, dir, src, ref, old string) error {
	_, err := r.run(op, "push", GuardedArgs(dir, "push", r.url, "--force-with-lease="+ref+":"+old, src+":"+ref))
	return err
}

// LsRemote runs git ls-remote with patterns after the url. heads restricts it
// to branch heads and makes git exit 2 when none match. It returns git's
// combined output even on failure, and a failure wraps the *exec.ExitError, so
// a caller can read the exit code through errors.As.
func (r Remote) LsRemote(op string, heads bool, patterns ...string) ([]byte, error) {
	args := []string{"ls-remote"}
	if heads {
		args = append(args, "--exit-code", "--heads")
	}
	return r.run(op, "ls-remote", append(append(args, r.url), patterns...))
}

// ForcePush runs `git push --force-with-lease extraArgs...` in dir, with the
// credential scoped to the Remote's url; the push target is whatever extraArgs
// and dir's remotes name. An extraArg naming a program for git to run
// (--receive-pack, --exec) is refused without running git. The returned output
// is git's raw combined output, unredacted, so the caller can classify forge
// stderr markers; the caller redacts it before embedding it in an error. An
// overrun's error wraps context.DeadlineExceeded.
func (r Remote) ForcePush(dir string, extraArgs ...string) ([]byte, error) {
	for _, a := range extraArgs {
		if strings.HasPrefix(a, "--receive-pack") || strings.HasPrefix(a, "--exec") {
			return nil, fmt.Errorf("gitexec: ForcePush refuses %q: it names a program for git to run", a)
		}
	}
	args := append([]string{"-C", dir, "push", "--force-with-lease"}, extraArgs...)
	out, err := r.git(args)
	return out, r.cred.Explain(err, out, r.url)
}

// RefID returns the object id the remote holds for ref, or "" when it holds
// none. Only stdout is parsed, so a transport warning on stderr cannot be
// mistaken for an id; a failure's RemoteError Output is git's stderr.
func (r Remote) RefID(op, ref string) (string, error) {
	const verb = "ls-remote"
	out, err := runBoundedStdout(r.parent(), r.timeout, func(ctx context.Context) *exec.Cmd {
		return r.command(ctx, []string{verb, r.url, ref})
	})
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		var stderr []byte
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			stderr = ee.Stderr
		}
		return "", r.fail(op, verb, err, stderr)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "", nil
	}
	return fields[0], nil
}

// RemoteError is a failed Remote operation. Its text names the caller, the op
// and the git verb, with the url and git's output redacted. A caller with its
// own established error text rebuilds it from Err and Output.
type RemoteError struct {
	name, op, verb, url string
	cred                Credential
	// Err is RunBounded's failure: a timeout error wrapping
	// context.DeadlineExceeded, or git's *exec.ExitError.
	Err error
	// Output is git's raw combined output (stderr alone for RefID),
	// unredacted; redact it before
	// rendering.
	Output []byte
}

func (e *RemoteError) Error() string {
	redacted := RedactURLCredentials(e.url)
	if errors.Is(e.Err, context.DeadlineExceeded) {
		return fmt.Sprintf("%s: %s: git %s %s: %v", e.name, e.op, e.verb, redacted, e.Err)
	}
	return fmt.Sprintf("%s: %s: git %s %s: %v%s", e.name, e.op, e.verb, redacted, e.Cause(), RedactedOutputTail(e.Output))
}

// Cause is Err with the credential hint added, except on a timeout, which has
// no git output to explain.
func (e *RemoteError) Cause() error {
	if errors.Is(e.Err, context.DeadlineExceeded) {
		return e.Err
	}
	return e.cred.Explain(e.Err, e.Output, e.url)
}

// Detail is Cause followed by git's redacted output, or the bare timeout, which
// has no output to show.
func (e *RemoteError) Detail() error {
	if errors.Is(e.Err, context.DeadlineExceeded) {
		return e.Err
	}
	return fmt.Errorf("%w: %s", e.Cause(), RedactURLCredentials(string(bytes.TrimSpace(e.Output))))
}

func (e *RemoteError) Unwrap() error { return e.Err }

func (r Remote) run(op, verb string, args []string) ([]byte, error) {
	out, err := r.git(args)
	if err == nil {
		return out, nil
	}
	return out, r.fail(op, verb, err, out)
}

// command prompts for nothing: Apply sets GIT_TERMINAL_PROMPT=0 only for a
// credentialed http(s) URL, and a missing credential must fail, not hang.
func (r Remote) command(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{}, r.gitArgs...), args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return r.cred.Apply(cmd, r.url)
}

func (r Remote) fail(op, verb string, err error, out []byte) error {
	return &RemoteError{name: r.name, op: op, verb: verb, url: r.url, cred: r.cred, Err: err, Output: out}
}

// git runs one bounded git command with the credential applied. It reports
// success whenever git itself exited 0: a descendant (an ssh ControlPersist
// master) holding the output pipe surfaces as ErrWaitDelay, or as a timeout
// when the deadline lands inside RunBounded's WaitDelay window, and neither
// says git failed.
func (r Remote) git(args []string) ([]byte, error) {
	var cmd *exec.Cmd
	out, err := runBounded(r.parent(), r.timeout, func(ctx context.Context) *exec.Cmd {
		cmd = r.command(ctx, args)
		return cmd
	}, (*exec.Cmd).CombinedOutput)
	if err != nil && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return out, nil
	}
	return out, err
}

// runLocalStep runs a git step that touches only the local mirror: bounded, but
// with no credential and no remote url in its error, which names step alone.
func runLocalStep(parent context.Context, timeout time.Duration, step string, args ...string) error {
	out, err := runBounded(parent, timeout, func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "git", args...)
	}, (*exec.Cmd).CombinedOutput)
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", step, err)
	}
	return fmt.Errorf("%s: %w: %s", step, err, bytes.TrimSpace(out))
}
