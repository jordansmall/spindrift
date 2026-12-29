package gitplumbing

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

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/testutil"
)

func TestMatchesAnyMarker(t *testing.T) {
	cases := []struct {
		name    string
		stderr  string
		markers []string
		want    bool
	}{
		{
			name:    "mixed-case stderr matches lowercase marker",
			stderr:  "HTTP 502: Bad Gateway",
			markers: []string{"bad gateway"},
			want:    true,
		},
		{
			name:    "empty marker slice never matches",
			stderr:  "error: bad gateway",
			markers: []string{},
			want:    false,
		},
		{
			name:    "no marker present",
			stderr:  "error: permission denied",
			markers: []string{"bad gateway", "timeout"},
			want:    false,
		},
		{
			name:    "first marker hits",
			stderr:  "error: timeout while connecting",
			markers: []string{"timeout", "bad gateway"},
			want:    true,
		},
		{
			name:    "later marker hits",
			stderr:  "error: bad gateway",
			markers: []string{"timeout", "bad gateway"},
			want:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchesAnyMarker(tc.stderr, tc.markers); got != tc.want {
				t.Fatalf("MatchesAnyMarker(%q, %v) = %v, want %v", tc.stderr, tc.markers, got, tc.want)
			}
		})
	}
}

// MatchesAnyMarker requires its markers to be lowercase already, because a
// mixed-case marker would silently never match. This checks every
// package-level marker slice fed to it.
func TestMarkerVars_AreLowercase(t *testing.T) {
	// Register every package-level marker slice here as it is added.
	sets := map[string][]string{
		"mergeConflictMarkers":      mergeConflictMarkers,
		"sharedTransientMarkers":    sharedTransientMarkers,
		"mergeTransientMarkers":     mergeTransientMarkers,
		"stalePushRejectionMarkers": stalePushRejectionMarkers,
		"pushTransientMarkers":      pushTransientMarkers,
		"pushClientErrorMarkers":    pushClientErrorMarkers,
		"pushRateLimitMarkers":      pushRateLimitMarkers,
	}
	for name, markers := range sets {
		for _, marker := range markers {
			if marker == "" {
				t.Errorf("%s: contains an empty marker", name)
			}
			if marker != strings.ToLower(marker) {
				t.Errorf("%s: marker %q is not lowercase", name, marker)
			}
		}
	}
}

func TestMergeTransientMarkers_HaveNoBareWords(t *testing.T) {
	for _, marker := range mergeTransientMarkers {
		if marker == "timeout" || marker == "eof" {
			t.Errorf("mergeTransientMarkers: bare %q matches branch names and rejection text", marker)
		}
	}
}

func TestIsMergeConflict_DetectsMergeConflictMarker(t *testing.T) {
	if !IsMergeConflict("error: merge conflict in file.go") {
		t.Fatal("want true for stderr containing 'merge conflict'")
	}
}

func TestIsMergeConflict_IgnoresUnrelatedError(t *testing.T) {
	if IsMergeConflict("error: permission denied") {
		t.Fatal("want false for unrelated stderr")
	}
}

