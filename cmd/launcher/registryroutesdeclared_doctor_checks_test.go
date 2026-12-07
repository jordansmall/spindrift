package main

import (
	"errors"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registrypathset"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/testutil"
)

const declaredDoctorRoutes = `binding = "intercept"

[[routes]]
match-host = "artifactory.example.com"
credential = { env = "SPINDRIFT_TEST_DECLARED_A" }
path-set = "declared"
allow = ["/artifactory/api/foo", "/artifactory/api/bar"]

[[routes]]
match-host = "plain.example.com"
credential = { env = "SPINDRIFT_TEST_DECLARED_B" }

[[routes]]
match-host = "other.example.com"
credential = { env = "SPINDRIFT_TEST_DECLARED_C" }
path-set = "declared"
allow = ["/other"]
`

func TestRegistryRouteDeclaredChecks_OneAdvisoryRowPerDeclaredRoute(t *testing.T) {
	routes := mustLoadRoutes(t, writeRoutesFile(t, declaredDoctorRoutes), driftRows)
	checks := registryRouteDeclaredChecks(routes, nil)
	if len(checks) != 2 {
		t.Fatalf("registryRouteDeclaredChecks() returned %d rows, want 2", len(checks))
	}
	for i, want := range []struct{ host, prefixes string }{
		{"artifactory.example.com", "/artifactory/api/foo, /artifactory/api/bar"},
		{"other.example.com", "/other"},
	} {
		ch := checks[i]
		if ch.Tier != doctor.Advisory {
			t.Errorf("row %d Tier = %v, want Advisory", i, ch.Tier)
		}
		if !strings.Contains(ch.Name, want.host) {
			t.Errorf("row %d Name %q must name host %q", i, ch.Name, want.host)
		}
		_, err := ch.Probe()
		if err == nil {
			t.Fatalf("row %d Probe() succeeded, want a drift warning", i)
		}
		for _, s := range []string{want.host, want.prefixes, "not checked for drift"} {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("row %d warning %q must contain %q", i, err.Error(), s)
			}
		}
	}
}

func TestRegistryRouteDeclaredChecks_NoRowWithoutDeclaredRoute(t *testing.T) {
	routes := mustLoadRoutes(t, writeRoutesFile(t, `
[[routes]]
match-host = "plain.example.com"
credential = { env = "SPINDRIFT_TEST_DECLARED_B" }
`), driftRows)
	if got := registryRouteDeclaredChecks(routes, nil); len(got) != 0 {
		t.Errorf("registryRouteDeclaredChecks() returned %d rows, want 0", len(got))
	}
}

func derivedDeclaredHost(subtrees ...registryvocab.Subtree) func() ([]registrypathset.HostPathSet, error) {
	return func() ([]registrypathset.HostPathSet, error) {
		return []registrypathset.HostPathSet{{Host: "crates.example.com", Subtrees: subtrees}}, nil
	}
}

const pinnedDoctorRoutes = `binding = "intercept"

[[routes]]
match-host = "crates.example.com"
credential = { env = "SPINDRIFT_TEST_DECLARED_A" }
path-set = "declared"
allow = ["/index"]
`

func TestRegistryRouteDeclaredChecks_DerivedHostListsLeftOutSubtrees(t *testing.T) {
	routes := mustLoadRoutes(t, writeRoutesFile(t, pinnedDoctorRoutes), driftRows)
	checks := registryRouteDeclaredChecks(routes, derivedDeclaredHost(
		registryvocab.Subtree{Ecosystem: "alpha", Path: "/index"},
		registryvocab.Subtree{Ecosystem: "alpha", Path: "/api/v1/crates"},
		registryvocab.Subtree{Ecosystem: "beta", Path: "/api/v1/crates"},
	))
	if len(checks) != 1 {
		t.Fatalf("returned %d rows, want 1", len(checks))
	}
	if checks[0].Tier != doctor.Advisory {
		t.Errorf("Tier = %v, want Advisory", checks[0].Tier)
	}
	_, err := checks[0].Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want a warning")
	}
	for _, s := range []string{"crates.example.com", "Strategy-derived", "alpha, beta", "/index", "leaves out derived subtrees", "/api/v1/crates"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("warning %q must contain %q", err.Error(), s)
		}
	}
	if strings.Count(err.Error(), "/api/v1/crates") != 1 {
		t.Errorf("warning %q must list a left-out subtree once", err.Error())
	}
	if strings.Contains(err.Error(), "no Ecosystem Strategy reads") {
		t.Errorf("warning %q must not claim no Strategy reads the host", err.Error())
	}
}

func TestRegistryRouteDeclaredChecks_DerivedHostLeavingNothingOut(t *testing.T) {
	routes := mustLoadRoutes(t, writeRoutesFile(t, pinnedDoctorRoutes), driftRows)
	checks := registryRouteDeclaredChecks(routes, derivedDeclaredHost(
		registryvocab.Subtree{Ecosystem: "alpha", Path: "/index"},
	))
	_, err := checks[0].Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want a warning")
	}
	if !strings.Contains(err.Error(), "Strategy-derived") || !strings.Contains(err.Error(), "leaves out no derived subtree") {
		t.Errorf("warning %q must say the pin leaves out no derived subtree", err.Error())
	}
}

