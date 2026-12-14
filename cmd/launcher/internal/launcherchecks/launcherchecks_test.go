package launcherchecks

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/driver"
)

// checkByName looks a row up by name, mirroring cmd/launcher/checks_test.go's
// helper of the same name, so reordering the underlying slice does not break
// these tests.
func checkByName(t *testing.T, checks []doctor.Check, name string) doctor.Check {
	t.Helper()
	for _, ch := range checks {
		if ch.Name == name {
			return ch
		}
	}
	t.Fatalf("no check named %q in checks", name)
	return doctor.Check{}
}

// minimalValidConfig returns a Config that passes every RequiredKnobChecks and
// CrossKnobChecks row, so a test can flip exactly the one field it cares about
// away from a known-good baseline.
func minimalValidConfig() Config {
	return Config{
		RepoSlug:     "owner/repo",
		GitUserName:  "Test User",
		GitUserEmail: "test@example.com",

		Drivers:     driver.NewSet(),
		Driver:      "claude",
		Credentials: map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "claude-token", "GH_TOKEN": "gh-token"},

		IssueTracker: "github",
		CodeForge:    "github",
	}
}

// minimalDeps returns Deps matching the github/github pairing
// minimalValidConfig fixes. Its github row leaves ValidateTracker and
// ValidateCodeForge nil on purpose, so crossKnobCheck exercises axis
// membership alone; the real row's ValidateTracker (forge/github/strategy.go)
// requires REPO_SLUG.
func minimalDeps() Deps {
	return Deps{
		Signals: func(codeForge, issueTracker string) Signals {
			return Signals{}
		},
		Backend: func(name string) (Backend, bool) {
			if name != "github" {
				return Backend{}, false
			}
			return Backend{Descriptor: backend.GitHub}, true
		},
		TrackerNames:   func() []string { return []string{"github", "jira"} },
		CodeForgeNames: func() []string { return []string{"github", "git"} },
	}
}

func TestRequiredKnobChecks_ReturnsFiveRowsInOrder_NoRuntimeRow(t *testing.T) {
	checks := RequiredKnobChecks(minimalValidConfig(), minimalDeps())
	want := []string{"repo-slug", "git-user-name", "git-user-email", "backend-credential", "driver-credentials"}
	if len(checks) != len(want) {
		t.Fatalf("RequiredKnobChecks returned %d rows, want %d", len(checks), len(want))
	}
	for i, name := range want {
		if checks[i].Name != name {
			t.Errorf("RequiredKnobChecks[%d].Name = %q, want %q", i, checks[i].Name, name)
		}
	}
}

func TestRequiredKnobChecks_AllRequiredTier(t *testing.T) {
	for _, ch := range RequiredKnobChecks(minimalValidConfig(), minimalDeps()) {
		if ch.Tier != doctor.Required {
			t.Errorf("check %q has Tier %v, want Required", ch.Name, ch.Tier)
		}
	}
}

func TestCrossKnobChecks_AllRequiredTier(t *testing.T) {
	for _, ch := range CrossKnobChecks(minimalValidConfig(), minimalDeps()) {
		if ch.Tier != doctor.Required {
			t.Errorf("check %q has Tier %v, want Required", ch.Name, ch.Tier)
		}
	}
}

func TestRequiredKnobChecks_RepoSlug(t *testing.T) {
	c := minimalValidConfig()
	c.RepoSlug = ""
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "repo-slug")
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("repo-slug Probe() must fail when RepoSlug is empty")
	}
	want := "pass --repo-slug owner/repo or set forge.repoSlug (the target repository)"
	if err.Error() != want {
		t.Errorf("repo-slug Probe() error = %q, want %q", err.Error(), want)
	}
	if ch.Remedy != want {
		t.Errorf("repo-slug Remedy = %q, want %q", ch.Remedy, want)
	}

	c2 := minimalValidConfig()
	ch2 := checkByName(t, RequiredKnobChecks(c2, minimalDeps()), "repo-slug")
	if _, err := ch2.Probe(); err != nil {
		t.Errorf("repo-slug Probe() unexpected error: %v", err)
	}
}

