package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/butler"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// securityLaunchContext is a Security-kind launchContext over a local Ledger
// repo; the factory is left nil, so a refusal that wrongly reached a Box panics.
func securityLaunchContext(t *testing.T, repo, sources string) *launchContext {
	return &launchContext{
		config: config{Knobs: inputdoc.Knobs{
			CodeForge:          "local",
			RowKnobs:           map[string]string{"CODE_FORGE_ACCUMULATION_REPO_DIR": repo},
			SecuritySources:    sources,
			ButlerClaimTimeout: inputdoc.SchemaDefault("BUTLER_CLAIM_TIMEOUT"),
			DaemonAwakeWindow:  inputdoc.SchemaDefault("DAEMON_AWAKE_WINDOW"),
			BaseBranch:         inputdoc.SchemaDefault("BASE_BRANCH"),
		}, dispatchKind: dispatchkind.Security},
		capabilities: forge.Capabilities{HostPostedIssueFiler: testHostFiler(t)},
		cleanup:      func() {},
	}
}

func TestParseUnitArgs_Source(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    string
		wantErr string
	}{
		{"source", []string{"--source", "dependency"}, "dependency", ""},
		{"none", nil, "", ""},
		{"no value", []string{"--source"}, "", "flag --source requires a non-empty value"},
		{"swallowing a flag", []string{"--source", "--no-build"}, "", `flag --source requires a source name, got "--no-build"`},
		{"twice", []string{"--source", "a", "--source", "b"}, "", "flag --source given more than once"},
		{"the butler's flag is unknown here", []string{"--chore", "bugs"}, "", "unrecognized argument: --chore"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := parseUnitArgs(tc.args, "source")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("= %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

// The Security verb refuses before any claim or Box, naming the knob that
// would enable the source (ADR 0083), and leaves the Butler's namespace alone.
func TestCmdButler_SecurityRefusals(t *testing.T) {
	cases := []struct {
		name, sources, source, want string
	}{
		{"no sources enabled", "", "", "security: no Security sources enabled (SECURITY_SOURCES is empty)"},
		{"named source with none enabled", "", "dependency", `security: source "dependency" is not enabled (SECURITY_SOURCES="")`},
		{"name outside the catalog", "dependency", "bogus", `security: source "bogus" is not enabled (SECURITY_SOURCES="dependency")`},
		{"a Consumer cannot declare a source", "bogus", "", "security: SECURITY_SOURCES: source \"bogus\": a Consumer cannot declare a Security source"},
		{"malformed name", "dependency", "bad.name", `security: source "bad.name": invalid name format`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := ledgertest.NewRepo(t)
			var stderr bytes.Buffer
			code := cmdButler(securityLaunchContext(t, repo, tc.sources), tc.source, &stderr)
			if code != int(exitcode.ConfigInvalid) || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("code = %d, stderr = %q, want %d naming %q", code, stderr.String(), int(exitcode.ConfigInvalid), tc.want)
			}
			if out := mustGitOutput(t, repo, "for-each-ref", "refs/spindrift/"); out != "" {
				t.Errorf("a refused run left refs: %q", out)
			}
		})
	}
}

func TestSecurityVerbHandler_RefusesMalformedSourceFlag(t *testing.T) {
	var stderr bytes.Buffer
	if code := ledgerVerbHandler(dispatchkind.Security, "source")(nil, []string{"--source"}, io.Discard, &stderr); code != int(exitcode.Failed) {
		t.Errorf("code = %d, want %d", code, int(exitcode.Failed))
	}
	if !strings.Contains(stderr.String(), "flag --source requires a non-empty value") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

// With SECURITY_SOURCES=dependency a run sweeps that source through the verb:
// the cited alert's finding is filed under the security label and the claim
// lands under the security Ledger's namespace, never the Butler's.
func TestCmdButler_SecuritySweepsTheDependencySource(t *testing.T) {
	sweepDependencySource(t, "dependency")
}

// A bare `spindrift security` (no --source) sweeps the one due enabled source.
func TestCmdButler_BareSecuritySweepsTheDueSource(t *testing.T) {
	sweepDependencySource(t, "")
}

// sweepDependencySource runs the security verb with SECURITY_SOURCES=dependency
// and source as the --source value, asserting the one finding is filed and the
// claim lands in the security namespace.
func sweepDependencySource(t *testing.T, source string) {
	t.Helper()
	sweepSecuritySource(t, "dependency", source, forge.SecurityAlert{
		ID: "7", Kind: forge.AlertKindDependency, Severity: "high", CreatedAt: time.Now().Add(-72 * time.Hour),
		URL: "https://forge.test/o/r/security/dependabot/7",
		Dependency: &forge.AlertDependency{
			Ecosystem: "widget", Package: "left-pad", ManifestPath: "web/package.json",
			VulnerableRange: "< 1.2.3", PatchedVersion: "1.2.3", AdvisoryID: "GHSA-cfgh-2345-mpqr",
		},
	}, `{"title":"bump left-pad","body":"left-pad < 1.2.3","type":"chore","class":"dependency-bump","cites":["7"],"dedupTerms":["left-pad 7"]}`)
}

// A code alert needs a decision at once, and `--source code` sweeps it into a
// finding linking the alert.
func TestCmdButler_SecuritySweepsTheCodeSource(t *testing.T) {
	sweepSecuritySource(t, "code", "code", forge.SecurityAlert{
		ID: "7", Kind: forge.AlertKindCode, Severity: "high", CreatedAt: time.Now().Add(-time.Minute),
		URL:  "https://forge.test/o/r/security/code-scanning/7",
		Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "query built from user input"},
	}, `{"title":"fix sql injection","body":"db/query.go:12","type":"bug","class":"code-fix","cites":["7"],"dedupTerms":["db/query.go:12"]}`)
}

// sweepSecuritySource runs the security verb with SECURITY_SOURCES=enabled and
// source as the --source value over one scripted alert, asserting the Box's
// payload is filed as one finding linking the alert, and the claim lands in
// the source's own security namespace.
func sweepSecuritySource(t *testing.T, enabled, source string, alert forge.SecurityAlert, payload string) {
	t.Helper()
	setKnob(t, "FILER_MODEL", "test-model")
	repo := ledgertest.NewRepo(t)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://forge.test/o/r/issues/41"
	fc.SetSecurityAlerts(alert)

	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		lines := outcome.Outcome{Landing: "none", Status: outcome.StatusReady, Note: "swept"}.Line() + "\n" +
			fmt.Sprintf("%s %s %s\n", outcome.IssueIntentToken, box.Env["RUN_NONCE"], base64.StdEncoding.EncodeToString([]byte(payload)))
		_, err := box.Output.Write([]byte(lines))
		return err
	}

	lc := securityLaunchContext(t, repo, enabled)
	lc.factory = testFactory(t, t.TempDir(), fr)
	lc.issueTracker = fc.AsIssueFiler()
	lc.capabilities = fakeCapabilities(fc)
	lc.merge = settle.NewFake()
	lc.terminated = terminate.NewRegistry()

	var stderr bytes.Buffer
	if code := cmdButler(lc, source, &stderr); code != 0 {
		t.Fatalf("cmdButler code = %d, stderr = %q, want 0", code, stderr.String())
	}
	if len(fc.PostIssueCalls) != 1 || !strings.Contains(fc.PostIssueCalls[0].Body, alert.URL) {
		t.Fatalf("PostIssueCalls = %+v, want one finding linking %s", fc.PostIssueCalls, alert.URL)
	}
	if refs := mustGitOutput(t, repo, "for-each-ref", "--format=%(refname)", "refs/spindrift/"); strings.TrimSpace(refs) != "refs/spindrift/security/"+enabled {
		t.Errorf("ledger refs = %q, want only refs/spindrift/security/%s", refs, enabled)
	}
}

