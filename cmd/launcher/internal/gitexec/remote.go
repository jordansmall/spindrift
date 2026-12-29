package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// Remote is one network repository a host reads or writes: clone, mirror,
// fetch, ls-remote and push. Every operation runs bounded (RunBounded) with the
// credential applied through the environment, so a stalled transport cannot
// hang the host and a token never reaches argv, the URL or a config file,
// provided the caller's url carries no userinfo. Remote offers no way to run an
// arbitrary command and no unbounded path.
type Remote struct {
	name    string
	url     string
	cred    Credential
	timeout time.Duration
}

// NewRemote returns a Remote for url. name prefixes its errors (the caller's
// own name, such as "github"); timeout bounds each operation, and a
// non-positive timeout expires at once rather than meaning unbounded.
func NewRemote(name, url string, cred Credential, timeout time.Duration) Remote {
	return Remote{name: name, url: url, cred: cred, timeout: timeout}
}

// Clone clones the remote into dir, persisting the no-auto-maintenance pins in
// the clone's config (--config applies them during the clone itself). op names
// the step in the error.
func (r Remote) Clone(op, dir string, shape CloneShape) error {
	args := append([]string{"clone"}, NoAutoMaintenance("--config")...)
	if shape == CloneAllBranches {
		args = append(args, "--no-single-branch")
	}
	_, err := r.run(op, "clone", append(args, r.url, dir), false)
	return err
}

// BareClone mirrors the remote into dir as a bare repository. The pins are
// command-scope (-c), so nothing is persisted into the mirror's config.
func (r Remote) BareClone(op, dir string) error {
	args := append(NoAutoMaintenance("-c"), "clone", "--bare", r.url, dir)
	_, err := r.run(op, "clone", args, false)
	return err
}

// RefreshMirror makes dir a bare mirror of every branch on the remote, HEAD at
// baseBranch, initialising dir first when it holds no repository and pruning
// branches the remote has dropped. Its errors name the failing step alone, with
// no name/op prefix: the text its one caller has always reported.
func (r Remote) RefreshMirror(dir, baseBranch string) error {
	redacted := RedactURLCredentials(r.url)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); os.IsNotExist(err) {
		if err := runLocalStep(r.timeout, "init mirror", "init", "--bare", dir); err != nil {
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
		if errors.Is(re.Err, context.DeadlineExceeded) {
			return fmt.Errorf("fetch %s: %w", redacted, re.Err)
		}
		return fmt.Errorf("fetch %s: %w: %s", redacted, re.Cause(), RedactURLCredentials(string(bytes.TrimSpace(re.Output))))
	}
	if ok, err := HasBranch(dir, baseBranch); err != nil {
		return fmt.Errorf("verify base branch %q: %w", baseBranch, err)
	} else if !ok {
		return fmt.Errorf("base branch %q is not on the remote %s", baseBranch, redacted)
	}
	return runLocalStep(r.timeout, "set mirror HEAD", "-C", dir, "symbolic-ref", "HEAD", "refs/heads/"+baseBranch)
}

// Fetch runs git fetch of refspecs from the remote in dir, leaving FETCH_HEAD.
func (r Remote) Fetch(op, dir string, refspecs ...string) error {
	return r.fetch(op, dir, nil, refspecs...)
}

func (r Remote) fetch(op, dir string, flags []string, refspecs ...string) error {
	args := append(append([]string{"fetch"}, flags...), r.url)
	_, err := r.run(op, "fetch", GuardedArgs(dir, append(args, refspecs...)...), true)
	return err
}

// Push runs git push of refspecs to the remote from dir. It is never forced.
func (r Remote) Push(op, dir string, refspecs ...string) error {
	_, err := r.run(op, "push", GuardedArgs(dir, append([]string{"push", r.url}, refspecs...)...), true)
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
	return r.run(op, "ls-remote", append(append(args, r.url), patterns...), true)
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
	// Output is git's raw combined output, unredacted; redact it before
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

func (e *RemoteError) Unwrap() error { return e.Err }

// run executes git bounded. tolerateWaitDelay treats exec.ErrWaitDelay as
// success: git itself exited 0 and only a grandchild held the output pipe open.
func (r Remote) run(op, verb string, args []string, tolerateWaitDelay bool) ([]byte, error) {
	out, err := RunBounded(r.timeout, func(ctx context.Context) *exec.Cmd {
		return r.cred.Apply(exec.CommandContext(ctx, "git", args...), r.url)
	})
	if err == nil || (tolerateWaitDelay && errors.Is(err, exec.ErrWaitDelay)) {
		return out, nil
	}
	return out, &RemoteError{name: r.name, op: op, verb: verb, url: r.url, cred: r.cred, Err: err, Output: out}
}

// runLocalStep runs a git step that touches only the local mirror: bounded, but
// with no credential and no remote url in its error, which names step alone.
func runLocalStep(timeout time.Duration, step string, args ...string) error {
	out, err := RunBounded(timeout, func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "git", args...)
	})
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", step, err)
	}
	return fmt.Errorf("%s: %w: %s", step, err, bytes.TrimSpace(out))
}
