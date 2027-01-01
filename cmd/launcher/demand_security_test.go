package main

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/chore"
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
	section := func() ([]demandUnit, error) { return securityDemand(rc, policy, row, nil, time.Now) }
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

// demandSecurityAsk is one `demand --answer-cache` ask of the Security section
// at now, over the given cache (nil for no flag) and Ledger row.
func demandSecurityAsk(t *testing.T, rc readContext, row backendkit.Strategy, cache *connectorhost.AnswerCache, now time.Time) string {
	t.Helper()
	sources, err := loadSecuritySources(rc.config)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := securityDemandPolicy(rc.config, sources)
	if err != nil {
		t.Fatal(err)
	}
	units, err := securityDemand(rc, policy, row, cache, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, u := range units {
		fmt.Fprintf(&b, "%s due=%t next=%q;", u.Name, u.Due, u.NextDue)
	}
	return b.String()
}

// countingLedgerRow is the Security Ledger row with every Ledger lookup counted.
func countingLedgerRow(t *testing.T, rc readContext) (backendkit.Strategy, *int) {
	t.Helper()
	row, _ := backendkit.ByName(rc.config.CodeForge)
	fetches := 0
	newLedger := row.NewLedger
	row.NewLedger = func(s backendkit.Shared, l backendkit.Lookup) (backendkit.LedgerSite, error) {
		fetches++
		return newLedger(s, l)
	}
	return row, &fetches
}

// dependencyAlertGraceEnding is a dependency alert whose grace period ends at
// end, so a source holding only it is not due until end.
func dependencyAlertGraceEnding(end time.Time) forge.SecurityAlert {
	return forge.SecurityAlert{
		ID: "1", Kind: forge.AlertKindDependency, Severity: "high", CreatedAt: end.Add(-24 * time.Hour),
		URL:        "https://forge.test/o/r/security/dependabot/1",
		Dependency: &forge.AlertDependency{Ecosystem: "widget", Package: "left-pad", ManifestPath: "web/package.json", VulnerableRange: "< 1.2.3", PatchedVersion: "1.2.3", AdvisoryID: "GHSA-cfgh-2345-mpqr"},
	}
}

// dueCodeAlert is a code alert opened a minute before now, so it is due at once.
func dueCodeAlert(now time.Time) forge.SecurityAlert {
	return forge.SecurityAlert{
		ID: "2", Kind: forge.AlertKindCode, Severity: "high", CreatedAt: now.Add(-time.Minute),
		URL:  "https://forge.test/o/r/security/code-scanning/2",
		Code: &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/query.go", Line: 12, Message: "m"},
	}
}

// A second ask before a source's not-due instant replays the instant: no alert
// read and no Ledger lookup, and the same entry.
func TestDemandSecurity_AnswerCacheReplaysANotDueSourceBeforeItsInstant(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fc := forge.NewFake()
	fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10 * time.Minute)))
	crossings := forge.ObserveCrossings(t, fc)
	rc := demandSecurityContext(t, fc, "dependency")
	row, fetches := countingLedgerRow(t, rc)
	cache := connectorhost.ReadAnswerCache(t.TempDir())

	first := demandSecurityAsk(t, rc, row, cache, now)
	reads, ledgers := alertReads(crossings), *fetches
	second := demandSecurityAsk(t, rc, row, cache, now.Add(time.Minute))

	if reads != 1 || ledgers != 1 {
		t.Fatalf("first ask: %d alert reads, %d ledger lookups, want 1 and 1", reads, ledgers)
	}
	if got := alertReads(crossings); got != reads {
		t.Errorf("alert reads = %d after the second ask, want %d (no new read)", got, reads)
	}
	if *fetches != ledgers {
		t.Errorf("ledger lookups = %d after the second ask, want %d (no new fetch)", *fetches, ledgers)
	}
	if second != first || !strings.Contains(first, "due=false") {
		t.Errorf("answers = %q, %q, want the same not-due entry", first, second)
	}
}