func TestRegistryRouteDeclaredChecks_PinUnderDerivedSubtreeIsPartialNotLeftOut(t *testing.T) {
	routes := mustLoadRoutes(t, writeRoutesFile(t, strings.Replace(pinnedDoctorRoutes, `"/index"`, `"/index/pinned"`, 1)), driftRows)
	checks := registryRouteDeclaredChecks(routes, derivedDeclaredHost(
		registryvocab.Subtree{Ecosystem: "alpha", Path: "/index"},
	))
	_, err := checks[0].Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want a warning")
	}
	for _, s := range []string{"leaves out no derived subtree", "covers only part of derived subtrees: /index"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("warning %q must contain %q", err.Error(), s)
		}
	}
	if strings.Contains(err.Error(), "leaves out derived subtrees") {
		t.Errorf("warning %q must not report a partly covered subtree as left out", err.Error())
	}
}

func TestRegistryRouteDeclaredChecks_DeriveErrorOrUnderivedHostKeepsPlainMessage(t *testing.T) {
	routes := mustLoadRoutes(t, writeRoutesFile(t, pinnedDoctorRoutes), driftRows)
	for name, derive := range map[string]func() ([]registrypathset.HostPathSet, error){
		"error": func() ([]registrypathset.HostPathSet, error) { return nil, errors.New("boom") },
		"other host": func() ([]registrypathset.HostPathSet, error) {
			return []registrypathset.HostPathSet{{Host: "elsewhere.example.com", Subtrees: []registryvocab.Subtree{{Ecosystem: "alpha", Path: "/index"}}}}, nil
		},
	} {
		checks := registryRouteDeclaredChecks(routes, derive)
		_, err := checks[0].Probe()
		if err == nil || !strings.Contains(err.Error(), "not checked for drift") || strings.Contains(err.Error(), "boom") {
			t.Errorf("%s: warning %v must be the plain message", name, err)
		}
	}
}

func TestDoctorCheckSets_ReportCarriesDeclaredRowsIndependentOfRepo(t *testing.T) {
	withDriftRepoDir(t, "")
	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, declaredDoctorRoutes)
	_, report := doctorCheckSets(c)
	n := 0
	for _, ch := range report {
		if strings.HasPrefix(ch.Name, "registry-route-declared[") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("report carries %d declared-path rows, want 2", n)
	}
}

const pinnedDerivedHostRoutes = `binding = "intercept"

[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_DECLARED_PIN" }
path-set = "declared"
allow = ["/other"]
`

func withDoctorStrategyRows(t *testing.T, rows ...ecosystem.Strategy) {
	t.Helper()
	orig := doctorStrategyRows
	doctorStrategyRows = func() []ecosystem.Strategy { return rows }
	t.Cleanup(func() { doctorStrategyRows = orig })
}

func assertPinLeavesOutIndex(t *testing.T, c config) {
	t.Helper()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, pinnedDerivedHostRoutes)
	_, report := doctorCheckSets(c)
	_, err := checkByName(t, report, "registry-route-declared[registry.example.com]").Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want a warning")
	}
	for _, s := range []string{"Strategy-derived", "synthetic", "leaves out derived subtrees: /index"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("warning %q must contain %q", err.Error(), s)
		}
	}
}

// The wiring reads a real Target-repo checkout through doctorCheckSets: a
// hand-built derive closure would not catch a wrong source or Strategy rows.
func TestDoctorCheckSets_DeclaredRowListsSubtreesLeftOutOfPinnedDerivedHost_Cwd(t *testing.T) {
	withDoctorStrategyRows(t, synthetic.Strategy)
	checkout := mustSeedableCheckout(t)
	testutil.WriteFixture(t, checkout, synthetic.Strategy.InTreeConfigPath, "main = https://registry.example.com/index\n")
	testutil.GitRun(t, checkout, "add", synthetic.Strategy.InTreeConfigPath)
	testutil.GitRun(t, checkout, "commit", "-m", "add registry config")
	withDriftRepoDir(t, checkout)
	withDriftMatchingRemote(t)
	assertPinLeavesOutIndex(t, minimalValidConfig())
}

func TestDoctorCheckSets_DeclaredRowListsSubtreesLeftOutOfPinnedDerivedHost_LocalRef(t *testing.T) {
	withDoctorStrategyRows(t, synthetic.Strategy)
	accumRepo := mustLocalAccumulationRepo(t, synthetic.Strategy.InTreeConfigPath, "main = https://registry.example.com/index\n")
	withDriftRepoDir(t, "")
	assertPinLeavesOutIndex(t, minimalValidLocalConfigForRoutes(accumRepo))
}