func TestRequiredKnobChecks_GitUserName(t *testing.T) {
	c := minimalValidConfig()
	c.GitUserName = ""
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "git-user-name")
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("git-user-name Probe() must fail when GitUserName is empty")
	}
	want := "pass --user-name or set git.user.name, or configure git user.name on the host"
	if err.Error() != want {
		t.Errorf("git-user-name Probe() error = %q, want %q", err.Error(), want)
	}

	c2 := minimalValidConfig()
	ch2 := checkByName(t, RequiredKnobChecks(c2, minimalDeps()), "git-user-name")
	if _, err := ch2.Probe(); err != nil {
		t.Errorf("git-user-name Probe() unexpected error: %v", err)
	}
}

func TestRequiredKnobChecks_GitUserEmail(t *testing.T) {
	c := minimalValidConfig()
	c.GitUserEmail = ""
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "git-user-email")
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("git-user-email Probe() must fail when GitUserEmail is empty")
	}
	want := "pass --user-email or set git.user.email, or configure git user.email on the host"
	if err.Error() != want {
		t.Errorf("git-user-email Probe() error = %q, want %q", err.Error(), want)
	}

	c2 := minimalValidConfig()
	ch2 := checkByName(t, RequiredKnobChecks(c2, minimalDeps()), "git-user-email")
	if _, err := ch2.Probe(); err != nil {
		t.Errorf("git-user-email Probe() unexpected error: %v", err)
	}
}

func TestRequiredKnobChecks_BackendCredential(t *testing.T) {
	c := minimalValidConfig()
	c.Credentials["GH_TOKEN"] = ""
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "backend-credential")
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("backend-credential Probe() must fail when GH_TOKEN is empty")
	}
	want := "set GH_TOKEN, the credential of the github backend"
	if err.Error() != want {
		t.Errorf("backend-credential Probe() error = %q, want %q", err.Error(), want)
	}

	ch2 := checkByName(t, RequiredKnobChecks(minimalValidConfig(), minimalDeps()), "backend-credential")
	if _, err := ch2.Probe(); err != nil {
		t.Errorf("backend-credential Probe() unexpected error: %v", err)
	}
}