// A cached instant belongs to the target it was read for: another repository
// or another Ledger location under the same source knobs is read afresh.
func TestDemandSecurity_AnswerCacheMissesForAnotherTarget(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *config)
	}{
		{"another repository", func(c *config) { c.RepoSlug = "other/repo" }},
		{"another Ledger location knob", func(c *config) {
			c.RowKnobs = maps.Clone(c.RowKnobs)
			c.RowKnobs["FORGEJO_BASE_URL"] = "https://elsewhere.test/o/r"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().Truncate(time.Second)
			fc := forge.NewFake()
			fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10 * time.Minute)))
			crossings := forge.ObserveCrossings(t, fc)
			rc := demandSecurityContext(t, fc, "dependency")
			row, _ := backendkit.ByName(rc.config.CodeForge)
			cache := connectorhost.ReadAnswerCache(t.TempDir())

			demandSecurityAsk(t, rc, row, cache, now)
			before := alertReads(crossings)
			other := rc
			tc.mutate(&other.config)
			demandSecurityAsk(t, other, row, cache, now.Add(time.Minute))

			if got := alertReads(crossings); got != before+1 {
				t.Errorf("alert reads = %d, want %d (the other target is read, not replayed)", got, before+1)
			}
		})
	}
}

// Budget room is shared across every enabled source, so an answer cached while
// a sibling was enabled is not the answer once the sibling is dropped.
func TestDemandSecurity_AnswerCacheMissesWhenASiblingSourceIsDropped(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fc := forge.NewFake()
	fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10 * time.Minute)))
	crossings := forge.ObserveCrossings(t, fc)
	rc := demandSecurityContext(t, fc, "dependency code")
	row, _ := backendkit.ByName(rc.config.CodeForge)
	cache := connectorhost.ReadAnswerCache(t.TempDir())

	demandSecurityAsk(t, rc, row, cache, now)
	before := alertReads(crossings)
	alone := rc
	alone.config.SecuritySources = "dependency"
	demandSecurityAsk(t, alone, row, cache, now.Add(time.Minute))

	if got := alertReads(crossings); got != before+1 {
		t.Errorf("alert reads = %d, want %d (the narrower source list is read, not replayed)", got, before+1)
	}
}

// A backend credential decides whether a read succeeds, not what it says, so
// rotating one, selected or not, still replays the cached instant.
func TestDemandSecurity_AnswerCacheIgnoresBackendTokenKnobs(t *testing.T) {
	for _, b := range backendkit.Strategies() {
		if b.TokenEnvVar == "" {
			continue
		}
		t.Run(b.Name, func(t *testing.T) {
			now := time.Now().Truncate(time.Second)
			fc := forge.NewFake()
			fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10 * time.Minute)))
			crossings := forge.ObserveCrossings(t, fc)
			rc := demandSecurityContext(t, fc, "dependency")
			rc.config.RowKnobs[b.TokenEnvVar] = "old"
			row, _ := backendkit.ByName(rc.config.CodeForge)
			cache := connectorhost.ReadAnswerCache(t.TempDir())

			demandSecurityAsk(t, rc, row, cache, now)
			before := alertReads(crossings)
			rotated := rc
			rotated.config.RowKnobs = maps.Clone(rc.config.RowKnobs)
			rotated.config.RowKnobs[b.TokenEnvVar] = "new"
			demandSecurityAsk(t, rotated, row, cache, now.Add(time.Minute))

			if got := alertReads(crossings); got != before {
				t.Errorf("alert reads = %d, want %d (a rotated %s replays)", got, before, b.TokenEnvVar)
			}
		})
	}
}

// Past the instant the source is read again and may report due.
func TestDemandSecurity_AnswerCacheReadsAgainAfterTheInstant(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fc := forge.NewFake()
	fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10 * time.Minute)))
	crossings := forge.ObserveCrossings(t, fc)
	rc := demandSecurityContext(t, fc, "dependency")
	row, _ := backendkit.ByName(rc.config.CodeForge)
	cache := connectorhost.ReadAnswerCache(t.TempDir())

	demandSecurityAsk(t, rc, row, cache, now)
	before := alertReads(crossings)
	got := demandSecurityAsk(t, rc, row, cache, now.Add(11*time.Minute))

	if alertReads(crossings) != before+1 {
		t.Errorf("alert reads = %d, want %d (one read past the instant)", alertReads(crossings), before+1)
	}
	if !strings.Contains(got, "due=true") {
		t.Errorf("answer = %q, want the source due", got)
	}
}

// A due source is never cached, and without the flag every ask reads afresh.
func TestDemandSecurity_AnswerCacheNeverServesDueAndNilCacheAlwaysReads(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	cases := []struct {
		name    string
		alert   forge.SecurityAlert
		sources string
		cached  bool
	}{
		{"due source with a cache", dueCodeAlert(now), "code", true},
		{"not-due source without a cache", dependencyAlertGraceEnding(now.Add(10 * time.Minute)), "dependency", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := forge.NewFake()
			fc.SetSecurityAlerts(tc.alert)
			crossings := forge.ObserveCrossings(t, fc)
			rc := demandSecurityContext(t, fc, tc.sources)
			row, _ := backendkit.ByName(rc.config.CodeForge)
			var cache *connectorhost.AnswerCache
			if tc.cached {
				cache = connectorhost.ReadAnswerCache(t.TempDir())
			}

			demandSecurityAsk(t, rc, row, cache, now)
			demandSecurityAsk(t, rc, row, cache, now.Add(time.Minute))

			if got := alertReads(crossings); got != 2 {
				t.Errorf("alert reads = %d, want 2 (one per ask)", got)
			}
		})
	}
}

