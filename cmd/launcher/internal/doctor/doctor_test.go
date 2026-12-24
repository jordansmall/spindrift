package doctor

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
)

func defaultDoctorConfig() Config {
	return Config{
		IssueTracker:    "github",
		TokenHint:       "GH_TOKEN",
		Label:           "ready-for-agent",
		InProgressLabel: "agent-in-progress",
		FailedLabel:     "agent-failed",
		CompleteLabel:   "agent-complete",
		// "manual" keeps the branch-protection row Advisory (issue #2570): most
		// tests' forge.Fake never scripts SetBranchProtected, so Required would
		// fail spuriously. Branch-protection tests override MergePolicy and
		// BaseBranch.
		MergePolicy: "manual",
		BaseBranch:  "main",
	}
}

func TestAdvisoryLabelNames_MatchesTierFuncsConcatenatedInOrder(t *testing.T) {
	var want []string
	want = append(want, ResearchLabelNames()...)
	want = append(want, PriorityLabelNames()...)
	want = append(want, AmbiguousLabelNames()...)
	// Named rows, not a LedgerKeyed() filter, so a bug in the filter
	// ledgerTiers uses cannot hide on both sides.
	want = append(want, ledgerLabelNamesFor([]*dispatchkind.Descriptor{dispatchkind.Butler, dispatchkind.Security})...)
	want = append(want, FlakeLabelNames()...)
	want = append(want, RecoverLabelNames()...)

	got := AdvisoryLabelNames()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AdvisoryLabelNames() = %v, want %v", got, want)
	}
}

// An empty ref (ambiguous-spec's) must add no space, or a report line gets a
// double space before the em dash.
func TestRefSuffix(t *testing.T) {
	cases := []struct {
		ref  string
		want string
	}{
		{"", ""},
		{"(ADR 0040)", " (ADR 0040)"},
	}
	for _, c := range cases {
		if got := refSuffix(c.ref); got != c.want {
			t.Errorf("refSuffix(%q) = %q, want %q", c.ref, got, c.want)
		}
	}
}

// Pinned to cmd/launcher/testdata/golden/doctor-healthy-report.txt's wording.
func TestAllLabelsPresentMessage_ExactString(t *testing.T) {
	const want = "all triage, research, priority, ambiguous-spec, butler, security, flake, and recover labels present"
	if got := allLabelsPresentMessage(); got != want {
		t.Fatalf("allLabelsPresentMessage() = %q, want %q", got, want)
	}
}

func TestRun_ConnectivityAndRecoverableIssuesProbesSucceed(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	wantLines := []string{
		"ok: issue tracker confirmed — owner/repo is reachable",
		"ok: code forge confirmed — owner/repo is reachable",
		"ok: 0 recoverable issue(s) — run `spindrift recover <issue>` to land each",
	}
	lastIdx := -1
	for _, want := range wantLines {
		idx := strings.Index(out, want)
		if idx == -1 {
			t.Fatalf("output missing line %q, got:\n%s", want, out)
		}
		if idx <= lastIdx {
			t.Fatalf("line %q not in expected order, got:\n%s", want, out)
		}
		lastIdx = idx
	}
}

// Research labels stay advisory (ADR 0022): the daemon's startup preflight
// (issue #3544) gates on doctor's exit code, so promoting one to Required
// would refuse daemon startups for a family ADR 0022 keeps optional.
func TestRun_MissingResearchLabelsAreAdvisoryNotFatal(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	for _, label := range ResearchLabelNames() {
		wantAdvisory := "advisory: label \"" + label + "\" missing"
		if !strings.Contains(out, wantAdvisory) {
			t.Errorf("output missing advisory line for %q, got:\n%s", label, out)
		}
		wantFatal := "MISSING: label \"" + label + "\" missing"
		if strings.Contains(out, wantFatal) {
			t.Errorf("output reports research label %q as MISSING (fatal), want advisory only:\n%s", label, out)
		}
	}
}

