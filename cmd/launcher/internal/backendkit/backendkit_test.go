package backendkit

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
)

func reset(t *testing.T) {
	t.Helper()
	saved := registry
	registry = nil
	t.Cleanup(func() { registry = saved })
}

func strategy(name string) Strategy {
	return Strategy{Descriptor: backend.Descriptor{Name: name}}
}

func TestRegisterThenByNameRoundTrips(t *testing.T) {
	reset(t)
	Register(strategy("alpha"))
	got, ok := ByName("alpha")
	if !ok || got.Name != "alpha" {
		t.Fatalf("ByName(alpha) = %q, %v; want alpha, true", got.Name, ok)
	}
}

func TestRegisterDuplicatePanicsNamingBackend(t *testing.T) {
	reset(t)
	Register(strategy("alpha"))
	defer func() {
		msg, _ := recover().(string)
		if !strings.Contains(msg, "alpha") {
			t.Fatalf("panic = %q, want one naming alpha", msg)
		}
	}()
	Register(strategy("alpha"))
	t.Fatal("duplicate Register did not panic")
}

func TestByNameUnregisteredIsNotOK(t *testing.T) {
	reset(t)
	if _, ok := ByName("missing"); ok {
		t.Fatal("ByName(missing) ok = true, want false")
	}
}

func TestStrategiesInRegistrationOrder(t *testing.T) {
	reset(t)
	want := []string{"zeta", "alpha", "mid"}
	for _, n := range want {
		Register(strategy(n))
	}
	var got []string
	for _, s := range Strategies() {
		got = append(got, s.Name)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Strategies() names = %v, want %v", got, want)
	}
}

func TestStrategiesReturnsACopy(t *testing.T) {
	reset(t)
	Register(strategy("alpha"))
	Strategies()[0] = strategy("clobbered")
	if s, ok := ByName("alpha"); !ok || s.Name != "alpha" {
		t.Fatalf("mutating Strategies() result changed the registry")
	}
}

func withRemedy(name, remedy string) Strategy {
	s := strategy(name)
	s.AutoMergeRemedy = func(Shared) string { return remedy }
	return s
}

func TestAutoMergeForgesNamesOnlyRemedyBackendsInOrder(t *testing.T) {
	ss := []Strategy{withRemedy("b", "x"), strategy("plain"), withRemedy("a", "y")}
	if got := AutoMergeForges(ss); got != "b or a" {
		t.Fatalf("AutoMergeForges = %q; want %q", got, "b or a")
	}
	if got := AutoMergeForges([]Strategy{strategy("plain")}); got != "" {
		t.Fatalf("AutoMergeForges with no remedy backend = %q; want empty", got)
	}
}

func TestAutoMergeRemedyClause(t *testing.T) {
	if got := withRemedy("a", "do it").AutoMergeRemedyClause(Shared{}); got != " — do it" {
		t.Fatalf("clause = %q; want %q", got, " — do it")
	}
	if got := strategy("plain").AutoMergeRemedyClause(Shared{}); got != "" {
		t.Fatalf("clause without hook = %q; want empty", got)
	}
}

func TestAutoMergeRemedyClauseReadsShared(t *testing.T) {
	s := strategy("a")
	s.AutoMergeRemedy = func(sh Shared) string { return "use " + sh.MergeMethod }
	if got := s.AutoMergeRemedyClause(Shared{MergeMethod: "squash"}); got != " — use squash" {
		t.Fatalf("clause = %q", got)
	}
}

func TestRowGatesKeysTheGatedStrategiesByName(t *testing.T) {
	reset(t)
	gated := strategy("gated")
	gated.RowGate = func(func(string) string) bool { return false }
	Register(gated)
	Register(strategy("plain"))
	gates := RowGates()
	if len(gates) != 1 || gates["gated"] == nil {
		t.Fatalf("RowGates() = %v, want only the gated strategy's gate", gates)
	}
}

