package dispatch

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/branchrecovery"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/signalsocket"
)

// Issue #3445 made an IssueTextFor error fatal to the dispatch. Callers of
// this helper pass configs that cannot produce that error, so a non-nil error
// here means buildBoxEnv itself broke, not the thing under test.
func mustBuildBoxEnv(t *testing.T, cfg Config, number, title string, fixPass int, ciFailureSummary, nonce string) map[string]string {
	t.Helper()
	env, err := buildBoxEnv(cfg, issueSubject(number, title), fixPass, ciFailureSummary, nonce)
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	return env
}

func TestBuildBoxEnvForwardsSchemaVars(t *testing.T) {
	t.Setenv("REPO_SLUG", "owner/repo")
	t.Setenv("EXAMPLE_VAR", "tok")

	cfg := Config{BoxEnvVars: "REPO_SLUG EXAMPLE_VAR"}
	env := mustBuildBoxEnv(t, cfg, "7", "Test issue", 0, "", "")

	if env["REPO_SLUG"] != "owner/repo" {
		t.Errorf("REPO_SLUG: got %q, want %q", env["REPO_SLUG"], "owner/repo")
	}
	if env["EXAMPLE_VAR"] != "tok" {
		t.Errorf("EXAMPLE_VAR: got %q, want %q", env["EXAMPLE_VAR"], "tok")
	}
	if env["ISSUE_NUMBER"] != "7" {
		t.Errorf("ISSUE_NUMBER: got %q, want %q", env["ISSUE_NUMBER"], "7")
	}
	if env["ISSUE_TITLE"] != "Test issue" {
		t.Errorf("ISSUE_TITLE: got %q, want %q", env["ISSUE_TITLE"], "Test issue")
	}
	if _, ok := env["FIX_PASS"]; ok {
		t.Error("FIX_PASS should not be set for fixPass=0")
	}
	if _, ok := env["CI_FAILURE_SUMMARY"]; ok {
		t.Error("CI_FAILURE_SUMMARY should not be set when empty")
	}
}

// buildBoxEnv resolves each BoxEnvVars name through Config.ResolveEnv rather
// than a raw os.Getenv, so a boxEnv knob's document-baked value still reaches
// the Box when the operator never set it as an ambient env var (ADR 0020).
func TestBuildBoxEnvUsesResolveEnv(t *testing.T) {
	cfg := Config{
		BoxEnvVars: "MODEL",
		ResolveEnv: func(num, name string) string {
			if name == "MODEL" {
				return "from-resolver"
			}
			return ""
		},
	}
	env := mustBuildBoxEnv(t, cfg, "7", "Test issue", 0, "", "")
	if env["MODEL"] != "from-resolver" {
		t.Errorf("MODEL: got %q, want from-resolver", env["MODEL"])
	}
}

// Issue #1734: CODE_FORGE=local resolves BASE_BRANCH per seam, so ResolveEnv
// has to know which issue it is resolving for. Each seam may key its
// Integration branch off a different parent.
func TestBuildBoxEnvResolveEnvReceivesIssueNumber(t *testing.T) {
	var gotNum string
	cfg := Config{
		BoxEnvVars: "BASE_BRANCH",
		ResolveEnv: func(num, name string) string {
			gotNum = num
			return ""
		},
	}
	mustBuildBoxEnv(t, cfg, "1734", "Test issue", 0, "", "")
	if gotNum != "1734" {
		t.Errorf("ResolveEnv num: got %q, want %q", gotNum, "1734")
	}
}

func TestBuildBoxEnvSetsFixPassAndSummary(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{}, "3", "T", 2, "lint failed", "")
	if env["FIX_PASS"] != "2" {
		t.Errorf("FIX_PASS: got %q, want %q", env["FIX_PASS"], "2")
	}
	if env["CI_FAILURE_SUMMARY"] != "lint failed" {
		t.Errorf("CI_FAILURE_SUMMARY: got %q, want %q", env["CI_FAILURE_SUMMARY"], "lint failed")
	}
}

// ADR 0022 added DISPATCH_KIND. It defaults to "work" when Config.Kind is
// unset so every pre-existing, kind-unaware caller keeps behaving the same
// way.
func TestBuildBoxEnvSetsDispatchKind(t *testing.T) {
	if got := mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")["DISPATCH_KIND"]; got != "work" {
		t.Errorf("DISPATCH_KIND with unset Config.Kind: got %q, want %q", got, "work")
	}
	if got := mustBuildBoxEnv(t, Config{Kind: "research"}, "3", "T", 0, "", "")["DISPATCH_KIND"]; got != "research" {
		t.Errorf("DISPATCH_KIND with Config.Kind=research: got %q, want %q", got, "research")
	}
}

// Issue #3996: the Box reads its axes as separate facts, never
// DISPATCH_KIND (display-only there).
func TestBuildBoxEnvSetsDispatchAxes(t *testing.T) {
	for _, d := range dispatchkind.All {
		env := mustBuildBoxEnv(t, Config{Kind: d.Name}, "3", "T", 0, "", "")
		if got := env["DISPATCH_KEYING"]; got != d.Keying.String() {
			t.Errorf("%s: DISPATCH_KEYING = %q, want %q", d.Name, got, d.Keying.String())
		}
		if got := env["DISPATCH_ANNOUNCE_VERB"]; got != d.AnnounceVerb {
			t.Errorf("%s: DISPATCH_ANNOUNCE_VERB = %q, want %q", d.Name, got, d.AnnounceVerb)
		}
		if got := env["DISPATCH_KEY"]; got != "3" {
			t.Errorf("%s: DISPATCH_KEY = %q, want %q", d.Name, got, "3")
		}
	}
}

