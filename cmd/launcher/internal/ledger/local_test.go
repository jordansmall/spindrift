package ledger_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
)

// setGitIdentityEnv gives ambient git commands a commit identity, matching
// internal/forge/local's convention: production code (commitIdentityEnv)
// always sets identity explicitly on the commits it makes, but plumbing
// commands like `git init` still consult the ambient environment.
func setGitIdentityEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Test Bot")
	t.Setenv("GIT_AUTHOR_EMAIL", "bot@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@example.com")
}

func runGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return runGitOutputWithStdin(t, dir, "", args...)
}

func runGitOutputWithStdin(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", full...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", full, err)
	}
	return strings.TrimSpace(string(out))
}

func newHarness(t *testing.T) ledgertest.Harness {
	t.Helper()
	setGitIdentityEnv(t)
	return localHarness{bare: ledgertest.NewRepo(t)}
}

// localHarness is the ledgertest.Harness for Local: Backend and Rival are
// two independent Local handles over the same bare repo.
type localHarness struct {
	bare string
}

func (h localHarness) Backend() ledger.Backend { return ledger.Local{Repo: h.bare} }
func (h localHarness) Rival() ledger.Backend   { return ledger.Local{Repo: h.bare} }

func (h localHarness) Branches(t *testing.T) map[string]string {
	t.Helper()
	out, err := exec.Command("git", "-C", h.bare, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/").Output()
	if err != nil {
		t.Fatalf("for-each-ref refs/heads/: %v", err)
	}
	branches := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		branches[fields[0]] = fields[1]
	}
	return branches
}

func TestLocalLedgerContract(t *testing.T) {
	ledgertest.RunContract(t, newHarness)
}

// TestLocalChain asserts what the contract can't in a backend-agnostic way:
// a done commit's parent is the claim commit, and the ref lives under
// refs/spindrift/butler/, never refs/heads/.
func TestLocalChain(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	b := ledger.Local{Repo: bare}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim, err := ledger.Claim(b, "chore-1", ledger.Tip{}, ledger.ClaimedBy{Host: "worker", Start: start})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	done, err := ledger.Finish(b, "chore-1", claim, ledger.State{}, start.Add(time.Minute))
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}

	parent := runGitOutput(t, bare, "rev-parse", done.Commit+"^")
	if parent != claim.Commit {
		t.Fatalf("done commit's parent = %s, want the claim commit %s", parent, claim.Commit)
	}

	if _, err := exec.Command("git", "-C", bare, "rev-parse", "-q", "--verify", ledger.RefPrefix+"chore-1").Output(); err != nil {
		t.Fatalf("ref %s does not resolve: %v", ledger.RefPrefix+"chore-1", err)
	}
	if _, err := exec.Command("git", "-C", bare, "rev-parse", "-q", "--verify", "refs/heads/chore-1").Output(); err == nil {
		t.Fatal("a branch refs/heads/chore-1 was created; the Ledger must never write under refs/heads/")
	}
}

// TestInvalidChoreName asserts that a chore name that turns into a git
// revision expression when appended to RefPrefix (e.g. "x~1") is rejected
// by Read, History, and Append rather than silently resolving to some other
// Chore's ancestor commit.
func TestInvalidChoreName(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	b := ledger.Local{Repo: bare}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim, err := ledger.Claim(b, "x", ledger.Tip{}, ledger.ClaimedBy{Host: "worker", Start: start})
	if err != nil {
		t.Fatalf("Claim on chore x: %v", err)
	}
	if _, err := ledger.Finish(b, "x", claim, ledger.State{}, start.Add(time.Minute)); err != nil {
		t.Fatalf("Finish on chore x: %v", err)
	}

	if tip, err := b.Read("x~1"); err == nil {
		t.Fatalf("Read(\"x~1\"): got nil error and Tip %+v, want an error (chore x's Claimed commit is %s)", tip, claim.Commit)
	}
	if _, err := b.History("x~1", start); err == nil {
		t.Fatal("History(\"x~1\", ...): got nil error, want one")
	}
	if _, err := b.Append("x~1", "", ledger.State{}, start); err == nil {
		t.Fatal("Append(\"x~1\", ...): got nil error, want one")
	}
}

