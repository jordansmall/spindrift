package gitexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/testutil"
)

type fixedToken string

func (f fixedToken) Value() string { return string(f) }

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// bareWithTwoBranches returns a bare repository holding main, other and a tag.
func bareWithTwoBranches(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	runGit(t, work, "init", "-q", "-b", "main")
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "base")
	runGit(t, work, "tag", "v1")
	runGit(t, work, "checkout", "-q", "-b", "other")
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "other")
	runGit(t, work, "checkout", "-q", "main")
	bare := filepath.Join(t.TempDir(), "src.git")
	runGit(t, work, "clone", "-q", "--bare", work, bare)
	return bare
}

func TestRemoteCloneShapes(t *testing.T) {
	src := bareWithTwoBranches(t)
	// Without --depth both shapes fetch every branch, so they leave the same refs.
	for name, shape := range map[string]CloneShape{"plain": ClonePlain, "all branches": CloneAllBranches} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "clone")
			if err := NewRemote("test", src, Credential{}, time.Minute).Clone("clone it", dir, shape); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
				t.Errorf("no worktree checkout: %v", err)
			}
			if got := runGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
				t.Errorf("HEAD = %q, want main", got)
			}
			for _, ref := range []string{"refs/remotes/origin/main", "refs/remotes/origin/other", "refs/tags/v1"} {
				runGit(t, dir, "rev-parse", "--verify", "--quiet", ref)
			}
			// Persisted so a later fetch in the clone cannot start a detached gc.
			for _, kv := range NoAutoMaintenanceConfig() {
				if got := runGit(t, dir, "config", "--local", "--get", kv[0]); got != kv[1] {
					t.Errorf("config %s = %q, want %q", kv[0], got, kv[1])
				}
			}
		})
	}
}