func TestIsMergeTransient(t *testing.T) {
	cases := []struct {
		name   string
		stderr string
		want   bool
	}{
		{
			name:   "502 bad gateway",
			stderr: "HTTP 502: Bad Gateway (https://api.github.com/repos/org/repo/pulls/1/merge)",
			want:   true,
		},
		{
			name:   "PR number containing 502 is not a status code",
			stderr: "GraphQL: Resource not accessible by integration (pulls/5021/merge, agent/issue-5034)",
			want:   false,
		},
		{
			name:   "503 status line without reason phrase",
			stderr: "HTTP 503 (https://api.github.com/repos/org/repo/pulls/1/merge)",
			want:   true,
		},
		{
			name:   "504 status line without reason phrase",
			stderr: "HTTP 504 (https://api.github.com/repos/org/repo/pulls/1/merge)",
			want:   true,
		},
		{
			name:   "timeout",
			stderr: "error: context deadline exceeded: request timeout",
			want:   true,
		},
		{
			name:   "branch name containing eof-like text is not transient",
			stderr: "GraphQL: Resource not accessible by integration (mergePullRequest) agent/issue-42-geoff-fix",
			want:   false,
		},
		{
			name:   "merge-queue timeout policy rejection is not transient",
			stderr: "GraphQL: Pull request is in clean status but merge-queue timeout policy blocks it (mergePullRequest)",
			want:   false,
		},
		{
			name:   "transport EOF",
			stderr: `Post "https://api.github.com/graphql": EOF`,
			want:   true,
		},
		{
			name:   "transport unexpected EOF",
			stderr: `Post "https://api.github.com/graphql": unexpected EOF`,
			want:   true,
		},
		{
			name:   "TLS handshake timeout",
			stderr: `Post "https://api.github.com/graphql": net/http: TLS handshake timeout`,
			want:   true,
		},
		{
			name:   "context deadline exceeded awaiting headers",
			stderr: `Post "https://api.github.com/graphql": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`,
			want:   true,
		},
		{
			name:   "transport EOF with trailing newline",
			stderr: "Post \"https://api.github.com/graphql\": EOF\n",
			want:   true,
		},
		{
			name:   "branch name starting with eof is not transient",
			stderr: "GraphQL: Base branch was modified (mergePullRequest) head branch: eof-fix",
			want:   false,
		},
		{
			name:   "GraphQL query timeout",
			stderr: "GraphQL: Something went wrong while executing your query. This may be the result of a timeout, or it could be a GitHub bug. Please include `ABCD:1234:5678` when reporting this issue.",
			want:   true,
		},
		{
			name:   "client timeout exceeded while awaiting headers",
			stderr: `Post "https://api.github.com/graphql": net/http: request canceled (Client.Timeout exceeded while awaiting headers)`,
			want:   true,
		},
		{
			name:   "timeout awaiting response headers",
			stderr: `Post "https://api.github.com/graphql": net/http: timeout awaiting response headers`,
			want:   true,
		},
		{
			name:   "HTTP 408 is a client error, not transient",
			stderr: "HTTP 408: Request Timeout (https://api.github.com/repos/org/repo/pulls/1/merge)",
			want:   false,
		},
		{
			name:   "genuine merge conflict",
			stderr: "error: merge conflict in file.go: not mergeable",
			want:   false,
		},
		{
			name:   "unrelated auth failure",
			stderr: "error: permission denied: bad credentials",
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsMergeTransient(tc.stderr); got != tc.want {
				t.Fatalf("IsMergeTransient(%q) = %v, want %v", tc.stderr, got, tc.want)
			}
		})
	}
}

// A genuine stale-lease rejection must be terminal, not transient: a retry is
// pointless. The stderr-substring assertion also covers #684.
func TestForcePush_StaleLeaseIsNotTransient(t *testing.T) {
	dir := t.TempDir()
	bare := filepath.Join(dir, "origin.git")
	work := filepath.Join(dir, "work")
	other := filepath.Join(dir, "other")

	run := func(d string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", d}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	writeFile := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run("", "init", "--bare", bare)
	run("", "clone", bare, work)
	run(work, "checkout", "-B", "main")
	run(work, "config", "user.email", "test@example.com")
	run(work, "config", "user.name", "Test")
	writeFile(filepath.Join(work, "a.txt"), "one\n")
	run(work, "add", "a.txt")
	run(work, "commit", "-m", "first")
	run(work, "push", "-u", "origin", "main")

	run("", "clone", bare, other)
	run(other, "checkout", "-B", "main", "origin/main")
	run(other, "config", "user.email", "test@example.com")
	run(other, "config", "user.name", "Test")
	writeFile(filepath.Join(other, "b.txt"), "two\n")
	run(other, "add", "b.txt")
	run(other, "commit", "-m", "second")
	run(other, "push", "origin", "main")

	// work's remote-tracking ref is now stale relative to origin/main.
	run(work, "commit", "--allow-empty", "-m", "local change")

	err := ForcePush(gitexec.NewRemote("test", "", gitexec.Credential{}, time.Minute), work)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "stale info") {
		t.Fatalf("want error to include git's stderr (stale info), got: %v", err)
	}
	if errors.Is(err, forge.ErrTransientPushFailure) {
		t.Fatalf("want a terminal (non-transient) error for a genuine stale-lease rejection, got: %v", err)
	}
}