func TestRun_IssueTrackerAuthFailure_CodeForgeProbeDoesNotRun(t *testing.T) {
	it := forge.NewFake()
	it.ProbeErr = forge.ErrAuthFailure
	cf := forge.NewFake()
	cf.ProbeRepo = "owner/repo"

	var buf bytes.Buffer
	err := Run(it, cf, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, forge.ErrAuthFailure) {
		t.Errorf("want ErrAuthFailure, got %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}
	if !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Errorf("want error to mention GH_TOKEN, got: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "ok: issue tracker confirmed") {
		t.Errorf("want no issue-tracker success line on failure, got:\n%s", out)
	}
	if strings.Contains(out, "ok: code forge confirmed") {
		t.Errorf("want code forge probe to never run (fail-fast, no short-circuit into an extra live call) once the issue-tracker probe fails, got:\n%s", out)
	}
}

func TestRun_IssueTrackerProbeError_SentinelTextNotDuplicated(t *testing.T) {
	const detail = "backend detail XYZ"
	// echo is the phrase a wrapper prefix would repeat; auth's old prefix
	// "forge auth check failed" echoed its sentinel without matching it verbatim.
	for _, tc := range []struct {
		sentinel error
		echo     string
	}{
		{forge.ErrAuthFailure, "forge auth"},
		{forge.ErrRepoNotFound, forge.ErrRepoNotFound.Error()},
		{forge.ErrRateLimit, forge.ErrRateLimit.Error()},
	} {
		sentinel := tc.sentinel
		t.Run(sentinel.Error(), func(t *testing.T) {
			it := forge.NewFake()
			it.ProbeErr = fmt.Errorf("%w: %s", sentinel, detail)

			var buf bytes.Buffer
			err := Run(it, forge.NewFake(), defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if n := strings.Count(err.Error(), tc.echo); n != 1 {
				t.Errorf("%q appears %d times, want 1: %v", tc.echo, n, err)
			}
			if !strings.Contains(err.Error(), detail) {
				t.Errorf("want backend detail preserved, got: %v", err)
			}
			if !errors.Is(err, ErrConnectivity) || !errors.Is(err, sentinel) {
				t.Errorf("want ErrConnectivity and %v in chain, got %v", sentinel, err)
			}
		})
	}
}

// The launcher refuses REPO_SLUG as an env var (#6623), so the default
// repo-not-found hint must name the flag and the config key instead.
func TestRun_RepoNotFound_DefaultSlugHintNamesFlagAndConfigKey(t *testing.T) {
	it := forge.NewFake()
	it.ProbeErr = fmt.Errorf("%w", forge.ErrRepoNotFound)

	var buf bytes.Buffer
	err := Run(it, forge.NewFake(), defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "--repo-slug / forge.repoSlug") {
		t.Errorf("want hint naming --repo-slug / forge.repoSlug, got: %v", err)
	}
	if strings.Contains(err.Error(), "REPO_SLUG") {
		t.Errorf("want no REPO_SLUG env var in hint, got: %v", err)
	}
}

func TestRun_IssueTrackerRepoMoved_NamesRepoSlugWithBaseURLFallback(t *testing.T) {
	it := forge.NewFake()
	// The shape connectortracker's CheckProbeStatus returns for a 3xx.
	it.ProbeErr = fmt.Errorf("%w: %w", forge.ErrRepoNotFound, forge.ErrRepoMoved)
	cfg := defaultDoctorConfig()
	cfg.SlugHint = "--forgejo-base-url / issues.forgejo.baseURL"

	var buf bytes.Buffer
	err := Run(it, forge.NewFake(), cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrConnectivity) || !errors.Is(err, forge.ErrRepoNotFound) {
		t.Errorf("want ErrConnectivity and ErrRepoNotFound in chain, got %v", err)
	}
	if !strings.Contains(err.Error(), "update REPO_SLUG / --repo-slug / forge.repoSlug to its new name") {
		t.Errorf("want remedy naming REPO_SLUG, got: %v", err)
	}
	// A wrong host redirects too, so the base URL stays a fallback clause.
	if !strings.Contains(err.Error(), "or check --forgejo-base-url / issues.forgejo.baseURL is correct if only the host moved") {
		t.Errorf("want base URL fallback clause, got: %v", err)
	}
}

func TestRun_IssueTrackerRepoMoved_NoSlugScopeKeepsBackendHint(t *testing.T) {
	it := forge.NewFake()
	// A Jira probe has no repository, but its redirect wraps the same sentinels.
	it.ProbeErr = fmt.Errorf("%w: %w", forge.ErrRepoNotFound, forge.ErrRepoMoved)
	cfg := defaultDoctorConfig()
	cfg.NoRepoSlugScope = true
	cfg.SlugHint = "JIRA_BASE_URL / JIRA_PROJECT_KEY"

	var buf bytes.Buffer
	err := Run(it, forge.NewFake(), cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrConnectivity) || !errors.Is(err, forge.ErrRepoNotFound) {
		t.Errorf("want ErrConnectivity and ErrRepoNotFound in chain, got %v", err)
	}
	if !strings.Contains(err.Error(), "check JIRA_BASE_URL / JIRA_PROJECT_KEY is correct") {
		t.Errorf("want the Jira hint, got: %v", err)
	}
	if strings.Contains(err.Error(), "REPO_SLUG") {
		t.Errorf("want no REPO_SLUG remedy for a tracker with its own scope knob, got: %v", err)
	}
}

func TestRun_IssueTrackerRateLimitWrappedAsNotFound_SaysQuotaNotSlug(t *testing.T) {
	it := forge.NewFake()
	// The shape connectortracker.Probe returns: TestProbeRateLimitAndAuthAlsoMatchNotFound.
	it.ProbeErr = fmt.Errorf("%w: %w", forge.ErrRepoNotFound, forge.ErrRateLimit)

	var buf bytes.Buffer
	err := Run(it, forge.NewFake(), defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "quota window") {
		t.Errorf("want error to mention the quota window, got: %v", err)
	}
	if strings.Contains(err.Error(), "is correct") {
		t.Errorf("want no slug hint for a rate-limited probe, got: %v", err)
	}
}

func TestRun_IssueTrackerRateLimit_CodeForgeProbeDoesNotRun(t *testing.T) {
	it := forge.NewFake()
	it.ProbeErr = forge.ErrRateLimit
	cf := forge.NewFake()
	cf.ProbeRepo = "owner/repo"

	var buf bytes.Buffer
	err := Run(it, cf, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, forge.ErrRateLimit) {
		t.Errorf("want ErrRateLimit, got %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}
	if !strings.Contains(err.Error(), "quota window") {
		t.Errorf("want error to mention the quota window, got: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "ok: issue tracker confirmed") {
		t.Errorf("want no issue-tracker success line on failure, got:\n%s", out)
	}
	if strings.Contains(out, "ok: code forge confirmed") {
		t.Errorf("want code forge probe to never run (fail-fast, no short-circuit into an extra live call) once the issue-tracker probe fails, got:\n%s", out)
	}
}

// A failing code-forge row must not be written to w as a MISSING line: the
// caller (doctorReport) already prints the returned error, so reporting the row
// too would double-report it. The recoverable-issues probe never runs either.
func TestRun_CodeForgeProbeFailure_OmitsMissingLineAndSkipsRecoverableCheck(t *testing.T) {
	it := forge.NewFake()
	it.ProbeRepo = "owner/repo"
	cf := forge.NewFake()
	wantErr := errors.New("boom")
	cf.ProbeErr = wantErr

	var buf bytes.Buffer
	err := Run(it, cf, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "code forge connectivity check failed") || !errors.Is(err, wantErr) {
		t.Errorf("want wrapped code-forge connectivity error, got: %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "MISSING: code-forge") {
		t.Errorf("want no MISSING line for the failing code-forge row (reported only via the returned error), got:\n%s", out)
	}
	if strings.Contains(out, "recoverable issue(s)") {
		t.Errorf("want recoverable-issues probe to never run once code-forge fails, got:\n%s", out)
	}
	if len(it.ListIssuesCalls) != 0 {
		t.Errorf("want ListIssues never called once code-forge probe fails, got calls: %v", it.ListIssuesCalls)
	}
}

// A connectivity failure in quiet mode writes nothing to w: the returned error
// is the only report, so a remedy line or MISSING row on stdout would
// double-report it.
func TestRun_ConnectivityFailure_QuietWritesNothingToStdout(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func() (*forge.Fake, *forge.Fake)
	}{
		{"issue-tracker", func() (*forge.Fake, *forge.Fake) {
			it := forge.NewFake()
			it.ProbeErr = forge.ErrAuthFailure
			cf := forge.NewFake()
			cf.ProbeRepo = "owner/repo"
			return it, cf
		}},
		{"code-forge", func() (*forge.Fake, *forge.Fake) {
			it := forge.NewFake()
			it.ProbeRepo = "owner/repo"
			cf := forge.NewFake()
			cf.ProbeErr = errors.New("boom")
			return it, cf
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			it, cf := tc.setup()
			var buf bytes.Buffer
			err := Run(it, cf, defaultDoctorConfig(), NewReporter(&buf, false), bufio.NewScanner(strings.NewReader("")), false, nil)
			if !errors.Is(err, ErrConnectivity) {
				t.Errorf("want ErrConnectivity, got %v", err)
			}
			if got := buf.String(); got != "" {
				t.Errorf("want empty stdout in quiet mode, got:\n%s", got)
			}
		})
	}
}

// A caller-supplied extraChecks row that fails is reported but never fails Run,
// even at the Required tier: extraChecks are informational only.
func TestRun_ExtraChecks_FailingRequiredRowIsReportedButDoesNotFailRun(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	wantErr := errors.New("extra required check failed")
	extra := []Check{
		{
			Name:  "fake required launcher check",
			Tier:  Required,
			Probe: func() (any, error) { return nil, wantErr },
		},
	}

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, extra)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "fake required launcher check") {
		t.Errorf("want output to report the failing extraChecks row, got:\n%s", out)
	}
	if !strings.Contains(out, wantErr.Error()) {
		t.Errorf("want output to include the row's error text, got:\n%s", out)
	}
}

func TestRun_ExtraChecks_FailingAdvisoryRowDoesNotFailRun(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

	extra := []Check{
		{
			Name:  "fake advisory launcher check",
			Tier:  Advisory,
			Probe: func() (any, error) { return nil, errors.New("advisory check failed") },
		},
	}

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, extra)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "fake advisory launcher check") {
		t.Errorf("want output to report the failing advisory extraChecks row, got:\n%s", out)
	}
}

// Merge policies "immediate", "auto" and the empty default all map to the
// Required tier, so an unprotected base branch fails Run (AC1).
func TestRun_BranchProtection_RequiredTierUnprotectedFailsRun(t *testing.T) {
	for _, mergePolicy := range []string{"immediate", "auto", ""} {
		t.Run(mergePolicy, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
			f.SetBranchProtected("main", false)

			cfg := defaultDoctorConfig()
			cfg.MergePolicy = mergePolicy
			cfg.BaseBranch = "main"

			var buf bytes.Buffer
			err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "not protected") {
				t.Errorf("want error to mention base branch and not-protected, got: %v", err)
			}
		})
	}
}

