package dispatch

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/branchrecovery"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
)

// nonceHexWidth is newNonce's hex width. nix/checks/prompts.nix parses this
// binding out of this file's source to derive the research-verdict payload
// budget, so its name and single-space spelling are load-bearing there.
const nonceHexWidth = 32

// Pins newNonce's length (16 random bytes, hex-encoded). The research-verdict
// fragments' payload budget (issue #3669) is BASH_MAX_OUTPUT_LENGTH minus the
// whole marker prefix, i.e. minus (len("SPINDRIFT_COMMENT ") + len(nonce) + 1),
// so a silent change to the nonce width would invalidate the budget text
// baked into those fragments without this test catching it.
func TestNewNonce_LengthIsNonceHexWidth(t *testing.T) {
	if got := len(newNonce()); got != nonceHexWidth {
		t.Fatalf("len(newNonce()) = %d, want %d", got, nonceHexWidth)
	}
}

// A nil generation means "use the runner adapter's own startup-baked default",
// matching runner.Box.ClosureGeneration's nil-means-default contract.
func TestFactory_AgentGenerationNilBeforeSet(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	if got := f.AgentGeneration(); got != nil {
		t.Errorf("AgentGeneration before any SetAgentGeneration: want nil, got %+v", got)
	}
}

func TestFactory_SetAgentGenerationThenGet(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	gen := runner.NewAgentGeneration("/nix/store/abc-agent-files")
	f.SetAgentGeneration(&gen)

	got := f.AgentGeneration()
	if got != &gen {
		t.Errorf("AgentGeneration after SetAgentGeneration: want %p, got %p", &gen, got)
	}
}

// holdingFake is a runner that, like the bwrap adapter, holds the generation a
// swap installs.
type holdingFake struct {
	*runner.Fake
	held []*runner.AgentGeneration
}

func (h *holdingFake) HoldAgentGeneration(gen *runner.AgentGeneration) {
	h.held = append(h.held, gen)
}

