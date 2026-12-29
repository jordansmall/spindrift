package bundlerelay

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/seambundle"
)

// localRemote is the push Remote for tests whose origin is the clone's own
// local path: no credential, and a bound far past a local push.
func localRemote() gitexec.Remote {
	return gitexec.NewRemote("test", "", gitexec.Credential{}, time.Minute)
}

// localClone returns a clone closure that does a plain local `git clone bare
// dir`, standing in for a backend's own gh/token-authenticated clone: Relay's
// contract only requires that dir end up a working clone of the target repo,
// not how it got there.
func localClone(bare string) func(dir string) error {
	return func(dir string) error {
		if _, err := exec.Command("git", "clone", "--no-single-branch", bare, dir).CombinedOutput(); err != nil {
			return err
		}
		return nil
	}
}

// seedRelayBundleCommits mirrors forgetest.SeedRelayBundle but seeds branch
// with one commit per subject, in order, so a test can prove CommitSubjects
// preserves oldest-first order across more than one commit rather than only
// the trivial single-commit case.
func seedRelayBundleCommits(t *testing.T, bare, base, outboxDir, branch string, subjects ...string) {
	t.Helper()
	work := t.TempDir()
	forgetest.Run(t, "", "clone", bare, work)
	forgetest.Run(t, work, "checkout", base)
	forgetest.Run(t, work, "checkout", "-b", branch)
	for _, subject := range subjects {
		forgetest.WriteFile(t, filepath.Join(work, "feature.txt"), subject+"\n")
		forgetest.Run(t, work, "add", "feature.txt")
		forgetest.Run(t, work, "commit", "-m", subject)
	}
	forgetest.Run(t, work, "bundle", "create", filepath.Join(outboxDir, seambundle.FileName), base+".."+branch)
}

func newBundleRelayHarness(t *testing.T) *forgetest.GitRepoFixture {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Test Bot")
	t.Setenv("GIT_AUTHOR_EMAIL", "bot@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@example.com")
	repo := forgetest.NewGitRepoFixture(t, "main")
	// A raw `git init --bare` leaves HEAD at whatever init.defaultBranch was
	// (often "master") regardless of the branch NewGitRepoFixture pushed,
	// unlike a real forge remote. Point it at "main" so a --no-single-branch
	// clone resolves "main" as a local branch, not just origin/main, which
	// CommitSubjects's base argument needs for `git log base..ref`.
	if out, err := exec.Command("git", "-C", repo.Bare, "symbolic-ref", "HEAD", "refs/heads/main").CombinedOutput(); err != nil {
		t.Fatalf("set bare repo HEAD to refs/heads/main: %v: %s", err, out)
	}
	return repo
}

func TestRelay_PushesRefToOrigin(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-2212"
	wantSHA := forgetest.SeedRelayBundle(t, repo.Bare, "main", outbox, branch)

	if err := Relay("test", outbox, branch, localRemote(), localClone(repo.Bare)); err != nil {
		t.Fatalf("Relay: %v", err)
	}

	if got := forgetest.RevParse(t, repo.Bare, "refs/heads/"+branch); got != wantSHA {
		t.Errorf("refs/heads/%s = %s, want %s", branch, got, wantSHA)
	}
}

// outboxDir is a nonexistent path, so any filesystem work Relay did before
// rejecting the ref would fail with a different error.
func TestRelay_InvalidRefErrorsBeforeFilesystemWork(t *testing.T) {
	for _, ref := range []string{"", "-x"} {
		t.Run(ref, func(t *testing.T) {
			called := false
			err := Relay("test", "/nonexistent/outbox/dir", ref, localRemote(), func(dir string) error {
				called = true
				return nil
			})
			if err == nil {
				t.Fatal("Relay with invalid ref: got nil error, want one")
			}
			if !strings.Contains(err.Error(), "invalid ref") {
				t.Errorf("Relay with invalid ref: err = %v, want it to mention %q", err, "invalid ref")
			}
			if called {
				t.Error("Relay with invalid ref: clone closure was called, want it skipped")
			}
		})
	}
}