// Merge policy "manual" maps to the Advisory tier, so an unprotected base
// branch is reported without failing Run.
func TestRun_BranchProtection_AdvisoryTierUnprotectedReportsButDoesNotFailRun(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	f.SetBranchProtected("main", false)

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "manual"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "advisory: branch-protection") {
		t.Errorf("want advisory line for branch-protection row, got:\n%s", out)
	}
}

// A forge with no branch-protection API (push-only, local) reports the row as
// not applicable under every merge policy.
func TestRun_BranchProtection_NotApplicableForForgeWithoutProtectionAPI(t *testing.T) {
	for _, mergePolicy := range []string{"immediate", "manual"} {
		t.Run(mergePolicy, func(t *testing.T) {
			it := forge.NewFake()
			it.ProbeRepo = "owner/repo"
			it.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
			cf := it.AsPushOnly()

			cfg := defaultDoctorConfig()
			cfg.MergePolicy = mergePolicy
			cfg.BaseBranch = "main"

			var buf bytes.Buffer
			err := Run(it, cf, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			out := buf.String()
			const want = "ok: not applicable (code forge has no branch-protection API)\n"
			if !strings.Contains(out, want) {
				t.Errorf("want output to contain %q, got:\n%s", want, out)
			}
		})
	}
}

// A probe failure, such as a missing token permission, degrades to
// non-blocking even under a Required merge policy (AC3), while the failure and
// its remedy line stay visible in the output.
func TestRun_BranchProtection_ProbeFailureDegradesAndDoesNotFailRun(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	probeErr := errors.New("missing token permission")
	f.SetBranchProtectedErr("main", probeErr)

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "auto"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "advisory: branch-protection") {
		t.Errorf("want advisory line for the degraded branch-protection row, got:\n%s", out)
	}
	if strings.Contains(out, "MISSING: branch-protection") {
		t.Errorf("want no MISSING line for the degraded branch-protection row, got:\n%s", out)
	}
	if strings.Contains(out, "check degraded") {
		t.Errorf("want ErrDegraded's internal sentinel text trimmed from output, got:\n%s", out)
	}
	if !strings.Contains(out, "remedy:") {
		t.Errorf("want remedy line printed for the degraded branch-protection row, got:\n%s", out)
	}
	if !strings.Contains(out, probeErr.Error()) {
		t.Errorf("want output to include the underlying probe error text, got:\n%s", out)
	}
}

func TestRun_BranchProtection_ProtectedAndRequiredSucceeds(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	f.SetBranchProtected("main", true)

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, `ok: base branch "main" is protected`) {
		t.Errorf("want ok line for branch-protection row, got:\n%s", out)
	}
}

func TestRun_RecoverableIssuesProbeFailure_WrapsErrConnectivity(t *testing.T) {
	// Recoverable must map to a real label: the probe skips the ListIssues
	// round-trip for an unmapped state (it lists no issue anyway), so this test
	// would never reach the failure it pins. forge.NewFake() leaves it unmapped.
	f := forge.NewFake(forge.DispatchLabels{Recoverable: "needs-recovery"})
	f.ProbeRepo = "owner/repo"
	wantErr := errors.New("boom")
	f.ListIssuesErr = wantErr

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("want wrapped underlying error, got: %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}
}

func TestRun_ListLabelsFailure_WrapsErrConnectivity(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	wantErr := errors.New("boom")
	f.ListLabelsErr = wantErr

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("want wrapped underlying error, got: %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}
}

// Creating a label is itself a connectivity operation against the forge, so a
// CreateLabel failure carries the same classification (issue #2569).
func TestRun_CreateLabelFailure_WrapsErrConnectivity(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // three work labels missing
	wantErr := errors.New("boom")
	f.CreateLabelErr = wantErr

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("want wrapped underlying error, got: %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}
}

// A CreateLabel failure on an advisory-tier label (here, ambiguous-spec) must
// not fail Run: accepting the create-labels prompt must never be worse than
// declining it (issue #2569).
func TestRun_CreateLabelFailure_AdvisoryLabelDoesNotFailRun(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	// Only the ambiguous-spec and butler labels are missing: pinning the row's
	// exact text needs a single deterministic ambiguous-spec miss rather than
	// the whole research family.
	f.Labels = append([]string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"},
		append(ResearchLabelNames(), PriorityLabelNames()...)...)
	wantErr := errors.New("boom")
	f.CreateLabelErr = wantErr

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err != nil {
		t.Fatalf("advisory-label create failure must not fail Run, got: %v", err)
	}
	// Pins the row through rep.Finding(Advisory, ...): the "advisory: " prefix
	// plus a trailing newline, and nothing else on the line.
	want := "advisory: create label \"agent-ambiguous-spec\" failed: boom — does not fail this check\n"
	if !strings.Contains(buf.String(), want) {
		t.Errorf("want exact advisory create-failure line %q, got:\n%s", want, buf.String())
	}
}

// The error must name each missing label rather than say "one or more", so a
// stderr summary tells an operator exactly which labels to create, and each
// row must carry the fatal MISSING prefix rather than advisory (issue #2569).
func TestRun_NonInteractive_MissingWorkLabels_WrapsErrRequiredLabelsMissing(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // agent-in-progress, agent-failed, agent-complete missing

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrRequiredLabelsMissing) {
		t.Errorf("want ErrRequiredLabelsMissing (issue #2569 exit-code vocabulary), got %v", err)
	}
	for _, label := range []string{"agent-in-progress", "agent-failed", "agent-complete"} {
		if !strings.Contains(err.Error(), label) {
			t.Errorf("want error to name missing label %q, got: %v", label, err)
		}
		if !strings.Contains(buf.String(), "MISSING: label \""+label+"\" missing") {
			t.Errorf("want fatal MISSING line for work label %q, got:\n%s", label, buf.String())
		}
	}
}

func TestRun_TTY_Decline_WrapsErrRequiredLabelsMissing(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // three work labels missing

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("n\n")), true, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrRequiredLabelsMissing) {
		t.Errorf("want ErrRequiredLabelsMissing (issue #2569 exit-code vocabulary), got %v", err)
	}
	// A declined prompt writes one bare "\n" right after the prompt's `[N]one `:
	// Passthrough adds no prefix and no newline of its own.
	if got := buf.String(); !strings.HasSuffix(got, "[N]one \n") {
		t.Errorf("want the declined prompt followed by a bare newline with no prefix, got tail: %q", got[max(0, len(got)-30):])
	}
}

func TestRun_StillMissingAfterCreation_WrapsErrRequiredLabelsMissing(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	present := []string{"ready-for-agent", "agent-in-progress", "agent-failed"} // agent-complete missing
	f.Labels = present
	f.LabelsSeq = [][]string{
		present,
		present, // re-verify: agent-complete still missing despite CreateLabel "succeeding"
	}

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrRequiredLabelsMissing) {
		t.Errorf("want ErrRequiredLabelsMissing (issue #2569 exit-code vocabulary), got %v", err)
	}
	if !strings.Contains(err.Error(), "agent-complete") {
		t.Errorf("want error to name still-missing label \"agent-complete\", got: %v", err)
	}
}

