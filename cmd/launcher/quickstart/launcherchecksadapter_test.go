package main

import (
	"bytes"
	"reflect"
	"slices"
	"spindrift.dev/launcher/internal/backendkit"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/launcherchecks"
	"spindrift.dev/launcher/internal/runner"
)

func validAnswers() answers {
	return answers{
		repoSlug:     "jordansmall/spindrift",
		runtime:      "podman",
		gitUserName:  "Ada Lovelace",
		gitUserEmail: "ada@example.com",
		tracker:      firstPartyChoice("github", nil),
		forge:        firstPartyChoice("github", nil),
		tokens:       map[string]string{"github": "ghp_faketoken"},
		drivers:      driver.NewSet(),
		credentials:  []credential{{env: "CLAUDE_CODE_OAUTH_TOKEN", value: "claude-oauth-faketoken"}},
	}
}

func TestQuickstartCheckConfig_MapsFields(t *testing.T) {
	a := validAnswers()
	c := quickstartCheckConfig(a)

	want := launcherchecks.Config{
		RepoSlug:     a.repoSlug,
		GitUserName:  a.gitUserName,
		GitUserEmail: a.gitUserEmail,
		Credentials:  map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "claude-oauth-faketoken", "GH_TOKEN": a.tokens["github"]},
		IssueTracker: a.tracker.name,
		CodeForge:    "github",
		Drivers:      a.drivers,
		// Quickstart tolerates a skipped Driver credential (issue #8300).
		DriverCredentialsPending: true,
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("quickstartCheckConfig(a) = %+v, want %+v", c, want)
	}
}

// The issue-tracker-config and code-forge-config rows fall back to an
// axis-membership check when no validator is wired, so the Backend closure
// must still report these flags accurately.
func TestQuickstartCheckDeps_BackendAxisMembership(t *testing.T) {
	a := validAnswers()
	deps := quickstartCheckDeps(nil, a)
	b, ok := deps.Backend("jira")
	if !ok {
		t.Fatal(`quickstartCheckDeps(nil, a).Backend("jira") ok = false, want true`)
	}
	if !b.ValidAsTracker {
		t.Error(`quickstartCheckDeps(nil, a).Backend("jira").ValidAsTracker = false, want true`)
	}
	if b.ValidAsCodeForge {
		t.Error(`quickstartCheckDeps(nil, a).Backend("jira").ValidAsCodeForge = true, want false`)
	}
}

// Quickstart passes no extra cross-knob rows because it has no
// REGISTRY_PROXY_ROUTES_FILE knob.
func TestQuickstartCheckDeps_ExtraCrossKnobIsNil(t *testing.T) {
	a := validAnswers()
	deps := quickstartCheckDeps(nil, a)
	if deps.ExtraCrossKnob != nil {
		t.Errorf("quickstartCheckDeps(nil, a).ExtraCrossKnob = %v, want nil", deps.ExtraCrossKnob)
	}
}

// The expected names come from backend.Registry's own
// ValidAsTracker/ValidAsCodeForge flags.
func TestQuickstartCheckDeps_TrackerAndCodeForgeNames(t *testing.T) {
	a := validAnswers()
	deps := quickstartCheckDeps(nil, a)

	trackers := deps.TrackerNames()
	for _, name := range []string{"github", "jira", "local", "forgejo"} {
		if !slices.Contains(trackers, name) {
			t.Errorf("quickstartCheckDeps(nil, a).TrackerNames() = %v, want it to contain %q", trackers, name)
		}
	}

	forges := deps.CodeForgeNames()
	for _, name := range []string{"github", "git", "forgejo"} {
		if !slices.Contains(forges, name) {
			t.Errorf("quickstartCheckDeps(nil, a).CodeForgeNames() = %v, want it to contain %q", forges, name)
		}
	}
}