func TestResolve(t *testing.T) {
	reset(t)
	Register(strategy("alpha"))
	thirdParty := backendrows.Row{Name: "fixture", DisplayName: "Fixture", Axes: []string{"tracker"}}
	rows := backendrows.NewSet(
		thirdParty,
		backendrows.Row{Name: "alpha", Axes: []string{"tracker"}},
		backendrows.Row{Name: "forge-only", Axes: []string{"forge"}},
		backendrows.Row{Name: "no-axes"},
	)

	if s, ok := Resolve("alpha", rows); !ok || s.ValidAsTracker || s.NewIssueTracker != nil {
		t.Errorf("Resolve(alpha) = %+v, %v; want the registered Strategy even with a same-named row", s.Descriptor, ok)
	}
	s, ok := Resolve("fixture", rows)
	if !ok || s.NewIssueTracker == nil || !s.ValidAsTracker || s.DisplayName != "Fixture" || !s.ConnectorOnly {
		t.Errorf("Resolve(fixture) = %+v, %v; want the generic tracker Connector Strategy", s.Descriptor, ok)
	}
	for _, name := range []string{"forge-only", "no-axes", "absent"} {
		if s, ok := Resolve(name, rows); ok && s.NewIssueTracker != nil {
			t.Errorf("Resolve(%q) built a tracker Strategy, want none: no tracker axis declared", name)
		}
	}
}