// Each selected backend row's TokenEnvVar is required, with no per-backend
// branch: a pairing needs one credential per distinct variable its rows name,
// and a row with none (git, local) needs nothing.
func TestRequiredKnobChecks_BackendCredential_ByPairing(t *testing.T) {
	rows := map[string]Backend{
		"github":  {Descriptor: backend.GitHub},
		"forgejo": {Descriptor: backend.Forgejo},
		"jira":    {Descriptor: backend.Jira},
		"git":     {Descriptor: backend.Git},
		"local":   {Descriptor: backend.Local},
	}
	for _, tc := range []struct {
		tracker, forge string
		wantEnvs       []string
	}{
		{"github", "github", []string{"GH_TOKEN"}},
		{"forgejo", "forgejo", []string{"FORGEJO_TOKEN"}},
		{"forgejo", "github", []string{"GH_TOKEN", "FORGEJO_TOKEN"}},
		{"jira", "github", []string{"GH_TOKEN", "JIRA_TOKEN"}},
		{"jira", "forgejo", []string{"FORGEJO_TOKEN", "JIRA_TOKEN"}},
		{"github", "forgejo", []string{"GH_TOKEN", "FORGEJO_TOKEN"}},
		{"github", "git", []string{"GH_TOKEN"}},
		{"github", "local", []string{"GH_TOKEN"}},
		{"jira", "git", []string{"JIRA_TOKEN"}},
		{"local", "git", nil},
		{"local", "local", nil},
	} {
		t.Run(tc.tracker+"-"+tc.forge, func(t *testing.T) {
			d := minimalDeps()
			d.Backend = func(name string) (Backend, bool) {
				b, ok := rows[name]
				return b, ok
			}
			probe := func(creds map[string]string) error {
				c := minimalValidConfig()
				c.IssueTracker, c.CodeForge = tc.tracker, tc.forge
				c.Credentials = creds
				_, err := checkByName(t, RequiredKnobChecks(c, d), "backend-credential").Probe()
				return err
			}

			all := map[string]string{}
			for _, env := range tc.wantEnvs {
				all[env] = "token"
			}
			if err := probe(all); err != nil {
				t.Errorf("every required credential set: Probe() unexpected error: %v", err)
			}

			// Unrelated variables never satisfy a row's credential.
			stray := map[string]string{"GH_TOKEN": "t", "FORGEJO_TOKEN": "t", "JIRA_TOKEN": "t"}
			for _, env := range tc.wantEnvs {
				without := map[string]string{}
				for k, v := range stray {
					without[k] = v
				}
				delete(without, env)
				err := probe(without)
				if err == nil {
					t.Errorf("%s unset: Probe() = nil, want an error", env)
				} else if !strings.Contains(err.Error(), "set "+env+",") {
					t.Errorf("%s unset: Probe() error = %q, want it to name %s", env, err, env)
				}
			}

			err := probe(nil)
			if len(tc.wantEnvs) == 0 {
				if err != nil {
					t.Errorf("no credentials set: Probe() unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("no credentials set: Probe() = nil, want an error")
			}
			for _, env := range []string{"GH_TOKEN", "FORGEJO_TOKEN", "JIRA_TOKEN"} {
				if got, want := strings.Contains(err.Error(), env), slices.Contains(tc.wantEnvs, env); got != want {
					t.Errorf("no credentials set: error %q names %s = %v, want %v", err, env, got, want)
				}
				// A credential both rows name is reported once.
				if n := strings.Count(err.Error(), "set "+env+","); n > 1 {
					t.Errorf("no credentials set: error %q names %s %d times, want once", err, env, n)
				}
			}
		})
	}
}

func TestRequiredKnobChecks_RepoSlugBackendCredential_ExemptFullyLocal(t *testing.T) {
	c := minimalValidConfig()
	c.RepoSlug = ""
	c.Credentials["GH_TOKEN"] = ""
	d := minimalDeps()
	d.Signals = func(codeForge, issueTracker string) Signals {
		return Signals{FullyLocal: true}
	}
	checks := RequiredKnobChecks(c, d)
	if _, err := checkByName(t, checks, "repo-slug").Probe(); err != nil {
		t.Errorf("repo-slug Probe() unexpected error under FullyLocal: %v", err)
	}
	if _, err := checkByName(t, checks, "backend-credential").Probe(); err != nil {
		t.Errorf("backend-credential Probe() unexpected error under FullyLocal: %v", err)
	}
}

func TestRequiredKnobChecks_RepoSlug_RoutedFullyLocal(t *testing.T) {
	d := minimalDeps()
	d.Signals = func(codeForge, issueTracker string) Signals {
		return Signals{FullyLocal: true}
	}
	cases := []struct {
		name    string
		routed  bool
		slug    string
		wantErr bool
	}{
		{name: "unrouted, no slug", routed: false, slug: "", wantErr: false},
		{name: "routed, no slug", routed: true, slug: "", wantErr: true},
		{name: "routed, slug", routed: true, slug: "o/r", wantErr: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := minimalValidConfig()
			c.RepoSlug, c.Credentials["GH_TOKEN"], c.IssueRouted = tc.slug, "", tc.routed
			checks := RequiredKnobChecks(c, d)
			_, err := checkByName(t, checks, "repo-slug").Probe()
			if (err != nil) != tc.wantErr {
				t.Errorf("repo-slug Probe() err = %v, wantErr %v", err, tc.wantErr)
			}
			if _, err := checkByName(t, checks, "backend-credential").Probe(); err != nil {
				t.Errorf("backend-credential Probe() = %v, want nil: a fully-local routed run needs no GH_TOKEN", err)
			}
		})
	}
}

// A route is a work-prompt notion: a self-contained research run clones no
// Target repo, so its exemption survives a set route.
func TestRequiredKnobChecks_RepoSlug_RoutedSelfContainedResearch(t *testing.T) {
	c := minimalValidConfig()
	c.RepoSlug, c.Credentials["GH_TOKEN"], c.IssueRouted = "", "", true
	c.ResearchDispatch, c.SelfContained = true, true
	d := minimalDeps()
	d.Signals = func(codeForge, issueTracker string) Signals {
		return Signals{InBoxUnreachableTracker: true}
	}
	if _, err := checkByName(t, RequiredKnobChecks(c, d), "repo-slug").Probe(); err != nil {
		t.Errorf("repo-slug Probe() = %v, want nil for a routed self-contained research run", err)
	}
}

func TestRequiredKnobChecks_RepoSlugBackendCredential_ExemptSelfContainedResearch(t *testing.T) {
	c := minimalValidConfig()
	c.RepoSlug = ""
	c.Credentials["GH_TOKEN"] = ""
	c.ResearchDispatch = true
	c.SelfContained = true
	d := minimalDeps()
	d.Signals = func(codeForge, issueTracker string) Signals {
		return Signals{InBoxUnreachableTracker: true}
	}
	checks := RequiredKnobChecks(c, d)
	if _, err := checkByName(t, checks, "repo-slug").Probe(); err != nil {
		t.Errorf("repo-slug Probe() unexpected error under self-contained research exemption: %v", err)
	}
	if _, err := checkByName(t, checks, "backend-credential").Probe(); err != nil {
		t.Errorf("backend-credential Probe() unexpected error under self-contained research exemption: %v", err)
	}
}

// Each half of the self-contained research exemption alone is not enough, and
// both flags together still fail without the tracker signal.
func TestRequiredKnobChecks_RepoSlug_NotExemptOtherwise(t *testing.T) {
	cases := []Config{
		func() Config { c := minimalValidConfig(); c.RepoSlug = ""; c.ResearchDispatch = true; return c }(),
		func() Config { c := minimalValidConfig(); c.RepoSlug = ""; c.SelfContained = true; return c }(),
		func() Config {
			c := minimalValidConfig()
			c.RepoSlug = ""
			c.ResearchDispatch = true
			c.SelfContained = true
			return c
		}(),
	}
	for i, c := range cases {
		d := minimalDeps()
		d.Signals = func(codeForge, issueTracker string) Signals { return Signals{} }
		ch := checkByName(t, RequiredKnobChecks(c, d), "repo-slug")
		if _, err := ch.Probe(); err == nil {
			t.Errorf("case %d: repo-slug Probe() unexpectedly passed without exemption signals", i)
		}
	}
}

// The error text is pinned verbatim because it is the operator-facing remedy
// `spindrift doctor` prints, so rewording it must break a test rather than
// pass silently.
func TestRequiredKnobChecks_DriverCredentials_Claude(t *testing.T) {
	const wantErr = "set CLAUDE_CODE_OAUTH_TOKEN (run 'claude setup-token') or ANTHROPIC_API_KEY"
	for _, driver := range []string{"claude", ""} {
		c := minimalValidConfig()
		c.Driver = driver
		c.Credentials = nil
		ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
		_, err := ch.Probe()
		if err == nil || err.Error() != wantErr {
			t.Errorf("driver-credentials Probe() with Driver=%q = %v, want %q", driver, err, wantErr)
		}
	}

	c := minimalValidConfig()
	c.Driver = "claude"
	c.Credentials = map[string]string{"ANTHROPIC_API_KEY": "sk-ant-x"}
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	if _, err := ch.Probe(); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error with AnthropicAPIKey set: %v", err)
	}
}