// doctor.Config.Runtime already reports the runtime, so handing doctor.Run
// a set with a runtime row double-reports it. This test fails if
// launcherchecks reintroduces one.
func TestQuickstartLauncherRows_NoRuntimeRow(t *testing.T) {
	a := validAnswers()
	rows := launcherchecks.All(quickstartCheckConfig(a), quickstartCheckDeps(nil, a))
	for _, ch := range rows {
		if ch.Name == runner.RuntimePrerequisiteName {
			t.Fatalf("launcherchecks row set contains the %q row, want none (doctor.Config.Runtime reports it)", runner.RuntimePrerequisiteName)
		}
	}
}

// This test mirrors cmd/launcher's own TestRunDoctor_WiresDoctorReportChecksIntoOutput
// (issue #2725). The answer set leaves the git user name blank so the
// transcript must report the launcherchecks "git-user-name" row, proving the
// doctor.Run call site is not handed nil.
func TestRunQuickstart_WiresLauncherChecksIntoDoctorOutput(t *testing.T) {
	requireConnector(t)
	dir := t.TempDir()
	var out bytes.Buffer
	stdin := strings.NewReader(strings.Join([]string{
		"",                      // issue tracker, default
		"",                      // code forge, default
		"jordansmall/spindrift", // repoSlug
		"podman",                // runtime
		"",                      // git user name, left blank
		"ada@example.com",       // git user email
		"ghp_faketoken",         // GH_TOKEN
	}, "\n") + "\n")
	env := fakeEnvironment{env: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "claude-oauth-faketoken"}, runtimes: map[string]bool{"podman": true}}

	err := runQuickstartT(t, dir, env, &fakeCommandRunner{}, fakeForgeBuilder(passingForge()), &out, stdin, true, false)
	if err != nil {
		t.Fatalf("runQuickstart: %v", err) // launcherchecks rows are informational-only, never fail Run
	}
	if !strings.Contains(out.String(), "MISSING: git-user-name") {
		t.Errorf("want transcript to report the launcherchecks git-user-name row, got:\n%s", out.String())
	}
	// doctor.Config.Runtime always reports one runtime line, and its exact
	// wording depends on whether "podman" is on this test host's PATH, so
	// this counts occurrences: an unstripped row set would report a second
	// line through extraChecks.
	const runtimeSubstr = `runtime "podman"`
	if n := strings.Count(out.String(), runtimeSubstr); n != 1 {
		t.Errorf("want %q to appear exactly once in the transcript (proves the runtime row stays stripped), appeared %d times:\n%s", runtimeSubstr, n, out.String())
	}
}