// DISPATCH_KEY carries the same bare issue key an issue Dispatch's outcome
// line uses (dispatchkey.Key.String()).
func TestBuildBoxEnvDispatchKeyForIssue(t *testing.T) {
	if got := mustBuildBoxEnv(t, Config{}, "42", "T", 0, "", "")["DISPATCH_KEY"]; got != "42" {
		t.Errorf("DISPATCH_KEY: got %q, want %q", got, "42")
	}
}

// DISPATCH_KEY carries the byte-identical "butler-<chore>" outcome-line key
// (dispatchkey.Chore(name).String()) for a butler Dispatch.
func TestBuildBoxEnvDispatchKeyForChore(t *testing.T) {
	env, err := buildBoxEnv(Config{Kind: dispatchkind.Butler.Name}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "lint-sweep"}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if got := env["DISPATCH_KEY"]; got != "butler-lint-sweep" {
		t.Errorf("DISPATCH_KEY: got %q, want %q", got, "butler-lint-sweep")
	}
}

// Issue #2202: box reads SELF_CONTAINED to skip the clone and
// select the self-contained research prompt.
func TestBuildBoxEnv_SelfContainedSetsMarker(t *testing.T) {
	if got := mustBuildBoxEnv(t, Config{SelfContained: true}, "3", "T", 0, "", "")["SELF_CONTAINED"]; got != "1" {
		t.Errorf("SELF_CONTAINED with Config.SelfContained=true: got %q, want %q", got, "1")
	}
}

// SELF_CONTAINED stays unset, not "0" and not "", matching every pre-#2202
// construction site.
func TestBuildBoxEnv_SelfContainedAbsentByDefault(t *testing.T) {
	if _, ok := mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")["SELF_CONTAINED"]; ok {
		t.Error("SELF_CONTAINED should be absent when Config.SelfContained is false")
	}
}

// Issue #3901: the Box resolves its advise-only posture from DISPATCH_KIND
// itself, so a second ADVISE_ONLY input must never come back to disagree.
func TestBuildBoxEnv_AdviseOnlyNeverForwarded(t *testing.T) {
	for _, d := range dispatchkind.All {
		env := mustBuildBoxEnv(t, Config{Kind: d.Name}, "3", "T", 0, "", "")
		if _, ok := env["ADVISE_ONLY"]; ok {
			t.Errorf("ADVISE_ONLY should never be forwarded (kind=%s)", d.Name)
		}
		if got := env["DISPATCH_KIND"]; got != d.Name {
			t.Errorf("DISPATCH_KIND with Config.Kind=%s: got %q, want %q", d.Name, got, d.Name)
		}
	}
	if _, ok := mustBuildBoxEnv(t, Config{Kind: "bogus-kind"}, "3", "T", 0, "", "")["ADVISE_ONLY"]; ok {
		t.Error("ADVISE_ONLY should be absent for an unrecognized Config.Kind")
	}
}

// Issue #1937: the Box reads the Dispatch's per-run nonce as RUN_NONCE.
func TestBuildBoxEnvSetsRunNonce(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "the-nonce")
	if env["RUN_NONCE"] != "the-nonce" {
		t.Errorf("RUN_NONCE: got %q, want %q", env["RUN_NONCE"], "the-nonce")
	}
}

// Issue #3063: Config carries the two resolved backend.Descriptor rows
// directly instead of the wider forge.Capabilities value. Each var is present
// only as "1" when true, and absent rather than "0" when false.
func TestBuildBoxEnvForwardsDescriptors(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{
		ForgeDescriptor:   backend.Descriptor{HostMediatedRemote: true, OutboxRelayCapable: true},
		TrackerDescriptor: backend.Descriptor{InBoxUnreachableTracker: true},
	}, "3", "T", 0, "", "")
	if got := env["BOX_HOST_MEDIATED_REMOTE"]; got != "1" {
		t.Errorf("BOX_HOST_MEDIATED_REMOTE with ForgeDescriptor.HostMediatedRemote=true: got %q, want %q", got, "1")
	}
	if got := env["BOX_OUTBOX_RELAY_CAPABLE"]; got != "1" {
		t.Errorf("BOX_OUTBOX_RELAY_CAPABLE with ForgeDescriptor.OutboxRelayCapable=true: got %q, want %q", got, "1")
	}
	// FullyLocal is HostMediatedRemote && InBoxUnreachableTracker, both true here.
	if got := env["BOX_FULLY_LOCAL"]; got != "1" {
		t.Errorf("BOX_FULLY_LOCAL with both seams local: got %q, want %q", got, "1")
	}
	if got := env["BOX_IN_BOX_UNREACHABLE_TRACKER"]; got != "1" {
		t.Errorf("BOX_IN_BOX_UNREACHABLE_TRACKER with TrackerDescriptor.InBoxUnreachableTracker=true: got %q, want %q", got, "1")
	}

	env = mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")
	if _, ok := env["BOX_HOST_MEDIATED_REMOTE"]; ok {
		t.Error("BOX_HOST_MEDIATED_REMOTE should be absent when ForgeDescriptor.HostMediatedRemote is false")
	}
	if _, ok := env["BOX_OUTBOX_RELAY_CAPABLE"]; ok {
		t.Error("BOX_OUTBOX_RELAY_CAPABLE should be absent when ForgeDescriptor.OutboxRelayCapable is false")
	}
	if _, ok := env["BOX_FULLY_LOCAL"]; ok {
		t.Error("BOX_FULLY_LOCAL should be absent when ForgeDescriptor/TrackerDescriptor are zero-value")
	}
	if _, ok := env["BOX_IN_BOX_UNREACHABLE_TRACKER"]; ok {
		t.Error("BOX_IN_BOX_UNREACHABLE_TRACKER should be absent when TrackerDescriptor.InBoxUnreachableTracker is false")
	}
}