// Pins issue #8511: the bwrap runner's lifetime lock must follow the swap, so
// the Factory forwards every generation it stores, nil included.
func TestFactory_SetAgentGenerationForwardsToHoldingRunner(t *testing.T) {
	dir := tempLogDir(t)

	hr := &holdingFake{Fake: runner.NewFake()}
	f, err := NewFactory(Config{}, dir, hr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	gen := runner.NewAgentGeneration("/nix/store/jkl-agent-files")
	f.SetAgentGeneration(&gen)
	f.SetAgentGeneration(nil)

	if len(hr.held) != 2 || hr.held[0] != &gen || hr.held[1] != nil {
		t.Errorf("HoldAgentGeneration calls: want [&gen nil], got %v", hr.held)
	}
}

// A hot-swap has to be able to land after dispatching already started.
func TestFactory_SetAgentGenerationAfterNewStillApplies(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	f.New("1", "first dispatch")

	gen := runner.NewAgentGeneration("/nix/store/def-agent-files")
	f.SetAgentGeneration(&gen)

	if got := f.AgentGeneration(); got != &gen {
		t.Errorf("AgentGeneration after New() then SetAgentGeneration: want %p, got %p", &gen, got)
	}
}

// Every non-bwrap-hotswap caller depends on this unchanged nil default.
func TestRun_BoxClosureGenerationDefaultNil(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	d := f.New("99", "no generation set")
	if result := d.Run(); !result.ok() {
		t.Fatalf("Run: want succeeded, got %+v", result)
	}

	if len(fr.RunCalls) != 1 {
		t.Fatalf("RunCalls: want 1, got %d", len(fr.RunCalls))
	}
	if got := fr.RunCalls[0].ClosureGeneration; got != nil {
		t.Errorf("Box.ClosureGeneration with no SetAgentGeneration: want nil, got %+v", got)
	}
}

func TestRun_BoxClosureGenerationSnapshottedAtNew(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	gen := runner.NewAgentGeneration("/nix/store/ghi-agent-files")
	f.SetAgentGeneration(&gen)

	d := f.New("100", "generation set before New")
	if result := d.Run(); !result.ok() {
		t.Fatalf("Run: want succeeded, got %+v", result)
	}

	if len(fr.RunCalls) != 1 {
		t.Fatalf("RunCalls: want 1, got %d", len(fr.RunCalls))
	}
	if got := fr.RunCalls[0].ClosureGeneration; got != &gen {
		t.Errorf("Box.ClosureGeneration: want %p, got %p", &gen, got)
	}
}

// Pins issue #2682: a Dispatch minted before a hot-swap keeps launching Boxes
// with the generation it snapshotted at its own New(), even across a Run() that
// happens after a later SetAgentGeneration, while a Dispatch minted after the
// swap picks up the new generation.
func TestDispatch_KeepsAgentGenerationSnapshotFromNewDespiteLaterSwap(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	d1 := f.New("1", "pre-swap")

	gen := runner.NewAgentGeneration("/nix/store/swap-agent-closure")
	f.SetAgentGeneration(&gen)

	if result := d1.Run(); !result.ok() {
		t.Fatalf("d1.Run: want succeeded, got %+v", result)
	}
	if len(fr.RunCalls) != 1 {
		t.Fatalf("RunCalls after d1.Run: want 1, got %d", len(fr.RunCalls))
	}
	if got := fr.RunCalls[0].ClosureGeneration; got != nil {
		t.Errorf("d1 Box.ClosureGeneration after later swap: want nil (snapshot from before swap), got %+v", got)
	}

	d2 := f.New("2", "post-swap")
	if result := d2.Run(); !result.ok() {
		t.Fatalf("d2.Run: want succeeded, got %+v", result)
	}
	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls after d2.Run: want 2, got %d", len(fr.RunCalls))
	}
	if got := fr.RunCalls[1].ClosureGeneration; got != &gen {
		t.Errorf("d2 Box.ClosureGeneration: want %p, got %p", &gen, got)
	}
}

// Issue #3875 (ADR 0056): NewChore keys the Dispatch "butler-"+Name, distinct
// from any tracker issue number New() could be called with, so its log path
// carries the same key.
func TestFactory_NewChore_KeysLogPathButlerPrefixed(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	d := f.NewChore(Chore{Name: "lint-sweep", Branch: "butler/lint-sweep"})
	want := logPathFor(dir, "butler-lint-sweep")
	if got := d.logPath(); got != want {
		t.Errorf("NewChore logPath: got %q, want %q", got, want)
	}
}