func TestRequiredKnobChecks_DriverCredentials_OpencodeCopilot(t *testing.T) {
	c := minimalValidConfig()
	c.Driver = "opencode"
	c.Models = []string{"github-copilot/gpt-4"}
	c.Credentials = nil
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	_, err := ch.Probe()
	want := "set OPENCODE_AUTH_CONTENT for the github-copilot Provider (run 'opencode auth login -p github-copilot' on a host, then export the auth slice) under the opencode Driver"
	if err == nil || err.Error() != want {
		t.Errorf("driver-credentials Probe() = %v, want %q", err, want)
	}

	c.Credentials = map[string]string{"OPENCODE_AUTH_CONTENT": "auth-blob"}
	ch = checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	if _, err := ch.Probe(); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error with OPENCODE_AUTH_CONTENT set: %v", err)
	}
}

func TestRequiredKnobChecks_DriverCredentials_OpencodeNonCopilotPasses(t *testing.T) {
	c := minimalValidConfig()
	c.Driver = "opencode"
	c.Models = []string{"anthropic/claude-3"}
	c.Credentials = nil
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	if _, err := ch.Probe(); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error for non-copilot opencode Models: %v", err)
	}
}

// The probe reads every model tier, not only the leading one: a copilot model
// in a later tier needs the credential even when the first model does not.
func TestRequiredKnobChecks_DriverCredentials_OpencodeCopilotInLaterTier(t *testing.T) {
	c := minimalValidConfig()
	c.Driver = "opencode"
	c.Models = []string{"anthropic/claude-3", "", "github-copilot/gpt-4"}
	c.Credentials = nil
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	_, err := ch.Probe()
	if err == nil || !strings.Contains(err.Error(), "OPENCODE_AUTH_CONTENT") {
		t.Errorf("driver-credentials Probe() = %v, want the opencode remedy", err)
	}
}