func TestRemoteRefreshMirrorLeavesNoPinsInConfig(t *testing.T) {
	src := bareWithTwoBranches(t)
	dir := filepath.Join(t.TempDir(), "mirror.git")
	r := NewRemote("test", src, Credential{}, time.Minute)
	// The second pass takes the refresh path on the existing mirror.
	for pass := 0; pass < 2; pass++ {
		if err := r.RefreshMirror(dir, "main"); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}
	if got := runGit(t, dir, "config", "--get", "core.bare"); got != "true" {
		t.Errorf("core.bare = %q, want true", got)
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range NoAutoMaintenanceConfig() {
		if strings.Contains(string(cfg), kv[0]) {
			t.Errorf("mirror config persists %s:\n%s", kv[0], cfg)
		}
	}
}

func TestRemoteFailureNamesOpAndRedactsCredentials(t *testing.T) {
	const secret = "s3cr3t-token"
	url := "https://oauth2:" + secret + "@127.0.0.1:1/none.git"
	r := NewRemote("test", url, TokenCredential("oauth2", fixedToken(secret)), time.Minute)
	for name, c := range map[string]struct {
		op, verb string
		call     func(op string) error
	}{
		"clone":     {"clone base", "clone", func(op string) error { return r.Clone(op, filepath.Join(t.TempDir(), "c"), ClonePlain) }},
		"fetch":     {"fetch base", "fetch", func(op string) error { return r.Fetch(op, localRepo(t), "+refs/heads/*:refs/heads/*", FetchPlain) }},
		"prune":     {"fetch base", "fetch", func(op string) error { return r.Fetch(op, localRepo(t), "+refs/heads/*:refs/heads/*", FetchPrune) }},
		"shallow":   {"fetch base", "fetch", func(op string) error { return r.Fetch(op, localRepo(t), "+refs/heads/*:refs/heads/*", FetchShallow) }},
		"push":      {"push branch", "push", func(op string) error { return r.Push(op, localRepo(t), "HEAD:refs/heads/x") }},
		"lease":     {"push ledger", "push", func(op string) error { return r.PushLease(op, localRepo(t), "HEAD", "refs/heads/main", "") }},
		"ls-remote": {"list branches", "ls-remote", func(op string) error { _, err := r.LsRemote(op, false); return err }},
		"ref id":    {"check ref", "ls-remote", func(op string) error { _, err := r.RefID(op, "refs/heads/main"); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			err := c.call(c.op)
			if err == nil || !strings.HasPrefix(err.Error(), "test: "+c.op+": git "+c.verb+" ") {
				t.Fatalf("error = %v, want one naming the caller and op", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks the token: %v", err)
			}
			var re *RemoteError
			if !errors.As(err, &re) {
				t.Fatalf("error = %T, want a *RemoteError", err)
			}
			var ee *exec.ExitError
			if re.Err == nil || !errors.As(re.Err, &ee) || len(re.Output) == 0 {
				t.Errorf("RemoteError Err = %v, Output = %q; want git's exit error and its output", re.Err, re.Output)
			}
		})
	}
}

func TestRemoteRefreshMirrorFetchFailureNamesTheStepAndRedactsCredentials(t *testing.T) {
	const secret = "s3cr3t-token"
	r := NewRemote("test", "https://oauth2:"+secret+"@127.0.0.1:1/none.git", TokenCredential("oauth2", fixedToken(secret)), time.Minute)
	err := r.RefreshMirror(filepath.Join(t.TempDir(), "m"), "main")
	if want := "fetch " + RedactURLCredentials(r.url) + ": "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("error = %v, want prefix %q", err, want)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error leaks the token: %v", err)
	}
}

// Serial: a git shim goes on PATH via t.Setenv.
func TestRemoteOperationsAreBoundedAndKillTheWholeProcessGroup(t *testing.T) {
	const secret = "s3cr3t-token"
	r := NewRemote("test", "https://oauth2:"+secret+"@example.invalid/r.git", TokenCredential("oauth2", fixedToken(secret)), 200*time.Millisecond)
	// Made before the shim is on PATH, so the first git call RefreshMirror makes is the fetch.
	mirror := filepath.Join(t.TempDir(), "m.git")
	runGit(t, "", "init", "-q", "--bare", mirror)
	// want is the text the deadline error must carry: the op label, or for
	// RefreshMirror, which takes none, its step.
	cases := map[string]struct {
		want string
		call func(dir string) error
	}{
		"clone": {"stalled clone", func(dir string) error { return r.Clone("stalled clone", dir, ClonePlain) }},
		"all":   {"stalled clone", func(dir string) error { return r.Clone("stalled clone", dir, CloneAllBranches) }},
		"fetch": {"stalled fetch", func(dir string) error { return r.Fetch("stalled fetch", dir, "+refs/heads/*:refs/heads/*", FetchPlain) }},
		"prune": {"stalled prune", func(dir string) error { return r.Fetch("stalled prune", dir, "+refs/heads/*:refs/heads/*", FetchPrune) }},
		"shallow": {"stalled shallow", func(dir string) error {
			return r.Fetch("stalled shallow", dir, "+refs/heads/*:refs/heads/*", FetchShallow)
		}},
		"push":       {"stalled push", func(dir string) error { return r.Push("stalled push", dir, "HEAD:refs/heads/x") }},
		"lease":      {"stalled lease", func(dir string) error { return r.PushLease("stalled lease", dir, "HEAD", "refs/heads/main", "") }},
		"ls-remote":  {"stalled ls-remote", func(dir string) error { _, err := r.LsRemote("stalled ls-remote", false); return err }},
		"ref id":     {"stalled ref id", func(string) error { _, err := r.RefID("stalled ref id", "refs/heads/main"); return err }},
		"force push": {"timed out after", func(dir string) error { _, err := r.ForcePush(dir, "origin", "main"); return err }},
		"mirror":     {"fetch ", func(string) error { return r.RefreshMirror(mirror, "main") }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// The shim leaves a transport-like child holding the output pipe,
			// then blocks, as a stalled ssh clone would.
			shimDir := t.TempDir()
			pidFile := filepath.Join(shimDir, "child.pid")
			script := "#!/bin/sh\nsleep 120 & echo $! > " + pidFile + "; wait\n"
			if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Cleanup(func() {
				if pid := testutil.RecordedPid(pidFile); pid > 0 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			done := make(chan error, 1)
			go func() { done <- c.call(filepath.Join(t.TempDir(), "dest")) }()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("error = %v, want a deadline error naming the op", err)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks the token: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("a stalled git call was never bounded")
			}
			pid := testutil.RecordedPid(pidFile)
			if pid == 0 {
				t.Fatal("the shim's clone child never recorded its pid")
			}
			for deadline := time.Now().Add(5 * time.Second); !testutil.PidGone(pid); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("clone child %d outlived the clone's deadline", pid)
				}
			}
		})
	}
}