// srcDir is a nonexistent path for the srcDir cases, so any filesystem work
// PushBranch did before rejecting the arg would fail with a different error.
func TestPushBranch_InvalidArgsErrorBeforeFilesystemWork(t *testing.T) {
	cases := []struct {
		name                           string
		srcDir, localRef, branch, base string
		wantErrSubstr                  string
	}{
		{"empty srcDir", "", "localref", "branch", "main", "invalid srcDir"},
		{"dash srcDir", "-x", "localref", "branch", "main", "invalid srcDir"},
		{"empty localRef", "/nonexistent/src/dir", "", "branch", "main", "invalid localRef"},
		{"dash localRef", "/nonexistent/src/dir", "-x", "branch", "main", "invalid localRef"},
		{"empty branch", "/nonexistent/src/dir", "localref", "", "main", "invalid branch"},
		{"dash branch", "/nonexistent/src/dir", "localref", "-x", "main", "invalid branch"},
		{"empty base", "/nonexistent/src/dir", "localref", "branch", "", "invalid base"},
		{"dash base", "/nonexistent/src/dir", "localref", "branch", "-x", "invalid base"},
		{"branch is base", "/nonexistent/src/dir", "localref", "main", "main", "base branch"},
		{"branch is base, refs/heads/ prefixed", "/nonexistent/src/dir", "localref", "refs/heads/main", "main", "base branch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			err := PushBranch("test", tc.srcDir, tc.localRef, tc.branch, tc.base, localRemote(), func(dir string) error {
				called = true
				return nil
			})
			if err == nil {
				t.Fatal("PushBranch with an invalid arg: got nil error, want one")
			}
			if !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Errorf("PushBranch with an invalid arg: err = %v, want it to mention %q", err, tc.wantErrSubstr)
			}
			if called {
				t.Error("PushBranch with an invalid arg: clone closure was called, want it skipped")
			}
		})
	}
}

// A localRef absent from srcDir must fail the `git fetch` step, distinct from
// the checkout failure TestPushBranch_CheckoutFailureErrors pins below.
func TestPushBranch_FetchFailureErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	src := t.TempDir()
	forgetest.Run(t, "", "clone", repo.Bare, src)

	err := PushBranch("test", src, "nonexistent-ref", "agent/issue-4071", "main", localRemote(), localClone(repo.Bare))
	if err == nil {
		t.Fatal("PushBranch with a localRef missing from srcDir: got nil error, want one")
	}
	if !strings.Contains(err.Error(), "git fetch") {
		t.Errorf("PushBranch with a localRef missing from srcDir: err = %v, want it to mention %q", err, "git fetch")
	}
}

// "bad..name" is a syntactically invalid git ref (two consecutive dots), so
// the fetch of a real localRef succeeds and `git checkout -B` is what fails.
func TestPushBranch_CheckoutFailureErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	src := t.TempDir()
	forgetest.Run(t, "", "clone", repo.Bare, src)
	forgetest.Run(t, src, "checkout", "-b", "work")
	forgetest.WriteFile(t, filepath.Join(src, "feature.txt"), "feature\n")
	forgetest.Run(t, src, "add", "feature.txt")
	forgetest.Run(t, src, "commit", "-m", "feature")

	err := PushBranch("test", src, "work", "bad..name", "main", localRemote(), localClone(repo.Bare))
	if err == nil {
		t.Fatal("PushBranch with an invalid branch ref name: got nil error, want one")
	}
	if !strings.Contains(err.Error(), "git checkout -B") {
		t.Errorf("PushBranch with an invalid branch ref name: err = %v, want it to mention %q", err, "git checkout -B")
	}
	if strings.Contains(err.Error(), "git fetch") {
		t.Fatalf("PushBranch with an invalid branch ref name: err = %v, want it to fail at checkout, not fetch", err)
	}
}