// A push to a missing repository is a permanent failure with no transport or
// server marker in stderr, so callers must not retry it.
func TestForcePush_MissingRepositoryIsPermanent(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")

	run := func(d string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", d}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}

	run("", "init", work)
	run(work, "checkout", "-B", "main")
	run(work, "config", "user.email", "test@example.com")
	run(work, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "a.txt")
	run(work, "commit", "-m", "first")
	// No real remote: the push fails with a missing-repository error.
	run(work, "remote", "add", "origin", filepath.Join(dir, "does-not-exist"))

	err := ForcePush(gitexec.NewRemote("test", "", gitexec.Credential{}, time.Minute), work)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if errors.Is(err, forge.ErrTransientPushFailure) {
		t.Fatalf("want a permanent error for a missing repository, got: %v", err)
	}
}

func TestWrapForcePushError_Classification(t *testing.T) {
	cases := []struct {
		name         string
		stderr       string
		want         bool
		wantWorkflow bool
	}{
		{"connection reset", "fatal: unable to access 'https://github.com/o/r.git/': Recv failure: Connection reset by peer", true, false},
		{"connection refused", "fatal: unable to access 'https://github.com/o/r.git/': Failed to connect to github.com port 443 after 3 ms: Connection refused", true, false},
		{"timeout", "fatal: unable to access 'https://github.com/o/r.git/': Operation timed out after 300000 milliseconds", true, false},
		{"http 502", "error: RPC failed; HTTP 502 curl 22 The requested URL returned error: 502\nfatal: the remote end hung up unexpectedly", true, false},
		{"http 503", "fatal: unable to access 'https://github.com/o/r.git/': The requested URL returned error: 503", true, false},
		{"remote hung up", "fatal: the remote end hung up unexpectedly", true, false},
		{"unexpected disconnect", "error: RPC failed; curl 56 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: unexpected disconnect while reading sideband packet", true, false},
		{"early eof", "error: 1234 bytes of body are still expected\nfatal: early EOF\nfatal: fetch-pack: invalid index-pack output", true, false},
		{"network unreachable", "fatal: unable to access 'https://github.com/o/r.git/': Failed to connect to github.com port 443: Network is unreachable", true, false},
		{"i/o timeout", "fatal: unable to access 'https://github.com/o/r.git/': Get \"https://github.com/\": dial tcp 140.82.112.3:443: i/o timeout", true, false},
		{"internal server error", "remote: Internal Server Error\nfatal: unable to access 'https://git.example.com/o/r.git/'", true, false},
		{"bad gateway", "remote: Bad Gateway\nfatal: unable to access 'https://git.example.com/o/r.git/'", true, false},
		{"service unavailable", "remote: Service Unavailable\nfatal: unable to access 'https://git.example.com/o/r.git/'", true, false},
		{"gateway timeout", "remote: Gateway Timeout\nfatal: unable to access 'https://git.example.com/o/r.git/'", true, false},
		{"ssh kex exchange", "kex_exchange_identification: Connection closed by remote host\nfatal: Could not read from remote repository.", true, false},
		{"broken pipe", "error: send-pack: Broken pipe\nfatal: the remote end hung up unexpectedly", true, false},
		{"gnutls handshake", "fatal: unable to access 'https://git.example.com/o/r.git/': gnutls_handshake() failed: The TLS connection was non-properly terminated.", true, false},
		{"ssl error syscall", "fatal: unable to access 'https://git.example.com/o/r.git/': OpenSSL SSL_read: SSL_ERROR_SYSCALL, errno 104", true, false},
		{"http 429", "error: RPC failed; HTTP 429 curl 22 The requested URL returned error: 429\nfatal: the remote end hung up unexpectedly", true, false},
		{"http 403 then hung up", "error: RPC failed; HTTP 403 curl 22 The requested URL returned error: 403\nfatal: the remote end hung up unexpectedly", false, false},
		{"http 413 then hung up", "error: RPC failed; HTTP 413 curl 22 The requested URL returned error: 413\nfatal: the remote end hung up unexpectedly", false, false},
		{"dns", "fatal: unable to access 'https://github.com/o/r.git/': Could not resolve host: github.com", true, false},
		{"ssh permission denied", "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.", false, false},
		{"https auth failed", "fatal: Authentication failed for 'https://github.com/o/r.git/'", false, false},
		{"http 403", "remote: Permission to o/r.git denied to bot.\nfatal: unable to access 'https://github.com/o/r.git/': The requested URL returned error: 403", false, false},
		{"repo not found", "remote: Repository not found.\nfatal: repository 'https://github.com/o/r.git/' not found", false, false},
		{"unrecognised", "fatal: something unexpected", false, false},
		{"empty stderr", "", false, false},
		{"stale info", "! [rejected] main -> main (stale info)\nerror: failed to push some refs", false, false},
		{"non-fast-forward", "! [rejected] main -> main (non-fast-forward)", false, false},
		{"workflow scope", "! [remote rejected] agent/issue-1 -> agent/issue-1 (refusing to allow a Personal Access Token to create or update workflow `.github/workflows/agent-dispatch.yml` without `workflow` scope)", false, true},
		{"workflows permission", "! [remote rejected] agent/issue-1 -> agent/issue-1 (refusing to allow a GitHub App to create or update workflow `.github/workflows/ci.yml` without `workflows` permission)", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := wrapForcePushError(errors.New("exit status 128"), tc.stderr)
			if got := errors.Is(err, forge.ErrTransientPushFailure); got != tc.want {
				t.Fatalf("errors.Is(ErrTransientPushFailure) = %v, want %v: %v", got, tc.want, err)
			}
			if !tc.want && strings.Contains(err.Error(), "transient") {
				t.Fatalf("permanent error mentions transient: %v", err)
			}
			if got := errors.Is(err, forge.ErrWorkflowPermissionDenied); got != tc.wantWorkflow {
				t.Fatalf("errors.Is(ErrWorkflowPermissionDenied) = %v, want %v: %v", got, tc.wantWorkflow, err)
			}
		})
	}
}