// Serial: a git shim goes on PATH via t.Setenv.
func TestRemoteWithContextCancelEndsEveryOperationAndKillsTheWholeProcessGroup(t *testing.T) {
	// Made before the shim is on PATH, so the first git call RefreshMirror makes is the fetch.
	mirror := filepath.Join(t.TempDir(), "m.git")
	runGit(t, "", "init", "-q", "--bare", mirror)
	cases := map[string]func(r Remote, dir string) error{
		"clone":      func(r Remote, dir string) error { return r.Clone("op", dir, ClonePlain) },
		"fetch":      func(r Remote, dir string) error { return r.Fetch("op", dir, "+refs/heads/*:refs/heads/*", FetchPlain) },
		"push":       func(r Remote, dir string) error { return r.Push("op", dir, "HEAD:refs/heads/x") },
		"lease":      func(r Remote, dir string) error { return r.PushLease("op", dir, "HEAD", "refs/heads/main", "") },
		"ls-remote":  func(r Remote, dir string) error { _, err := r.LsRemote("op", false); return err },
		"ref id":     func(r Remote, dir string) error { _, err := r.RefID("op", "refs/heads/main"); return err },
		"force push": func(r Remote, dir string) error { _, err := r.ForcePush(dir, "origin", "main"); return err },
		"mirror":     func(r Remote, dir string) error { return r.RefreshMirror(mirror, "main") },
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			shimDir := t.TempDir()
			pidFile := filepath.Join(shimDir, "child.pid")
			script := "#!/bin/sh\nsleep 120 & echo $! > " + pidFile + "; wait\n"
			if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Cleanup(func() {
				if pid := testutil.RecordedPid(pidFile); pid > 0 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// The timeout is far past the test's ceiling, so only the cancel can end the call.
			r := NewRemote("test", "https://example.invalid/r.git", Credential{}, time.Minute).WithContext(ctx)
			done := make(chan error, 1)
			go func() { done <- call(r, filepath.Join(t.TempDir(), "dest")) }()
			for deadline := time.Now().Add(5 * time.Second); testutil.RecordedPid(pidFile) == 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the shim never started")
				}
			}
			cancel()
			select {
			case err := <-done:
				if err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("error = %v, want a cancellation failure that is not a timeout", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("cancelling the context did not end the call")
			}
			testutil.RequireChildKilled(t, pidFile)
		})
	}
}

// localRepo returns a one-commit repository for a Fetch or Push to run in.
func localRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "seed")
	return dir
}

func TestRemoteRefreshMirrorMirrorsEveryBranchAndPointsHEADAtBase(t *testing.T) {
	src := bareWithTwoBranches(t)
	dir := filepath.Join(t.TempDir(), "mirror.git")
	r := NewRemote("test", src, Credential{}, time.Minute)
	// The second pass takes the refresh path on the existing mirror.
	for pass := 0; pass < 2; pass++ {
		if err := r.RefreshMirror(dir, "main"); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		for _, br := range []string{"main", "other"} {
			runGit(t, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+br)
		}
		if got := runGit(t, dir, "symbolic-ref", "HEAD"); got != "refs/heads/main" {
			t.Errorf("pass %d: HEAD = %q, want refs/heads/main", pass, got)
		}
	}
}

func TestRemoteRefreshMirrorNamesAMissingBaseBranch(t *testing.T) {
	src := bareWithTwoBranches(t)
	runGit(t, src, "symbolic-ref", "HEAD", "refs/heads/main")
	r := NewRemote("test", src, Credential{}, time.Minute)
	err := r.RefreshMirror(filepath.Join(t.TempDir(), "m.git"), "nope")
	if want := `base branch "nope" is not on the remote ` + src + `, whose default branch is "main"`; err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestRemoteRefreshMirrorOmitsTheDefaultWhenItIsUnreadable(t *testing.T) {
	src := bareWithTwoBranches(t)
	// A dangling HEAD advertises no symref, so there is no default to name.
	runGit(t, src, "symbolic-ref", "HEAD", "refs/heads/gone")
	err := NewRemote("test", src, Credential{}, time.Minute).RefreshMirror(filepath.Join(t.TempDir(), "m.git"), "nope")
	if want := `base branch "nope" is not on the remote ` + src; err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestRemotePushFetchLsRemoteRoundTrip(t *testing.T) {
	src := bareWithTwoBranches(t)
	r := NewRemote("test", src, Credential{}, time.Minute)
	dir := filepath.Join(t.TempDir(), "clone")
	if err := r.Clone("clone", dir, ClonePlain); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "pushed")
	head := runGit(t, dir, "rev-parse", "HEAD")
	if err := r.Push("push", dir, "HEAD:refs/heads/pushed"); err != nil {
		t.Fatal(err)
	}
	out, err := r.LsRemote("ls", true, "refs/heads/pushed")
	if err != nil || !strings.HasPrefix(string(out), head) {
		t.Fatalf("ls-remote = %q, %v; want %s first", out, err, head)
	}
	if err := r.Fetch("fetch", dir, "pushed", FetchPlain); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "rev-parse", "FETCH_HEAD"); got != head {
		t.Errorf("FETCH_HEAD = %s, want %s", got, head)
	}
}

