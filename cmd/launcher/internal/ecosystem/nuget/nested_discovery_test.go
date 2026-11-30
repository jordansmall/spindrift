package nuget_test

import (
	"reflect"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/nuget"
	"spindrift.dev/launcher/internal/registrydiscover"
	"spindrift.dev/launcher/internal/registrypathset"
)

// Issue #7682: a solution in a subdirectory with its nuget.config beside it,
// nothing at the repo root, still declares its registry.
func TestNestedConfig_ExtractReadsSolutionConfig(t *testing.T) {
	dir := emptyRepo(t)
	writeFile(t, dir, "src/Acme.Widgets/Acme.Widgets.sln", "")
	// Discovery reads git-tracked files only; tracking needs no commit.
	writeFile(t, dir, solutionConfig, nestedNuGetConfig)
	gitIn(t, dir, "add", solutionConfig)

	decls, notes, err := registrydiscover.Extract(dir, []ecosystem.Strategy{nuget.Strategy})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(notes) != 0 || len(decls) != 1 {
		t.Fatalf("Extract = %+v, %+v, want one declaration and no notes", decls, notes)
	}
	d := decls[0]
	if d.Host != "artifactory.example.test" || d.ConfigPath != solutionConfig || d.Ecosystem != nuget.Strategy.Name {
		t.Errorf("declaration = %+v, want artifactory.example.test from %s", d, solutionConfig)
	}
	if want := "https://artifactory.example.test/artifactory/api/nuget/v3/nuget"; d.UpstreamBaseURL != want {
		t.Errorf("UpstreamBaseURL = %q, want %q", d.UpstreamBaseURL, want)
	}
}

func TestNestedConfig_DeriveFromGitRefReadsSolutionConfig(t *testing.T) {
	dir := emptyRepo(t)
	commitFile(t, dir, solutionConfig, nestedNuGetConfig)

	got, err := registrypathset.DeriveFromGitRef(dir, "HEAD", []ecosystem.Strategy{nuget.Strategy})
	if err != nil {
		t.Fatalf("DeriveFromGitRef: unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].Host != "artifactory.example.test" {
		t.Fatalf("DeriveFromGitRef = %+v, want one host artifactory.example.test", got)
	}
	var paths []string
	for _, s := range got[0].Subtrees {
		paths = append(paths, s.Path)
	}
	if !reflect.DeepEqual(paths, []string{"/artifactory/api/nuget/v3/nuget"}) {
		t.Errorf("subtree paths = %v, want [/artifactory/api/nuget/v3/nuget]", paths)
	}
}
