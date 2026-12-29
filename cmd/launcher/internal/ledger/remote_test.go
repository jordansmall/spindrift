package ledger_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/testutil"
)

// remoteHarness is the ledgertest.Harness for Remote: Backend and Rival are
// each a Remote over its own scratch repo, sharing one bare "remote". t is
// captured because the Harness methods take no *testing.T.
type remoteHarness struct {
	t      *testing.T
	remote string
}

func (h remoteHarness) newRemote() ledger.Remote {
	h.t.Helper()
	r, err := ledger.NewRemote(h.t.TempDir(), h.remote, gitexec.Credential{})
	if err != nil {
		h.t.Fatalf("NewRemote: %v", err)
	}
	return r
}

func (h remoteHarness) Backend() ledger.Backend { return h.newRemote() }
func (h remoteHarness) Rival() ledger.Backend   { return h.newRemote() }

func (h remoteHarness) Branches(t *testing.T) map[string]string {
	t.Helper()
	out, err := exec.Command("git", "-C", h.remote, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/").Output()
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

func newRemoteHarness(t *testing.T) ledgertest.Harness {
	t.Helper()
	setGitIdentityEnv(t)
	return remoteHarness{t: t, remote: ledgertest.NewRepo(t)}
}

func TestRemoteLedgerContract(t *testing.T) {
	ledgertest.RunContract(t, newRemoteHarness)
}

// TestNewRemoteUnreachableNotLostRace asserts that NewRemote's own sync
// failing (the remote URL is unreachable) surfaces as a plain error, never
// ErrLostRace.
func TestNewRemoteUnreachableNotLostRace(t *testing.T) {
	setGitIdentityEnv(t)
	scratch := t.TempDir()
	// A path with no repo at all: git fails to even connect.
	unreachable := t.TempDir() + "/does-not-exist.git"
	_, err := ledger.NewRemote(scratch, unreachable, gitexec.Credential{})
	if err == nil {
		t.Fatal("NewRemote against an unreachable remote: got nil error, want one")
	}
	if errors.Is(err, ledger.ErrLostRace) {
		t.Fatalf("NewRemote against an unreachable remote: got ErrLostRace, want a plain error: %v", err)
	}
}

// TestRemoteAppendAppliedDespitePushError asserts that a push the remote
// applies while the client still sees an error (e.g. the connection drops
// after receive-pack updates the ref) returns the new commit, not
// ErrLostRace: the remote now holds our own commit, so the claim won.
func TestRemoteAppendAppliedDespitePushError(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)

	// A git-receive-pack on --exec-path that runs the real one, so the ref
	// update lands, then exits non-zero so the client's push fails anyway.
	execDir := t.TempDir()
	script := "#!/bin/sh\ngit receive-pack \"$@\"\nexit 1\n"
	if err := os.WriteFile(filepath.Join(execDir, "git-receive-pack"), []byte(script), 0o755); err != nil {
		t.Fatalf("write git-receive-pack wrapper: %v", err)
	}

	r, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{}, "--exec-path="+execDir)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}

	got, err := r.Append("chore-applied", "", ledger.State{Phase: ledger.Claimed}, time.Now())
	if err != nil {
		t.Fatalf("Append whose push applied despite an error: %v", err)
	}
	out, err := exec.Command("git", "-C", bare, "rev-parse", ledger.RefPrefix+"chore-applied").Output()
	if err != nil {
		t.Fatalf("rev-parse remote Ledger ref: %v", err)
	}
	if tip := strings.TrimSpace(string(out)); tip != got {
		t.Fatalf("remote Ledger tip = %s, want Append's commit %s", tip, got)
	}
}

// TestRemoteRedactsCredentials asserts that NewRemote's own sync error never
// leaks a token carried as URL userinfo (the Forgejo tokened URL shape).
func TestRemoteRedactsCredentials(t *testing.T) {
	setGitIdentityEnv(t)
	scratch := t.TempDir()
	// Port 1 on loopback: nothing listens there, so git fails to connect
	// (not a DNS failure, which some environments intercept), and the
	// userinfo is included right in the connection error text if unredacted.
	tokened := "https://user:secret@127.0.0.1:1/x.git"
	_, err := ledger.NewRemote(scratch, tokened, gitexec.Credential{})
	if err == nil {
		t.Fatal("NewRemote against an unreachable remote: got nil error, want one")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("NewRemote error leaked the URL's credential: %v", err)
	}
}