// Issue #2533: each var is absent when its Config field is empty, including
// TrackerAxisWrite's legitimate empty-for-local-tracker case.
func TestBuildBoxEnvForwardsTrackerAxisAndForgeBackend(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{
		TrackerAxisRead:  "GITHUB",
		TrackerAxisWrite: "GITHUB",
		TrackerAxisFiler: "GH",
		ForgeBackend:     "GH",
	}, "3", "T", 0, "", "")
	if got := env["BOX_TRACKER_AXIS_READ"]; got != "GITHUB" {
		t.Errorf("BOX_TRACKER_AXIS_READ: got %q, want %q", got, "GITHUB")
	}
	if got := env["BOX_TRACKER_AXIS_WRITE"]; got != "GITHUB" {
		t.Errorf("BOX_TRACKER_AXIS_WRITE: got %q, want %q", got, "GITHUB")
	}
	if got := env["BOX_TRACKER_AXIS_FILER"]; got != "GH" {
		t.Errorf("BOX_TRACKER_AXIS_FILER: got %q, want %q", got, "GH")
	}
	if got := env["BOX_FORGE_BACKEND"]; got != "GH" {
		t.Errorf("BOX_FORGE_BACKEND: got %q, want %q", got, "GH")
	}

	env = mustBuildBoxEnv(t, Config{TrackerAxisRead: "LOCAL", TrackerAxisWrite: ""}, "3", "T", 0, "", "")
	if got := env["BOX_TRACKER_AXIS_READ"]; got != "LOCAL" {
		t.Errorf("BOX_TRACKER_AXIS_READ: got %q, want %q", got, "LOCAL")
	}
	if _, ok := env["BOX_TRACKER_AXIS_WRITE"]; ok {
		t.Error("BOX_TRACKER_AXIS_WRITE should be absent when Config.TrackerAxisWrite is empty (local tracker)")
	}

	env = mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")
	for _, name := range []string{"BOX_TRACKER_AXIS_READ", "BOX_TRACKER_AXIS_WRITE", "BOX_TRACKER_AXIS_FILER", "BOX_FORGE_BACKEND"} {
		if _, ok := env[name]; ok {
			t.Errorf("%s should be absent when Config is zero-valued", name)
		}
	}
}

// Issue #2533: each var is present only as "1" when true and absent rather
// than "0" when false, matching BOX_FULLY_LOCAL's forwarding shape.
func TestBuildBoxEnvForwardsFilerEnabledWorkerProvisioned(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{
		FilerEnabled:      true,
		WorkerProvisioned: true,
	}, "3", "T", 0, "", "")
	for _, name := range []string{"BOX_FILER_ENABLED", "BOX_WORKER_PROVISIONED"} {
		if got := env[name]; got != "1" {
			t.Errorf("%s: got %q, want %q", name, got, "1")
		}
	}

	env = mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")
	for _, name := range []string{"BOX_FILER_ENABLED", "BOX_WORKER_PROVISIONED"} {
		if _, ok := env[name]; ok {
			t.Errorf("%s should be absent when the Config field is false", name)
		}
	}
}

// ADR 0075 / issue #7338: ISSUE_ROUTE itself stays off the Box env, so the
// Box learns only that a route is set, as "1" or absent.
func TestBuildBoxEnvForwardsIssueRouted(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{IssueRouted: true}, "3", "T", 0, "", "")
	if got := env["BOX_ISSUE_ROUTED"]; got != "1" {
		t.Errorf("BOX_ISSUE_ROUTED: got %q, want %q", got, "1")
	}
	env = mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")
	if _, ok := env["BOX_ISSUE_ROUTED"]; ok {
		t.Error("BOX_ISSUE_ROUTED should be absent when IssueRouted is false")
	}
}

// Issue #3171: absence is the load-bearing half, because these vars carry
// only an operator's explicit dispatch-time REVIEW_MODEL/REVIEW_EFFORT, so a
// forwarded schema default or document value would silently override the
// baked roster on every dispatch.
func TestBuildBoxEnvForwardsReviewOverrides(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{
		ReviewModelOverride:  "claude-sonnet-5",
		ReviewEffortOverride: "high",
	}, "3", "T", 0, "", "")
	if got := env["BOX_REVIEW_MODEL_OVERRIDE"]; got != "claude-sonnet-5" {
		t.Errorf("BOX_REVIEW_MODEL_OVERRIDE: got %q, want %q", got, "claude-sonnet-5")
	}
	if got := env["BOX_REVIEW_EFFORT_OVERRIDE"]; got != "high" {
		t.Errorf("BOX_REVIEW_EFFORT_OVERRIDE: got %q, want %q", got, "high")
	}

	env = mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")
	for _, name := range []string{"BOX_REVIEW_MODEL_OVERRIDE", "BOX_REVIEW_EFFORT_OVERRIDE"} {
		if _, ok := env[name]; ok {
			t.Errorf("%s should be absent when the Config field is empty", name)
		}
	}
}