// The wizard's doctor step must reach the backend-credential verdict
// `spindrift doctor` reaches against the wizard's harness.env (#3325): each
// chosen backend's token is filed under the env var harness.env writes it as,
// so a scaffold missing a chosen backend's token reports that variable, and a
// pairing whose rows name none needs no token.
func TestQuickstartCheckConfig_CredentialsMirrorHarnessEnv(t *testing.T) {
	for _, tc := range []struct {
		issueTracker string
		codeForge    string
		tokens       map[string]string
		wantCreds    map[string]string
		wantMissing  string
	}{
		{issueTracker: "github", codeForge: "github", tokens: map[string]string{"github": "ghp_faketoken"}, wantCreds: map[string]string{"GH_TOKEN": "ghp_faketoken"}},
		{issueTracker: "forgejo", codeForge: "forgejo", tokens: map[string]string{"forgejo": "forgejo-faketoken"}, wantCreds: map[string]string{"FORGEJO_TOKEN": "forgejo-faketoken"}},
		// A forgejo tracker on a github forge writes both credentials.
		{issueTracker: "forgejo", codeForge: "github", tokens: map[string]string{"forgejo": "forgejo-faketoken", "github": "ghp_faketoken"}, wantCreds: map[string]string{"GH_TOKEN": "ghp_faketoken", "FORGEJO_TOKEN": "forgejo-faketoken"}},
		// The github forge's own credential is still required.
		{issueTracker: "forgejo", codeForge: "github", tokens: map[string]string{"forgejo": "forgejo-faketoken"}, wantCreds: map[string]string{"GH_TOKEN": "", "FORGEJO_TOKEN": "forgejo-faketoken"}, wantMissing: "GH_TOKEN"},
		{issueTracker: "local", codeForge: "git", wantCreds: map[string]string{}},
	} {
		t.Run(tc.issueTracker+"/"+tc.codeForge, func(t *testing.T) {
			a := validAnswers()
			a.tracker = firstPartyChoice(tc.issueTracker, nil)
			a.forge = firstPartyChoice(tc.codeForge, nil)
			a.tokens = tc.tokens

			c := quickstartCheckConfig(a)
			for env, want := range tc.wantCreds {
				if got := c.Credentials[env]; got != want {
					t.Errorf("quickstartCheckConfig(...).Credentials[%q] = %q, want %q", env, got, want)
				}
			}

			row := launcherRow(t, a, "backend-credential")
			_, err := row.Probe()
			switch {
			case tc.wantMissing != "" && (err == nil || !strings.Contains(err.Error(), "set "+tc.wantMissing+",")):
				t.Errorf("backend-credential Probe() = %v, want an error naming %s", err, tc.wantMissing)
			case tc.wantMissing == "" && err != nil:
				t.Errorf("backend-credential Probe() unexpected error: %v", err)
			}
		})
	}
}

// This test guards drift between harnessEnvTokenEnvVar's callers:
// the name the helper reports, and hence the knob quickstartCheckConfig
// mirrors, is the name renderHarnessEnv writes into harness.env.
func TestHarnessEnvTokenEnvVar_MatchesRenderedFile(t *testing.T) {
	for _, name := range launcherchecks.TrackerNamesFromRegistry() {
		t.Run(name, func(t *testing.T) {
			out := harnessEnvFor(name, "faketoken", []credential{{env: "CLAUDE_CODE_OAUTH_TOKEN", value: "claude-oauth-faketoken"}})
			env := harnessEnvTokenEnvVar(name)
			if env == "" {
				if strings.Contains(out, "=faketoken") {
					t.Errorf("a backend with no token env var must write no token line, got:\n%s", out)
				}
				return
			}
			if want := env + "=faketoken"; !strings.Contains(out, want) {
				t.Errorf("renderHarnessEnv for %q does not contain %q, got:\n%s", name, want, out)
			}
		})
	}
}

// harnessEnvFor renders harness.env for one backend on both axes.
func harnessEnvFor(name, token string, creds []credential) string {
	return renderHarnessEnv(answers{
		tracker:     firstPartyChoice(name, nil),
		forge:       firstPartyChoice(name, nil),
		tokens:      map[string]string{name: token},
		credentials: creds,
	})
}

// Every Strategy's own validators are bound, not just forgejo's, so no row is
// special-cased by name; github's needs only the repo slug the wizard holds.
func TestQuickstartCheckDeps_BindsEachStrategyValidators(t *testing.T) {
	a := validAnswers()
	deps := quickstartCheckDeps(nil, a)
	for _, s := range backendkit.Strategies() {
		b, ok := deps.Backend(s.Name)
		if !ok {
			t.Fatalf("Backend(%q) ok = false, want true", s.Name)
		}
		if (b.ValidateTracker != nil) != (s.ValidateTracker != nil) {
			t.Errorf("Backend(%q).ValidateTracker bound = %v, want %v", s.Name, b.ValidateTracker != nil, s.ValidateTracker != nil)
		}
		if (b.ValidateCodeForge != nil) != (s.ValidateCodeForge != nil) {
			t.Errorf("Backend(%q).ValidateCodeForge bound = %v, want %v", s.Name, b.ValidateCodeForge != nil, s.ValidateCodeForge != nil)
		}
	}
}