// A Security source the token cannot read is refused by name with the
// Connector's own text, which says which permission to grant, and the run exits
// QueueEmpty, not Failed, so the Daemon waits instead of backing off toward its
// breaker. It writes nothing under refs/spindrift/, so no Ledger is claimed.
func TestCmdButler_SecurityRefusesASourceTheTokenCannotRead(t *testing.T) {
	setKnob(t, "FILER_MODEL", "test-model")
	repo := ledgertest.NewRepo(t)
	const perm = `grant the "Dependabot alerts" repository permission (read)`
	fc := forge.NewFake()
	fc.SetSecurityAlertsRefusalFor("", connectorhost.PermissionDenied, perm)

	lc := securityLaunchContext(t, repo, "dependency")
	lc.issueTracker = fc.AsIssueFiler()
	lc.capabilities = fakeCapabilities(fc)
	lc.merge = settle.NewFake()
	lc.terminated = terminate.NewRegistry()

	var stderr bytes.Buffer
	code := cmdButler(lc, "dependency", &stderr)
	if code != int(exitcode.QueueEmpty) || !strings.Contains(stderr.String(), "dependency") || !strings.Contains(stderr.String(), perm) {
		t.Errorf("code = %d, stderr = %q, want %d naming the source and %q", code, stderr.String(), int(exitcode.QueueEmpty), perm)
	}
	if refs := mustGitOutput(t, repo, "for-each-ref", "refs/spindrift/"); refs != "" {
		t.Errorf("a refused Security source left refs: %q", refs)
	}
}