// Issue #3445: a failing closure errors rather than silently dropping the
// var: every issue-prompt.md-family prompt tells the Box its body lives in
// the injected ISSUE_TEXT section and not to fetch it from the tracker, so a
// Box launched without it has no recourse.
func TestBuildBoxEnvForwardsIssueText(t *testing.T) {
	env, err := buildBoxEnv(Config{}, issueSubject("3", "T"), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if _, ok := env["ISSUE_TEXT"]; ok {
		t.Error("ISSUE_TEXT should be absent when Config.IssueTextFor is nil")
	}

	env, err = buildBoxEnv(Config{
		IssueTextFor: func(number string) (string, error) { return "the issue body", nil },
	}, issueSubject("3", "T"), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if got := env["ISSUE_TEXT"]; got != "the issue body" {
		t.Errorf("ISSUE_TEXT: got %q, want %q", got, "the issue body")
	}

	// Issue #3470: an empty issue text never becomes a box.Env entry at all,
	// so the runner tests that pass ISSUE_TEXT="" exercise a state real
	// dispatch never produces.
	env, err = buildBoxEnv(Config{
		IssueTextFor: func(number string) (string, error) { return "", nil },
	}, issueSubject("3", "T"), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if _, ok := env["ISSUE_TEXT"]; ok {
		t.Errorf("ISSUE_TEXT should be absent when Config.IssueTextFor resolves to an empty string, got %q", env["ISSUE_TEXT"])
	}

	_, err = buildBoxEnv(Config{
		IssueTextFor: func(number string) (string, error) { return "", errors.New("boom") },
	}, issueSubject("3", "T"), 0, "", "")
	if err == nil {
		t.Fatal("buildBoxEnv: want a non-nil error when Config.IssueTextFor errors")
	}
	if !strings.Contains(err.Error(), "3") {
		t.Errorf("buildBoxEnv error = %v, want it to mention the issue number", err)
	}
}

// Issue #3157: BOX_SCOUT_PROVISIONED mirrors WorkerProvisioned's forwarding
// shape exactly, present only as "1" when true and absent rather than "0"
// when false.
func TestBuildBoxEnvForwardsScoutProvisioned(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{ScoutProvisioned: true}, "3", "T", 0, "", "")
	if got := env["BOX_SCOUT_PROVISIONED"]; got != "1" {
		t.Errorf("BOX_SCOUT_PROVISIONED: got %q, want %q", got, "1")
	}

	env = mustBuildBoxEnv(t, Config{}, "3", "T", 0, "", "")
	if _, ok := env["BOX_SCOUT_PROVISIONED"]; ok {
		t.Error("BOX_SCOUT_PROVISIONED should be absent when Config.ScoutProvisioned is false")
	}
}

// Issue #3875 (ADR 0056): a chore Dispatch forwards CHORE_* and BASE_BRANCH
// straight from the Chore, and never the issue-keyed trio, since a chore key
// names no tracker issue.
func TestBuildBoxEnv_ChoreForwardsChoreVarsNotIssueVars(t *testing.T) {
	var resolveEnvCalls, gotKeys []string
	cfg := Config{
		BoxEnvVars: "BASE_BRANCH MODEL",
		ResolveEnv: func(num, name string) string {
			resolveEnvCalls = append(resolveEnvCalls, name)
			gotKeys = append(gotKeys, num)
			if name == "MODEL" {
				return "from-resolver"
			}
			return ""
		},
		IssueTextFor: func(number string) (string, error) {
			t.Fatalf("IssueTextFor must not be called for a chore Dispatch, got number=%q", number)
			return "", nil
		},
	}
	c := Chore{
		Name:   "lint-sweep",
		Branch: "butler/lint-sweep",
		Scope: chore.Scope{
			Head:      "deadbeef",
			DiffRange: "cafe..deadbeef",
			Slice:     []string{"a.go", "b.go"},
		},
		PromotionClasses: []string{"flaky-test", "dead-code"},
		ClassList:        []string{"flaky-test", "dead-code", "typo"},
		PatchClasses:     []string{"docs-drift"},
	}
	env, err := buildBoxEnv(cfg, choreSubject(dispatchkind.DefaultLedger, c), 0, "", "the-nonce")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}

	if got := env["CHORE_NAME"]; got != "lint-sweep" {
		t.Errorf("CHORE_NAME: got %q, want %q", got, "lint-sweep")
	}
	if got := env["CHORE_HEAD"]; got != "deadbeef" {
		t.Errorf("CHORE_HEAD: got %q, want %q", got, "deadbeef")
	}
	if got := env["CHORE_DIFF_RANGE"]; got != "cafe..deadbeef" {
		t.Errorf("CHORE_DIFF_RANGE: got %q, want %q", got, "cafe..deadbeef")
	}
	if got := env["CHORE_SLICE"]; got != "a.go\nb.go" {
		t.Errorf("CHORE_SLICE: got %q, want %q", got, "a.go\nb.go")
	}
	if got := env["CHORE_CLASSES"]; got != "flaky-test dead-code" {
		t.Errorf("CHORE_CLASSES: got %q, want %q", got, "flaky-test dead-code")
	}
	if got := env["CHORE_CLASS_LIST"]; got != "flaky-test dead-code typo" {
		t.Errorf("CHORE_CLASS_LIST: got %q, want %q", got, "flaky-test dead-code typo")
	}
	if got := env["CHORE_PATCH_CLASSES"]; got != "docs-drift" {
		t.Errorf("CHORE_PATCH_CLASSES: got %q, want %q", got, "docs-drift")
	}
	if got := env["BASE_BRANCH"]; got != "butler/lint-sweep" {
		t.Errorf("BASE_BRANCH: got %q, want %q", got, "butler/lint-sweep")
	}
	for _, unwanted := range []string{"ISSUE_NUMBER", "ISSUE_TITLE", "ISSUE_TEXT"} {
		if v, ok := env[unwanted]; ok {
			t.Errorf("%s should be absent for a chore Dispatch, got %q", unwanted, v)
		}
	}

	for _, name := range resolveEnvCalls {
		if name == "BASE_BRANCH" {
			t.Error("ResolveEnv must not be called with BASE_BRANCH for a chore Dispatch")
		}
	}
	if got := env["MODEL"]; got != "from-resolver" {
		t.Errorf("MODEL: got %q, want %q (other BoxEnvVars still resolve normally)", got, "from-resolver")
	}
	for _, got := range gotKeys {
		if want := dispatchkey.Chore("lint-sweep").String(); got != want {
			t.Errorf("ResolveEnv key: got %q, want %q (subj.key.String(), issue #3954)", got, want)
		}
	}
}

// A chore whose Scope carries no Head/DiffRange/Slice (the first run over an
// empty tree, in principle) forwards none of CHORE_HEAD/CHORE_DIFF_RANGE/
// CHORE_SLICE, matching every other optional field's absent-when-empty shape.
func TestBuildBoxEnv_ChoreOmitsEmptyScopeFields(t *testing.T) {
	env, err := buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "empty", Branch: "b"}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	for _, name := range []string{"CHORE_HEAD", "CHORE_DIFF_RANGE", "CHORE_SLICE"} {
		if v, ok := env[name]; ok {
			t.Errorf("%s should be absent for an empty Scope, got %q", name, v)
		}
	}
}