func TestRelaysOutbox(t *testing.T) {
	reset(t)
	relay := strategy("relay")
	relay.OutboxRelayCapable = true
	Register(relay)
	Register(strategy("plain"))
	rows := backendrows.NewSet(
		backendrows.Row{Name: "fixture", Axes: []string{"forge"}},
		backendrows.Row{Name: "tracker-only", Axes: []string{"tracker"}},
	)
	for name, want := range map[string]bool{
		"relay": true, "plain": false, "fixture": true, "tracker-only": false, "absent": false,
	} {
		if got := RelaysOutbox(name, rows); got != want {
			t.Errorf("RelaysOutbox(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestTrackerNames(t *testing.T) {
	reset(t)
	tracker := strategy("alpha")
	tracker.ValidAsTracker = true
	Register(tracker)
	Register(strategy("beta"))
	rows := backendrows.NewSet(
		backendrows.Row{Name: "fixture", Axes: []string{"tracker"}},
		backendrows.Row{Name: "alpha", Axes: []string{"tracker"}},
		backendrows.Row{Name: "forge-only", Axes: []string{"forge"}},
	)
	got := TrackerNames(rows)
	if want := []string{"alpha", "fixture"}; !slices.Equal(got, want) {
		t.Errorf("TrackerNames = %v, want %v: registered trackers, then unregistered tracker rows", got, want)
	}
}

// A row declaring the forge axis resolves to a generic Code Forge Strategy with
// the host-mediated facets a third-party forge can derive; one declaring both
// axes gets both halves; a tracker-only row gets no forge.
func TestConnectorForgeAxis(t *testing.T) {
	forgeOnly := Connector(backendrows.Row{Name: "fixture", DisplayName: "Fixture", Axes: []string{"forge"}})
	if !forgeOnly.ValidAsCodeForge || !forgeOnly.RelayCapable || !forgeOnly.ConnectorOnly || forgeOnly.ValidAsTracker {
		t.Errorf("forge-only descriptor = %+v, want the third-party forge one", forgeOnly.Descriptor)
	}
	if forgeOnly.NewCodeForge == nil || forgeOnly.LandedBanner == nil || forgeOnly.NewIssueTracker != nil || !forgeOnly.ConnectorRouted {
		t.Errorf("forge-only Strategy facets wrong: forge=%v banner=%v tracker=%v", forgeOnly.NewCodeForge != nil, forgeOnly.LandedBanner != nil, forgeOnly.NewIssueTracker != nil)
	}
	both := Connector(backendrows.Row{Name: "fixture", Axes: []string{"tracker", "forge"}})
	if !both.ValidAsTracker || !both.ValidAsCodeForge || both.NewIssueTracker == nil || both.NewCodeForge == nil {
		t.Errorf("both-axes Strategy = %+v, want both halves", both.Descriptor)
	}
	trackerOnly := Connector(backendrows.Row{Name: "fixture", Axes: []string{"tracker"}})
	if trackerOnly.ValidAsCodeForge || trackerOnly.NewCodeForge != nil || trackerOnly.LandedBanner != nil {
		t.Errorf("tracker-only Strategy has a forge half: %+v", trackerOnly.Descriptor)
	}
	if got := forgeOnly.LandedBanner(Shared{RepoSlug: "o/r"}); got != "branches pushed and PRs opened on o/r" {
		t.Errorf("LandedBanner = %q", got)
	}
}

func TestForgeReadsThroughConnector(t *testing.T) {
	reset(t)
	Register(strategy("alpha"))
	if ForgeReadsThroughConnector(backendrows.Row{Name: "alpha", Axes: []string{"forge"}}) {
		t.Error("a registered unrouted backend reads through its Connector")
	}
	if !ForgeReadsThroughConnector(backendrows.Row{Name: "fixture", Axes: []string{"forge"}}) {
		t.Error("a third-party forge row does not read through its Connector")
	}
	if ForgeReadsThroughConnector(backendrows.Row{Name: "fixture", Axes: []string{"tracker"}}) {
		t.Error("a tracker-only row reads as a forge")
	}
}

func TestForgeNames(t *testing.T) {
	reset(t)
	forge := strategy("alpha")
	forge.ValidAsCodeForge = true
	Register(forge)
	Register(strategy("beta"))
	rows := backendrows.NewSet(
		backendrows.Row{Name: "fixture", Axes: []string{"forge"}},
		backendrows.Row{Name: "alpha", Axes: []string{"forge"}},
		backendrows.Row{Name: "tracker-only", Axes: []string{"tracker"}},
	)
	got := ForgeNames(rows)
	if want := []string{"alpha", "fixture"}; !slices.Equal(got, want) {
		t.Errorf("ForgeNames = %v, want %v: registered forges, then unregistered forge rows", got, want)
	}
}

func TestConnectorRemoteMatch(t *testing.T) {
	row := func(gitRemote string) backendrows.Row {
		return backendrows.Row{Name: "fixture", Axes: []string{"forge"}, GitRemote: gitRemote}
	}
	for _, tc := range []struct {
		name, gitRemote, slug, remote string
		want                          bool
	}{
		{"https", "https://git.example", "o/r", "https://git.example/o/r", true},
		{"https .git", "https://git.example", "o/r", "https://git.example/o/r.git", true},
		{"scp", "https://git.example", "o/r", "git@git.example:o/r.git", true},
		{"ssh with port", "https://git.example:3000", "o/r", "ssh://git@git.example:2222/o/r.git", true},
		{"case-insensitive", "https://Git.Example", "O/R", "git@git.example:o/r.git", true},
		{"other slug", "https://git.example", "o/r", "https://git.example/o/x.git", false},
		{"other host", "https://git.example", "o/r", "https://other.example/o/r.git", false},
		{"empty slug", "https://git.example", "", "https://git.example/o/r.git", false},
		{"garbage remote", "https://git.example", "o/r", "not a remote", false},
		{"no host in GitRemote", "", "o/r", "https://git.example/o/r.git", false},
		{"subpath https", "https://git.example/gitea/", "o/r", "https://git.example/gitea/o/r.git", true},
		{"subpath https with port", "https://git.example/gitea", "o/r", "https://git.example:8443/gitea/o/r.git", true},
		{"subpath differing case", "https://git.example/gitea", "o/r", "https://git.example/Gitea/o/r.git", false},
		{"subpath GitRemote, https remote without subpath", "https://git.example/gitea", "o/r", "https://git.example/o/r.git", false},
		{"subpath scp", "https://git.example/gitea", "o/r", "git@git.example:o/r.git", true},
		{"subpath ssh", "https://git.example/gitea", "o/r", "ssh://git@git.example:2222/o/r.git", true},
		{"other subpath", "https://git.example/gitea", "o/r", "https://git.example/other/o/r.git", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Connector(row(tc.gitRemote))
			if got := s.RemoteMatch(Shared{RepoSlug: tc.slug}, nil, tc.remote); got != tc.want {
				t.Errorf("RemoteMatch(%q) = %v, want %v", tc.remote, got, tc.want)
			}
		})
	}
	if Connector(backendrows.Row{Name: "fixture", Axes: []string{"tracker"}}).RemoteMatch != nil {
		t.Error("a tracker-only row has a RemoteMatch")
	}
}
