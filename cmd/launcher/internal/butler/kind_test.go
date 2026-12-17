package butler

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/report"
)

// syntheticKind is a second Ledger-keyed kind: every Dispatch key the engine
// emits must take its prefix from the row, never from the default Ledger's.
var syntheticKind = &dispatchkind.Descriptor{
	Name:               "synthetic",
	Keying:             dispatchkind.ByChore,
	KeyPrefix:          "synthetic-",
	LedgerRefNamespace: "refs/spindrift/synthetic/",
	PatchRef:           "refs/synthetic/patch",
}

// installRawPipeReporter is testutil.InstallPipeReporter returning the raw
// wire lines: the synthetic kind is not in dispatchkind.All, so decoding its
// records back into a report.Record would fail.
func installRawPipeReporter(t *testing.T) func() []string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() { r.Close() })
	t.Cleanup(func() { w.Close() })
	rep := report.FromEnv(func(string) string { return strconv.Itoa(int(w.Fd())) }, os.Stderr)
	t.Cleanup(report.Install(rep))
	scanner := bufio.NewScanner(r)
	return func() []string {
		w.Close()
		var out []string
		for scanner.Scan() {
			out = append(out, scanner.Text())
		}
		return out
	}
}

// wantKeyedSynthetic fails unless lines is exactly one record naming chore
// bugs under the synthetic kind.
func wantKeyedSynthetic(t *testing.T, lines []string) {
	t.Helper()
	if len(lines) != 1 || !strings.Contains(lines[0], `"chore":"bugs"`) || !strings.Contains(lines[0], `"key_kind":"synthetic"`) {
		t.Errorf("records = %q, want one record for chore bugs with key_kind synthetic", lines)
	}
}

// TestSweep_NotDueKeyUsesPolicyKind pins that a NotDue report carries the
// configured kind's key, not the default Ledger's (issue #8310).
func TestSweep_NotDueKeyUsesPolicyKind(t *testing.T) {
	readRecords := installRawPipeReporter(t)
	backend := ledger.Local{Repo: ledgertest.NewRepo(t), Kind: syntheticKind}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	seedDone(t, backend, "bugs", "head1", now.Add(-10*time.Minute))

	policy := testPolicy()
	policy.Kind = syntheticKind
	policy.Chores = []chore.Chore{{Name: "bugs", Every: time.Hour}}
	r := New(backend, fakeTree{head: "head2", files: []string{"a.go"}}, forge.NewFake().AsIssueFiler(), func(dispatch.Chore) dispatch.Dispatcher { return dispatch.NewFake() }, policy, func() time.Time { return now })
	if _, err := r.Sweep([]string{"bugs"}); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	wantKeyedSynthetic(t, readRecords())
}

// TestSweep_AlreadyInFlightLineUsesPolicyKind pins that the skip line names
// the configured kind's key.
func TestSweep_AlreadyInFlightLineUsesPolicyKind(t *testing.T) {
	installRawPipeReporter(t)
	backend := ledger.Local{Repo: ledgertest.NewRepo(t), Kind: syntheticKind}
	d := dispatch.NewFake()
	d.RunResult = dispatch.Skipped()
	policy := testRunPolicy(noRunEvery, "bugs")
	policy.Kind = syntheticKind
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := New(backend, fakeTree{head: "headsha", files: []string{"a.go"}}, forge.NewFake().AsIssueFiler(), func(dispatch.Chore) dispatch.Dispatcher { return d }, policy, func() time.Time { return now })
	stdout := captureSweepOutput(t, r, func() {
		if _, err := r.Sweep([]string{"bugs"}); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
	})
	if !strings.Contains(stdout, "#synthetic-bugs  status=already-in-flight") {
		t.Errorf("stdout = %q, want an already-in-flight line keyed synthetic-bugs", stdout)
	}
}

// TestSettleRun_ReportsKindKey pins that the settled record carries the
// settleRun's kind key.
func TestSettleRun_ReportsKindKey(t *testing.T) {
	readRecords := installRawPipeReporter(t)
	backend := ledger.Local{Repo: ledgertest.NewRepo(t), Kind: syntheticKind}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := claimButlerChore(t, backend, "bugs", start)
	now := start.Add(time.Minute)
	s := newSettleRun(forge.NewFake().AsIssueFiler(), backend, "bugs", claim, chore.Scope{Head: "headsha", NextCursor: "c"}, func() time.Time { return now }, chore.Room{}, promotion{}, patchRung{}, testKindLabels, io.Discard)
	s.kind = syntheticKind

	s.settle(dispatch.NewFake(), readyResult())

	wantKeyedSynthetic(t, readRecords())
}

// TestGitTreeCommitPatch_StagesAtKindPatchRef pins that the staging ref comes
// from the kind's row, not a literal (issue #8310).
func TestGitTreeCommitPatch_StagesAtKindPatchRef(t *testing.T) {
	t.Parallel()
	kind := syntheticKind
	bare, tip := newTreeBareRepo(t)
	diff := makeDiff(t, bare, tip, "a.go", "package a\n\n// patched\n")

	tree := GitTree{Repo: bare, Name: "Bot", Email: "bot@example.com", Kind: kind}
	pc, err := tree.CommitPatch("main", ScannedCommit(tip), diff, "msg")
	if err != nil {
		t.Fatalf("CommitPatch: %v", err)
	}
	if pc.Ref != kind.PatchRef {
		t.Fatalf("PatchCommit.Ref = %s, want %s", pc.Ref, kind.PatchRef)
	}
	resolveRef(t, bare, kind.PatchRef)
}