// A chore whose PromotionClasses is empty omits CHORE_CLASSES entirely, the
// same absent-when-empty shape as every other optional Chore field.
func TestBuildBoxEnv_ChoreOmitsEmptyClasses(t *testing.T) {
	env, err := buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "empty", Branch: "b"}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if v, ok := env["CHORE_CLASSES"]; ok {
		t.Errorf("CHORE_CLASSES should be absent when PromotionClasses is empty, got %q", v)
	}
	if v, ok := env["CHORE_CLASS_LIST"]; ok {
		t.Errorf("CHORE_CLASS_LIST should be absent when ClassList is empty, got %q", v)
	}
}

// CHORE_PATCH_CLASSES (issue #4072, ADR 0057) gets the same
// absent-when-empty treatment.
func TestBuildBoxEnv_ChoreOmitsEmptyPatchClasses(t *testing.T) {
	env, err := buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "empty", Branch: "b"}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if v, ok := env["CHORE_PATCH_CLASSES"]; ok {
		t.Errorf("CHORE_PATCH_CLASSES should be absent when PatchClasses is empty, got %q", v)
	}
}

// CHORE_MAX_FINDINGS forwards the sweep's own room (issue #3994), falling
// back to signalsocket.DefaultMaxIssueIntents when MaxFindings is zero -- the
// same fallback startSignalSocket applies to the socket carrier's cap, so a
// log-carrier Box is told the number a socket-carrier listener enforces.
func TestBuildBoxEnv_ChoreForwardsMaxFindings(t *testing.T) {
	cases := []struct {
		name        string
		maxFindings int
		want        string
	}{
		{"host cap set", 12, "12"},
		{"host cap unset", 0, strconv.Itoa(signalsocket.DefaultMaxIssueIntents)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "empty", Branch: "b", MaxFindings: tc.maxFindings}), 0, "", "")
			if err != nil {
				t.Fatalf("buildBoxEnv: unexpected error: %v", err)
			}
			if got := env["CHORE_MAX_FINDINGS"]; got != tc.want {
				t.Errorf("CHORE_MAX_FINDINGS: got %q, want %q", got, tc.want)
			}
		})
	}
}

// subject is the single source of a Dispatch's key and title (issue #3954,
// #3988): newDispatch sets d.number from subj.key.String(), and announce
// prints subj.title.
func TestSubjectKeyAndTitle(t *testing.T) {
	cases := []struct {
		name      string
		subj      subject
		wantKey   string
		wantTitle string
	}{
		{
			name:      "issue",
			subj:      issueSubject("42", "Fix the thing"),
			wantKey:   "42",
			wantTitle: "Fix the thing",
		},
		{
			name:      "chore",
			subj:      choreSubject(dispatchkind.DefaultLedger, Chore{Name: "lint-sweep"}),
			wantKey:   dispatchkey.Chore("lint-sweep").String(),
			wantTitle: "butler: lint-sweep",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.subj.key.String(); got != c.wantKey {
				t.Errorf("key.String(): got %q, want %q", got, c.wantKey)
			}
			if got := c.subj.title; got != c.wantTitle {
				t.Errorf("title: got %q, want %q", got, c.wantTitle)
			}
		})
	}
}

// RESEARCH_VERDICTS is JSON; the Box derives the research prompt's status enum
// from it (issue #4159), so quotes and spaces must reach the Box unmangled.
func TestBuildBoxEnvForwardsResearchVerdictsJSONVerbatim(t *testing.T) {
	const verdicts = `[{"verdict":"accept","label":"l-accept","description":"a b"}]`
	t.Setenv("RESEARCH_VERDICTS", verdicts)

	cfg := Config{BoxEnvVars: "RESEARCH_VERDICTS"}
	env := mustBuildBoxEnv(t, cfg, "7", "Test issue", 0, "", "")

	if env["RESEARCH_VERDICTS"] != verdicts {
		t.Errorf("RESEARCH_VERDICTS: got %q, want %q", env["RESEARCH_VERDICTS"], verdicts)
	}
}

