package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
)

// demandSecurityContext is a Security-kind readContext over a fresh local
// Ledger, reading alerts from fc.
func demandSecurityContext(t *testing.T, fc *forge.Fake, sources string) readContext {
	t.Helper()
	c := securityLaunchContext(t, ledgertest.NewRepo(t), sources).config
	return readContext{config: c, issueTracker: fc, codeForge: fc, capabilities: fakeCapabilities(fc)}
}

// demandSecurityRecord answers demand over two ready work issues, one ready
// research issue and the Security section read from rc, returning the code and
// stdout.
func demandSecurityRecord(t *testing.T, rc readContext) (int, string) {
	t.Helper()
	sources, err := loadSecuritySources(rc.config)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := securityDemandPolicy(rc.config, sources)
	if err != nil {
		t.Fatal(err)
	}
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
	work.SetIssue(forge.Issue{Number: "2", Labels: []string{"ready-for-agent"}})
	research.SetIssue(forge.Issue{Number: "3", Labels: []string{"agent-research"}})
	var stdout, stderr bytes.Buffer
	row, _ := backendkit.ByName(rc.config.CodeForge)
	section := func() ([]demandUnit, error) { return securityDemand(rc, policy, row) }
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), t.TempDir(), false, section, noSandboxFailure, &stdout, &stderr)
	return code, stdout.String()
}

// A code alert needs a decision at once; a dependency alert waits out its grace
// period. Each enabled source is listed once, in SECURITY_SOURCES order, and
// the not-due one carries the instant a `security` run would report.
func TestDemandReport_SecurityListsEachSourceOnce(t *testing.T) {
	// Ten minutes of grace left, inside the hour a poll would wait, so the
	// instant is the grace end rather than a moving "now plus an hour".
	created := time.Now().Add(-24*time.Hour + 10*time.Minute).Truncate(time.Second)
	fc := forge.NewFake()
	fc.SetSecurityAlerts(
		forge.SecurityAlert{
			ID: "1", Kind: forge.AlertKindDependency, Severity: "high", CreatedAt: created,
			URL:        "https://forge.test/o/r/security/dependabot/1",
			Dependency: &forge.AlertDependency{Ecosystem: "widget", Package: "left-pad", ManifestPath: "web/package.json", VulnerableRange: "< 1.2.3", PatchedVersion: "1.2.3", AdvisoryID: "GHSA-cfgh-2345-mpqr"},
		},
		forge.SecurityAlert{
			ID: "2", Kind: forge.AlertKindCode, Severity: "high", CreatedAt: time.Now().Add(-time.Minute),
			URL:  "https://forge.test/o/r/security/code-scanning/2",
			Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "query built from user input"},
		},
	)

	code, stdout := demandSecurityRecord(t, demandSecurityContext(t, fc, "dependency code"))

	if code != int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d, want %d; stdout = %q", code, exitcode.DemandAnswered, stdout)
	}
	want := `"security":[{"name":"dependency","due":false,"next_due":"` + created.Add(24*time.Hour).UTC().Format(time.RFC3339Nano) + `"},{"name":"code","due":true}]},"error":null}` + "\n"
	if !strings.HasSuffix(stdout, want) {
		t.Errorf("stdout = %q, want the suffix %q", stdout, want)
	}
}