func piCredentialProbe(t *testing.T, models []string, creds map[string]string) error {
	t.Helper()
	c := minimalValidConfig()
	c.Driver = "pi"
	c.Models = models
	c.Credentials = creds
	_, err := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials").Probe()
	return err
}

func TestRequiredKnobChecks_DriverCredentials_PiProviderKey(t *testing.T) {
	err := piCredentialProbe(t, []string{"openai/gpt-5"}, nil)
	want := "set OPENAI_API_KEY for the openai Provider under the pi Driver"
	if err == nil || err.Error() != want {
		t.Errorf("driver-credentials Probe() = %v, want %q", err, want)
	}
	if err := piCredentialProbe(t, []string{"openai/gpt-5"}, map[string]string{"OPENAI_API_KEY": "sk-x"}); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error with OPENAI_API_KEY set: %v", err)
	}
	// Another Provider's key does not satisfy this one.
	if err := piCredentialProbe(t, []string{"openai/gpt-5"}, map[string]string{"GEMINI_API_KEY": "k"}); err == nil {
		t.Error("driver-credentials Probe() passed with only GEMINI_API_KEY for an openai model")
	}
}

func TestRequiredKnobChecks_DriverCredentials_PiLaterTier(t *testing.T) {
	err := piCredentialProbe(t, []string{"openai/gpt-5", "google/gemini-3"}, map[string]string{"OPENAI_API_KEY": "sk-x"})
	if err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Errorf("driver-credentials Probe() = %v, want the google Provider remedy", err)
	}
}

func TestRequiredKnobChecks_DriverCredentials_PiReportsEveryMissingProvider(t *testing.T) {
	err := piCredentialProbe(t, []string{"openai/gpt-5", "groq/llama"}, nil)
	if err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") || !strings.Contains(err.Error(), "GROQ_API_KEY") {
		t.Errorf("driver-credentials Probe() = %v, want both OPENAI_API_KEY and GROQ_API_KEY named", err)
	}
}

func TestRequiredKnobChecks_DriverCredentials_PiUnlistedProviderPasses(t *testing.T) {
	if err := piCredentialProbe(t, []string{"cohere/command"}, nil); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error for a Provider with no rule: %v", err)
	}
}

func TestRequiredKnobChecks_DriverCredentials_UnknownDriverFails(t *testing.T) {
	c := minimalValidConfig()
	c.Driver = "not-a-real-driver"
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("driver-credentials Probe() must fail for an unknown DRIVER value")
	}
	if !strings.Contains(err.Error(), "unknown DRIVER") {
		t.Errorf("driver-credentials Probe() error = %q, want it to mention unknown DRIVER", err.Error())
	}
}

func TestCrossKnobChecks_ReturnsRowsBeforeExtra(t *testing.T) {
	extra := doctor.Check{Name: "registry-proxy-routes", Tier: doctor.Required, Remedy: "r"}
	d := minimalDeps()
	d.ExtraCrossKnob = []doctor.Check{extra}
	checks := CrossKnobChecks(minimalValidConfig(), d)
	want := []string{"issue-tracker-config", "code-forge-config", "registry-proxy-routes"}
	if len(checks) != len(want) {
		t.Fatalf("CrossKnobChecks returned %d rows, want %d", len(checks), len(want))
	}
	for i, name := range want {
		if checks[i].Name != name {
			t.Errorf("CrossKnobChecks[%d].Name = %q, want %q", i, checks[i].Name, name)
		}
	}
}

func TestCrossKnobChecks_NoExtraRows(t *testing.T) {
	checks := CrossKnobChecks(minimalValidConfig(), minimalDeps())
	want := []string{"issue-tracker-config", "code-forge-config"}
	if len(checks) != len(want) {
		t.Fatalf("CrossKnobChecks returned %d rows, want %d", len(checks), len(want))
	}
}