// TestRemoteAppendPushFailureRedactsCredentials asserts that a push that
// fails for a real reason (a rejecting pre-receive hook, not a lost lease)
// still redacts the URL's credential in the returned error;
// TestRemoteRedactsCredentials fails at the fetch and never reaches push.
func TestRemoteAppendPushFailureRedactsCredentials(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	tokened := "https://user:secret@example.invalid/x.git"

	// Reject every push, echoing the tokened URL to stderr (git relays a
	// hook's stderr as "remote: ..." lines) the way a real forge's error
	// page might, so the push failure's combined output carries the
	// credential unless Remote.Append redacts it.
	hook := filepath.Join(bare, "hooks", "pre-receive")
	script := "#!/bin/sh\necho \"remote: rejecting push to " + tokened + "\" >&2\nexit 1\n"
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatalf("write pre-receive hook: %v", err)
	}

	scratch := t.TempDir()
	r, err := ledger.NewRemote(scratch, tokened, gitexec.Credential{}, "-c", "url."+bare+".insteadOf="+tokened)
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}

	_, err = r.Append("chore-push-redact", "", ledger.State{Phase: ledger.Claimed}, time.Now())
	if err == nil {
		t.Fatal("Append against a rejecting pre-receive hook: got nil error, want one")
	}
	if errors.Is(err, ledger.ErrLostRace) {
		t.Fatalf("Append against a rejecting pre-receive hook: got ErrLostRace, want a plain error: %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("Append error leaked the URL's credential: %v", err)
	}

	// The mirror committed before the push was rejected; that phantom commit
	// must not outlive the Append, or a later Read reports a claim the
	// remote never received.
	tip, err := r.Read("chore-push-redact")
	if err != nil {
		t.Fatalf("Read after rejected push: %v", err)
	}
	if tip.Commit != "" {
		t.Fatalf("Read after rejected push = %+v, want the remote's zero Tip", tip)
	}
}

// TestRemoteReadHistoryNoFetch asserts that the only routine fetch is
// NewRemote's own construction-time sync: Read and History afterwards serve
// from the mirror with no network round-trip at all.
func TestRemoteReadHistoryNoFetch(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)

	seed, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote (seed): %v", err)
	}
	if _, err := seed.Append("chore-no-refetch", "", ledger.State{Phase: ledger.Claimed}, time.Now()); err != nil {
		t.Fatalf("Append (seed): %v", err)
	}

	trace := filepath.Join(t.TempDir(), "trace2.log")
	t.Setenv("GIT_TRACE2_EVENT", trace)

	r, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	if got := ledgertest.CmdCount(t, trace, "fetch"); got != 1 {
		t.Fatalf("fetch count after NewRemote = %d, want exactly 1", got)
	}

	if _, err := r.Read("chore-no-refetch"); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if _, err := r.History("chore-no-refetch", time.Time{}); err != nil {
		t.Fatalf("History: %v", err)
	}
	if got := ledgertest.CmdCount(t, trace, "fetch"); got != 1 {
		t.Errorf("fetch count after Read/History = %d, want still 1 (no re-fetch)", got)
	}
}

// TestRemoteStaleMirrorInvisibleUntilRace asserts that an already-open
// Remote's mirror does not pick up a rival's push just because the rival
// pushed: only losing its own compare-and-swap against the remote triggers
// the mirror's next sync.
func TestRemoteStaleMirrorInvisibleUntilRace(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)

	r, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	rival, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote (rival): %v", err)
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rivalTip, err := ledger.Claim(rival, "chore-stale-mirror", ledger.Tip{}, ledger.ClaimedBy{Host: "rival", Start: start})
	if err != nil {
		t.Fatalf("Claim (rival): %v", err)
	}

	// r's mirror was synced (empty) before rival's push landed, so it still
	// sees an empty tip.
	tip, err := r.Read("chore-stale-mirror")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.Commit != "" {
		t.Fatalf("Read before losing a race = %q, want \"\" (mirror unchanged by rival's push)", tip.Commit)
	}

	// r's own Claim, built against its stale (empty) tip, loses the race;
	// only that failure resyncs the mirror. A distinct ClaimedBy.Host from
	// rival's keeps the two commits from coincidentally hashing the same.
	_, err = ledger.Claim(r, "chore-stale-mirror", ledger.Tip{}, ledger.ClaimedBy{Host: "loser", Start: start})
	if !errors.Is(err, ledger.ErrLostRace) {
		t.Fatalf("Claim against a stale mirror: got err %v, want errors.Is(err, ledger.ErrLostRace)", err)
	}

	tip, err = r.Read("chore-stale-mirror")
	if err != nil {
		t.Fatalf("Read after losing the race: %v", err)
	}
	if tip.Commit != rivalTip.Commit {
		t.Fatalf("Read after losing the race = %q, want the rival's commit %q (lost race resynced the mirror)", tip.Commit, rivalTip.Commit)
	}
}

