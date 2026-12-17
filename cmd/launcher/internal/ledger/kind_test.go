package ledger_test

import (
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
)

// syntheticKind is a second Ledger-keyed kind: the engine must take its ref
// namespace from the row, never from a literal (issue #8310).
var syntheticKind = &dispatchkind.Descriptor{
	Name:               "synthetic",
	Keying:             dispatchkind.ByChore,
	KeyPrefix:          "synthetic-",
	LedgerRefNamespace: "refs/spindrift/synthetic/",
	PatchRef:           "refs/synthetic/patch",
}

// assertKindsIsolated appends to the same chore name through a Butler and a
// synthetic backend over one repo, then checks each wrote under its own
// namespace and read only its own entry.
func assertKindsIsolated(t *testing.T, repo string, butler, synth ledger.Backend) {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	bCommit, err := butler.Append("sweep", "", ledger.State{Cursor: "b"}, at)
	if err != nil {
		t.Fatalf("butler Append: %v", err)
	}
	sCommit, err := synth.Append("sweep", "", ledger.State{Cursor: "s"}, at.Add(time.Second))
	if err != nil {
		t.Fatalf("synthetic Append: %v", err)
	}
	if got := runGitOutput(t, repo, "rev-parse", dispatchkind.Butler.LedgerRefNamespace+"sweep"); got != bCommit {
		t.Errorf("butler ref = %s, want %s", got, bCommit)
	}
	if got := runGitOutput(t, repo, "rev-parse", syntheticKind.LedgerRefNamespace+"sweep"); got != sCommit {
		t.Errorf("synthetic ref = %s, want %s", got, sCommit)
	}
	for _, c := range []struct {
		name string
		b    ledger.Backend
		want string
	}{{"butler", butler, "b"}, {"synthetic", synth, "s"}} {
		tip, err := c.b.Read("sweep")
		if err != nil {
			t.Fatalf("%s Read: %v", c.name, err)
		}
		if tip.State.Cursor != c.want {
			t.Errorf("%s Read cursor = %q, want %q", c.name, tip.State.Cursor, c.want)
		}
		hist, err := c.b.History("sweep", time.Time{})
		if err != nil {
			t.Fatalf("%s History: %v", c.name, err)
		}
		if len(hist) != 1 {
			t.Errorf("%s History len = %d, want 1", c.name, len(hist))
		}
	}
}

func TestLocalKindNamespacesAreIsolated(t *testing.T) {
	setGitIdentityEnv(t)
	repo := ledgertest.NewRepo(t)
	assertKindsIsolated(t, repo, ledger.Local{Repo: repo}, ledger.Local{Repo: repo, Kind: syntheticKind})
}

func TestRemoteKindNamespacesAreIsolated(t *testing.T) {
	setGitIdentityEnv(t)
	remote := ledgertest.NewRepo(t)
	b, err := ledger.NewRemote(t.TempDir(), remote, gitexec.Credential{})
	if err != nil {
		t.Fatalf("NewRemote: %v", err)
	}
	// The synthetic Remote is built after the butler Append, so its initial
	// fetch must not mirror the butler namespace and its --prune must not
	// drop its own refs.
	if _, err := b.Append("other", "", ledger.State{}, time.Now()); err != nil {
		t.Fatalf("butler Append: %v", err)
	}
	s, err := ledger.NewRemoteFromKind(syntheticKind, t.TempDir(), remote, gitexec.StaticCredential(gitexec.Credential{}))
	if err != nil {
		t.Fatalf("NewRemoteFromKind: %v", err)
	}
	if out := runGitOutput(t, remote, "for-each-ref", "--format=%(refname)", syntheticKind.LedgerRefNamespace); out != "" {
		t.Fatalf("synthetic namespace not empty before append: %q", out)
	}
	assertKindsIsolated(t, remote, b, s)
	// A fresh synthetic mirror sees only its own entries.
	s2, err := ledger.NewRemoteFromKind(syntheticKind, t.TempDir(), remote, gitexec.StaticCredential(gitexec.Credential{}))
	if err != nil {
		t.Fatalf("NewRemoteFromKind: %v", err)
	}
	if tip, err := s2.Read("other"); err != nil || tip.Commit != "" {
		t.Errorf("synthetic Read(other) = %+v, %v; want zero tip", tip, err)
	}
	if tip, err := s2.Read("sweep"); err != nil || !strings.HasPrefix(tip.State.Cursor, "s") {
		t.Errorf("synthetic Read(sweep) = %+v, %v; want cursor s", tip, err)
	}
}