func TestCrossKnobChecks_UnknownBackendName(t *testing.T) {
	c := minimalValidConfig()
	c.IssueTracker = "not-a-backend"
	d := minimalDeps()
	d.TrackerNames = func() []string { return []string{"github", "jira", "local"} }
	ch := checkByName(t, CrossKnobChecks(c, d), "issue-tracker-config")
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("issue-tracker-config Probe() must fail for an unregistered backend name")
	}
	want := `ISSUE_TRACKER="not-a-backend" is not valid; must be github, jira, or local`
	if err.Error() != want {
		t.Errorf("issue-tracker-config Probe() error = %q, want %q", err.Error(), want)
	}
}

func TestCrossKnobChecks_ValidatorErrorPropagates(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "git"
	wantErr := errors.New("boom: CODE_FORGE_REMOTE_URL required")
	d := minimalDeps()
	d.Backend = func(name string) (Backend, bool) {
		if name != "git" {
			return Backend{}, false
		}
		return Backend{
			Descriptor:        backend.Git,
			ValidateCodeForge: func() error { return wantErr },
		}, true
	}
	ch := checkByName(t, CrossKnobChecks(c, d), "code-forge-config")
	_, err := ch.Probe()
	if err == nil || (!errors.Is(err, wantErr) && err.Error() != wantErr.Error()) {
		t.Errorf("code-forge-config Probe() error = %v, want %v", err, wantErr)
	}
}

// A blank REPO_SLUG is owned by the repo-slug row, so issue-tracker-config
// drops the slug sentinel and keeps every other validator error.
func TestCrossKnobChecks_IssueTrackerConfigDropsRepoSlugError(t *testing.T) {
	probe := func(validateErr error) error {
		d := minimalDeps()
		d.Backend = func(name string) (Backend, bool) {
			return Backend{Descriptor: backend.GitHub, ValidateTracker: func() error { return validateErr }}, name == "github"
		}
		_, err := checkByName(t, CrossKnobChecks(minimalValidConfig(), d), "issue-tracker-config").Probe()
		return err
	}
	slugErr := backendkit.RequireRepoSlug(backendkit.Shared{}, "github")
	if err := probe(slugErr); err != nil {
		t.Errorf("issue-tracker-config Probe() = %v, want nil for a blank-slug error", err)
	}
	other := errors.New("set FORGEJO_TOKEN")
	if err := probe(other); !errors.Is(err, other) {
		t.Errorf("issue-tracker-config Probe() = %v, want %v", err, other)
	}
	if err := probe(errors.Join(other, slugErr)); !errors.Is(err, other) {
		t.Errorf("issue-tracker-config Probe() = %v, want the joined %v kept", err, other)
	}
}

func TestCrossKnobChecks_NilValidatorPasses(t *testing.T) {
	// A nil ValidateTracker or ValidateCodeForge means no validation beyond axis
	// membership, and minimalDeps' github row leaves both nil.
	checks := CrossKnobChecks(minimalValidConfig(), minimalDeps())
	if _, err := checkByName(t, checks, "issue-tracker-config").Probe(); err != nil {
		t.Errorf("issue-tracker-config Probe() unexpected error with nil validator: %v", err)
	}
	if _, err := checkByName(t, checks, "code-forge-config").Probe(); err != nil {
		t.Errorf("code-forge-config Probe() unexpected error with nil validator: %v", err)
	}
}

func TestAll_ReturnsEightRowsInOrder(t *testing.T) {
	extra := doctor.Check{Name: "registry-proxy-routes", Tier: doctor.Required, Remedy: "r"}
	d := minimalDeps()
	d.ExtraCrossKnob = []doctor.Check{extra}
	checks := All(minimalValidConfig(), d)
	want := []string{
		"repo-slug", "git-user-name", "git-user-email", "backend-credential", "driver-credentials",
		"issue-tracker-config", "code-forge-config", "registry-proxy-routes",
	}
	if len(checks) != len(want) {
		t.Fatalf("All returned %d rows, want %d", len(checks), len(want))
	}
	for i, name := range want {
		if checks[i].Name != name {
			t.Errorf("All[%d].Name = %q, want %q", i, checks[i].Name, name)
		}
	}
}