// A blocking branch-protection failure must not short-circuit the rest of Run
// the way a connectivity-phase failure does (AC3, issue #2798): the later rows
// and the failing row's own MISSING and remedy lines must all still reach the
// output.
func TestRun_BranchProtection_RequiredTierUnprotectedDoesNotSkipLaterRows(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
	f.SetBranchProtected("main", false)

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "not protected") {
		t.Errorf("want error to mention base branch and not-protected, got: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "recoverable issue(s)") {
		t.Errorf("want recoverable-issues row to still run past a blocking branch-protection failure, got:\n%s", out)
	}
	for _, label := range []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"} {
		if !strings.Contains(out, `ok: label "`+label+`" present`) {
			t.Errorf("want per-label row for %q to still run, got:\n%s", label, out)
		}
	}
	if !strings.Contains(out, "MISSING: branch-protection") {
		t.Errorf("want MISSING line for the blocking branch-protection row, got:\n%s", out)
	}
	if !strings.Contains(out, "remedy:") {
		t.Errorf("want remedy line for the blocking branch-protection row, got:\n%s", out)
	}
}

// An unprotected base under a Required merge policy must not suppress the
// interactive create-missing-labels offer (AC3, issue #2798), and the deferred
// configuration-phase error still wins over any label error.
func TestRun_BranchProtection_RequiredTierUnprotected_StillOffersLabelCreation(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // agent-in-progress, agent-failed, agent-complete missing
	f.SetBranchProtected("main", false)

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "not protected") {
		t.Errorf("want the returned error to still be the branch-protection failure, got: %v", err)
	}
	if errors.Is(err, ErrRequiredLabelsMissing) {
		t.Errorf("want branch-protection error to take precedence over any label error, got: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "missing label(s)") {
		t.Errorf("want the create-label offer to still be printed, got:\n%s", out)
	}
	gotNames := make(map[string]bool, len(f.CreateLabelCalls))
	for _, c := range f.CreateLabelCalls {
		gotNames[c.Name] = true
	}
	for _, label := range []string{"agent-in-progress", "agent-failed", "agent-complete"} {
		if !gotNames[label] {
			t.Errorf("want CreateLabel called for missing label %q, got calls: %v", label, f.CreateLabelCalls)
		}
	}
}

// The precedence rule (issue #2798): with both an unprotected required base
// branch and missing work labels in non-interactive mode, Run returns the branch-protection error, not ErrRequiredLabelsMissing.
func TestRun_BranchProtection_RequiredTierUnprotected_NonInteractivePrecedence(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // three work labels missing
	f.SetBranchProtected("main", false)

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "not protected") {
		t.Errorf("want the branch-protection error to win, got: %v", err)
	}
	if errors.Is(err, ErrRequiredLabelsMissing) {
		t.Errorf("want branch-protection error to take precedence over the label error, got: %v", err)
	}
}

// The loser of the #2798 precedence rule must not disappear: the deferred
// branch-protection error still wins Run's return value, but the ListLabels
// failure it masks must still reach the operator through the report stream.
func TestRun_BranchProtection_RequiredTierUnprotected_ListLabelsErrorReportedNotSwallowed(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.SetBranchProtected("main", false)
	wantLabelErr := errors.New("label boom")
	f.ListLabelsErr = wantLabelErr

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "not protected") {
		t.Errorf("want the branch-protection error to win, got: %v", err)
	}
	if errors.Is(err, ErrConnectivity) {
		t.Errorf("want returned error to stay the branch-protection error, not the masked label error, got: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "label boom") {
		t.Errorf("want the masked label-check error reported to w, got:\n%s", out)
	}
}

// The create-label twin of the ListLabels test above: an interactive, accepted
// work-tier CreateLabel failure is also masked by the deferred
// branch-protection error and must still be reported to w.
func TestRun_BranchProtection_RequiredTierUnprotected_CreateLabelErrorReportedNotSwallowed(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = []string{"ready-for-agent"} // three work labels missing
	f.SetBranchProtected("main", false)
	wantCreateErr := errors.New("create boom")
	f.CreateLabelErr = wantCreateErr

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "not protected") {
		t.Errorf("want the branch-protection error to win, got: %v", err)
	}
	if errors.Is(err, ErrConnectivity) {
		t.Errorf("want returned error to stay the branch-protection error, not the masked create-label error, got: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "create boom") {
		t.Errorf("want the masked create-label error reported to w, got:\n%s", out)
	}
}

// The precedence rule for the other repository-state row: a blocking
// recoverable-issues failure defers the same way a blocking branch-protection
// failure does (both rows share one FirstRequiredError call), so it also wins
// over a later ListLabels failure. The passing branch-protection row here
// proves the deferral is not specific to branch-protection.
func TestRun_RecoverableIssuesRequiredFailure_PrecedesLaterListLabelsError(t *testing.T) {
	f := forge.NewFake(forge.DispatchLabels{Recoverable: "needs-recovery"})
	f.ProbeRepo = "owner/repo"
	f.SetBranchProtected("main", true)
	wantRecoverableErr := errors.New("recoverable boom")
	f.ListIssuesErr = wantRecoverableErr
	wantLabelErr := errors.New("label boom")
	f.ListLabelsErr = wantLabelErr

	cfg := defaultDoctorConfig()
	cfg.MergePolicy = "immediate"
	cfg.BaseBranch = "main"

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, wantRecoverableErr) {
		t.Errorf("want the deferred recoverable-issues error to win, got: %v", err)
	}
	if !errors.Is(err, ErrConnectivity) {
		t.Errorf("want ErrConnectivity (issue #2569 exit-code vocabulary), got %v", err)
	}
	if !strings.Contains(err.Error(), "recoverable") {
		t.Errorf("want the returned error to name the recoverable-issues check, got: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "label boom") {
		t.Errorf("want the masked ListLabels error still reported to w, got:\n%s", out)
	}
}

// mixedMissingLabelsFake returns a forge.Fake missing two work-tier labels
// and one label from each of the research, priority, ambiguous-spec, and
// butler tiers, so a single fixture exercises the recap across every tier at
// once (issue #3777 AC5, ADR 0056).
func mixedMissingLabelsFake() (f *forge.Fake, workMissing, advisoryMissing []string) {
	f = forge.NewFake()
	f.ProbeRepo = "owner/repo"

	research := ResearchLabelNames()
	priority := PriorityLabelNames()
	ambiguous := AmbiguousLabelNames()
	ledger := LedgerLabelNames()

	present := []string{"ready-for-agent", "agent-in-progress"} // agent-failed, agent-complete missing
	present = append(present, research[:len(research)-1]...)
	present = append(present, priority[:len(priority)-1]...)
	present = append(present, ledger[:len(ledger)-1]...)
	present = append(present, FlakeLabelNames()...)
	present = append(present, RecoverLabelNames()...)
	f.Labels = present

	workMissing = []string{"agent-failed", "agent-complete"}
	advisoryMissing = []string{research[len(research)-1], priority[len(priority)-1], ambiguous[0], ledger[len(ledger)-1]}

	// A second ListLabels read — only reached if the prompt is accepted —
	// reports every label present, as if CreateLabel had just succeeded for
	// all six (the fake's CreateLabel is a no-op recorder and never mutates
	// Labels itself).
	allPresent := append(append(append([]string{}, present...), workMissing...), advisoryMissing...)
	f.LabelsSeq = [][]string{present, allPresent}

	return f, workMissing, advisoryMissing
}