// TestAppendUpdateRefFailureNotLostRace asserts that an update-ref failure
// with the ref still at old (a transient/lock failure, not a real race)
// surfaces as a plain error, not ErrLostRace.
func TestAppendUpdateRefFailureNotLostRace(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	b := ledger.Local{Repo: bare}
	const chore = "chore-lock"

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tip, err := ledger.Claim(b, chore, ledger.Tip{}, ledger.ClaimedBy{Host: "worker", Start: start})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}

	// A stale lock file on the ref makes the next update-ref fail while the
	// ref itself is still at tip.Commit, so this is not a lost race.
	lock := filepath.Join(bare, ledger.RefPrefix+chore+".lock")
	if err := os.WriteFile(lock, []byte(""), 0o644); err != nil {
		t.Fatalf("write lock file: %v", err)
	}

	_, err = ledger.Finish(b, chore, tip, ledger.State{}, start.Add(time.Minute))
	if err == nil {
		t.Fatal("Finish with a stale lock file: got nil error, want one")
	}
	if errors.Is(err, ledger.ErrLostRace) {
		t.Fatalf("Finish with a stale lock file: got ErrLostRace, want a plain error: %v", err)
	}
}

// TestDispositionsSurviveClaimAndTakeover asserts the alerts scope source's
// dispositions (ADR 0083) round-trip through the git Ledger and ride every
// Claim, including a takeover of a crashed claim, so a later sweep still
// sees what an earlier one decided.
func TestDispositionsSurviveClaimAndTakeover(t *testing.T) {
	setGitIdentityEnv(t)
	b := ledger.Local{Repo: ledgertest.NewRepo(t)}
	const chore = "chore-1"
	want := map[string]ledger.AlertDisposition{
		"7":  {State: ledger.AlertFiled, Issue: "42", Filings: 1},
		"8":  {State: ledger.AlertDeferred, FixPR: "9"},
		"11": {State: ledger.AlertBelowGrace},
	}

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim, err := ledger.Claim(b, chore, ledger.Tip{}, ledger.ClaimedBy{Host: "w1", Start: start})
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	done, err := ledger.Finish(b, chore, claim, ledger.State{AlertDispositions: want}, start.Add(time.Minute))
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	read, err := b.Read(chore)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !reflect.DeepEqual(read.State.AlertDispositions, want) {
		t.Fatalf("Read dispositions = %+v, want %+v", read.State.AlertDispositions, want)
	}

	next, err := ledger.Claim(b, chore, done, ledger.ClaimedBy{Host: "w2", Start: start.Add(2 * time.Minute)})
	if err != nil {
		t.Fatalf("Claim over done: %v", err)
	}
	if !reflect.DeepEqual(next.State.AlertDispositions, want) {
		t.Fatalf("Claim dispositions = %+v, want %+v", next.State.AlertDispositions, want)
	}

	reserved, err := ledger.Reserve(b, chore, next, ledger.Reservation{Promotions: 1}, start.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	takeover, err := ledger.Claim(b, chore, reserved, ledger.ClaimedBy{Host: "w3", Start: start.Add(time.Hour)})
	if err != nil {
		t.Fatalf("takeover Claim: %v", err)
	}
	read, err = b.Read(chore)
	if err != nil {
		t.Fatalf("Read after takeover: %v", err)
	}
	if !reflect.DeepEqual(read.State.AlertDispositions, want) || !reflect.DeepEqual(takeover.State.AlertDispositions, want) {
		t.Fatalf("takeover dispositions = %+v (read %+v), want %+v", takeover.State.AlertDispositions, read.State.AlertDispositions, want)
	}
}