// A fresh branch, the only kind the butler patch rung ever pushes, is created
// at the pushed tip.
func TestPushBranch_CreatesFreshBranch(t *testing.T) {
	repo := newBundleRelayHarness(t)
	src := t.TempDir()
	forgetest.Run(t, "", "clone", repo.Bare, src)
	forgetest.Run(t, src, "checkout", "-b", "work")
	forgetest.WriteFile(t, filepath.Join(src, "feature.txt"), "v1\n")
	forgetest.Run(t, src, "add", "feature.txt")
	forgetest.Run(t, src, "commit", "-m", "v1")
	wantSHA := forgetest.RevParse(t, src, "work")

	if err := PushBranch("test", src, "work", "agent/issue-4104", "main", localRemote(), localClone(repo.Bare)); err != nil {
		t.Fatalf("PushBranch onto a fresh branch: %v", err)
	}

	if got := forgetest.RevParse(t, repo.Bare, "refs/heads/agent/issue-4104"); got != wantSHA {
		t.Errorf("refs/heads/agent/issue-4104 = %s, want %s", got, wantSHA)
	}
}

// PushBranch must be create-only (issue #4104): a branch that already exists
// on the remote must refuse, leaving the remote ref's SHA unchanged, even
// though the fresh scratch clone's own origin/<branch> lease would otherwise
// pass. Covers both an agent branch and "main", which a bare clone-relative
// lease let PushBranch clobber. base is "trunk", not "main", for both
// subtests so the "main" case still reaches the remote-side create-only
// refusal instead of the earlier branch-is-base guard.
func TestPushBranch_ExistingBranchRefusesAndLeavesRemoteUnchanged(t *testing.T) {
	for _, branch := range []string{"agent/issue-4104", "main"} {
		t.Run(branch, func(t *testing.T) {
			repo := newBundleRelayHarness(t)
			if branch != "main" {
				// Seed branch onto the remote first, so this case exercises
				// refusing an already-pushed agent branch, not a fresh one.
				seedSrc := t.TempDir()
				forgetest.Run(t, "", "clone", repo.Bare, seedSrc)
				forgetest.Run(t, seedSrc, "checkout", "-b", branch)
				forgetest.WriteFile(t, filepath.Join(seedSrc, "seed.txt"), "seed\n")
				forgetest.Run(t, seedSrc, "add", "seed.txt")
				forgetest.Run(t, seedSrc, "commit", "-m", "seed")
				forgetest.Run(t, seedSrc, "push", "origin", branch)
			}
			wantSHA := forgetest.RevParse(t, repo.Bare, "refs/heads/"+branch)

			// Commit on an orphan branch in a fresh clone of repo.Bare, so
			// this push's payload shares no history with whatever branch is
			// already on the remote.
			src := t.TempDir()
			forgetest.Run(t, "", "clone", repo.Bare, src)
			forgetest.Run(t, src, "checkout", "--orphan", "test-payload")
			forgetest.WriteFile(t, filepath.Join(src, "feature.txt"), "v1\n")
			forgetest.Run(t, src, "add", "feature.txt")
			forgetest.Run(t, src, "commit", "-m", "v1")

			err := PushBranch("test", src, "test-payload", branch, "trunk", localRemote(), localClone(repo.Bare))
			if err == nil {
				t.Fatalf("PushBranch onto existing branch %q: got nil error, want one", branch)
			}
			if !strings.Contains(err.Error(), "stale info") && !strings.Contains(err.Error(), "already exists on origin") {
				t.Errorf("PushBranch onto existing branch %q: err = %v, want it to mention %q or %q", branch, err, "stale info", "already exists on origin")
			}

			if got := forgetest.RevParse(t, repo.Bare, "refs/heads/"+branch); got != wantSHA {
				t.Errorf("refs/heads/%s = %s, want %s (unchanged)", branch, got, wantSHA)
			}
		})
	}
}