// wrapForcePushError must never echo a credential: the error reaches a public
// issue comment (settle.mergeImmediate). Git anonymizes URLs in its connect
// diagnostics but not in other shapes like this crafted 403.
func TestWrapForcePushError_RedactsCredentialsFromStderr(t *testing.T) {
	const secret = "sometoken123"
	stderr := "fatal: unable to access 'https://oauth2:" + secret + "@git.example.com/org/repo.git/': The requested URL returned error: 403"

	err := wrapForcePushError(errors.New("exit status 128"), stderr)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("wrapForcePushError leaks embedded credential: %v", err)
	}
}

func TestHasUnmergedPaths(t *testing.T) {
	d := t.TempDir()
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, "a.txt"), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	forgetest.Run(t, d, "init", "-b", "main")
	forgetest.Run(t, d, "config", "user.email", "test@example.com")
	forgetest.Run(t, d, "config", "user.name", "Test")
	write("base\n")
	forgetest.Run(t, d, "add", "a.txt")
	forgetest.Run(t, d, "commit", "-m", "base")

	got, err := HasUnmergedPaths(context.Background(), d)
	if err != nil || got {
		t.Fatalf("clean repo: HasUnmergedPaths = %v, %v; want false, nil", got, err)
	}

	forgetest.Run(t, d, "checkout", "-b", "other")
	write("other\n")
	forgetest.Run(t, d, "commit", "-am", "other")
	forgetest.Run(t, d, "checkout", "main")
	write("main\n")
	forgetest.Run(t, d, "commit", "-am", "main")
	// The merge conflicts on purpose; only the resulting index state matters.
	_ = exec.Command("git", "-C", d, "merge", "other").Run()

	got, err = HasUnmergedPaths(context.Background(), d)
	if err != nil || !got {
		t.Fatalf("conflicted repo: HasUnmergedPaths = %v, %v; want true, nil", got, err)
	}
}

// A stalled transport is bounded by the Remote's timeout, its whole process
// group is killed, and the overrun is transient so a retry is safe. Serial: a
// git shim goes on PATH via t.Setenv.
func TestForcePush_StalledTransportIsTransientAndBounded(t *testing.T) {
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

	r := gitexec.NewRemote("test", "", gitexec.Credential{}, 200*time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- ForcePush(r, t.TempDir(), "-u", "origin", "main") }()
	select {
	case err := <-done:
		if !errors.Is(err, forge.ErrTransientPushFailure) {
			t.Fatalf("error = %v, want errors.Is(err, forge.ErrTransientPushFailure)", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stalled force push was never bounded")
	}
	pid := testutil.RecordedPid(pidFile)
	if pid == 0 {
		t.Fatal("the shim never recorded its transport child's pid")
	}
	for deadline := time.Now().Add(5 * time.Second); !testutil.PidGone(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("transport child %d outlived the push's deadline", pid)
		}
	}
}
