package gitexec

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// CloneTimeout is the default bound for one host-side network git operation (a
// clone, fetch, ls-remote, push or force push), sized for a cold clone of a
// large repository.
const CloneTimeout = 5 * time.Minute

// boundedWaitDelay bounds how long a killed command waits on a pipe a
// grandchild still holds.
const boundedWaitDelay = time.Second

// RunBounded runs the command build returns and returns its combined output.
// The command is bounded by timeout and runs in its own process group, killed
// whole on overrun so a transport child (ssh) cannot outlive it. An overrun
// returns an error wrapping context.DeadlineExceeded; any other failure is the
// exec error unchanged. The group is not the caller's, so a terminal Ctrl-C no
// longer reaches the command.
func RunBounded(timeout time.Duration, build func(ctx context.Context) *exec.Cmd) ([]byte, error) {
	return runBounded(timeout, build, (*exec.Cmd).CombinedOutput)
}

// runBoundedStdout is RunBounded returning stdout alone, for output a caller
// parses; a failing command's stderr rides on the error's *exec.ExitError.
func runBoundedStdout(timeout time.Duration, build func(ctx context.Context) *exec.Cmd) ([]byte, error) {
	return runBounded(timeout, build, (*exec.Cmd).Output)
}

func runBounded(timeout time.Duration, build func(ctx context.Context) *exec.Cmd, collect func(*exec.Cmd) ([]byte, error)) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := build(ctx)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// A descendant that escaped the group must not hold the output pipe open.
	cmd.WaitDelay = boundedWaitDelay
	out, err := collect(cmd)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, fmt.Errorf("timed out after %s: %w", timeout, ctx.Err())
	}
	return out, err
}