// A fast-forward push (the new commit's parent is the remote branch's current
// tip) is still refused: create-only means no push at all onto an existing
// branch, not merely a rejection of non-fast-forwards.
func TestPushBranch_FastForwardOntoExistingBranchRefused(t *testing.T) {
	repo := newBundleRelayHarness(t)
	branch := "agent/issue-4104"

	seedSrc := t.TempDir()
	forgetest.Run(t, "", "clone", repo.Bare, seedSrc)
	forgetest.Run(t, seedSrc, "checkout", "-b", branch)
	forgetest.WriteFile(t, filepath.Join(seedSrc, "seed.txt"), "seed\n")
	forgetest.Run(t, seedSrc, "add", "seed.txt")
	forgetest.Run(t, seedSrc, "commit", "-m", "seed")
	forgetest.Run(t, seedSrc, "push", "origin", branch)
	wantSHA := forgetest.RevParse(t, repo.Bare, "refs/heads/"+branch)

	// src is a clone that already has branch's tip as an ancestor, so the new
	// commit fast-forwards it.
	src := t.TempDir()
	forgetest.Run(t, "", "clone", repo.Bare, src)
	forgetest.Run(t, src, "checkout", branch)
	forgetest.WriteFile(t, filepath.Join(src, "feature.txt"), "v1\n")
	forgetest.Run(t, src, "add", "feature.txt")
	forgetest.Run(t, src, "commit", "-m", "v1")

	err := PushBranch("test", src, branch, branch, "trunk", localRemote(), localClone(repo.Bare))
	if err == nil {
		t.Fatal("PushBranch fast-forwarding an existing branch: got nil error, want one")
	}
	if !strings.Contains(err.Error(), "stale info") && !strings.Contains(err.Error(), "already exists on origin") {
		t.Errorf("PushBranch fast-forwarding an existing branch: err = %v, want it to mention %q or %q", err, "stale info", "already exists on origin")
	}

	if got := forgetest.RevParse(t, repo.Bare, "refs/heads/"+branch); got != wantSHA {
		t.Errorf("refs/heads/%s = %s, want %s (unchanged)", branch, got, wantSHA)
	}
}

func TestRelay_MissingBundleErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()

	err := Relay("test", outbox, "agent/issue-2212", localRemote(), localClone(repo.Bare))
	if err == nil {
		t.Fatal("Relay with no bundle file present: got nil error, want one")
	}
	if !errors.Is(err, forge.ErrBundleNotFound) {
		t.Errorf("Relay with no bundle file present: err = %v, want errors.Is(err, forge.ErrBundleNotFound)", err)
	}
}

// A wholly-absent outbox directory must collapse into the same
// forge.ErrBundleNotFound case as a present dir holding no bundle file.
func TestRelay_MissingOutboxDirErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := filepath.Join(t.TempDir(), "does-not-exist")

	err := Relay("test", outbox, "agent/issue-2212", localRemote(), localClone(repo.Bare))
	if err == nil {
		t.Fatal("Relay with no outbox dir present: got nil error, want one")
	}
	if !errors.Is(err, forge.ErrBundleNotFound) {
		t.Errorf("Relay with no outbox dir present: err = %v, want errors.Is(err, forge.ErrBundleNotFound)", err)
	}
}

// A corrupt bundle file must fail `git bundle verify` with a generic error,
// never forge.ErrBundleNotFound, which callers treat as "the Box wrote none".
func TestRelay_MalformedBundleErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	forgetest.WriteFile(t, filepath.Join(outbox, seambundle.FileName), "not a bundle")

	err := Relay("test", outbox, "agent/issue-2212", localRemote(), localClone(repo.Bare))
	if err == nil {
		t.Fatal("Relay with a malformed bundle file: got nil error, want one")
	}
	if errors.Is(err, forge.ErrBundleNotFound) {
		t.Errorf("Relay with a malformed bundle file: err = %v, want a generic error, not forge.ErrBundleNotFound", err)
	}
}

func TestRelay_CloneErrorPropagatesVerbatim(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	forgetest.SeedRelayBundle(t, repo.Bare, "main", outbox, "agent/issue-2212")

	sentinel := errors.New("sentinel clone failure")
	err := Relay("test", outbox, "agent/issue-2212", localRemote(), func(dir string) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Relay with a failing clone closure: err = %v, want exactly sentinel %v", err, sentinel)
	}
	if err != sentinel {
		t.Errorf("Relay with a failing clone closure: err = %v (%T), want the exact sentinel value unwrapped", err, sentinel)
	}
}