func TestNewRemote_ScratchDisablesAutoMaintenance(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	setGitIdentityEnv(t)
	scratch := t.TempDir()
	if _, err := ledger.NewRemote(scratch, ledgertest.NewRepo(t), gitexec.Credential{}); err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	for key, want := range map[string]string{"maintenance.auto": "false", "gc.auto": "0"} {
		out, err := exec.Command("git", "-C", scratch, "config", "--get", key).Output()
		if err != nil {
			t.Fatalf("git config --get %s: %v", key, err)
		}
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

// requireBoundedDeadline fails unless err is a deadline error naming op.
func requireBoundedDeadline(t *testing.T, err error, op string) {
	t.Helper()
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), op) {
		t.Fatalf("error = %v, want a deadline error naming %q", err, op)
	}
}

// boundCeiling is the bound a 200ms timeout leaves ample slack under.
const boundCeiling = 10 * time.Second

// Serial: a git shim goes on PATH via t.Setenv.
func TestNewRemote_StalledSyncIsBoundedAndKillsTheWholeProcessGroup(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	t.Cleanup(ledger.SetNetworkTimeout(200 * time.Millisecond))
	pidFile := testutil.InstallStalledGitShim(t, "fetch")

	err := testutil.RunBounded(t, boundCeiling, func() error {
		_, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
		return err
	})
	requireBoundedDeadline(t, err, "sync mirror")
	testutil.RequireChildKilled(t, pidFile)
}

// Serial: a git shim goes on PATH via t.Setenv.
func TestRemoteLsRemote_StalledIsBoundedAndKillsTheWholeProcessGroup(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	t.Cleanup(ledger.SetNetworkTimeout(200 * time.Millisecond))
	r, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	pidFile := testutil.InstallStalledGitShim(t, "ls-remote")

	err = testutil.RunBounded(t, boundCeiling, func() error { _, err := r.LsRemote("refs/heads/main"); return err })
	requireBoundedDeadline(t, err, "check refs/heads/main")
	testutil.RequireChildKilled(t, pidFile)
}

// A push that times out means the remote is unreachable: Append must return
// at once, as a deadline error rather than ErrLostRace, without spending
// another bound on ls-remote or a re-sync fetch.
//
// Serial: git shims go on PATH via t.Setenv.
func TestRemoteAppend_StalledPushIsBoundedAndSkipsRequeryAndResync(t *testing.T) {
	setGitIdentityEnv(t)
	bare := ledgertest.NewRepo(t)
	t.Cleanup(ledger.SetNetworkTimeout(200 * time.Millisecond))
	r, err := ledger.NewRemote(t.TempDir(), bare, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	testutil.InstallGitShim(t, "ls-remote", "echo ls-remote >> '"+ran+"'")
	testutil.InstallGitShim(t, "fetch", "echo fetch >> '"+ran+"'")
	pidFile := testutil.InstallStalledGitShim(t, "push")

	err = testutil.RunBounded(t, boundCeiling, func() error {
		_, err := r.Append("chore-stalled-push", "", ledger.State{Phase: ledger.Claimed}, time.Now())
		return err
	})
	requireBoundedDeadline(t, err, "push "+ledger.RefPrefix+"chore-stalled-push")
	if errors.Is(err, ledger.ErrLostRace) {
		t.Errorf("error = %v, want a timeout, not ErrLostRace", err)
	}
	if b, _ := os.ReadFile(ran); len(b) > 0 {
		t.Errorf("Append ran network steps after the timed-out push:\n%s", b)
	}
	testutil.RequireChildKilled(t, pidFile)
}