// A cached not-due source beside an uncached one: only the uncached is read,
// and the entries stay in SECURITY_SOURCES order.
func TestDemandSecurity_AnswerCachePartialHitReadsOnlyTheMisses(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fc := forge.NewFake()
	fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10*time.Minute)), dueCodeAlert(now))
	crossings := forge.ObserveCrossings(t, fc)
	rc := demandSecurityContext(t, fc, "dependency code")
	row, fetches := countingLedgerRow(t, rc)
	cache := connectorhost.ReadAnswerCache(t.TempDir())
	first := demandSecurityAsk(t, rc, row, cache, now)
	afterFirst := alertReads(crossings)
	// A read of the cached source would now fail the ask.
	fc.SetSecurityAlertsErrorFor(forge.AlertKindDependency, errors.New("502 bad gateway"))
	second := demandSecurityAsk(t, rc, row, cache, now.Add(time.Minute))

	if afterFirst != 2 || alertReads(crossings) != 3 {
		t.Errorf("alert reads = %d then %d, want 2 then 3 (only the uncached source is read)", afterFirst, alertReads(crossings))
	}
	if *fetches != 2 {
		t.Errorf("ledger lookups = %d, want 2 (a partial hit still fetches)", *fetches)
	}
	if second != first || !strings.HasPrefix(second, "dependency due=false") {
		t.Errorf("answers = %q, %q, want the same entries in source order", first, second)
	}
}

// alertReads counts the alert reads that crossed to the forge, of any kind.
func alertReads(crossings func() []connectorhost.AuditEntry) int {
	n := 0
	for _, e := range crossings() {
		if e.Path == "/forge/securityAlerts" {
			n++
		}
	}
	return n
}

// The forge web URL can come from the process environment (GitHub's GH_HOST)
// rather than a row knob, so it is digested on its own: the same repository on
// another host is another target.
func TestDemandSecurity_AnswerCacheMissesForAnotherForgeWebURL(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fc := forge.NewFake()
	fc.SetSecurityAlerts(dependencyAlertGraceEnding(now.Add(10 * time.Minute)))
	crossings := forge.ObserveCrossings(t, fc)
	rc := demandSecurityContext(t, fc, "dependency")
	row, _ := backendkit.ByName(rc.config.CodeForge)
	host := "github.com"
	row.WebURL = func(s backendkit.Shared, _ backendkit.Lookup) string { return "https://" + host + "/" + s.RepoSlug }
	cache := connectorhost.ReadAnswerCache(t.TempDir())

	demandSecurityAsk(t, rc, row, cache, now)
	before := alertReads(crossings)
	host = "ghe.example.com"
	demandSecurityAsk(t, rc, row, cache, now.Add(time.Minute))

	if got := alertReads(crossings); got != before+1 {
		t.Errorf("alert reads = %d, want %d (another forge host is read, not replayed)", got, before+1)
	}
}

// The key digests chore.Chore and chore.Budgets with %+v, which prints a
// pointer, func, chan or interface by address or dynamic value, so such a field
// would change the key every process and the cache would silently never hit.
func TestSecurityAnswerKeyInputsHoldOnlyPlainValues(t *testing.T) {
	var walk func(path string, ty reflect.Type)
	walk = func(path string, ty reflect.Type) {
		switch ty.Kind() {
		case reflect.Pointer, reflect.Func, reflect.Chan, reflect.UnsafePointer, reflect.Interface:
			t.Errorf("%s is a %s: the security answer key digests it with %%+v, so it would differ every process and the answer cache would never hit", path, ty.Kind())
		case reflect.Struct:
			for i := range ty.NumField() {
				walk(path+"."+ty.Field(i).Name, ty.Field(i).Type)
			}
		case reflect.Slice, reflect.Array:
			walk(path+"[]", ty.Elem())
		case reflect.Map:
			walk(path+"[key]", ty.Key())
			walk(path+"[]", ty.Elem())
		}
	}
	walk("chore.Chore", reflect.TypeFor[chore.Chore]())
	walk("chore.Budgets", reflect.TypeFor[chore.Budgets]())
}
