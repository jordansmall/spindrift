// Package gitexec holds the git-invocation conventions shared across
// packages: command building, bounded and credentialed remote operations, and
// error redaction.
package gitexec

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Cmd builds a git command from a fresh copy of gitArgs followed by args.
// GIT_TERMINAL_PROMPT=0 makes a missing credential fail fast, not hang.
func Cmd(gitArgs []string, args ...string) *exec.Cmd {
	full := append(append([]string{}, gitArgs...), args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}

var noAutoMaintenance = [][2]string{{"gc.auto", "0"}, {"maintenance.auto", "false"}}

// HasBranch reports whether dir holds refs/heads/<branch> resolving to a
// commit. Nothing else checks the base branch, so a missing one otherwise
// surfaces only as a failed checkout inside the Box.
func HasBranch(dir, branch string) (bool, error) {
	out, err := Cmd(nil, "-C", dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}").CombinedOutput()
	if err == nil {
		return true, nil
	}
	// --quiet exits 1 with no output for a ref that does not resolve.
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git rev-parse in %s: %w: %s", dir, err, bytes.TrimSpace(out))
}

// NoAutoMaintenanceConfig returns the config pairs that keep a detached auto
// gc or maintenance run from outliving a scratch clone and racing its cleanup.
func NoAutoMaintenanceConfig() [][2]string {
	return append([][2]string{}, noAutoMaintenance...)
}

// NoAutoMaintenance returns those pairs as flag key=value arguments, each
// preceded by flag ("-c" per invocation, "--config" to persist at clone time).
// The slice is fresh each call, so callers may append to it.
func NoAutoMaintenance(flag string) []string {
	args := make([]string, 0, 2*len(noAutoMaintenance))
	for _, kv := range noAutoMaintenance {
		args = append(args, flag, kv[0]+"="+kv[1])
	}
	return args
}

// GuardedArgs returns the argv for a git command run in dir with auto gc and
// maintenance off for that invocation: -C dir, the guard, then args. The slice
// is fresh each call.
func GuardedArgs(dir string, args ...string) []string {
	return append(append([]string{"-C", dir}, NoAutoMaintenance("-c")...), args...)
}

// OutputErr wraps err from a git command run with Output(), appending any
// captured stderr unredacted: for a remote git command, which can echo a
// tokened URL, use RedactURLCredentials instead.
func OutputErr(prefix string, err error, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return fmt.Errorf("%s: %s: %w: %s", prefix, msg, err, bytes.TrimSpace(exitErr.Stderr))
	}
	return fmt.Errorf("%s: %s: %w", prefix, msg, err)
}

// IsCheckoutTop reports whether dir is the top of its own git checkout. A dir
// that is merely not a checkout is ordinary; a missing git is not, and would
// otherwise pass for "not a checkout" everywhere, so it is an error.
func IsCheckoutTop(dir string) (bool, error) {
	out, err := Cmd(nil, "-C", dir, "rev-parse", "--show-toplevel").Output()
	if errors.Is(err, exec.ErrNotFound) {
		return false, err
	}
	if err != nil {
		return false, nil
	}
	top, errTop := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	want, errDir := filepath.EvalSymlinks(dir)
	return errTop == nil && errDir == nil && top == want, nil
}
