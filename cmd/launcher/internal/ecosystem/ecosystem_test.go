package ecosystem

import (
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/registrymanifest"
)

// Strategy order is the export-file order, so the stub's export-less Strategy must be
// skipped without disturbing the rest.
func TestEnvExportRows_FollowsInputOrder(t *testing.T) {
	renderer := func(int, string, func(string) string, []registrymanifest.Route) ([]EnvExport, []string) {
		return nil, nil
	}
	rows := []Strategy{
		{Name: "first", EnvExports: renderer},
		{Name: "no-exports"},
		{Name: "second", EnvExports: renderer},
		{Name: "third", EnvExports: renderer},
	}

	var got []string
	for _, row := range EnvExportRows(rows) {
		got = append(got, row.Name)
	}

	want := []string{"first", "second", "third"}
	if len(got) != len(want) {
		t.Fatalf("EnvExportRows() = %v, want %v", got, want)
	}
	for i, name := range want {
		if got[i] != name {
			t.Errorf("row %d = %q, want %q (full order %v)", i, got[i], name, got)
		}
	}
}

func TestHomeConfigRows_KeepsHomeConfigRowsInInputOrder(t *testing.T) {
	rows := []Strategy{
		{Name: "b", HomeConfig: &HomeConfig{}},
		{Name: "none"},
		{Name: "a", HomeConfig: &HomeConfig{}},
	}

	var got []string
	for _, row := range HomeConfigRows(rows) {
		got = append(got, row.Name)
	}

	if len(got) != 2 || got[0] != "b" || got[1] != "a" {
		t.Errorf("HomeConfigRows() = %v, want [b a]", got)
	}
}

func TestNestedConfigPaths(t *testing.T) {
	t.Parallel()
	nested := Strategy{
		DiscoveryConfigPaths: []string{"nuget.config", "NuGet.config", "NuGet.Config"},
		NestedConfigs:        true,
	}
	candidates := []string{
		"nuget.config",           // root: the root probe owns it
		"src/NuGet.Config",       // later spelling loses to the earlier one beside it
		"src/nuget.config",       // first spelling wins in src
		"src/app/NuGet.Config",   // only spelling in its dir
		"src/app/Program.cs",     // unrelated basename
		"docs/NUGET.CONFIG",      // case variant not listed
		"docs/nuget.config.bak",  // not an exact basename
		"tools/NuGet.config",     // sorted after src
		"tools/NuGet.config",     // repeat
		"nuget.config/other.txt", // a directory named like a spelling is not a file match
		"a/nuget.config/NuGet.Config",
	}
	want := []string{"a/nuget.config/NuGet.Config", "src/app/NuGet.Config", "src/nuget.config", "tools/NuGet.config"}
	if got := nested.NestedConfigPaths(candidates); !slices.Equal(got, want) {
		t.Errorf("NestedConfigPaths = %q, want %q", got, want)
	}

	rootOnly := nested
	rootOnly.NestedConfigs = false
	if got := rootOnly.NestedConfigPaths(candidates); got != nil {
		t.Errorf("NestedConfigPaths without NestedConfigs = %q, want nil", got)
	}
}

func TestNestedConfigPaths_EveryConfigPathKeepsEverySpelling(t *testing.T) {
	t.Parallel()
	every := Strategy{
		DiscoveryConfigPaths: []string{"settings.gradle", "build.gradle"},
		NestedConfigs:        true,
		EveryConfigPath:      true,
	}
	candidates := []string{
		"build.gradle", // root: the root probe owns it
		"app/build.gradle",
		"app/settings.gradle",
		"app/build.gradle.kts", // not a listed spelling
		"lib/build.gradle",
	}
	want := []string{"app/build.gradle", "app/settings.gradle", "lib/build.gradle"}
	if got := every.NestedConfigPaths(candidates); !slices.Equal(got, want) {
		t.Errorf("NestedConfigPaths = %q, want %q", got, want)
	}
}

func TestConfigLocations_EveryConfigPathJoinsWithAnd(t *testing.T) {
	t.Parallel()
	parser := func(string) ([]Declaration, bool, error) { return nil, false, nil }
	row := Strategy{Name: "e", DiscoveryConfigPaths: []string{"a.cfg", "b.cfg"}, EveryConfigPath: true, ConfigParser: parser}
	if got, want := ConfigLocations([]Strategy{row}), "(all of `a.cfg` and `b.cfg`) at the repo root"; got != want {
		t.Errorf("ConfigLocations = %q, want %q", got, want)
	}
}

func TestConfigLocations(t *testing.T) {
	t.Parallel()
	parser := func(string) ([]Declaration, bool, error) { return nil, false, nil }
	rooted := Strategy{Name: "r", DiscoveryConfigPaths: []string{"a.cfg", "b.cfg"}, ConfigParser: parser}
	nested := Strategy{Name: "n", DiscoveryConfigPaths: []string{"N.cfg"}, NestedConfigs: true, ConfigParser: parser}
	for name, tc := range map[string]struct {
		rows []Strategy
		want string
	}{
		"root only":   {[]Strategy{rooted}, "`a.cfg` or `b.cfg` at the repo root"},
		"nested only": {[]Strategy{nested}, "`N.cfg` in any directory"},
		"both":        {[]Strategy{rooted, nested}, "`a.cfg` or `b.cfg` at the repo root; `N.cfg` in any directory"},
		"no parser":   {[]Strategy{{Name: "p", DiscoveryConfigPaths: []string{"a.cfg"}}}, ""},
		"none":        {nil, ""},
	} {
		if got := ConfigLocations(tc.rows); got != tc.want {
			t.Errorf("%s: ConfigLocations = %q, want %q", name, got, tc.want)
		}
	}
}

// An all-of group beside an any-of group in one reach must not read as one
// list, or the neighbour's spellings look like members of the all-of set.
func TestConfigLocations_EveryConfigPathGroupIsSetApartFromNeighbours(t *testing.T) {
	t.Parallel()
	parser := func(string) ([]Declaration, bool, error) { return nil, false, nil }
	every := Strategy{Name: "e", DiscoveryConfigPaths: []string{"a.cfg", "b.cfg"}, EveryConfigPath: true, NestedConfigs: true, ConfigParser: parser}
	other := Strategy{Name: "n", DiscoveryConfigPaths: []string{"c.cfg", "C.cfg"}, NestedConfigs: true, ConfigParser: parser}
	if got, want := ConfigLocations([]Strategy{every, other}), "(all of `a.cfg` and `b.cfg`), `c.cfg` or `C.cfg` in any directory"; got != want {
		t.Errorf("ConfigLocations = %q, want %q", got, want)
	}
}
