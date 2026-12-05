package main

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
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
	checks := registryRouteDeclaredChecks(routes)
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
	if got := registryRouteDeclaredChecks(routes); len(got) != 0 {
		t.Errorf("registryRouteDeclaredChecks() returned %d rows, want 0", len(got))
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
