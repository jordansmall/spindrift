package backend

import (
	"reflect"
	"slices"
	"testing"
)

func TestByName(t *testing.T) {
	cases := []struct {
		name string
		want Descriptor
		ok   bool
	}{
		{"github", GitHub, true},
		{"forgejo", Forgejo, true},
		{"jira", Jira, true},
		{"local", Local, true},
		{"git", Git, true},
		{"nope", Descriptor{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ByName(tc.name)
			if ok != tc.ok {
				t.Fatalf("ByName(%q) ok = %v, want %v", tc.name, ok, tc.ok)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ByName(%q) = %+v, want %+v", tc.name, got, tc.want)
			}
		})
	}
}

// TestCapabilityBits pins the capability bits mkHarness's eval asserts read
// straight off the registry rows: the read-only pair (issue #2526),
// RelayCapable on the forge axis and HostPostingCapable on the tracker axis,
// PRReviewCapable (issue #8151, ADR 0080 proposed in #8149), and
// PRReviewBotCapable (issue #8197, ADR 0082), and DraftMergeableReliable
// (issue #8533).
func TestCapabilityBits(t *testing.T) {
	relayCases := []struct {
		name string
		desc Descriptor
		want bool
	}{
		{"github", GitHub, true},
		{"forgejo", Forgejo, true},
		{"local", Local, true},
		{"git", Git, true},
	}
	for _, tc := range relayCases {
		t.Run("RelayCapable/"+tc.name, func(t *testing.T) {
			if got := tc.desc.RelayCapable; got != tc.want {
				t.Fatalf("%s.RelayCapable = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	prReviewCases := []struct {
		name string
		desc Descriptor
		want bool
	}{
		{"github", GitHub, true},
		{"forgejo", Forgejo, true},
		{"local", Local, false},
		{"git", Git, false},
	}
	for _, tc := range prReviewCases {
		t.Run("PRReviewCapable/"+tc.name, func(t *testing.T) {
			if got := tc.desc.PRReviewCapable; got != tc.want {
				t.Fatalf("%s.PRReviewCapable = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	prReviewBotCases := []struct {
		name string
		desc Descriptor
		want bool
	}{
		{"github", GitHub, true},
		{"forgejo", Forgejo, false},
		{"local", Local, false},
		{"git", Git, false},
	}
	for _, tc := range prReviewBotCases {
		t.Run("PRReviewBotCapable/"+tc.name, func(t *testing.T) {
			if got := tc.desc.PRReviewBotCapable; got != tc.want {
				t.Fatalf("%s.PRReviewBotCapable = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	draftMergeableCases := []struct {
		name string
		desc Descriptor
		want bool
	}{
		{"github", GitHub, true},
		{"forgejo", Forgejo, false},
		{"local", Local, false},
		{"git", Git, false},
	}
	for _, tc := range draftMergeableCases {
		t.Run("DraftMergeableReliable/"+tc.name, func(t *testing.T) {
			if got := tc.desc.DraftMergeableReliable; got != tc.want {
				t.Fatalf("%s.DraftMergeableReliable = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	hostPostingCases := []struct {
		name string
		desc Descriptor
		want bool
	}{
		{"github", GitHub, true},
		{"forgejo", Forgejo, true},
		{"local", Local, true},
		{"jira", Jira, true},
	}
	for _, tc := range hostPostingCases {
		t.Run("HostPostingCapable/"+tc.name, func(t *testing.T) {
			if got := tc.desc.HostPostingCapable; got != tc.want {
				t.Fatalf("%s.HostPostingCapable = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// TestLabelRegistry pins which trackers manage labels as registered objects
// (doctor's extra Required labels would deadlock a preflight on one that does
// not, issue #4400) and which carry labels on their issues, registry or not:
// jira does, though it has no label registry (issue #6347).
func TestLabelRegistry(t *testing.T) {
	for _, tc := range []struct {
		name              string
		desc              Descriptor
		registry, wearing bool
	}{
		{"github", GitHub, true, true},
		{"forgejo", Forgejo, true, true},
		{"local", Local, false, false},
		{"jira", Jira, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.desc.LabelRegistry; got != tc.registry {
				t.Errorf("%s.LabelRegistry = %v, want %v", tc.name, got, tc.registry)
			}
			if got := tc.desc.IssuesWearLabels; got != tc.wearing {
				t.Errorf("%s.IssuesWearLabels = %v, want %v", tc.name, got, tc.wearing)
			}
		})
	}
	// A registered label the tracker's issues cannot wear means nothing, so no
	// row may set LabelRegistry without IssuesWearLabels.
	for _, d := range Registry {
		if d.LabelRegistry && !d.IssuesWearLabels {
			t.Errorf("%s sets LabelRegistry without IssuesWearLabels", d.Name)
		}
	}
}

func TestClosesRef(t *testing.T) {
	closing := map[[2]string]bool{
		{"github", "github"}:   true,
		{"forgejo", "forgejo"}: true,
	}
	rows := append([]Descriptor{{}}, Registry...)
	for _, forge := range rows {
		for _, tracker := range rows {
			want := closing[[2]string{forge.Name, tracker.Name}]
			if got := ClosesRef(forge, tracker); got != want {
				t.Errorf("ClosesRef(forge %q, tracker %q) = %v, want %v", forge.Name, tracker.Name, got, want)
			}
		}
	}
}

// A third-party Connector's forge may not parse `Closes #N`, and the Box's
// PR_BODY_CLOSES gate cannot see its row, so host and Box agree on false.
func TestClosesRefThirdPartyIsFalse(t *testing.T) {
	acme := ThirdParty("acme", "Acme", true, true)
	if ClosesRef(acme, acme) {
		t.Error("ClosesRef(third-party forge, same third-party tracker) = true, want false")
	}
}

func TestTrackerAxisAndForgeBackendSignals(t *testing.T) {
	cases := []struct {
		name               string
		read, write, filer string
		forge              string
	}{
		{"github", "GITHUB", "GITHUB", "GH", "GH"},
		{"local", "LOCAL", "", "GH", "GH"},
		{"forgejo", "FORGEJO", "FORGEJO", "FORGEJO", "FORGEJO"},
		{"jira", "JIRA", "GITHUB", "GH", "GH"},
		// Only an empty name means github; a name no first-party row owns is a
		// third-party row, whose signal core derives from the name (ADR 0073).
		{"", "GITHUB", "GITHUB", "GH", "GH"},
		{"not-a-real-backend", "NOT_A_REAL_BACKEND", "NOT_A_REAL_BACKEND", "NOT_A_REAL_BACKEND", "NOT_A_REAL_BACKEND"},
		{"acme-hub", "ACME_HUB", "ACME_HUB", "ACME_HUB", "ACME_HUB"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			read, write, filer := TrackerAxisSignals(tc.name)
			if read != tc.read || write != tc.write || filer != tc.filer {
				t.Errorf("TrackerAxisSignals(%q) = (%q,%q,%q), want (%q,%q,%q)", tc.name, read, write, filer, tc.read, tc.write, tc.filer)
			}
			if got := ForgeBackendSignal(tc.name); got != tc.forge {
				t.Errorf("ForgeBackendSignal(%q) = %q, want %q", tc.name, got, tc.forge)
			}
		})
	}
}

func TestThirdPartySignal(t *testing.T) {
	for name, want := range map[string]string{
		"my-thing": "MY_THING",
		"acme":     "ACME",
		"a-b-c":    "A_B_C",
	} {
		if got := ThirdPartySignal(name); got != want {
			t.Errorf("ThirdPartySignal(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestQuickstartBlocks pins the shipped rows' quickstart declarations; every
// block must name the tracker axis, since quickstart's answer is the tracker.
func TestQuickstartBlocks(t *testing.T) {
	want := map[string]QuickstartBlock{
		"github":  {Hosts: []string{"github.com"}, Axes: []string{"tracker", "forge"}},
		"forgejo": {Hosts: []string{"codeberg.org"}, Axes: []string{"tracker", "forge"}},
	}
	for _, d := range Registry {
		w, ok := want[d.Name]
		if !ok {
			if d.Quickstart != nil {
				t.Errorf("%s carries an unexpected quickstart block %+v", d.Name, *d.Quickstart)
			}
			continue
		}
		if d.Quickstart == nil || !reflect.DeepEqual(*d.Quickstart, w) {
			t.Errorf("%s quickstart = %+v, want %+v", d.Name, d.Quickstart, w)
		}
	}
}

// TestRouteKindsAreDeclaredPerRow pins ADR 0075 decision 1: every tracker row
// declares label, jira declares component too, and a non-tracker row declares
// none, since a tracker that ignored the route would quietly list the whole
// Tracker scope.
func TestRouteKindsAreDeclaredPerRow(t *testing.T) {
	declared := map[string][]string{
		"github":  {"label"},
		"local":   {"label"},
		"jira":    {"label", "component"},
		"forgejo": {"label"},
	}
	for _, d := range Registry {
		if !reflect.DeepEqual(d.RouteKinds, declared[d.Name]) {
			t.Errorf("%s.RouteKinds = %v, want %v", d.Name, d.RouteKinds, declared[d.Name])
		}
	}
}

// TestEveryTrackerRowDeclaresLabelRoute fails for any future tracker row the
// per-name table above does not list: ADR 0075 makes label universal, and a
// tracker that ignored a label route would list the whole Tracker scope.
func TestEveryTrackerRowDeclaresLabelRoute(t *testing.T) {
	for _, d := range Registry {
		if d.ValidAsTracker && !slices.Contains(d.RouteKinds, "label") {
			t.Errorf("tracker row %s does not declare the label route kind (RouteKinds = %v)", d.Name, d.RouteKinds)
		}
	}
}

// TestRelaysBundle pins the single "this Box hands its branch back as an
// outbox bundle" decision: a host-mediated remote or a relay-capable forge.
func TestRelaysBundle(t *testing.T) {
	for _, d := range []Descriptor{Local, GitHub, Forgejo, Git} {
		if !RelaysBundle(d) {
			t.Errorf("RelaysBundle(%s) = false, want true", d.Name)
		}
	}
	if RelaysBundle(Descriptor{}) {
		t.Error("RelaysBundle of a relay-incapable forge = true, want false")
	}
}

// TestThirdPartyTracker pins the Go mirror of lib/connector-names.nix's
// thirdPartyTrackerRow: the one descriptor every registered tracker Connector
// shares, its axes the derived signal.
func TestThirdPartyTracker(t *testing.T) {
	d := ThirdPartyTracker("my-thing", "My Thing")
	want := Descriptor{
		Name: "my-thing", DisplayName: "My Thing",
		ValidAsTracker: true, ConnectorOnly: true, InBoxUnwritableTracker: true, HostPostingCapable: true,
		TrackerAxisRead: "MY_THING", TrackerAxisWrite: "MY_THING", TrackerAxisFiler: "MY_THING",
	}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("ThirdPartyTracker = %+v, want %+v", d, want)
	}
	r, w, f := TrackerAxisSignals("my-thing")
	if r != d.TrackerAxisRead || w != d.TrackerAxisWrite || f != d.TrackerAxisFiler {
		t.Errorf("TrackerAxisSignals = %q %q %q, want the descriptor's %+v", r, w, f, d)
	}
}

// Doctor's rename remedy names REPO_SLUG only for a tracker the slug scopes.
func TestTrackerScopeKnob(t *testing.T) {
	for name, want := range map[string]string{"github": "", "forgejo": "", "local": "", "jira": "jiraProjectKey"} {
		d, ok := ByName(name)
		if !ok {
			t.Fatalf("ByName(%q) not found", name)
		}
		if d.TrackerScopeKnob != want {
			t.Errorf("%s.TrackerScopeKnob = %q, want %q", name, d.TrackerScopeKnob, want)
		}
	}
}

// TestThirdPartyForge pins the Go mirror of lib/connector-names.nix's
// thirdPartyForgeRow, and ThirdParty's merge of the two axes.
func TestThirdPartyForge(t *testing.T) {
	d := ThirdPartyForge("my-thing", "My Thing")
	want := Descriptor{
		Name: "my-thing", DisplayName: "My Thing",
		ValidAsCodeForge: true, ConnectorOnly: true, RelayCapable: true, OutboxRelayCapable: true,
		ForgeBackend: "MY_THING",
	}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("ThirdPartyForge = %+v, want %+v", d, want)
	}
}

func TestThirdParty(t *testing.T) {
	both := Descriptor{
		Name: "my-thing", DisplayName: "My Thing",
		ValidAsTracker: true, ValidAsCodeForge: true, ConnectorOnly: true,
		InBoxUnwritableTracker: true, HostPostingCapable: true,
		RelayCapable: true, OutboxRelayCapable: true,
		TrackerAxisRead: "MY_THING", TrackerAxisWrite: "MY_THING", TrackerAxisFiler: "MY_THING",
		ForgeBackend: "MY_THING",
	}
	for _, tc := range []struct {
		name           string
		tracker, forge bool
		want           Descriptor
	}{
		{"tracker only", true, false, ThirdPartyTracker("my-thing", "My Thing")},
		{"forge only", false, true, ThirdPartyForge("my-thing", "My Thing")},
		{"both", true, true, both},
		{"neither", false, false, Descriptor{Name: "my-thing", DisplayName: "My Thing", ConnectorOnly: true}},
	} {
		if got := ThirdParty("my-thing", "My Thing", tc.tracker, tc.forge); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ThirdParty = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// ThirdParty merges the two axis descriptors field by field; a Descriptor field
// ThirdPartyForge sets but the merge forgets would vanish for a both-axes row.
func TestThirdPartyCarriesEveryForgeField(t *testing.T) {
	bare := Descriptor{Name: "x", DisplayName: "X", ConnectorOnly: true}
	forge, both := reflect.ValueOf(ThirdPartyForge("x", "X")), reflect.ValueOf(ThirdParty("x", "X", true, true))
	base := reflect.ValueOf(bare)
	typ := forge.Type()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if reflect.DeepEqual(forge.Field(i).Interface(), base.Field(i).Interface()) {
			continue
		}
		if !reflect.DeepEqual(both.Field(i).Interface(), forge.Field(i).Interface()) {
			t.Errorf("ThirdParty(tracker, forge) drops Descriptor.%s that ThirdPartyForge sets", f.Name)
		}
	}
}

// TestRecoverableState pins that only local holds Recoverable as an issue
// state of its own; elsewhere it is not a real label (issue #8010).
func TestRecoverableState(t *testing.T) {
	for _, d := range Registry {
		if got, want := d.RecoverableState, d.Name == "local"; got != want {
			t.Errorf("%s.RecoverableState = %v, want %v", d.Name, got, want)
		}
	}
}