func TestJoinOxford(t *testing.T) {
	cases := []struct {
		words []string
		want  string
	}{
		{nil, ""},
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a or b"},
		{[]string{"a", "b", "c"}, "a, b, or c"},
		{[]string{"a", "b", "c", "d"}, "a, b, c, or d"},
	}
	for _, tc := range cases {
		if got := JoinOxford(tc.words); got != tc.want {
			t.Errorf("JoinOxford(%v) = %q, want %q", tc.words, got, tc.want)
		}
	}
}

func TestSignalsFromRegistry(t *testing.T) {
	if got := SignalsFromRegistry("local", "local"); !got.FullyLocal {
		t.Errorf("SignalsFromRegistry(local, local).FullyLocal = false, want true")
	}
	if got := SignalsFromRegistry("local", "local"); !got.InBoxUnreachableTracker {
		t.Errorf("SignalsFromRegistry(local, local).InBoxUnreachableTracker = false, want true")
	}
	if got := SignalsFromRegistry("github", "github"); got.FullyLocal {
		t.Errorf("SignalsFromRegistry(github, github).FullyLocal = true, want false")
	}
	if got := SignalsFromRegistry("github", "github"); got.InBoxUnreachableTracker {
		t.Errorf("SignalsFromRegistry(github, github).InBoxUnreachableTracker = true, want false")
	}
}

func TestRequiredKnobChecks_DriverCredentials_PiCopilotAuthContent(t *testing.T) {
	err := piCredentialProbe(t, []string{"github-copilot/gpt-5"}, nil)
	if err == nil || !strings.Contains(err.Error(), "PI_AUTH_CONTENT") {
		t.Errorf("driver-credentials Probe() = %v, want the PI_AUTH_CONTENT remedy", err)
	}
	if err := piCredentialProbe(t, []string{"github-copilot/gpt-5"}, map[string]string{"PI_AUTH_CONTENT": piCopilotAuth}); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error with PI_AUTH_CONTENT set: %v", err)
	}
	// A Provider API key does not stand in for the OAuth auth store.
	if err := piCredentialProbe(t, []string{"github-copilot/gpt-5"}, map[string]string{"OPENAI_API_KEY": "sk-x"}); err == nil {
		t.Error("driver-credentials Probe() passed with only OPENAI_API_KEY for a github-copilot model")
	}
}

const piCopilotAuth = `{"github-copilot":{"type":"oauth","access":"a","refresh":"r","expires":1}}`

func TestRequiredKnobChecks_DriverCredentials_PiAuthContentRejectsOtherOAuth(t *testing.T) {
	auth := `{"github-copilot":{"type":"oauth","access":"a","refresh":"r","expires":1},"anthropic":{"type":"oauth","access":"SECRET-A","refresh":"SECRET-R","expires":1}}`
	for _, models := range [][]string{{"github-copilot/gpt-5"}, {"openai/gpt-5"}} {
		creds := map[string]string{"PI_AUTH_CONTENT": auth, "OPENAI_API_KEY": "sk-x"}
		err := piCredentialProbe(t, models, creds)
		if err == nil {
			t.Fatalf("models %v: want rejection of the anthropic OAuth entry, got nil", models)
		}
		for _, want := range []string{"anthropic", "ANTHROPIC_API_KEY"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("models %v: error %q lacks %q", models, err, want)
			}
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("error echoes credential content: %q", err)
		}
	}
	if err := piCredentialProbe(t, []string{"github-copilot/gpt-5"}, map[string]string{"PI_AUTH_CONTENT": piCopilotAuth}); err != nil {
		t.Errorf("copilot-only OAuth entry rejected: %v", err)
	}
}

// A name that is unknown, or not valid for its axis, is the cross-knob rows'
// to reject: the credential row does not demand its token first.
func TestRequiredKnobChecks_BackendCredential_SkipsInvalidAxis(t *testing.T) {
	d := minimalDeps()
	d.Backend = func(name string) (Backend, bool) {
		if name == "jira" {
			return Backend{Descriptor: backend.Jira}, true
		}
		return Backend{}, false
	}
	c := minimalValidConfig()
	c.Credentials = nil
	c.IssueTracker, c.CodeForge = "nope", "jira"
	if _, err := checkByName(t, RequiredKnobChecks(c, d), "backend-credential").Probe(); err != nil {
		t.Errorf("backend-credential Probe() = %v, want nil: jira is no code forge and nope is unknown", err)
	}
}