func TestCommitSubjects_ReturnsSubjectOldestFirst(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-2447"
	forgetest.SeedRelayBundle(t, repo.Bare, "main", outbox, branch)

	got, err := CommitSubjects("test", outbox, "main", branch, localClone(repo.Bare))
	if err != nil {
		t.Fatalf("CommitSubjects: %v", err)
	}
	want := []string{"feature"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CommitSubjects = %v, want %v", got, want)
	}
}

// Order is unobservable with a single commit, so only two commits prove the
// --reverse flag on the underlying `git log` took effect.
func TestCommitSubjects_MultipleCommitsOldestFirst(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-2447"
	seedRelayBundleCommits(t, repo.Bare, "main", outbox, branch, "first", "second")

	got, err := CommitSubjects("test", outbox, "main", branch, localClone(repo.Bare))
	if err != nil {
		t.Fatalf("CommitSubjects: %v", err)
	}
	want := []string{"first", "second"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CommitSubjects = %v, want %v", got, want)
	}
}

// A Target's BASE_BRANCH config need not be its default branch, and a
// --no-single-branch clone only checks out a local branch for the default one;
// every other branch arrives as origin/<branch>. Before the fix, `git log
// base..ref` against the bare base name failed with "unknown revision" for any
// non-default base.
func TestCommitSubjects_ResolvesNonDefaultBaseBranch(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-2447"

	// Push "release" into repo.Bare without touching HEAD there, so "main"
	// stays the clone's default branch and "release" is a genuine non-default
	// one.
	work := t.TempDir()
	forgetest.Run(t, "", "clone", repo.Bare, work)
	forgetest.Run(t, work, "checkout", "-b", "release")
	forgetest.Run(t, work, "push", "origin", "release")

	forgetest.SeedRelayBundle(t, repo.Bare, "release", outbox, branch)

	got, err := CommitSubjects("test", outbox, "release", branch, localClone(repo.Bare))
	if err != nil {
		t.Fatalf("CommitSubjects: %v", err)
	}
	want := []string{"feature"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CommitSubjects = %v, want %v", got, want)
	}
}

// Mirrors TestRelay_MissingBundleErrors: both entry points must report a
// missing bundle the same way.
func TestCommitSubjects_MissingBundleErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()

	_, err := CommitSubjects("test", outbox, "main", "agent/issue-2447", localClone(repo.Bare))
	if err == nil {
		t.Fatal("CommitSubjects with no bundle file present: got nil error, want one")
	}
	if !errors.Is(err, forge.ErrBundleNotFound) {
		t.Errorf("CommitSubjects with no bundle file present: err = %v, want errors.Is(err, forge.ErrBundleNotFound)", err)
	}
}

// Mirrors TestRelay_MalformedBundleErrors: both entry points must keep a
// corrupt bundle distinct from a missing one.
func TestCommitSubjects_MalformedBundleErrors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	forgetest.WriteFile(t, filepath.Join(outbox, seambundle.FileName), "not a bundle")

	_, err := CommitSubjects("test", outbox, "main", "agent/issue-2447", localClone(repo.Bare))
	if err == nil {
		t.Fatal("CommitSubjects with a malformed bundle file: got nil error, want one")
	}
	if errors.Is(err, forge.ErrBundleNotFound) {
		t.Errorf("CommitSubjects with a malformed bundle file: err = %v, want a generic error, not forge.ErrBundleNotFound", err)
	}
}

// Unlike Relay, whose job is to land ref on origin, CommitSubjects only reads
// what the bundle carries.
func TestCommitSubjects_DoesNotMutateOrigin(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-2447"
	forgetest.SeedRelayBundle(t, repo.Bare, "main", outbox, branch)

	if _, err := CommitSubjects("test", outbox, "main", branch, localClone(repo.Bare)); err != nil {
		t.Fatalf("CommitSubjects: %v", err)
	}

	out, err := exec.Command("git", "-C", repo.Bare, "rev-parse", "--verify", "refs/heads/"+branch).CombinedOutput()
	if err == nil {
		t.Errorf("CommitSubjects must not push to origin: refs/heads/%s exists in repo.Bare: %s", branch, out)
	}
}