func TestQuickstartCheckDeps_GithubValidatorPassesWizardAnswers(t *testing.T) {
	if _, err := launcherRow(t, validAnswers(), "issue-tracker-config").Probe(); err != nil {
		t.Errorf("issue-tracker-config Probe() = %v, want nil", err)
	}
}

// A blank slug is reported by repo-slug alone, not twice (issue #5759).
func TestQuickstartCheckDeps_BlankSlugFailsOnlyRepoSlugRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    answers
	}{
		{"github", validAnswers()},
		{"forgejo", forgejoAnswers()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.a
			a.repoSlug = ""
			var failed []string
			for _, ch := range launcherchecks.All(quickstartCheckConfig(a), quickstartCheckDeps(nil, a)) {
				if _, err := ch.Probe(); err != nil {
					failed = append(failed, ch.Name)
				}
			}
			if len(failed) != 1 || failed[0] != "repo-slug" {
				t.Errorf("failing rows = %v, want [repo-slug]", failed)
			}
		})
	}
}

// forgejoAnswers fills in the input forgejo.ValidateForgejoEnv reads, so a
// test can blank one at a time.
func forgejoAnswers() answers {
	a := validAnswers()
	a.tracker = firstPartyChoice("forgejo", map[string]string{"FORGEJO_BASE_URL": "https://codeberg.org"})
	a.forge = a.tracker
	a.tokens = map[string]string{"forgejo": "forgejo-faketoken"}
	return a
}

func launcherRow(t *testing.T, a answers, name string) doctor.Check {
	t.Helper()
	for _, ch := range launcherchecks.All(quickstartCheckConfig(a), quickstartCheckDeps(nil, a)) {
		if ch.Name == name {
			return ch
		}
	}
	t.Fatalf("no %q row in the launcherchecks row set", name)
	return doctor.Check{}
}

// Forgejo's validator inputs are already held by the wizard, so its rows must reach the same verdict `spindrift doctor` reaches, not the
// weaker axis-membership check.
func TestQuickstartCheckDeps_ForgejoBindsValidator(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(a *answers)
		wantErr string
	}{
		{name: "blank base URL", mutate: func(a *answers) {
			a.tracker = firstPartyChoice("forgejo", map[string]string{"FORGEJO_BASE_URL": ""})
			a.forge = a.tracker
		}, wantErr: "--forgejo-base-url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := forgejoAnswers()
			tc.mutate(&a)
			for _, r := range []struct{ row, knob, other string }{
				{"issue-tracker-config", "ISSUE_TRACKER", "CODE_FORGE"},
				{"code-forge-config", "CODE_FORGE", "ISSUE_TRACKER"},
			} {
				_, err := launcherRow(t, a, r.row).Probe()
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), r.knob+"=forgejo") ||
					strings.Contains(err.Error(), r.other) {
					t.Errorf("%s Probe() = %v, want an error mentioning %s and %s=forgejo, not %s", r.row, err, tc.wantErr, r.knob, r.other)
				}
			}
		})
	}

	t.Run("well-formed", func(t *testing.T) {
		a := forgejoAnswers()
		for _, row := range []string{"issue-tracker-config", "code-forge-config"} {
			if _, err := launcherRow(t, a, row).Probe(); err != nil {
				t.Errorf("%s Probe() = %v, want nil", row, err)
			}
		}
	})
}

func TestQuickstartCheckConfig_CarriesDriver(t *testing.T) {
	a := validAnswers()
	a.driver = "opencode"
	a.credentials = nil
	c := quickstartCheckConfig(a)
	if c.Driver != "opencode" {
		t.Errorf("Driver = %q, want opencode", c.Driver)
	}
	// Only the chosen backend's token remains once the Driver's are cleared.
	if want := map[string]string{"GH_TOKEN": "ghp_faketoken"}; !reflect.DeepEqual(c.Credentials, want) {
		t.Errorf("Credentials = %v, want %v", c.Credentials, want)
	}
}
