package gradle

import (
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/hostprofile"
)

// publicMavenHosts and the hostprofile rows for the same registries are two
// copies of one fact: this package may not import hostprofile (ADR 0071).
func TestPublicMavenHostsMatchHostProfile(t *testing.T) {
	var want []string
	for _, r := range hostprofile.Rows() {
		switch r.Name {
		case "Maven Central", "Gradle Plugin Portal", "Google Maven":
			want = append(want, r.Hosts...)
		}
	}
	got := slices.Sorted(slices.Values(publicMavenHosts))
	if !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("publicMavenHosts = %v, hostprofile rows hold %v", got, want)
	}
}