// AC5 (issue #3777): quiet mode must never offer to create an advisory label
// it never showed: the prompt is preceded by an "advisory: label %q missing"
// recap of each, and the work-tier MISSING rows still print.
func TestRun_Quiet_Interactive_RecapsAdvisoryLabelsBeforePrompt(t *testing.T) {
	f, workMissing, advisoryMissing := mixedMissingLabelsFake()

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, false), bufio.NewScanner(strings.NewReader("n\n")), true, nil)
	if err == nil {
		t.Fatal("expected error (declined, work labels still missing), got nil")
	}

	out := buf.String()
	for _, label := range workMissing {
		if !strings.Contains(out, "MISSING: label \""+label+"\" missing") {
			t.Errorf("want fatal MISSING line for work label %q even in quiet mode, got:\n%s", label, out)
		}
	}

	promptIdx := strings.Index(out, "Create ")
	if promptIdx < 0 {
		t.Fatalf("want the create-labels prompt in output, got:\n%s", out)
	}
	recapEnd := promptIdx
	for i := len(advisoryMissing) - 1; i >= 0; i-- {
		want := "advisory: label \"" + advisoryMissing[i] + "\" missing\n"
		start := strings.LastIndex(out[:recapEnd], want)
		if start < 0 || start+len(want) != recapEnd {
			t.Fatalf("want %q immediately above the prompt (ending at %d), got tail:\n%s", want, recapEnd, out[max(0, recapEnd-200):recapEnd+40])
		}
		recapEnd = start
	}
}

// Under --verbose each advisory label row appears exactly once: the quiet-only
// recap (issue #3777 AC5) never fires.
func TestRun_Verbose_Interactive_NoDuplicateAdvisoryRecap(t *testing.T) {
	f, _, advisoryMissing := mixedMissingLabelsFake()

	var buf bytes.Buffer
	_ = Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("n\n")), true, nil)

	out := buf.String()
	for _, label := range advisoryMissing {
		want := "advisory: label \"" + label + "\" missing"
		if got := strings.Count(out, want); got != 1 {
			t.Errorf("want exactly one %q row under --verbose, got %d in:\n%s", want, got, out)
		}
	}
}

// With nothing but work-tier labels missing, there is nothing for the AC5
// recap to add — quiet output must show no "advisory:" rows at all.
func TestRun_Quiet_Interactive_NoAdvisoryMissing_NoRecap(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = append([]string{"ready-for-agent"}, AdvisoryLabelNames()...)
	// agent-in-progress, agent-failed, agent-complete missing; every advisory
	// label present.

	var buf bytes.Buffer
	_ = Run(f, f, defaultDoctorConfig(), NewReporter(&buf, false), bufio.NewScanner(strings.NewReader("n\n")), true, nil)

	out := buf.String()
	if strings.Contains(out, "advisory:") {
		t.Errorf("want no advisory rows when no advisory label is missing, got:\n%s", out)
	}
}

// Accepting the prompt in quiet mode must still emit the same "created:"
// lines as verbose (issue #3777 AC5's "created: lines ... unchanged").
func TestRun_Quiet_Interactive_Accept_CreatedLinesUnchanged(t *testing.T) {
	f, _, advisoryMissing := mixedMissingLabelsFake()

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, false), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	for _, label := range []string{"agent-failed", "agent-complete"} {
		if !strings.Contains(out, "created: label \""+label+"\"") {
			t.Errorf("want created: line for work label %q in quiet mode, got:\n%s", label, out)
		}
	}
	for _, label := range advisoryMissing {
		if !strings.Contains(out, "created: label \""+label+"\"") {
			t.Errorf("want created: line for advisory label %q in quiet mode, got:\n%s", label, out)
		}
	}
}

// Declining the prompt in quiet mode must still wrap ErrRequiredLabelsMissing
// exactly like verbose does (issue #3777 AC5's "exit codes ... unchanged").
func TestRun_Quiet_Interactive_Decline_SameExitPathAsVerbose(t *testing.T) {
	f, _, _ := mixedMissingLabelsFake()

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, false), bufio.NewScanner(strings.NewReader("n\n")), true, nil)
	if !errors.Is(err, ErrRequiredLabelsMissing) {
		t.Errorf("want ErrRequiredLabelsMissing declining in quiet mode too, got: %v", err)
	}
}

// Pins an issue #3777 AC3/AC5 tension on purpose: advisory count summaries
// print only under --verbose, but the "still missing after creation" lines are
// always-on passthrough. Do not "fix" it the other way.
func TestRun_Quiet_Interactive_StillMissingAfterCreation_AlwaysOn(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	missingResearch := ResearchLabelNames()[0]
	present := append([]string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"},
		append(PriorityLabelNames(), AmbiguousLabelNames()...)...)
	present = append(present, ResearchLabelNames()[1:]...)
	f.Labels = present
	// Both snapshots omit missingResearch, so CreateLabel "succeeds" (the
	// fake never mutates its label list) but the re-verify still finds it
	// absent — the "still missing after creation" path.
	f.LabelsSeq = [][]string{present, present}

	var buf bytes.Buffer
	err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, false), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err != nil {
		t.Fatalf("advisory-only still-missing must not fail Run, got: %v", err)
	}

	want := "advisory: 1 research label(s) still missing after creation (ADR 0022 / ADR 0041) — does not fail this check: " + missingResearch + "\n"
	if got := buf.String(); !strings.Contains(got, want) {
		t.Errorf("want the still-missing line even in quiet mode, want %q, got:\n%s", want, got)
	}
}

// Appending one advisoryTiers entry, with no other doctor.go edit, is enough
// for Run to report a new tier like a shipped one. It mutates the
// package-level table: safe only while no test in this package calls
// t.Parallel.
func TestRun_NewAdvisoryTier_OneTableEntryIsEnough(t *testing.T) {
	cfg := defaultDoctorConfig()
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	// Every shipped label, captured before the table grows, so only
	// agent-hypothetical reports missing.
	present := append([]string{cfg.Label, cfg.InProgressLabel, cfg.FailedLabel, cfg.CompleteLabel},
		AdvisoryLabelNames()...)
	f.Labels = present
	// Both snapshots omit agent-hypothetical, so the re-verify after creation
	// reaches the still-missing Passthrough too.
	f.LabelsSeq = [][]string{present, present}

	saved := advisoryTiers
	t.Cleanup(func() { advisoryTiers = saved })
	advisoryTiers = append(append([]labelTier{}, saved...), labelTier{
		noun:  "hypothetical",
		ref:   "(ADR 9999)",
		names: func(Config) []string { return []string{"agent-hypothetical"} },
	})

	if !slices.Contains(AdvisoryLabelNames(), "agent-hypothetical") {
		t.Errorf("want AdvisoryLabelNames to include the new tier's label, got %v", AdvisoryLabelNames())
	}

	var buf bytes.Buffer
	err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	out := buf.String()
	for _, want := range []string{
		labelMissingMsg("agent-hypothetical"),
		"advisory: 1 hypothetical label(s) missing (ADR 9999) — does not fail this check",
		"advisory: 1 hypothetical label(s) still missing after creation (ADR 9999) — does not fail this check: agent-hypothetical\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want the new tier reported as %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "all triage,") {
		t.Errorf("must not print the all-present success line when the new tier's label is missing, got:\n%s", out)
	}
}

var workLabelsOnly = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}

func newWorkLabelsFake() *forge.Fake {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = workLabelsOnly
	return f
}