// doctor --security folds the Security kind's own preflight into its exit
// code, the way --butler folds the Butler's (issue #3920): an otherwise-healthy
// config exits 2 naming SECURITY_SOURCES until a source is listed.
func TestDoctorReport_Security_ValidatesSourcesConfig(t *testing.T) {
	for _, tc := range []struct {
		sources, wantErr string
		want             int
	}{
		{"", "SECURITY_SOURCES", 2},
		{"bogus", "a Consumer cannot declare a Security source", 2},
		{"dependency", "", 0},
	} {
		t.Run(tc.sources, func(t *testing.T) {
			setKnob(t, "FILER_MODEL", "claude-haiku-4-5-20251001")
			f := forge.NewFake()
			f.ProbeRepo = "owner/repo"
			f.Labels = append([]string{"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete", "agent-review-finding"}, doctor.LedgerLabelNames()...)
			c := minimalValidConfig()
			c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel =
				"ready-for-agent", "agent-in-progress", "agent-failed", "agent-complete"
			c.CodeForge = "github"
			c.SecuritySources = tc.sources
			c.ButlerClaimTimeout = "15m"

			var stdout, stderr bytes.Buffer
			got := doctorReport(doctorReadContext(c, f), &stdout, &stderr, strings.NewReader(""), doctorOptions{verbose: true, selected: []string{"--security"}})
			if got != tc.want || !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("exit = %d, stderr = %q, want exit %d naming %q", got, stderr.String(), tc.want, tc.wantErr)
			}
		})
	}
}

// --source is scoped to the security verb, as --chore is to butler.
func TestParseFlags_SourceScopedToSecurity(t *testing.T) {
	remaining, _, err := parseFlags([]string{"security", "--source", "dependency"})
	if err != nil || strings.Join(remaining, " ") != "security --source dependency" {
		t.Errorf("parseFlags(security --source dependency) = %v, %v", remaining, err)
	}
	if _, _, err := parseFlags([]string{"butler", "--source", "dependency"}); err == nil || !strings.Contains(err.Error(), "unknown flag: --source") {
		t.Errorf("butler --source err = %v, want unknown flag", err)
	}
}

// A Security refusal names sources and the Security Ledger, never the Butler's
// chores, so an Operator running `spindrift security` reads their own verb.
func TestSecurityVerb_WordingNamesTheSecurityKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"lost race", butlerOutcomeErr("security", "source", butler.Outcome{Kind: butler.LostRace, Chore: "dependency"}), `security: source "dependency" claimed by another run first`},
		{"claim left", butlerOutcomeErr("security", "source", butler.Outcome{Kind: butler.ClaimLeft, Chore: "dependency"}), `security: source "dependency" run did not complete`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil || !strings.Contains(tc.err.Error(), tc.want) {
				t.Errorf("err = %v, want one containing %q", tc.err, tc.want)
			}
		})
	}

	lc := securityLaunchContext(t, ledgertest.NewRepo(t), "dependency")
	lc.config.CodeForge = "git"
	var stderr bytes.Buffer
	if code := cmdButler(lc, "", &stderr); code != int(exitcode.ConfigInvalid) || !strings.Contains(stderr.String(), "cannot host a security Ledger") {
		t.Errorf("code = %d, stderr = %q, want %d naming a security Ledger", code, stderr.String(), int(exitcode.ConfigInvalid))
	}
}

// securityPromotionRun sweeps the dependency source through the verb with the
// Security kind's own promotion knobs and returns the labels the one finding
// was filed with. Every host gate but the budget clears: dependency-bump is
// allow-listed, the finding names one manifest, and it carries a concurrence.
func securityPromotionRun(t *testing.T, perDay int, butlerPerDay int) []string {
	t.Helper()
	setKnob(t, "FILER_MODEL", "test-model")
	repo := ledgertest.NewRepo(t)

	fc := forge.NewFake()
	fc.PostIssueURL = "https://forge.test/o/r/issues/41"
	fc.SetSecurityAlerts(forge.SecurityAlert{
		ID: "7", Kind: forge.AlertKindDependency, Severity: "high", CreatedAt: time.Now().Add(-72 * time.Hour),
		URL: "https://forge.test/o/r/security/dependabot/7",
		Dependency: &forge.AlertDependency{
			Ecosystem: "widget", Package: "left-pad", ManifestPath: "web/package.json",
			VulnerableRange: "< 1.2.3", PatchedVersion: "1.2.3", AdvisoryID: "GHSA-cfgh-2345-mpqr",
		},
	})

	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		payload := `{"title":"bump left-pad","body":"left-pad < 1.2.3","type":"chore","class":"dependency-bump","cites":["7"],"dedupTerms":["web/package.json:left-pad"],"concurrence":"agreed"}`
		lines := outcome.Outcome{Landing: "none", Status: outcome.StatusReady, Note: "swept"}.Line() + "\n" +
			fmt.Sprintf("%s %s %s\n", outcome.IssueIntentToken, box.Env["RUN_NONCE"], base64.StdEncoding.EncodeToString([]byte(payload)))
		_, err := box.Output.Write([]byte(lines))
		return err
	}

	lc := securityLaunchContext(t, repo, "dependency")
	lc.config.SecuritySourceClasses = inputdoc.SchemaDefault("SECURITY_SOURCE_CLASSES")
	lc.config.SecurityMaxPromotionsPerDay = perDay
	lc.config.ButlerMaxPromotionsPerDay = butlerPerDay
	lc.config.ButlerPromotionMaxFiles = 3
	lc.config.ButlerChoreClasses = "bugs=error-handling"
	lc.config.workLabel = "ready-for-agent"
	lc.factory = testFactory(t, t.TempDir(), fr)
	lc.issueTracker = fc.AsIssueFiler()
	lc.capabilities = fakeCapabilities(fc)
	lc.merge = settle.NewFake()
	lc.terminated = terminate.NewRegistry()

	var stderr bytes.Buffer
	if code := cmdButler(lc, "", &stderr); code != 0 {
		t.Fatalf("cmdButler code = %d, stderr = %q, want 0", code, stderr.String())
	}
	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want one finding", fc.PostIssueCalls)
	}
	return fc.PostIssueCalls[0].Labels
}