const wadsworthProviders = `{"wadsworth":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://10.0.1.68:8080/v1"},"models":{"glm-5.3-flash":{"limit":{"context":131072,"output":16384}}}}}`

// A roster entirely on a self-hosted Provider needs no OPENCODE_AUTH_CONTENT.
func TestRequiredKnobChecks_DriverCredentials_OpencodeProvidersPassesWithoutAuth(t *testing.T) {
	c := minimalValidConfig()
	c.Driver = "opencode"
	c.Models = []string{"wadsworth/glm-5.3-flash", "wadsworth/glm-5.3-flash"}
	c.Credentials = map[string]string{"OPENCODE_PROVIDERS_CONTENT": wadsworthProviders}
	ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
	if _, err := ch.Probe(); err != nil {
		t.Errorf("driver-credentials Probe() unexpected error: %v", err)
	}
}

func TestRequiredKnobChecks_DriverCredentials_OpencodeProvidersInvalidJSON(t *testing.T) {
	for _, content := range []string{"not json", `["a"]`, "null", `"secret-token"`} {
		c := minimalValidConfig()
		c.Driver = "opencode"
		c.Models = []string{"wadsworth/glm-5.3-flash"}
		c.Credentials = map[string]string{"OPENCODE_PROVIDERS_CONTENT": content}
		ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
		_, err := ch.Probe()
		if err == nil || !strings.Contains(err.Error(), "OPENCODE_PROVIDERS_CONTENT") {
			t.Errorf("content %q: Probe() = %v, want an error naming OPENCODE_PROVIDERS_CONTENT", content, err)
			continue
		}
		if strings.Contains(err.Error(), "secret-token") {
			t.Errorf("content %q: error leaks the knob value: %v", content, err)
		}
	}
}

// Unset and whitespace-only (the Box skips both) add no error.
func TestRequiredKnobChecks_DriverCredentials_OpencodeProvidersUnsetPasses(t *testing.T) {
	for _, content := range []string{"", "  \n"} {
		c := minimalValidConfig()
		c.Driver = "opencode"
		c.Models = []string{"wadsworth/glm-5.3-flash"}
		c.Credentials = map[string]string{"OPENCODE_PROVIDERS_CONTENT": content}
		ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
		if _, err := ch.Probe(); err != nil {
			t.Errorf("content %q: unexpected error: %v", content, err)
		}
	}
}

func TestRequiredKnobChecks_DriverCredentials_Pending(t *testing.T) {
	probe := func(c Config) doctor.Result {
		ch := checkByName(t, RequiredKnobChecks(c, minimalDeps()), "driver-credentials")
		return doctor.RunChecks([]doctor.Check{ch})[0]
	}

	missing := minimalValidConfig()
	missing.Credentials = nil
	if res := probe(missing); res.Check.Tier != doctor.Required || !doctor.Blocking(res) || errors.Is(res.Err, doctor.ErrPending) {
		t.Errorf("standalone: missing credential = %v (tier %v), want a blocking, non-pending Required failure", res.Err, res.Check.Tier)
	}

	missing.DriverCredentialsPending = true
	if res := probe(missing); !errors.Is(res.Err, doctor.ErrPending) || doctor.Blocking(res) {
		t.Errorf("pending: missing credential = %v, want ErrPending and non-blocking", res.Err)
	}

	bad := minimalValidConfig()
	bad.Driver = "pi"
	bad.Models = []string{"github-copilot/gpt-4"}
	bad.Credentials = map[string]string{"PI_AUTH_CONTENT": "not json"}
	bad.DriverCredentialsPending = true
	if res := probe(bad); res.Err == nil || errors.Is(res.Err, doctor.ErrPending) || !doctor.Blocking(res) {
		t.Errorf("pending: malformed auth content = %v, want a blocking, non-pending failure", res.Err)
	}

	unknown := minimalValidConfig()
	unknown.Driver = "no-such-driver"
	unknown.DriverCredentialsPending = true
	if res := probe(unknown); !doctor.Blocking(res) {
		t.Errorf("pending: unknown DRIVER = %v, want blocking", res.Err)
	}
}