// A configured RESEARCH_VERDICTS set replaces the default recommend/reject/
// unclear labels in the research tier, both as advisory rows and when named
// in RequiredLabels.
func TestRun_ResearchTier_UsesConfiguredVerdictLabels(t *testing.T) {
	custom := forge.NewVerdictLabels(
		forge.VerdictLabel{Verdict: "go", Label: "research-go"},
		forge.VerdictLabel{Verdict: "nogo", Label: "research-nogo"},
	)
	for _, required := range []bool{false, true} {
		f := newWorkLabelsFake()

		cfg := defaultDoctorConfig()
		cfg.ResearchVerdicts = custom
		if required {
			cfg.RequiredLabels = ResearchLabelNamesFor(custom)
		}
		var buf bytes.Buffer
		err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
		if required != errors.Is(err, ErrRequiredLabelsMissing) {
			t.Fatalf("required=%v: err = %v", required, err)
		}
		out := buf.String()
		for _, label := range []string{"research-go", "research-nogo"} {
			if !strings.Contains(out, "label \""+label+"\" missing") {
				t.Errorf("required=%v: output missing a report for %q, got:\n%s", required, label, out)
			}
		}
		for _, label := range []string{"agent-research-recommend", "agent-research-reject", "agent-research-unclear"} {
			if strings.Contains(out, "\""+label+"\"") {
				t.Errorf("required=%v: output reports default verdict label %q, got:\n%s", required, label, out)
			}
		}
	}
}

// Verdict labels are operator-chosen, so a set may repeat a label or reuse a
// fixed research name; each name must still be reported and created once
// (issue #5461), or a second CreateLabel fails "already exists".
func TestRun_ResearchTier_DuplicateVerdictLabelsCheckedOnce(t *testing.T) {
	custom := forge.NewVerdictLabels(
		forge.VerdictLabel{Verdict: "reject", Label: "research-no"},
		forge.VerdictLabel{Verdict: "dup", Label: "research-no"},
		forge.VerdictLabel{Verdict: "fail", Label: "agent-research-failed"},
	)
	newCfg := func(required bool) Config {
		cfg := defaultDoctorConfig()
		cfg.ResearchVerdicts = custom
		if required {
			cfg.RequiredLabels = ResearchLabelNamesFor(custom)
		}
		return cfg
	}

	for _, required := range []bool{true, false} {
		name := "interactive create advisory"
		if required {
			name = "interactive create required"
		}
		t.Run(name, func(t *testing.T) {
			f := newWorkLabelsFake()
			var buf bytes.Buffer
			err := Run(f, f, newCfg(required), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil)
			if err != nil {
				t.Fatalf("Run: %v\n%s", err, buf.String())
			}
			counts := map[string]int{}
			for _, call := range f.CreateLabelCalls {
				counts[call.Name]++
			}
			for name, n := range counts {
				if n != 1 {
					t.Errorf("label %q created %d times, want once", name, n)
				}
			}
			for _, name := range []string{"research-no", "agent-research-failed"} {
				if counts[name] != 1 {
					t.Errorf("label %q not created", name)
				}
			}
			for _, name := range []string{"agent-research-recommend", "agent-research-reject", "agent-research-unclear"} {
				if counts[name] != 0 {
					t.Errorf("default verdict label %q created", name)
				}
			}
		})
	}

	t.Run("non-interactive report", func(t *testing.T) {
		f := newWorkLabelsFake()
		var buf bytes.Buffer
		err := Run(f, f, newCfg(false), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if n := strings.Count(buf.String(), "label \"research-no\" missing"); n != 1 {
			t.Errorf("research-no reported missing %d times, want once, got:\n%s", n, buf.String())
		}
	})
}

// Required labels' absence fails a non-interactive run naming them; the same
// labels stay advisory when no caller names them (issue #4400).
func TestRun_RequiredLabels_MissingFailsRun(t *testing.T) {
	for _, tc := range []struct {
		name  string
		names []string
	}{
		{"butler", LedgerLabelNames()},
		{"research", ResearchLabelNames()},
		{"recover", RecoverLabelNames()},
		{"review-finding", []string{"agent-review-finding"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = workLabelsOnly

			cfg := defaultDoctorConfig()
			cfg.RequiredLabels = tc.names
			var buf bytes.Buffer
			err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
			if !errors.Is(err, ErrRequiredLabelsMissing) {
				t.Fatalf("err = %v, want ErrRequiredLabelsMissing", err)
			}
			for _, label := range tc.names {
				if !strings.Contains(err.Error(), label) {
					t.Errorf("error does not name %q: %v", label, err)
				}
				if !strings.Contains(buf.String(), "MISSING: label \""+label+"\" missing") {
					t.Errorf("want fatal MISSING row for %q, got:\n%s", label, buf.String())
				}
			}

			buf.Reset()
			if err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil); err != nil {
				t.Errorf("run without RequiredLabels failed: %v", err)
			}
		})
	}
}

// Only the named labels are fatal: naming the butler finding label leaves
// its tier's patch and tuning labels advisory, and the tier summary counts
// those two.
func TestRun_RequiredLabels_RestOfTierStaysAdvisory(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = append(append([]string{}, workLabelsOnly...), "agent-butler-finding")

	cfg := defaultDoctorConfig()
	cfg.RequiredLabels = []string{"agent-butler-finding"}
	var buf bytes.Buffer
	if err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil); err != nil {
		t.Fatalf("err = %v, want nil (patch and tuning labels and research tier are advisory)", err)
	}
	out := buf.String()
	if !strings.Contains(out, "advisory: label \"agent-butler-patch\" missing") {
		t.Errorf("want advisory row for the patch label, got:\n%s", out)
	}
	if !strings.Contains(out, "advisory: label \"agent-tuning-finding\" missing") {
		t.Errorf("want advisory row for the tuning label, got:\n%s", out)
	}
	if !strings.Contains(out, "2 butler label(s) missing") {
		t.Errorf("want butler summary counting the patch and tuning labels, got:\n%s", out)
	}
	if !strings.Contains(out, "1 security label(s) missing (ADR 0083)") {
		t.Errorf("want the security label under its own tier, got:\n%s", out)
	}
}

// A tier whose every label is required prints no advisory summary.
func TestRun_RequiredLabels_FullyCoveredTierHasNoAdvisorySummary(t *testing.T) {
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = append(append([]string{}, workLabelsOnly...), LedgerLabelNames()...)

	cfg := defaultDoctorConfig()
	cfg.RequiredLabels = LedgerLabelNames()
	var buf bytes.Buffer
	if err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil); err != nil {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(buf.String(), "butler label(s) missing") {
		t.Errorf("unexpected butler advisory summary:\n%s", buf.String())
	}
}

// Interactive: required labels count as required in the prompt, declining
// leaves the check failing, and accepting creates them, agent-review-finding
// included with its own metadata rather than the gray fallback.
func TestRun_RequiredLabels_InteractivePrompt(t *testing.T) {
	newFake := func() *forge.Fake {
		f := forge.NewFake()
		f.ProbeRepo = "owner/repo"
		f.RequireLabelsExist = true
		f.Labels = slices.Concat(workLabelsOnly, ResearchLabelNames(),
			PriorityLabelNames(), AmbiguousLabelNames(), FlakeLabelNames(),
			RecoverLabelNames())
		return f
	}
	cfg := defaultDoctorConfig()
	cfg.RequiredLabels = []string{"agent-butler-finding", "agent-review-finding"}

	var buf bytes.Buffer
	err := Run(newFake(), newFake(), cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("n\n")), true, nil)
	if !errors.Is(err, ErrRequiredLabelsMissing) {
		t.Fatalf("declined: err = %v, want ErrRequiredLabelsMissing", err)
	}
	if want := "2 required (declining leaves this check failing) and 3 advisory"; !strings.Contains(buf.String(), want) {
		t.Errorf("prompt lacks %q, got:\n%s", want, buf.String())
	}

	f := newFake()
	buf.Reset()
	if err := Run(f, f, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil); err != nil {
		t.Fatalf("accepted: err = %v, want nil", err)
	}
	var found bool
	for _, c := range f.CreateLabelCalls {
		if c.Name == "agent-review-finding" {
			found = true
			if c.Color != "d4c5f9" || c.Description == "" {
				t.Errorf("agent-review-finding created with %+v, want its own metadata", c)
			}
		}
	}
	if !found {
		t.Errorf("agent-review-finding not created: %+v", f.CreateLabelCalls)
	}
}