func TestRemoteLsRemoteReturnsOutputAndExitErrorOnFailure(t *testing.T) {
	r := NewRemote("test", filepath.Join(t.TempDir(), "absent.git"), Credential{}, time.Minute)
	out, err := r.LsRemote("ls", false)
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("error = %v, want one wrapping *exec.ExitError", err)
	}
	if len(out) == 0 {
		t.Error("ls-remote returned no output on failure, want git's message")
	}
}

func TestRemoteLsRemoteHeadsExitsTwoWhenNothingMatches(t *testing.T) {
	r := NewRemote("test", bareWithTwoBranches(t), Credential{}, time.Minute)
	_, err := r.LsRemote("ls", true, "refs/heads/absent")
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("error = %v, want a git exit status 2", err)
	}
}

func TestRemoteFetchPruneMirrorsAndPrunes(t *testing.T) {
	src := bareWithTwoBranches(t)
	r := NewRemote("test", src, Credential{}, time.Minute)
	dir := localRepo(t)
	const spec = "+refs/heads/*:refs/mirror/*"
	if err := r.Fetch("sync", dir, spec, FetchPrune); err != nil {
		t.Fatal(err)
	}
	for _, br := range []string{"main", "other"} {
		runGit(t, dir, "rev-parse", "--verify", "--quiet", "refs/mirror/"+br)
	}
	runGit(t, src, "branch", "-D", "other")
	if err := r.Fetch("sync", dir, spec, FetchPrune); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "rev-parse", "--verify", "--quiet", "refs/mirror/main")
	if got := runGit(t, dir, "for-each-ref", "refs/mirror/other"); got != "" {
		t.Errorf("deleted ref survived the prune: %s", got)
	}
}

func TestRemoteFetchShallowForceUpdatesTheRef(t *testing.T) {
	src := bareWithTwoBranches(t)
	r := NewRemote("test", src, Credential{}, time.Minute)
	dir := localRepo(t)
	const spec = "+refs/heads/other:refs/heads/other"
	if err := r.Fetch("fetch", dir, spec, FetchShallow); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Errorf("is-shallow = %q, want true", got)
	}
	// Move the remote ref sideways so the next fetch is not a fast-forward.
	tree := runGit(t, src, "rev-parse", "main^{tree}")
	moved := runGit(t, src, "commit-tree", "-m", "moved", tree)
	runGit(t, src, "update-ref", "refs/heads/other", moved)
	if err := r.Fetch("fetch", dir, spec, FetchShallow); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "rev-parse", "refs/heads/other"); got != moved {
		t.Errorf("other = %s, want %s", got, moved)
	}
}

func TestRemoteRefIDReturnsTheIDOrEmpty(t *testing.T) {
	src := bareWithTwoBranches(t)
	r := NewRemote("test", src, Credential{}, time.Minute)
	got, err := r.RefID("probe", "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if want := runGit(t, src, "rev-parse", "refs/heads/main"); got != want {
		t.Errorf("RefID = %q, want %q", got, want)
	}
	if got, err := r.RefID("probe", "refs/heads/absent"); err != nil || got != "" {
		t.Errorf("RefID(absent) = %q, %v; want empty and no error", got, err)
	}
}

func TestRemoteRefIDFailureCarriesStderr(t *testing.T) {
	r := NewRemote("test", filepath.Join(t.TempDir(), "missing.git"), Credential{}, time.Minute)
	_, err := r.RefID("probe", "refs/heads/main")
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "does not appear to be a git repository") {
		t.Fatalf("error = %v, want git's stderr in a non-deadline error", err)
	}
}

func TestRemotePushLeaseHonoursTheExpectedOldValue(t *testing.T) {
	src := bareWithTwoBranches(t)
	r := NewRemote("test", src, Credential{}, time.Minute)
	dir := localRepo(t)
	first := runGit(t, dir, "rev-parse", "HEAD")
	const ref = "refs/notes/ledger"

	// Absent ref, old "": the lease holds.
	if err := r.PushLease("push", dir, "HEAD", ref, ""); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, src, "rev-parse", ref); got != first {
		t.Fatalf("remote %s = %s, want %s", ref, got, first)
	}
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "second")
	second := runGit(t, dir, "rev-parse", "HEAD")
	// A stale old value must not overwrite the ref, nor a "" claim on a present one.
	for _, stale := range []string{"", second} {
		err := r.PushLease("push", dir, "HEAD", ref, stale)
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("PushLease(old=%q) = %v, want a lease rejection", stale, err)
		}
		if got := runGit(t, src, "rev-parse", ref); got != first {
			t.Errorf("remote %s = %s after a rejected lease, want %s", ref, got, first)
		}
	}
	if err := r.PushLease("push", dir, "HEAD", ref, first); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, src, "rev-parse", ref); got != second {
		t.Errorf("remote %s = %s, want %s", ref, got, second)
	}
}