// installGitLogStderrNoiseShim puts a "git" shim ahead of the real one on PATH
// that writes noise to stderr for any invocation carrying a `log` argument.
// gitexec.GuardedArgs puts `-C dir` and `-c` guard pairs ahead of the
// subcommand, so the shim scans all of argv for `log` instead of testing a fixed
// position. It then execs the real git unchanged, so stdout still carries the
// genuine commit subjects and every other invocation is untouched.
func installGitLogStderrNoiseShim(t *testing.T, noise string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up real git: %v", err)
	}
	shimDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do\n" +
		"  [ \"$a\" = log ] || continue\n" +
		"  echo '" + noise + "' >&2\n" +
		"  break\n" +
		"done\n" +
		"exec " + realGit + " \"$@\"\n"
	shim := filepath.Join(shimDir, "git")
	forgetest.WriteFile(t, shim, script)
	if err := os.Chmod(shim, 0o755); err != nil {
		t.Fatalf("chmod git shim: %v", err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The subjects slice becomes the reconstructed PR's title (first subject) and
// body bullets in settle's reconstructPRText, so a `git log` hint leaking into
// it and sorting first would become a bogus PR title.
func TestCommitSubjects_IgnoresGitStderrNoise(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-2447"
	forgetest.SeedRelayBundle(t, repo.Bare, "main", outbox, branch)

	installGitLogStderrNoiseShim(t, "hint: this is not a commit subject")

	got, err := CommitSubjects("test", outbox, "main", branch, localClone(repo.Bare))
	if err != nil {
		t.Fatalf("CommitSubjects: %v", err)
	}
	want := []string{"feature"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CommitSubjects = %v, want %v (git log stderr noise must not leak into parsed subjects)", got, want)
	}
}

func TestCloneScratch_GitInDisablesAutoMaintenance(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_, gitIn, cleanup, err := cloneScratch("test", "relay bundle", func(dir string) error {
		return exec.Command("git", "init", dir).Run()
	})
	if err != nil {
		t.Fatalf("cloneScratch: %v", err)
	}
	defer cleanup()
	for key, want := range map[string]string{"maintenance.auto": "false", "gc.auto": "0"} {
		out, err := gitIn("config", "--get", key).Output()
		if err != nil {
			t.Fatalf("git config --get %s: %v", key, err)
		}
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestTip_ReturnsTheBundlesTipForRef(t *testing.T) {
	repo := newBundleRelayHarness(t)
	outbox := t.TempDir()
	branch := "agent/issue-8155"
	want := forgetest.SeedRelayBundle(t, repo.Bare, "main", outbox, branch)

	got, err := Tip(outbox, branch)
	if err != nil {
		t.Fatalf("Tip: %v", err)
	}
	if got != want {
		t.Errorf("Tip = %q, want %q", got, want)
	}
}

func TestTip_Errors(t *testing.T) {
	repo := newBundleRelayHarness(t)
	seeded := t.TempDir()
	forgetest.SeedRelayBundle(t, repo.Bare, "main", seeded, "agent/issue-8155")
	malformed := t.TempDir()
	forgetest.WriteFile(t, filepath.Join(malformed, seambundle.FileName), "not a bundle")

	for _, tc := range []struct {
		name         string
		outbox, ref  string
		wantNotFound bool
	}{
		{"missing bundle", t.TempDir(), "agent/issue-8155", true},
		{"missing outbox dir", filepath.Join(t.TempDir(), "nope"), "agent/issue-8155", true},
		{"malformed bundle", malformed, "agent/issue-8155", false},
		{"ref not in bundle", seeded, "agent/issue-1", false},
		{"option-like ref", seeded, "-x", false},
		{"empty ref", seeded, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Tip(tc.outbox, tc.ref)
			if err == nil {
				t.Fatalf("Tip = %q, want an error", got)
			}
			if errors.Is(err, forge.ErrBundleNotFound) != tc.wantNotFound {
				t.Errorf("errors.Is(err, ErrBundleNotFound) = %v, want %v: %v", !tc.wantNotFound, tc.wantNotFound, err)
			}
		})
	}
}