func TestLabelMetaFor(t *testing.T) {
	if m, ok := LabelMetaFor("agent-review-finding"); !ok || m.Color != "d4c5f9" {
		t.Errorf("LabelMetaFor(agent-review-finding) = %+v, %v", m, ok)
	}
	if m, ok := LabelMetaFor("agent-butler-finding"); !ok || m != TriageLabelMeta["agent-butler-finding"] {
		t.Errorf("LabelMetaFor(agent-butler-finding) = %+v, %v", m, ok)
	}
	if _, ok := LabelMetaFor("no-such-label"); ok {
		t.Errorf("LabelMetaFor(no-such-label) ok, want false")
	}
}

// A tracker with no label registry (local, jira) can neither list nor create a
// label ahead of time, so Run skips the label section whole — the work-tier
// labels included — instead of requiring labels it could never see (issue
// #5460).
func TestRun_NoLabelRegistry_SkipsLabelSection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interactive bool
		stdin       string
	}{
		{"non-interactive", false, ""},
		{"interactive", true, "y\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = []string{"ready-for-agent"}
			c := defaultDoctorConfig()
			c.IssueTracker = "jira"
			c.NoLabelRegistry = true

			var buf bytes.Buffer
			err := Run(f, f, c, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader(tc.stdin)), tc.interactive, nil)
			if err != nil {
				t.Fatalf("want nil, got %v", err)
			}
			out := buf.String()
			if !strings.Contains(out, "label check skipped") {
				t.Errorf("want the skip row, got:\n%s", out)
			}
			if strings.Contains(out, "MISSING") || strings.Contains(out, "missing label(s) —") {
				t.Errorf("want no missing-label row or create prompt, got:\n%s", out)
			}
			if len(f.CreateLabelCalls) != 0 {
				t.Errorf("want no CreateLabel calls, got %v", f.CreateLabelCalls)
			}
		})
	}
}

func TestRun_RuntimeLine_UsesRuntimeProbe(t *testing.T) {
	run := func(c Config) string {
		f := forge.NewFake()
		f.ProbeRepo = "owner/repo"
		f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
		var buf bytes.Buffer
		if err := Run(f, f, c, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil); err != nil {
			t.Fatalf("Run: %v (the runtime line is advisory)", err)
		}
		return buf.String()
	}

	c := defaultDoctorConfig()
	c.Runtime = "podman"
	c.RuntimeProbe = func() (any, error) { return nil, errors.New("probe says no") }
	if out := run(c); !strings.Contains(out, `runtime "podman" not ready: probe says no — does not fail this check`) {
		t.Errorf("missing the RuntimeProbe failure line, got:\n%s", out)
	}

	c.RuntimeProbe = func() (any, error) { return nil, nil }
	if out := run(c); !strings.Contains(out, `runtime "podman" found on PATH`) {
		t.Errorf("missing the RuntimeProbe success line, got:\n%s", out)
	}

	c.RuntimeProbe = nil
	c.Runtime = "not-a-real-runtime-binary"
	if out := run(c); !strings.Contains(out, `runtime "not-a-real-runtime-binary" not ready:`) {
		t.Errorf("a nil RuntimeProbe must default to the runtime prerequisite's, got:\n%s", out)
	}
}

// The repo-name row compares REPO_SLUG with the PR forge's canonical name and
// is Advisory: the daemon preflight reads doctor's exit code, so a rename must
// warn, never fail.
func TestRun_RepoNameRow(t *testing.T) {
	cases := []struct {
		name     string
		slug     string
		canon    string
		pushOnly bool
		want     []string
		wantNot  string
	}{
		{name: "match passes", slug: "owner/repo", canon: "owner/repo",
			want: []string{"ok: repository name owner/repo matches the code forge's canonical name"}},
		{name: "renamed warns naming both", slug: "owner/old", canon: "owner/new",
			want: []string{"advisory:", "owner/old", "owner/new", "REPO_SLUG / --repo-slug / forge.repoSlug"}},
		{name: "case-only difference warns", slug: "Owner/Repo", canon: "owner/repo",
			want: []string{"advisory:", "Owner/Repo", "owner/repo"}},
		{name: "push-only forge skips the row", slug: "owner/old", canon: "owner/new", pushOnly: true,
			wantNot: "canonical name"},
		{name: "empty slug skips the row", slug: "", canon: "owner/new",
			wantNot: "canonical name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = tc.canon
			f.Labels = []string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"}
			var cf forge.CodeForge = f
			if tc.pushOnly {
				cf = f.AsPushOnly()
			}
			cfg := defaultDoctorConfig()
			cfg.RepoSlug = tc.slug

			var buf bytes.Buffer
			if err := Run(f, cf, cfg, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil); err != nil {
				t.Fatalf("Run must not fail on a repo-name mismatch: %v", err)
			}
			out := buf.String()
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output missing %q, got:\n%s", w, out)
				}
			}
			if tc.wantNot != "" && strings.Contains(out, tc.wantNot) {
				t.Errorf("output must not contain %q, got:\n%s", tc.wantNot, out)
			}
		})
	}
}

