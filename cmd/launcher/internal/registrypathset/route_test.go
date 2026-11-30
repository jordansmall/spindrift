package registrypathset

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registryproxy"
)

// The fail-closed error tells the operator where the Target repo's registries
// are read from, so a config in a directory the route can never see is not a
// mystery.
func TestApplyToRoute_NoMatchingHost_NamesWhereConfigsAreRead(t *testing.T) {
	rows := []ecosystem.Strategy{
		synthetic.Spellings("rooted", "a.cfg"),
		synthetic.Nested("nested", "N.cfg", "n.cfg"),
	}
	want := "registries are read from `a.cfg` at the repo root and `N.cfg` or `n.cfg` in any directory"
	route := registryproxy.Route{MatchHost: "host.example.com"}

	_, err := ApplyToRoute(route, nil, rows)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("ApplyToRoute error = %v, want it to contain %q", err, want)
	}

}
