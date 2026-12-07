package registrydiscover

import (
	"reflect"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/testutil"
)

// TestExtract_NoConfigFilesYieldsEmptyResults verifies that a directory with
// none of the recognized config files yields empty Declaration and Note slices,
// not an error.
func TestExtract_NoConfigFilesYieldsEmptyResults(t *testing.T) {
	dir := t.TempDir()

	declared, notes, err := Extract(dir, syntheticRows)
	if err != nil {
		t.Fatalf("Extract: unexpected error: %v", err)
	}
	if len(declared) != 0 {
		t.Errorf("declared = %+v, want none", declared)
	}
	if len(notes) != 0 {
		t.Errorf("notes = %+v, want none", notes)
	}
}

// A file naming one literal and one unreadable registry URL routes the literal
// one and still reports the other, so discovery never guesses at it.
func TestExtract_UnreadableBesideRoutedReturnsBothDeclarationAndNote(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, cfgPath, "main = https://registry.example.com/\nother = $mirrorUrl\n")

	declared, notes, err := Extract(dir, syntheticRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(declared) != 1 || declared[0].Host != "registry.example.com" || declared[0].Unreadable != "" {
		t.Errorf("declared = %+v, want only the literal registry.example.com row", declared)
	}
	want := []ecosystem.Note{{ConfigPath: cfgPath, Ecosystem: synthetic.Strategy.Name, Unreadable: []string{"$mirrorUrl"}}}
	if !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %+v, want %+v", notes, want)
	}
}

// A file whose only registry URL is unreadable named registries, none usable.
func TestExtract_OnlyUnreadableIsSkippedNote(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, cfgPath, "main = $url\n")

	declared, notes, err := Extract(dir, syntheticRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(declared) != 0 {
		t.Errorf("declared = %+v, want none", declared)
	}
	want := []ecosystem.Note{{ConfigPath: cfgPath, Ecosystem: synthetic.Strategy.Name, Skipped: true, Unreadable: []string{"$url"}}}
	if !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %+v, want %+v", notes, want)
	}
}