// A source whose alerts cannot be read is listed unreadable with the reason,
// never guessed due or not due, and never fails the record: the counts and the
// exit code are those of an answer with every source readable. A source beside
// it that can be read is still judged.
func TestDemandReport_SecurityUnreadableSourceIsAnEntry(t *testing.T) {
	cases := []struct {
		name         string
		prepare      func(*forge.Fake, *readContext)
		want         string
		codeReadable bool
	}{
		{"read error", func(fc *forge.Fake, _ *readContext) {
			fc.SetSecurityAlertsErrorFor(forge.AlertKindDependency, errors.New("502 bad gateway"))
		}, `{"name":"dependency","due":false,"unreadable":true,"reason":"read security alerts: 502 bad gateway"}`, true},
		{"permission refused", func(fc *forge.Fake, _ *readContext) {
			fc.SetSecurityAlertsRefusalFor(forge.AlertKindDependency, connectorhost.PermissionDenied, "grant the alerts permission")
		}, `{"name":"dependency","due":false,"unreadable":true,"reason":"the forge refused to read the Security source's alerts for lack of permission: `, true},
		{"no security-alert reader", func(_ *forge.Fake, rc *readContext) {
			rc.capabilities.SecurityAlertReader = nil
		}, `{"name":"dependency","due":false,"unreadable":true,"reason":"the forge serves no security-alert read, so Security source \"dependency\" cannot be read"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := forge.NewFake()
			fc.SetSecurityAlerts(forge.SecurityAlert{
				ID: "2", Kind: forge.AlertKindCode, Severity: "high", CreatedAt: time.Now().Add(-time.Minute),
				URL:  "https://forge.test/o/r/security/code-scanning/2",
				Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "m"},
			})
			rc := demandSecurityContext(t, fc, "dependency code")
			tc.prepare(fc, &rc)

			code, stdout := demandSecurityRecord(t, rc)

			if code != int(exitcode.DemandAnswered) {
				t.Fatalf("code = %d, want %d; stdout = %q", code, exitcode.DemandAnswered, stdout)
			}
			rec := decodeOneRecord(t, stdout)
			if rec.Error != nil || rec.Kinds == nil {
				t.Fatalf("record = %+v, want an answer", rec)
			}
			if !strings.Contains(stdout, `"security":[`+tc.want) {
				t.Errorf("stdout = %q, want the first entry %q", stdout, tc.want)
			}
			if tc.codeReadable && !strings.Contains(stdout, `{"name":"code","due":true}`) {
				t.Errorf("stdout = %q, want the readable code source still due", stdout)
			}
			if !strings.Contains(stdout, `"work":{"ready":2,`) || !strings.Contains(stdout, `"research":{"ready":1,`) || !strings.Contains(stdout, `"recover":{"ready":0}`) {
				t.Errorf("stdout = %q, want the work, research and recover counts unchanged", stdout)
			}
		})
	}
}

// A forge that reports alerts as not enabled has nothing to judge, which is
// not the same as a source that cannot be read.
func TestDemandReport_SecurityNotEnabledIsNotDue(t *testing.T) {
	fc := forge.NewFake()
	fc.SetSecurityAlertsRefusal(connectorhost.NotEnabled)

	code, stdout := demandSecurityRecord(t, demandSecurityContext(t, fc, "dependency"))

	if code != int(exitcode.DemandAnswered) || !strings.Contains(stdout, `"security":[{"name":"dependency","due":false`) || strings.Contains(stdout, "unreadable") {
		t.Errorf("code = %d, stdout = %q, want a plain not-due entry", code, stdout)
	}
}

// demand reads the Ledger without writing it, so two answers agree and the
// second finds nothing claimed.
func TestDemandReport_SecurityDueAnswerClaimsNothing(t *testing.T) {
	fc := forge.NewFake()
	fc.SetSecurityAlerts(forge.SecurityAlert{
		ID: "2", Kind: forge.AlertKindCode, Severity: "high", CreatedAt: time.Now().Add(-time.Minute),
		URL:  "https://forge.test/o/r/security/code-scanning/2",
		Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "m"},
	})
	rc := demandSecurityContext(t, fc, "code")
	repo := rc.config.RowKnobs["CODE_FORGE_ACCUMULATION_REPO_DIR"]

	_, first := demandSecurityRecord(t, rc)
	_, second := demandSecurityRecord(t, rc)

	if first != second || !strings.Contains(first, `"security":[{"name":"code","due":true}]`) {
		t.Errorf("answers = %q, %q, want the same due entry twice", first, second)
	}
	if refs := strings.TrimSpace(mustGitOutput(t, repo, "for-each-ref", "refs/spindrift/")); refs != "" {
		t.Errorf("ledger refs = %q, want none written", refs)
	}
}

// No SECURITY_SOURCES means no Ledger and no read: the section is [] and the
// context is never built, so it cannot add a failure.
func TestLoadSecuritySources_EmptyIsNone(t *testing.T) {
	c := securityLaunchContext(t, t.TempDir(), "").config
	got, err := loadSecuritySources(c)
	if err != nil || len(got) != 0 {
		t.Errorf("loadSecuritySources = %v, %v, want none", got, err)
	}
	c.SecuritySources = "bogus"
	if _, err := loadSecuritySources(c); err == nil {
		t.Error("loadSecuritySources(bogus) = nil error, want a config error")
	}
}

// demandVerb runs cmdDemand as main wires it, in a scratch directory, over the
// fully-local env plus knobs, returning code and stdout.
func demandVerb(t *testing.T, knobs map[string]string) (int, string) {
	t.Helper()
	setFullyLocalEnv(t)
	setArtifact(t, "RUNTIME", "echo")
	for name, value := range knobs {
		setKnob(t, name, value)
	}
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	code := cmdDemand(connectorRuntime(t), dispatchkind.Work, dispatchkind.Research, dispatchkind.Security, nil, &stdout, &stderr)
	return code, stdout.String()
}

// A Security knob that cannot be honored is the operator's to fix: the record
// fails with the config class before any read.
func TestCmdDemand_SecurityConfigProblemsClassifyAsConfig(t *testing.T) {
	cases := []struct {
		name    string
		knobs   map[string]string
		wantMsg string
	}{
		{"unknown source", map[string]string{"SECURITY_SOURCES": "bogus"}, "bogus"},
		{"unparseable claim timeout", map[string]string{"SECURITY_SOURCES": "code", "BUTLER_CLAIM_TIMEOUT": "soon"}, "soon"},
		{"unparseable awake window", map[string]string{"SECURITY_SOURCES": "code", "DAEMON_AWAKE_WINDOW": "whenever"}, "whenever"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.knobs["CODE_FORGE_ACCUMULATION_REPO_DIR"] = ledgertest.NewRepo(t)
			code, stdout := demandVerb(t, tc.knobs)

			if code != int(exitcode.DemandConfigInvalid) {
				t.Errorf("code = %d, want %d; stdout = %q", code, exitcode.DemandConfigInvalid, stdout)
			}
			if rec := decodeOneRecord(t, stdout); rec.Error == nil || rec.Error.Class != "config" || !strings.Contains(rec.Error.Message, tc.wantMsg) {
				t.Errorf("record = %+v, want a config error naming %q", rec.Error, tc.wantMsg)
			}
		})
	}
}

// A CODE_FORGE with no Ledger site cannot host the Security Ledger; that is a
// config error naming the forges that can.
func TestCmdDemand_RefusesACodeForgeWithoutALedger(t *testing.T) {
	t.Cleanup(backendkit.ReplaceRegistryForTest(withoutLedger("local")))

	code, stdout := demandVerb(t, map[string]string{"SECURITY_SOURCES": "code"})

	if code != int(exitcode.DemandConfigInvalid) {
		t.Fatalf("code = %d, want %d; stdout = %q", code, exitcode.DemandConfigInvalid, stdout)
	}
	if rec := decodeOneRecord(t, stdout); rec.Error == nil || rec.Error.Class != "config" || !strings.Contains(rec.Error.Message, "cannot host a") {
		t.Errorf("record = %+v, want a config error refusing the Ledger", rec.Error)
	}
}

// withoutLedger is the registry with the named row's Ledger site removed.
func withoutLedger(name string) []backendkit.Strategy {
	var rows []backendkit.Strategy
	for _, s := range backendkit.Strategies() {
		if s.Name == name {
			s.NewLedger = nil
		}
		rows = append(rows, s)
	}
	return rows
}
