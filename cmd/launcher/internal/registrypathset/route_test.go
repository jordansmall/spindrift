package registrypathset

import (
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
)

// The fail-closed error tells the operator where the Target repo's registries
// are read from, so a config in a directory the route can never see is not a
// mystery.
func TestApplyToRoute_NoMatchingHost_NamesWhereConfigsAreRead(t *testing.T) {
	rows := []ecosystem.Strategy{
		synthetic.Spellings("rooted", "a.cfg"),
		synthetic.Nested("nested", "N.cfg", "n.cfg"),
	}
	want := "registries are read from `a.cfg` at the repo root; `N.cfg` or `n.cfg` in any directory"
	route := registryproxy.Route{MatchHost: "host.example.com"}

	_, err := ApplyToRoute(route, nil, rows)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ApplyToRoute error = %v, want it to contain %q", err, want)
	}

}

// A declared-path route (ADR 0079) takes its path-set from its declaration
// alone, so a host the Target repo has no registry on is not an error.
func TestApplyToRoute_DeclaredPaths_EnforcesTheDeclarationAlone(t *testing.T) {
	allow := []string{"/api/pkgs", "/v2"}
	for _, c := range []struct {
		name         string
		origin       string
		wantUpstream string
	}{
		{"no origin", "", "https://host.example.com"},
		{"origin overrides the default", "https://up.example.com", "https://up.example.com"},
	} {
		t.Run(c.name, func(t *testing.T) {
			route := registryproxy.Route{MatchHost: "host.example.com", UpstreamOrigin: c.origin, Allow: allow, DeclaredPathSet: true}
			got, err := ApplyToRoute(route, nil, nil)
			if err != nil {
				t.Fatalf("ApplyToRoute: %v", err)
			}
			if got.Upstream != c.wantUpstream {
				t.Errorf("Upstream = %q, want %q", got.Upstream, c.wantUpstream)
			}
			if !reflect.DeepEqual(got.EnforcedPaths, allow) {
				t.Errorf("EnforcedPaths = %v, want %v", got.EnforcedPaths, allow)
			}
			if len(got.EnforcedSubtrees) != 0 {
				t.Errorf("EnforcedSubtrees = %v, want none", got.EnforcedSubtrees)
			}
			got.EnforcedPaths[0] = "/mutated"
			if allow[0] != "/api/pkgs" {
				t.Error("EnforcedPaths aliases route.Allow")
			}
			allow[0] = "/api/pkgs"
		})
	}
}

// A pinned route on a host the Target repo's config names a registry on
// enforces its allow list alone: the Strategy's derived subtrees are not added.
func TestApplyToRoute_DeclaredPaths_PinsAHostAStrategyDerives(t *testing.T) {
	allow := []string{"/v2"}
	route := registryproxy.Route{MatchHost: "host.example.com", Allow: allow, DeclaredPathSet: true}
	sets := map[string]HostPathSet{
		"host.example.com": {Origin: "https://derived.example.com/", Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/derived"}}},
	}

	got, err := ApplyToRoute(route, sets, nil)
	if err != nil {
		t.Fatalf("ApplyToRoute: %v", err)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, allow) {
		t.Errorf("EnforcedPaths = %v, want %v", got.EnforcedPaths, allow)
	}
	if len(got.EnforcedSubtrees) != 0 {
		t.Errorf("EnforcedSubtrees = %v, want none", got.EnforcedSubtrees)
	}
	if want := []string{synthetic.Strategy.Name}; !reflect.DeepEqual(got.PinnedEcosystems, want) {
		t.Errorf("PinnedEcosystems = %v, want %v", got.PinnedEcosystems, want)
	}
	if want := "https://host.example.com"; got.Upstream != want {
		t.Errorf("Upstream = %q, want %q", got.Upstream, want)
	}
}