// A Chore's host-rendered Input (the tuning digest, ADR 0062) forwards as
// CHORE_INPUT verbatim, and a code Chore with none forwards no variable.
func TestBuildBoxEnv_ChoreForwardsInputOnlyWhenSet(t *testing.T) {
	const digest = "# Tuning digest\n\n| Anchor | n |\n|---|---|\n| a1 | 20 |"
	env, err := buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "tuning", Branch: "b", Input: digest}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if got := env["CHORE_INPUT"]; got != digest {
		t.Errorf("CHORE_INPUT: got %q, want %q", got, digest)
	}

	env, err = buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, Chore{Name: "bugs", Branch: "b"}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: unexpected error: %v", err)
	}
	if v, ok := env["CHORE_INPUT"]; ok {
		t.Errorf("CHORE_INPUT should be absent when Input is empty, got %q", v)
	}
}

// The Box clones the host-seeded mirror (git, #6898) and holds no forge
// credential: the remote URL's userinfo stays on the host.
func TestBuildBoxEnvMirrorCloneCarriesNoRemoteCredential(t *testing.T) {
	t.Setenv("CODE_FORGE_REMOTE_URL", "https://oauth2:s3cret@git.example.test/o/r.git")
	cfg := Config{BoxEnvVars: "CODE_FORGE_REMOTE_URL", ForgeDescriptor: backend.Git, TrackerDescriptor: backend.Jira}
	env := mustBuildBoxEnv(t, cfg, "3", "T", 0, "", "")
	if got, want := env["CODE_FORGE_REMOTE_URL"], "https://git.example.test/o/r.git"; got != want {
		t.Errorf("CODE_FORGE_REMOTE_URL = %q, want %q", got, want)
	}
}

// A Box holds no forge credential (issue #6900): no forge token name reaches
// it, whichever backends the run pairs and whatever the launcher's env holds;
// the keys are absent, not blank.
func TestBuildBoxEnvDropsEveryForgeToken(t *testing.T) {
	var tokenNames []string
	for _, d := range backend.Registry {
		if d.TokenEnvVar != "" {
			t.Setenv(d.TokenEnvVar, d.Name+"-secret")
			tokenNames = append(tokenNames, d.TokenEnvVar)
		}
	}
	for _, c := range []struct {
		name           string
		forge, tracker backend.Descriptor
	}{
		{"github", backend.GitHub, backend.GitHub},
		{"forgejo", backend.Forgejo, backend.Forgejo},
		{"local", backend.Local, backend.Local},
		{"git", backend.Git, backend.Jira},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := Config{
				BoxEnvVars:        "REPO_SLUG " + strings.Join(tokenNames, " "),
				ForgeDescriptor:   c.forge,
				TrackerDescriptor: c.tracker,
			}
			env := mustBuildBoxEnv(t, cfg, "3", "T", 0, "", "")
			for _, n := range tokenNames {
				if v, ok := env[n]; ok {
					t.Errorf("%s present: %q", n, v)
				}
			}
			if _, ok := env["REPO_SLUG"]; !ok {
				t.Error("REPO_SLUG dropped; only forge tokens may be")
			}
		})
	}
}

// A Box cannot ask the forge whether its branch has an open PR, so the host
// answers in BOX_HOST_OPEN_PR; a failed lookup must arrive as "unknown", never
// "none" (issue #7146).
func TestBuildBoxEnvHostOpenPR(t *testing.T) {
	errLookup := errors.New("forge down")
	for _, c := range []struct {
		name          string
		kind          string
		selfContained bool
		lookup        func(string) (forge.OpenPR, error)
		want          string
		wantAbsent    bool
		wantCalled    bool
	}{
		{name: "open", lookup: func(string) (forge.OpenPR, error) { return forge.OpenPR{Found: true}, nil }, want: branchrecovery.HostOpenPROpen, wantCalled: true},
		{name: "not open", lookup: func(string) (forge.OpenPR, error) { return forge.OpenPR{}, nil }, want: branchrecovery.HostOpenPRNone, wantCalled: true},
		{name: "error", lookup: func(string) (forge.OpenPR, error) { return forge.OpenPR{}, errLookup }, want: branchrecovery.HostOpenPRUnknown, wantCalled: true},
		{name: "error with found", lookup: func(string) (forge.OpenPR, error) { return forge.OpenPR{Found: true}, errLookup }, want: branchrecovery.HostOpenPRUnknown, wantCalled: true},
		{name: "nil lookup", want: branchrecovery.HostOpenPRUnknown},
		{name: "advise-only kind", kind: "research", lookup: func(string) (forge.OpenPR, error) { return forge.OpenPR{Found: true}, nil }, wantAbsent: true},
		{name: "self-contained", selfContained: true, lookup: func(string) (forge.OpenPR, error) { return forge.OpenPR{Found: true}, nil }, wantAbsent: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls []string
			cfg := Config{Kind: c.kind, SelfContained: c.selfContained}
			if c.lookup != nil {
				cfg.OpenPRForIssue = func(k string) (forge.OpenPR, error) {
					calls = append(calls, k)
					return c.lookup(k)
				}
			}
			env := mustBuildBoxEnv(t, cfg, "3", "T", 0, "", "")
			got, ok := env[branchrecovery.HostOpenPREnv]
			if c.wantAbsent {
				if ok {
					t.Errorf("BOX_HOST_OPEN_PR = %q, want absent", got)
				}
			} else if got != c.want {
				t.Errorf("BOX_HOST_OPEN_PR = %q, want %q", got, c.want)
			}
			if c.wantCalled {
				if len(calls) != 1 || calls[0] != env["DISPATCH_KEY"] {
					t.Errorf("OpenPRForIssue calls = %v, want one with DISPATCH_KEY %q", calls, env["DISPATCH_KEY"])
				}
			} else if len(calls) != 0 {
				t.Errorf("OpenPRForIssue called %v, want no lookup", calls)
			}
		})
	}
}

