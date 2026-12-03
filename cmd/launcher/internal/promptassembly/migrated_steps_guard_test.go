package promptassembly

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend"
)

// backendGateTokens are the `_`-delimited gate-name tokens that mark a row as
// gated on one backend rather than on a slot's axis signal: every registered
// backend's name, so a new backend's gate is caught, plus the "GH" arm alias.
var backendGateTokens = func() map[string]bool {
	tokens := map[string]bool{"GH": true}
	for _, d := range backend.Registry {
		tokens[strings.ToUpper(d.Name)] = true
	}
	return tokens
}()

// backendGatedRows returns the rows whose gate names a backend and whose var
// has no deprecated row in removedFragmentVars: a migrated step must hang off
// a slot, so only deprecation-window fills may still gate on a backend.
func backendGatedRows(rows []FragmentRow) []FragmentRow {
	var bad []FragmentRow
	for _, r := range rows {
		named := false
		for _, tok := range strings.Split(r.Gate, "_") {
			named = named || backendGateTokens[tok]
		}
		if named && !isDeprecatedFragmentVar(r.Var) {
			bad = append(bad, r)
		}
	}
	return bad
}

func TestBackendGatedRowsFlagsUndeprecatedRow(t *testing.T) {
	withRemovedFragmentVars(t,
		removedFragmentVar{"FIXTURE_CI_GITHUB_STEP", 9002, severityDeprecated, "FIXTURE_CI_STEP"})
	rows := []FragmentRow{
		{Gate: "FIXTURE_CI_GH", Var: "FIXTURE_CI_GITHUB_STEP"},
		{Gate: "FIXTURE_CI_GH", Var: "FIXTURE_CI_NEW_STEP"},
		{Gate: "ISSUE_TRACKER_GITHUB_READONLY_LOG", Var: "BRAND_NEW_STEP"},
		{Gate: "FIXTURE_CI_ANY", Var: "FIXTURE_CI_STEP"},
		{Gate: "", Var: "UNGATED_STEP"},
	}
	got := backendGatedRows(rows)
	if len(got) != 2 || got[0].Var != "FIXTURE_CI_NEW_STEP" || got[1].Var != "BRAND_NEW_STEP" {
		t.Errorf("backendGatedRows = %+v, want the two undeprecated backend-gated rows", got)
	}
}
