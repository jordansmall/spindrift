package forgejo_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgejo"
)

func mapLookup(m map[string]string) backendkit.Lookup {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestStrategyShape(t *testing.T) {
	t.Parallel()
	s := forgejo.Strategy
	if !reflect.DeepEqual(s.Descriptor, backend.Forgejo) {
		t.Errorf("Descriptor = %+v, want backend.Forgejo", s.Descriptor)
	}
	if s.ValidateTracker == nil || s.ValidateCodeForge == nil || s.NewIssueTracker == nil ||
		s.NewCodeForge == nil || s.NewLedger == nil {
		t.Error("forgejo must fill every closure")
	}
}

func TestStrategyValidateTrackerNamesBlankBaseURL(t *testing.T) {
	t.Parallel()
	err := forgejo.Strategy.ValidateTracker(backendkit.Shared{}, mapLookup(map[string]string{"FORGEJO_BASE_URL": ""}))
	if err == nil || !strings.Contains(err.Error(), "--forgejo-base-url") ||
		!strings.Contains(err.Error(), "ISSUE_TRACKER=forgejo") {
		t.Errorf("err = %v, want one naming --forgejo-base-url and ISSUE_TRACKER=forgejo", err)
	}
}

func TestStrategyLedgerURLUsesLookupBaseURL(t *testing.T) {
	t.Parallel()
	l := mapLookup(map[string]string{"FORGEJO_BASE_URL": "https://forge.example/forgejo/", "FORGEJO_TOKEN": "tok"})
	rt := useForgejoRow(t, "https://forge.example/forgejo/", func(*backendrows.Row) {})
	site, err := forgejo.Strategy.NewLedger(backendkit.Shared{RepoSlug: "o/r", Connectors: rt}, l)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://forge.example/forgejo/o/r.git"; site.URL != want {
		t.Errorf("URL = %q, want %q: the looked-up base with its subpath kept, then the slug", site.URL, want)
	}
}

func TestStrategyValidateTrackerRequiresSlug(t *testing.T) {
	t.Parallel()
	l := mapLookup(map[string]string{"FORGEJO_BASE_URL": "https://forge.example", "FORGEJO_TOKEN": "tok"})
	err := forgejo.Strategy.ValidateTracker(backendkit.Shared{}, l)
	if err == nil || err.Error() != "pass --repo-slug owner/repo or set forge.repoSlug when ISSUE_TRACKER=forgejo" {
		t.Errorf("err = %v, want the repo-slug remedy", err)
	}
	if err := forgejo.Strategy.ValidateTracker(backendkit.Shared{RepoSlug: "o/r"}, l); err != nil {
		t.Errorf("err = %v, want nil with a slug", err)
	}
}

func TestStrategyValidateCodeForgeIgnoresSlug(t *testing.T) {
	t.Parallel()
	l := mapLookup(map[string]string{"FORGEJO_BASE_URL": "https://forge.example", "FORGEJO_TOKEN": "tok"})
	if err := forgejo.Strategy.ValidateCodeForge(backendkit.Shared{}, l); err != nil {
		t.Errorf("err = %v, want nil: the slug is a tracker-axis requirement", err)
	}
}

func TestStrategyWebURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, slug, want string
		env              map[string]string
	}{
		{"default base", "o/r", "https://codeberg.org/o/r", nil},
		{"trailing slash", "o/r", "https://git.example.com/o/r", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/"}},
		{"empty slug", "", "", nil},
		// The launcher rejects an explicitly blank base, so the link is
		// withheld rather than guessed; unset (above) takes the default.
		{"explicit blank base", "o/r", "", map[string]string{"FORGEJO_BASE_URL": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := forgejo.Strategy.WebURL(backendkit.Shared{RepoSlug: tc.slug}, mapLookup(tc.env)); got != tc.want {
				t.Errorf("WebURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStrategyRemoteMatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, slug, remote string
		env                map[string]string
		want               bool
	}{
		{"default base", "owner/repo", "git@codeberg.org:owner/repo.git", nil, true},
		{"explicit base", "owner/repo", "git@codeberg.org:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://codeberg.org"}, true},
		{"case-insensitive", "owner/repo", "git@CODEBERG.ORG:Owner/Repo.git", nil, true},
		{"host mismatch", "owner/repo", "git@git.example.com:owner/repo.git", nil, false},
		{"slug mismatch", "owner/repo", "git@codeberg.org:owner/other.git", nil, false},
		{"custom base", "owner/repo", "https://git.example.com/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/"}, true},
		{"empty slug", "", "git@codeberg.org:owner/repo.git", nil, false},
		{"explicit blank base", "owner/repo", "git@codeberg.org:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": ""}, false},
		{"hostless base", "owner/repo", "git@codeberg.org:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "not a url"}, false},
		{":443 base vs scp remote", "owner/repo", "git@git.example.com:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:443"}, true},
		{":443 base vs https remote", "owner/repo", "https://git.example.com/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:443"}, true},
		{"portless base vs :443 remote", "owner/repo", "https://git.example.com:443/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com"}, true},
		{":8443 base vs scp remote", "owner/repo", "git@git.example.com:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:8443"}, true},
		{":8443 base vs same-port https remote", "owner/repo", "https://git.example.com:8443/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:8443"}, true},
		{":8443 base vs ssh remote on another port", "owner/repo", "ssh://git@git.example.com:2222/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:8443"}, true},
		{":8443 base vs other host", "owner/repo", "git@other.example.com:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:8443"}, false},
		{":8443 base vs slug mismatch", "owner/repo", "git@git.example.com:owner/other.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com:8443"}, false},
		{"subpath base, https remote", "owner/repo", "https://git.example.com/gitea/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea/"}, true},
		{"subpath base with port, https remote", "owner/repo", "https://git.example.com:8443/gitea/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea"}, true},
		{"subpath base, differing case", "owner/repo", "https://git.example.com/Gitea/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea"}, false},
		{"subpath base, https remote without subpath", "owner/repo", "https://git.example.com/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea"}, false},
		{"subpath base, scp remote", "owner/repo", "git@git.example.com:owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea"}, true},
		{"subpath base, ssh remote", "owner/repo", "ssh://git@git.example.com:2222/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea"}, true},
		{"other subpath", "owner/repo", "https://git.example.com/other/owner/repo.git", map[string]string{"FORGEJO_BASE_URL": "https://git.example.com/gitea"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := forgejo.Strategy.RemoteMatch(backendkit.Shared{RepoSlug: tc.slug}, mapLookup(tc.env), tc.remote); got != tc.want {
				t.Errorf("RemoteMatch(%q) = %v, want %v", tc.remote, got, tc.want)
			}
		})
	}
}

// ReadKnobs re-defaults a blank FORGEJO_BASE_URL to codeberg, which would send
// a self-hosted FORGEJO_TOKEN there; validation reads the raw lookup value and
// fails closed instead, on both axes.
func TestStrategyValidateRejectsBlankBaseURL(t *testing.T) {
	t.Parallel()
	l := mapLookup(map[string]string{"FORGEJO_BASE_URL": "", "FORGEJO_TOKEN": "tok"})
	for axis, validate := range map[string]func(backendkit.Shared, backendkit.Lookup) error{
		"ISSUE_TRACKER": forgejo.Strategy.ValidateTracker,
		"CODE_FORGE":    forgejo.Strategy.ValidateCodeForge,
	} {
		err := validate(backendkit.Shared{RepoSlug: "o/r"}, l)
		if err == nil || !strings.Contains(err.Error(), "--forgejo-base-url") || !strings.Contains(err.Error(), axis+"=forgejo") {
			t.Errorf("%s: err = %v, want one naming --forgejo-base-url and %s=forgejo", axis, err, axis)
		}
	}
}

func TestStrategyLedgerSiteCarriesCredentialNotUserinfo(t *testing.T) {
	const token = "tok-6860"
	l := mapLookup(map[string]string{"FORGEJO_BASE_URL": "https://forge.example", "FORGEJO_TOKEN": token})
	rt := useForgejoRow(t, "https://forge.example", func(*backendrows.Row) {})
	t.Setenv(connectorCredentialEnv, token)
	site, err := forgejo.Strategy.NewLedger(backendkit.Shared{RepoSlug: "o/r", Connectors: rt}, l)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(site.URL, "@") || strings.Contains(site.URL, token) {
		t.Errorf("URL = %q, want no userinfo and no token", site.URL)
	}
	if cred, err := site.Credential.Get(); err != nil || cred.Password != token {
		t.Errorf("Credential = (%v, %v), want the row's token as the password", cred, err)
	}
}

func TestStrategyNewCodeForgeWithoutARuntimeIsErrNoRuntime(t *testing.T) {
	t.Parallel()
	l := mapLookup(map[string]string{"FORGEJO_BASE_URL": "https://forgejo.example"})
	_, err := forgejo.Strategy.NewCodeForge(backendkit.Shared{}, l, forge.SanitizedParent{}, nil)
	if !errors.Is(err, connectorruntime.ErrNoRuntime) {
		t.Errorf("err = %v, want ErrNoRuntime", err)
	}
}
