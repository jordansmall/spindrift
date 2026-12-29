package gitexec

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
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

// Remote is one network repository a host-side clone reads. Every clone runs
// bounded (RunBounded) with the credential applied through the environment,
// so a stalled transport cannot hang the host and a token never reaches argv,
// the URL or a config file, provided the caller's url carries no userinfo.
// Remote offers no way to run an arbitrary command and no unbounded path.
type Remote struct {
	name    string
	url     string
	cred    Credential
	timeout time.Duration
}

// NewRemote returns a Remote for url. name prefixes its errors (the caller's
// own name, such as "github"); timeout bounds each clone, and a non-positive
// timeout expires at once rather than meaning unbounded.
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
	return r.run(op, append(args, r.url, dir))
}

// BareClone mirrors the remote into dir as a bare repository. The pins are
// command-scope (-c), so nothing is persisted into the mirror's config.
func (r Remote) BareClone(op, dir string) error {
	args := append(NoAutoMaintenance("-c"), "clone", "--bare", r.url, dir)
	return r.run(op, args)
}

func (r Remote) run(op string, args []string) error {
	out, err := RunBounded(r.timeout, func(ctx context.Context) *exec.Cmd {
		return r.cred.Apply(exec.CommandContext(ctx, "git", args...), r.url)
	})
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %s: git clone %s: %w", r.name, op, RedactURLCredentials(r.url), err)
	}
	return fmt.Errorf("%s: %s: git clone %s: %w%s", r.name, op, RedactURLCredentials(r.url), r.cred.Explain(err, out, r.url), RedactedOutputTail(out))
}