func TestRemoteWithGitArgsPrecedesEverySubcommand(t *testing.T) {
	src := bareWithTwoBranches(t)
	// The URL only resolves through the leading -c insteadOf rewrite.
	r := NewRemote("test", "https://example.invalid/r.git", Credential{}, time.Minute).
		WithGitArgs("-c", "url."+src+".insteadOf=https://example.invalid/r.git")
	if got, err := r.RefID("probe", "refs/heads/main"); err != nil || got == "" {
		t.Errorf("RefID = %q, %v; want the id through the rewritten URL", got, err)
	}
	dir := localRepo(t)
	if err := r.Fetch("fetch", dir, "+refs/heads/main:refs/mirror/main", FetchPrune); err != nil {
		t.Error(err)
	}
	if err := r.Clone("clone", filepath.Join(t.TempDir(), "c"), ClonePlain); err != nil {
		t.Error(err)
	}
	if err := r.PushLease("push", dir, "HEAD", "refs/heads/pushed", ""); err != nil {
		t.Error(err)
	}
}

func TestRemoteForcePushMovesTheRemoteRef(t *testing.T) {
	src := bareWithTwoBranches(t)
	dir := filepath.Join(t.TempDir(), "clone")
	r := NewRemote("test", src, Credential{}, time.Minute)
	if err := r.Clone("clone it", dir, ClonePlain); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "commit", "-q", "--amend", "--allow-empty", "-m", "rewritten")
	want := runGit(t, dir, "rev-parse", "HEAD")
	if _, err := r.ForcePush(dir, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, src, "rev-parse", "refs/heads/main"); got != want {
		t.Errorf("remote main = %s, want the rewritten %s", got, want)
	}
}

// Serial: a git shim goes on PATH via t.Setenv.
func TestRemoteForcePushSucceedsWhenADescendantHoldsTheOutputPipe(t *testing.T) {
	shimDir := t.TempDir()
	pidFile := filepath.Join(shimDir, "child.pid")
	// The backgrounded sleep inherits the output pipe, as an ssh ControlPersist master would.
	script := "#!/bin/sh\nsleep 120 & echo $! > " + pidFile + "; exit 0\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		if pid := testutil.RecordedPid(pidFile); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	r := NewRemote("test", "https://example.invalid/r.git", Credential{}, 30*time.Second)
	done := make(chan error, 1)
	go func() { _, err := r.ForcePush(t.TempDir(), "origin", "main"); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ForcePush = %v, want nil: git exited 0", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ForcePush never returned past the lingering descendant")
	}
}

func TestRemoteForcePushSucceedsWhenTheDeadlineLandsWhileADescendantHoldsThePipe(t *testing.T) {
	shimDir := t.TempDir()
	pidFile := filepath.Join(shimDir, "child.pid")
	script := "#!/bin/sh\nsleep 120 & echo $! > " + pidFile + "; exit 0\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		if pid := testutil.RecordedPid(pidFile); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	r := NewRemote("test", "https://example.invalid/r.git", Credential{}, 300*time.Millisecond)
	if _, err := r.ForcePush(t.TempDir(), "origin", "main"); err != nil {
		t.Fatalf("ForcePush = %v, want nil: git exited 0 before the deadline", err)
	}
}

func TestRemoteForcePushRefusesProgramNamingOptions(t *testing.T) {
	shimDir := t.TempDir()
	ran := filepath.Join(shimDir, "ran")
	script := "#!/bin/sh\ntouch " + ran + "\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	r := NewRemote("test", "https://example.invalid/r.git", Credential{}, 30*time.Second)
	for _, arg := range []string{"--receive-pack=evil", "--receive-pack", "--exec=evil"} {
		if _, err := r.ForcePush(t.TempDir(), arg, "origin", "main"); err == nil {
			t.Errorf("ForcePush(%q) = nil, want a refusal", arg)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("git ran despite a refused option")
	}
}