// SECURITY_MAX_PROMOTIONS_PER_DAY alone turns promotion on for the Security
// kind (ADR 0083): 0, the default, files the dependency-bump finding as
// before, and the Butler's own budget neither enables nor funds it.
func TestCmdButler_SecurityPromotionFollowsItsOwnBudget(t *testing.T) {
	if got := securityPromotionRun(t, 0, 5); slices.Contains(got, "ready-for-agent") {
		t.Errorf("labels = %v, want no dispatch label with SECURITY_MAX_PROMOTIONS_PER_DAY=0, whatever the Butler's budget", got)
	}
	got := securityPromotionRun(t, 1, 0)
	if !slices.Contains(got, "ready-for-agent") || !slices.Contains(got, "agent-security-finding") {
		t.Errorf("labels = %v, want ready-for-agent and agent-security-finding", got)
	}
}

// A never-promote or unknown class in SECURITY_SOURCE_CLASSES refuses the run
// before any claim, naming the class.
func TestCmdButler_SecurityRefusesAnUnpromotableClass(t *testing.T) {
	for _, tc := range []struct{ source, class, classes string }{
		{"dependency", "no-patch", "dependency=no-patch"},
		{"dependency", "other", "dependency=dependency-bump,other"},
		{"code", "false-positive", "code=code-fix,false-positive"},
		{"code", "other", "code=code-fix,other"},
	} {
		t.Run(tc.source+"="+tc.class, func(t *testing.T) {
			repo := ledgertest.NewRepo(t)
			lc := securityLaunchContext(t, repo, tc.source)
			lc.config.SecuritySourceClasses = tc.classes
			var stderr bytes.Buffer
			code := cmdButler(lc, "", &stderr)
			want := `security: SECURITY_SOURCE_CLASSES: source "` + tc.source + `": class "` + tc.class + `"`
			if code != int(exitcode.ConfigInvalid) || !strings.Contains(stderr.String(), want) {
				t.Errorf("code = %d, stderr = %q, want %d naming SECURITY_SOURCE_CLASSES and %s", code, stderr.String(), int(exitcode.ConfigInvalid), tc.class)
			}
			if out := mustGitOutput(t, repo, "for-each-ref", "refs/spindrift/"); out != "" {
				t.Errorf("a refused run left refs: %q", out)
			}
		})
	}
}

// A bad SECURITY_SEVERITY_FLOOR or SECURITY_SEVERITY_PRIORITIES refuses the
// run before any claim, naming the offender.
func TestCmdButler_SecurityRefusesBadSeverityKnobs(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		set        func(*config)
	}{
		{"floor", `SECURITY_SEVERITY_FLOOR: "severe"`, func(c *config) { c.SecuritySeverityFloor = "severe" }},
		{"priorities", `"ready-for-agent" is not a priority label`, func(c *config) { c.SecuritySeverityPriorities = "high=ready-for-agent" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := ledgertest.NewRepo(t)
			lc := securityLaunchContext(t, repo, "dependency")
			tc.set(&lc.config)
			var stderr bytes.Buffer
			code := cmdButler(lc, "", &stderr)
			if code != int(exitcode.ConfigInvalid) || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("code = %d, stderr = %q, want %d naming %s", code, stderr.String(), int(exitcode.ConfigInvalid), tc.want)
			}
			if out := mustGitOutput(t, repo, "for-each-ref", "refs/spindrift/"); out != "" {
				t.Errorf("a refused run left refs: %q", out)
			}
		})
	}
}