// Issue #3907: New and NewChore populate the sealed subject sum type
// directly, the seam buildBoxEnv and announce switch over.
func TestFactory_SetsSubject(t *testing.T) {
	dir := tempLogDir(t)
	f, err := NewFactory(Config{}, dir, runner.NewFake(), fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	d := f.New("7", "Test issue")
	wantSubj := issueSubject("7", "Test issue")
	if !reflect.DeepEqual(d.subject, wantSubj) {
		t.Errorf("subject: got %+v, want %+v", d.subject, wantSubj)
	}
	if d.number != d.subject.key.String() || d.number != "7" {
		t.Errorf("New: d.number = %q, want %q (== subject.key.String())", d.number, d.subject.key.String())
	}
	if got := d.subject.title; got != "Test issue" {
		t.Errorf("New: subject.title = %q, want %q", got, "Test issue")
	}

	c := Chore{Name: "lint-sweep", Branch: "butler/lint-sweep"}
	cd := f.NewChore(c)
	if !cd.subject.key.IsChore() || !reflect.DeepEqual(cd.subject.chore, c) {
		t.Errorf("NewChore subject: got %+v, want chore %+v", cd.subject, c)
	}
	if want := dispatchkey.Chore("lint-sweep").String(); cd.number != cd.subject.key.String() || cd.number != want {
		t.Errorf("NewChore: d.number = %q, want %q (== subject.key.String())", cd.number, want)
	}
	if got, want := cd.subject.title, "butler: lint-sweep"; got != want {
		t.Errorf("NewChore: subject.title = %q, want %q", got, want)
	}
}

// NewChore's Run() forwards the Chore straight through to buildBoxEnv, on the
// same seam Run() already uses for an issue-keyed Dispatch.
func TestFactory_NewChore_RunForwardsChoreEnv(t *testing.T) {
	dir := tempLogDir(t)

	fr := runner.NewFake()
	f, err := NewFactory(Config{}, dir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	d := f.NewChore(Chore{
		Name:   "lint-sweep",
		Branch: "butler/lint-sweep",
		Scope:  chore.Scope{Head: "deadbeef"},
	})
	if result := d.Run(); !result.ok() {
		t.Fatalf("Run: want succeeded, got %+v", result)
	}

	if len(fr.RunCalls) != 1 {
		t.Fatalf("RunCalls: want 1, got %d", len(fr.RunCalls))
	}
	env := fr.RunCalls[0].Env
	if got := env["CHORE_NAME"]; got != "lint-sweep" {
		t.Errorf("CHORE_NAME: got %q, want %q", got, "lint-sweep")
	}
	if got := env["BASE_BRANCH"]; got != "butler/lint-sweep" {
		t.Errorf("BASE_BRANCH: got %q, want %q", got, "butler/lint-sweep")
	}
	if _, ok := env["ISSUE_NUMBER"]; ok {
		t.Error("ISSUE_NUMBER should be absent for a chore Dispatch's Run()")
	}
}

func issueTextFactory(t *testing.T, fr runner.Runner, resolve func(string) (string, error)) *Factory {
	t.Helper()
	cfg := Config{OpenPRForIssue: noOpenPR, IssueTextFor: resolve}
	f, err := NewFactory(cfg, tempLogDir(t), fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	t.Cleanup(f.Cleanup)
	return f
}

// One Factory outlives many dispatches in the continuous loop, so a fresh
// Dispatch for the same issue number must re-resolve rather than serve text
// cached by an earlier dispatch (issue #4160).
func TestFactory_New_ResolvesIssueTextFreshPerDispatch(t *testing.T) {
	fr := runner.NewFake()
	text := "first body"
	f := issueTextFactory(t, fr, func(string) (string, error) { return text, nil })

	d1 := f.New("7", "t")
	if r := d1.Run(); !r.ok() {
		t.Fatalf("first Run: %+v", r)
	}
	d1.Close()
	text = "edited body"
	d2 := f.New("7", "t")
	defer d2.Close()
	if r := d2.Run(); !r.ok() {
		t.Fatalf("second Run: %+v", r)
	}

	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls = %d, want 2", len(fr.RunCalls))
	}
	if got := fr.RunCalls[0].Env["ISSUE_TEXT"]; got != "first body" {
		t.Errorf("first ISSUE_TEXT = %q, want %q", got, "first body")
	}
	if got := fr.RunCalls[1].Env["ISSUE_TEXT"]; got != "edited body" {
		t.Errorf("second ISSUE_TEXT = %q, want %q", got, "edited body")
	}
}

// Within one Dispatch every Box shares a byte-identical ISSUE_TEXT so the
// prompt's stable prefix keeps hitting the cache (issue #3445).
func TestFactory_New_IssueTextStableAcrossRunAndFix(t *testing.T) {
	fr := runner.NewFake()
	text := "first body"
	resolved := 0
	f := issueTextFactory(t, fr, func(string) (string, error) {
		resolved++
		return text, nil
	})

	d := f.New("7", "t")
	if r := d.Run(); !r.ok() {
		t.Fatalf("Run: %+v", r)
	}
	text = "edited body"
	if r := d.Fix(1, ""); !r.ok() {
		t.Fatalf("Fix: %+v", r)
	}

	if resolved != 1 {
		t.Errorf("resolver calls = %d, want 1 per Dispatch", resolved)
	}
	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls = %d, want 2", len(fr.RunCalls))
	}
	for i, c := range fr.RunCalls {
		if got := c.Env["ISSUE_TEXT"]; got != "first body" {
			t.Errorf("RunCalls[%d] ISSUE_TEXT = %q, want %q", i, got, "first body")
		}
	}
}

// Within one Dispatch every Box shares one PR_REVIEW_TEXT snapshot: the Fix
// pass rebuilds its env from the same Config, so only a per-Dispatch memo
// keeps a review comment landing mid-run out of the later Box (ADR 0080).
func TestFactory_New_PRReviewTextStableAcrossRunAndFix(t *testing.T) {
	fr := runner.NewFake()
	text := "first review"
	resolved := 0
	cfg := Config{OpenPRForIssue: noOpenPR, PRReviewTextFor: func(forge.OpenPR) (forge.PRReviewSnapshot, error) {
		resolved++
		return forge.PRReviewSnapshot{Text: text}, nil
	}}
	f, err := NewFactory(cfg, tempLogDir(t), fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	t.Cleanup(f.Cleanup)

	d := f.New("7", "t")
	if r := d.Run(); !r.ok() {
		t.Fatalf("Run: %+v", r)
	}
	text = "edited review"
	if r := d.Fix(1, ""); !r.ok() {
		t.Fatalf("Fix: %+v", r)
	}

	if resolved != 1 {
		t.Errorf("resolver calls = %d, want 1 per Dispatch", resolved)
	}
	if len(fr.RunCalls) != 2 {
		t.Fatalf("RunCalls = %d, want 2", len(fr.RunCalls))
	}
	for i, c := range fr.RunCalls {
		if got := c.Env["PR_REVIEW_TEXT"]; got != "first review" {
			t.Errorf("RunCalls[%d] PR_REVIEW_TEXT = %q, want %q", i, got, "first review")
		}
	}
}

// A PR that Run's own pass opened, or one Run's flaked lookup missed, must not
// be read by a later Fix pass: "no PR, no text" is the memoized decision (ADR
// 0080), while BOX_HOST_OPEN_PR stays a fresh lookup per Box.
func TestFactory_New_NoReviewTextAtRunStaysAtFix(t *testing.T) {
	for _, c := range []struct {
		name        string
		firstErr    bool
		wantRunHost string
	}{
		{name: "no PR at Run", wantRunHost: branchrecovery.HostOpenPRNone},
		{name: "lookup error at Run", firstErr: true, wantRunHost: branchrecovery.HostOpenPRUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			fr := runner.NewFake()
			lookups := 0
			var seen []forge.OpenPR
			cfg := Config{
				OpenPRForIssue: func(string) (forge.OpenPR, error) {
					lookups++
					if lookups == 1 {
						if c.firstErr {
							return forge.OpenPR{}, errors.New("forge down")
						}
						return forge.OpenPR{}, nil
					}
					return forge.OpenPR{Found: true, URL: "u"}, nil
				},
				PRReviewTextFor: func(pr forge.OpenPR) (forge.PRReviewSnapshot, error) {
					seen = append(seen, pr)
					if !pr.Found {
						return forge.PRReviewSnapshot{}, nil
					}
					return forge.PRReviewSnapshot{Text: "threads"}, nil
				},
			}
			f, err := NewFactory(cfg, tempLogDir(t), fr, fakeDriver{}, RealClock())
			if err != nil {
				t.Fatalf("NewFactory: %v", err)
			}
			t.Cleanup(f.Cleanup)

			d := f.New("7", "t")
			if r := d.Run(); !r.ok() {
				t.Fatalf("Run: %+v", r)
			}
			if r := d.Fix(1, ""); !r.ok() {
				t.Fatalf("Fix: %+v", r)
			}

			if len(seen) != 1 || seen[0].Found {
				t.Errorf("review resolver calls = %+v, want one with Found=false", seen)
			}
			if len(fr.RunCalls) != 2 {
				t.Fatalf("RunCalls = %d, want 2", len(fr.RunCalls))
			}
			for i, want := range []string{c.wantRunHost, branchrecovery.HostOpenPROpen} {
				if got := fr.RunCalls[i].Env[branchrecovery.HostOpenPREnv]; got != want {
					t.Errorf("RunCalls[%d] BOX_HOST_OPEN_PR = %q, want %q", i, got, want)
				}
				if got, ok := fr.RunCalls[i].Env["PR_REVIEW_TEXT"]; ok {
					t.Errorf("RunCalls[%d] PR_REVIEW_TEXT = %q, want absent", i, got)
				}
			}
		})
	}
}

// Issue #4952: a Chore's pinned ClaimTime mints its Record ID at construction,
// so the butler can key a tuning snapshot before launch, and Run keeps it.
func TestFactory_NewChore_ClaimTimePinsRecordIDBeforeRun(t *testing.T) {
	fr := runner.NewFake()
	f, err := NewFactory(Config{}, tempLogDir(t), fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	claim := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	d := f.NewChore(Chore{Name: "tuning", Branch: "main", ClaimTime: claim})
	want := dispatchrecord.RecordID(Config{}.kindName(), "butler-tuning", claim)
	if got := d.RecordID(); got != want {
		t.Fatalf("RecordID before Run = %q, want %q", got, want)
	}
	if result := d.Run(); !result.ok() {
		t.Fatalf("Run: %+v", result)
	}
	if got := d.RecordID(); got != want {
		t.Errorf("RecordID after Run = %q, want %q", got, want)
	}
}

func TestFactory_NewChore_ZeroClaimTimeMintsAtRun(t *testing.T) {
	f, err := NewFactory(Config{}, tempLogDir(t), runner.NewFake(), fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	defer f.Cleanup()

	d := f.NewChore(Chore{Name: "tuning", Branch: "main"})
	if got := d.RecordID(); got != "" {
		t.Fatalf("RecordID before Run = %q, want empty", got)
	}
}

// The cache removes through the runner so Box-owned (subuid) entries under
// rootless podman are evicted (issue #5387); os.RemoveAll alone would leak them.
func TestFactory_CacheRemovesThroughRunner(t *testing.T) {
	fr := runner.NewFake()
	cfg := Config{DriverSessionCacheDir: "/home/agent/.claude/projects"}
	f, err := NewFactory(cfg, tempLogDir(t), fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	root := f.cache.root

	d := f.New("55", "T")
	if f.cache.dirFor("55") == "" {
		t.Fatal("dirFor returned empty")
	}
	d.Close()
	if want := filepath.Join(root, "55"); len(fr.RemoveHostTreeCalls) != 1 || fr.RemoveHostTreeCalls[0] != want {
		t.Fatalf("after Close RemoveHostTreeCalls = %v, want [%s]", fr.RemoveHostTreeCalls, want)
	}

	f.Cleanup()
	if n := len(fr.RemoveHostTreeCalls); n != 2 || fr.RemoveHostTreeCalls[1] != root {
		t.Fatalf("after Cleanup RemoveHostTreeCalls = %v, want root %s last", fr.RemoveHostTreeCalls, root)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("cache root still present: %v", err)
	}
}

// Settle has no dispatch-time head, so the Result carries the fresh summaries
// the Box's env was built from (ADR 0080).
func TestDispatch_OutcomeResultCarriesFreshReviews(t *testing.T) {
	fresh := []forge.Review{{ID: "PRR_1", Author: "octocat", Body: "fix it", CommitID: "head"}}
	d := dispatchWithSnapshot(t, forge.PRReviewSnapshot{Text: "### Review summary", Fresh: fresh})
	got := d.outcomeResult(writeEmptyLog(t, d), resolvedReady)
	if !reflect.DeepEqual(got.FreshReviews, fresh) {
		t.Errorf("FreshReviews = %+v, want %+v", got.FreshReviews, fresh)
	}
}