// Issue #6924: the prompt offers the `signal issue` / `signal issue-search`
// verbs only where the socket serves them, so each signal is positive-only and
// requires both the socket carrier and a host-built reader/searcher.
func TestBuildBoxEnvForwardsIssueSignals(t *testing.T) {
	cases := []struct {
		name                 string
		carrier              string
		reader               signalsocket.IssueReader
		searcher             signalsocket.IssueSearcher
		wantRead, wantSearch bool
	}{
		{"socket with both", "socket", &fakeIssueReader{}, &fakeIssueSearcher{}, true, true},
		{"socket reader only", "socket", &fakeIssueReader{}, nil, true, false},
		{"socket with neither", "socket", nil, nil, false, false},
		{"log carrier with both", "log", &fakeIssueReader{}, &fakeIssueSearcher{}, false, false},
		{"default carrier with both", "", &fakeIssueReader{}, &fakeIssueSearcher{}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := mustBuildBoxEnv(t, Config{
				SignalCarrier: tc.carrier,
				IssueReader:   tc.reader,
				IssueSearcher: tc.searcher,
			}, "3", "T", 0, "", "")
			for name, want := range map[string]bool{
				"BOX_SIGNAL_ISSUE_READ":   tc.wantRead,
				"BOX_SIGNAL_ISSUE_SEARCH": tc.wantSearch,
			} {
				got, ok := env[name]
				switch {
				case want && got != "1":
					t.Errorf("%s: got %q, want %q", name, got, "1")
				case !want && ok:
					t.Errorf("%s: got %q, want absent", name, got)
				}
			}
		})
	}
}

// A third-party tracker's declared displayName reaches the Box; a first-party
// tracker's does not, so its Box env is unchanged.
func TestBuildBoxEnvForwardsThirdPartyTrackerDisplayName(t *testing.T) {
	env := mustBuildBoxEnv(t, Config{TrackerDescriptor: backend.ThirdPartyTracker("fixture", "Fixture")}, "3", "T", 0, "", "")
	if got := env["BOX_TRACKER_DISPLAY_NAME"]; got != "Fixture" {
		t.Errorf("BOX_TRACKER_DISPLAY_NAME: got %q, want %q", got, "Fixture")
	}
	env = mustBuildBoxEnv(t, Config{TrackerDescriptor: backend.GitHub}, "3", "T", 0, "", "")
	if _, ok := env["BOX_TRACKER_DISPLAY_NAME"]; ok {
		t.Error("BOX_TRACKER_DISPLAY_NAME should be absent for a first-party tracker")
	}
}

// A third-party forge's descriptor tells the Box it relays a PR hand-off and
// carries the derived backend signal, and mounts the outbox bundle.
func TestBuildBoxEnvThirdPartyForge(t *testing.T) {
	d := backend.ThirdPartyForge("fixture", "Fixture")
	cfg := Config{ForgeDescriptor: d, ForgeBackend: d.ForgeBackend}
	env := mustBuildBoxEnv(t, cfg, "3", "T", 0, "", "")
	if got := env["BOX_FORGE_BACKEND"]; got == "" || got != backend.ThirdPartySignal("fixture") {
		t.Errorf("BOX_FORGE_BACKEND = %q, want the derived signal %q", got, backend.ThirdPartySignal("fixture"))
	}
	if env["BOX_OUTBOX_RELAY_CAPABLE"] != "1" {
		t.Error("BOX_OUTBOX_RELAY_CAPABLE should be set for a third-party forge")
	}
	if !needsOutbox(cfg) {
		t.Error("needsOutbox = false, want true: a third-party forge's Box hands its bundle to the host")
	}
}