func TestRun_AuthFailure_HintNamesRowCredential(t *testing.T) {
	it := forge.NewFake()
	it.ProbeErr = forge.ErrAuthFailure
	c := defaultDoctorConfig()
	c.TokenHint = "FORGEJO_TOKEN"

	err := Run(it, forge.NewFake(), c, NewReporter(&bytes.Buffer{}, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil || !strings.Contains(err.Error(), "check FORGEJO_TOKEN is set and valid") {
		t.Errorf("want hint naming FORGEJO_TOKEN, got: %v", err)
	}
	if strings.Contains(err.Error(), "GH_TOKEN") {
		t.Errorf("want no GH_TOKEN in a forgejo hint, got: %v", err)
	}
}

func TestRun_AuthFailure_NoCredentialNamesNoVariable(t *testing.T) {
	it := forge.NewFake()
	it.ProbeErr = forge.ErrAuthFailure
	c := defaultDoctorConfig()
	c.TokenHint = ""

	err := Run(it, forge.NewFake(), c, NewReporter(&bytes.Buffer{}, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	if err == nil || !errors.Is(err, ErrConnectivity) || !errors.Is(err, forge.ErrAuthFailure) {
		t.Fatalf("want ErrConnectivity wrapping ErrAuthFailure, got: %v", err)
	}
	if strings.Contains(err.Error(), "GH_TOKEN") || strings.Contains(err.Error(), "is set and valid") {
		t.Errorf("want no credential named for a backend without one, got: %v", err)
	}
}

// agent-recover (queue-mode recover) and agent-recover-trigger (fires the
// recover workflows) are two separate advisory labels: a missing one is
// reported, never fails the run, and is created with its own registered color
// and description rather than the gray fallback.
func TestRun_RecoverLabels_AdvisoryAndCreatedWithMeta(t *testing.T) {
	base := slices.Concat(workLabelsOnly, ResearchLabelNames(),
		PriorityLabelNames(), AmbiguousLabelNames(), LedgerLabelNames(),
		FlakeLabelNames())
	if got, want := RecoverLabelNames(), []string{"agent-recover", "agent-recover-trigger"}; !slices.Equal(got, want) {
		t.Fatalf("RecoverLabelNames() = %v, want %v", got, want)
	}
	wantColor := map[string]string{"agent-recover": "5ebeff", "agent-recover-trigger": "7057ff"}

	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.Labels = base
	var buf bytes.Buffer
	if err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil); err != nil {
		t.Fatalf("Run: %v, want nil (recover labels are advisory)", err)
	}
	for name := range wantColor {
		if !strings.Contains(buf.String(), "advisory: label \""+name+"\" missing") {
			t.Errorf("want advisory row for %s, got:\n%s", name, buf.String())
		}
	}

	f = forge.NewFake()
	f.ProbeRepo = "owner/repo"
	f.RequireLabelsExist = true
	f.Labels = base
	buf.Reset()
	if err := Run(f, f, defaultDoctorConfig(), NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("y\n")), true, nil); err != nil {
		t.Fatalf("interactive Run: %v", err)
	}
	descs := map[string]string{}
	for _, c := range f.CreateLabelCalls {
		if color, ok := wantColor[c.Name]; ok {
			if c.Color != color || c.Description == "" {
				t.Errorf("%s created with %+v, want color %s and a registered description", c.Name, c, color)
			}
			descs[c.Name] = c.Description
		}
	}
	for name := range wantColor {
		if descs[name] == "" {
			t.Errorf("%s not created: %+v", name, f.CreateLabelCalls)
		}
	}
	if descs["agent-recover"] == descs["agent-recover-trigger"] {
		t.Errorf("both labels share description %q, want one each", descs["agent-recover"])
	}
}

// A recover label the operator makes required fails the run when missing.
func TestRun_RecoverLabel_RequiredFailsWhenMissing(t *testing.T) {
	for _, label := range []string{"agent-recover", "agent-recover-trigger"} {
		t.Run(label, func(t *testing.T) {
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = slices.Concat(workLabelsOnly, ResearchLabelNames(),
				PriorityLabelNames(), AmbiguousLabelNames(), LedgerLabelNames(),
				FlakeLabelNames())
			c := defaultDoctorConfig()
			c.RequiredLabels = []string{label}
			var buf bytes.Buffer
			err := Run(f, f, c, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
			if !errors.Is(err, ErrRequiredLabelsMissing) {
				t.Fatalf("Run: want ErrRequiredLabelsMissing for required %s, got %v\n%s", label, err, buf.String())
			}
		})
	}
}

// The ledger tier is derived from the kind and Chore rows; this pins what
// today's rows yield so a row edit that moves a label shows up here.
func TestLedgerLabelNames_FollowsTheRows(t *testing.T) {
	want := []string{"agent-butler-finding", "agent-butler-patch", "agent-tuning-finding", "agent-security-finding"}
	if got := LedgerLabelNames(); !slices.Equal(got, want) {
		t.Errorf("LedgerLabelNames() = %v, want %v", got, want)
	}
}

// A new ledger-keyed row's finding label joins the tier with no list to edit;
// an issue-keyed row's never does.
func TestLedgerLabelNamesFor_ReadsKeying(t *testing.T) {
	ledger := *dispatchkind.Butler
	ledger.Name = "security"
	ledger.FindingLabel = "agent-security-finding"
	ledger.PatchLabel = ""
	issue := *dispatchkind.Butler
	issue.Name = "scan"
	issue.Keying = dispatchkind.ByIssue
	issue.FindingLabel = "agent-scan-finding"
	issue.PatchLabel = ""

	got := ledgerLabelNamesFor(append(slices.Clone(dispatchkind.All), &ledger, &issue))
	if !slices.Contains(got, "agent-security-finding") {
		t.Errorf("ledgerLabelNamesFor() = %v, want the ledger-keyed row's finding label", got)
	}
	if slices.Contains(got, "agent-scan-finding") {
		t.Errorf("ledgerLabelNamesFor() = %v, must not carry an issue-keyed row's finding label", got)
	}
}

// Each ledger-keyed row is its own advisory tier, named and cited from the row,
// so a row's missing label is never reported under another kind's name; only a
// row whose units are Chores also carries the Chore catalog's finding labels.
func TestLedgerTiers_OnePerLedgerKeyedRowFromItsAxes(t *testing.T) {
	ledger := *dispatchkind.Security
	ledger.Name = "scan"
	ledger.DoctorAdr = "9999"
	ledger.FindingLabel = "agent-scan-finding"
	issue := *dispatchkind.Work
	issue.Name = "issue-only"
	issue.FindingLabel = "agent-issue-only-finding"

	tiers := ledgerTiers([]*dispatchkind.Descriptor{dispatchkind.Butler, &ledger, &issue})
	if len(tiers) != 2 {
		t.Fatalf("ledgerTiers() = %d tiers, want 2 (an issue-keyed row gets none)", len(tiers))
	}
	if tiers[0].noun != "butler" || tiers[0].ref != "(ADR 0056)" {
		t.Errorf("butler tier = {%q, %q}, want its row's name and DoctorAdr", tiers[0].noun, tiers[0].ref)
	}
	if !slices.Contains(tiers[0].names(Config{}), "agent-tuning-finding") {
		t.Errorf("butler tier = %v, want the Chore catalog's labels", tiers[0].names(Config{}))
	}
	if tiers[1].noun != "scan" || tiers[1].ref != "(ADR 9999)" {
		t.Errorf("scan tier = {%q, %q}, want {scan, (ADR 9999)}", tiers[1].noun, tiers[1].ref)
	}
	if got := tiers[1].names(Config{}); !slices.Equal(got, []string{"agent-scan-finding"}) {
		t.Errorf("scan tier names = %v, want only its own finding label", got)
	}
}

// The ADR citation in a ledger tier's report line is a row axis, so the two
// shipped ledger rows keep the references their lines carried when hardcoded.
func TestLedgerTiers_ShippedRowRefs(t *testing.T) {
	got := map[string]string{}
	for _, tr := range ledgerTiers(dispatchkind.All) {
		got[tr.noun] = tr.ref
	}
	want := map[string]string{"butler": "(ADR 0056)", "security": "(ADR 0083)"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ledger tier refs = %v, want %v", got, want)
	}
}

// The search-path row renders at Required tier only when asked, with the
// runtime prerequisite's remedy beneath it.
func TestRun_RuntimeRequiredRendersRequiredRow(t *testing.T) {
	var buf bytes.Buffer
	f := forge.NewFake()
	f.ProbeRepo = "owner/repo"
	c := Config{Runtime: "podman", RuntimeRequired: true, RuntimeProbe: func() (any, error) { return nil, errors.New("podman: not on PATH") }}
	_ = Run(f, f, c, NewReporter(&buf, true), bufio.NewScanner(strings.NewReader("")), false, nil)
	out := buf.String()
	if !strings.Contains(out, "runtime: podman: not on PATH") || !strings.Contains(out, "remedy:") || strings.Contains(out, "not on PATH — does not fail this check") {
		t.Errorf("report = %q, want a Required runtime row with a remedy", out)
	}
}