// ADR 0080: PR_REVIEW_TEXT is read only where BOX_HOST_OPEN_PR is, and only an
// issue-keyed Dispatch can have a PR to read.
func TestBuildBoxEnvPRReviewText(t *testing.T) {
	errRead := errors.New("forge down")
	for _, c := range []struct {
		name          string
		cfg           Config
		lookupErr     bool
		wantPR        forge.OpenPR
		hook          func(forge.OpenPR) (forge.PRReviewSnapshot, error)
		chore         bool
		want          string
		wantErr       bool
		wantCalled    bool
		wantKeyAbsent bool
	}{
		{name: "text", hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) {
			return forge.PRReviewSnapshot{Text: "### `a.go:1`\n"}, nil
		}, want: "### `a.go:1`\n", wantCalled: true, wantPR: forge.OpenPR{Found: true, URL: "https://forge.example/pr/9"}},
		{name: "empty", hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) { return forge.PRReviewSnapshot{Text: ""}, nil }, wantCalled: true, wantKeyAbsent: true, wantPR: forge.OpenPR{Found: true, URL: "https://forge.example/pr/9"}},
		{name: "error", hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) { return forge.PRReviewSnapshot{}, errRead }, wantErr: true, wantCalled: true, wantPR: forge.OpenPR{Found: true, URL: "https://forge.example/pr/9"}},
		{name: "lookup error", lookupErr: true, hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) {
			return forge.PRReviewSnapshot{}, nil
		}, wantCalled: true, wantKeyAbsent: true},
		{name: "nil hook", wantKeyAbsent: true},
		{name: "advise-only kind", cfg: Config{Kind: "research"}, hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) { return forge.PRReviewSnapshot{Text: "x"}, nil }, wantKeyAbsent: true},
		{name: "self-contained", cfg: Config{SelfContained: true}, hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) { return forge.PRReviewSnapshot{Text: "x"}, nil }, wantKeyAbsent: true},
		{name: "chore", chore: true, hook: func(forge.OpenPR) (forge.PRReviewSnapshot, error) { return forge.PRReviewSnapshot{Text: "x"}, nil }, wantKeyAbsent: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls []forge.OpenPR
			cfg := c.cfg
			cfg.OpenPRForIssue = func(string) (forge.OpenPR, error) {
				if c.lookupErr {
					return forge.OpenPR{}, errors.New("lookup down")
				}
				return forge.OpenPR{Found: true, URL: "https://forge.example/pr/9"}, nil
			}
			if c.hook != nil {
				cfg.PRReviewTextFor = func(pr forge.OpenPR) (forge.PRReviewSnapshot, error) {
					calls = append(calls, pr)
					return c.hook(pr)
				}
			}
			subj := issueSubject("3", "T")
			if c.chore {
				subj = choreSubject(dispatchkind.DefaultLedger, Chore{Name: "lint-sweep"})
			}
			env, err := buildBoxEnv(cfg, subj, 0, "", "")
			if (err != nil) != c.wantErr {
				t.Fatalf("buildBoxEnv err = %v, wantErr %v", err, c.wantErr)
			}
			if c.wantErr {
				if !strings.Contains(err.Error(), "3") {
					t.Errorf("error = %v, want it to mention the issue number", err)
				}
			} else if got, ok := env["PR_REVIEW_TEXT"]; c.wantKeyAbsent == ok || got != c.want {
				t.Errorf("PR_REVIEW_TEXT = %q (present %v), want %q (absent %v)", got, ok, c.want, c.wantKeyAbsent)
			}
			if (len(calls) > 0) != c.wantCalled {
				t.Errorf("hook calls = %v, wantCalled %v", calls, c.wantCalled)
			}
			if c.wantCalled && calls[0] != c.wantPR {
				t.Errorf("hook got %+v, want %+v", calls[0], c.wantPR)
			}
			if c.lookupErr {
				if got := env[branchrecovery.HostOpenPREnv]; got != branchrecovery.HostOpenPRUnknown {
					t.Errorf("BOX_HOST_OPEN_PR = %q, want unknown", got)
				}
			}
		})
	}
}

// One env build is one forge lookup: the review hook reuses the open-PR
// resolution BOX_HOST_OPEN_PR was rendered from.
func TestBuildBoxEnv_OneOpenPRLookupWithReviewHook(t *testing.T) {
	lookups := 0
	var seen []forge.OpenPR
	cfg := Config{
		OpenPRForIssue: func(string) (forge.OpenPR, error) {
			lookups++
			return forge.OpenPR{Found: true, URL: "u"}, nil
		},
		PRReviewTextFor: func(pr forge.OpenPR) (forge.PRReviewSnapshot, error) {
			seen = append(seen, pr)
			return forge.PRReviewSnapshot{Text: "x"}, nil
		},
	}
	mustBuildBoxEnv(t, cfg, "3", "T", 0, "", "")
	if lookups != 1 {
		t.Errorf("open-PR lookups = %d, want 1", lookups)
	}
	if len(seen) != 1 || seen[0] != (forge.OpenPR{Found: true, URL: "u"}) {
		t.Errorf("review hook calls = %+v, want one with the looked-up PR", seen)
	}
}

// PR_REVIEW_AUTOMATED rides with PR_REVIEW_TEXT: set to "1" only when the
// snapshot reports an automated reviewer's comment, absent otherwise.
func TestBuildBoxEnvPRReviewAutomated(t *testing.T) {
	for _, c := range []struct {
		name string
		snap forge.PRReviewSnapshot
		want bool
	}{
		{name: "automated", snap: forge.PRReviewSnapshot{Text: "x", Automated: true}, want: true},
		{name: "human only", snap: forge.PRReviewSnapshot{Text: "x"}},
		{name: "no text", snap: forge.PRReviewSnapshot{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := Config{
				OpenPRForIssue:  func(string) (forge.OpenPR, error) { return forge.OpenPR{Found: true, URL: "u"}, nil },
				PRReviewTextFor: func(forge.OpenPR) (forge.PRReviewSnapshot, error) { return c.snap, nil },
			}
			env := mustBuildBoxEnv(t, cfg, "3", "T", 0, "", "")
			got, ok := env["PR_REVIEW_AUTOMATED"]
			if ok != c.want || (ok && got != "1") {
				t.Errorf("PR_REVIEW_AUTOMATED = %q (present %v), want present %v with value 1", got, ok, c.want)
			}
		})
	}
}

// CHORE_REQUIRE_METRIC tells driver-exec a finding must name a metric; only a
// Chore that asks for it forwards it.
func TestBuildBoxEnv_ChoreForwardsRequireMetricOnlyWhenAsked(t *testing.T) {
	for _, want := range []bool{true, false} {
		c := Chore{Name: "tuning", Input: "digest", MetricRequired: want}
		env, err := buildBoxEnv(Config{}, choreSubject(dispatchkind.DefaultLedger, c), 0, "", "the-nonce")
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := env["CHORE_REQUIRE_METRIC"]; ok != want || (ok && got != "1") {
			t.Errorf("MetricRequired=%v: CHORE_REQUIRE_METRIC = %q (present %v), want \"1\" iff asked", want, got, ok)
		}
	}
}
