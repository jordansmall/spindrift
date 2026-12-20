package github

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
)

// routedHarness configures a github backend row at the scripted backend. The
// returned client is the production execClient.
func routedHarness(t *testing.T) (h *connectorHarness, c *execClient) {
	t.Helper()
	return harnessWithRow(t, withGithubRowAt)
}

// harnessWithRow is routedHarness with the github row decoded by useRow.
func harnessWithRow(t *testing.T, useRow func(t *testing.T, host string)) (h *connectorHarness, c *execClient) {
	t.Helper()
	h = newComposedHarness(t)
	useRow(t, h.backend.host)
	// The row's gitRemote is the loopback host, which a routed call requires to
	// be GH_HOST's; a test of the refusal overrides this after the harness.
	t.Setenv("GH_HOST", h.backend.host)
	old := connectorOptions
	connectorOptions = backendrows.Options{Client: h.backend.Client(), PublicForTest: connectorhost.LoopbackForTest}
	t.Cleanup(func() { connectorOptions = old })
	t.Setenv(tokenCredentialEnv, connectorToken)
	return h, newClient(t, connectorRepo, testLabels)
}

// withoutCapability makes the row's Connector load as one whose handshake lacks
// capName.
func withoutCapability(t *testing.T, capName string) {
	t.Helper()
	hookLoads(t, func(load func() (*connectorhost.Connector, error)) (*connectorhost.Connector, error) {
		conn, err := load()
		if conn != nil {
			conn.Capabilities = slices.DeleteFunc(slices.Clone(conn.Capabilities), func(c string) bool { return c == capName })
		}
		return conn, err
	})
}

// countLoads counts the row Connector loads.
func countLoads(t *testing.T) *int {
	t.Helper()
	loads := new(int)
	hookLoads(t, func(load func() (*connectorhost.Connector, error)) (*connectorhost.Connector, error) {
		*loads++
		return load()
	})
	return loads
}

// Under a github row the host-side reads doctor, the daemon and recover make
// are answered by the Connector over the API.
func TestExecClient_ConfiguredRowReadsGoThroughTheConnector(t *testing.T) {
	h, c := routedHarness(t)
	h.SeedProtection("main", 200, 0)
	h.SeedProtection("dev", 404, 0)
	h.SeedProtection("rel", 404, 2)
	h.SeedProtection("locked", 403, 0)
	for _, tc := range []struct {
		branch string
		want   bool
	}{{"main", true}, {"dev", false}, {"rel", true}} {
		if got, err := c.BranchProtected(tc.branch); err != nil || got != tc.want {
			t.Errorf("BranchProtected(%q) = %v, %v; want %v", tc.branch, got, err, tc.want)
		}
	}
	if _, err := c.BranchProtected("locked"); err == nil || errors.Is(err, backendkit.ErrUnsupported) {
		t.Errorf("BranchProtected of an unreadable branch = %v, want a failure that is not unsupported", err)
	}

	for _, allowed := range []bool{true, false} {
		h.backend.autoMerge = allowed
		if got, err := c.CanAutoMerge(); err != nil || got != allowed {
			t.Errorf("CanAutoMerge = %v, %v; want %v", got, err, allowed)
		}
	}

	ready, active := []string{testLabels.Dispatchable}, []string{testLabels.InProgress}
	for i, labels := range [][]string{ready, ready, active, ready, nil} {
		num := string(rune('1' + i))
		h.SeedIssue(forge.Issue{Number: num, Title: num, Labels: labels})
	}
	h.mutate("2", func(i *restIssue) { i.pull = true })

	for _, fresh := range []bool{false, true} {
		if n, err := c.CountReady(fresh); err != nil || n != 2 {
			t.Errorf("CountReady(%v) = %d, %v; want 2", fresh, n, err)
		}
	}

	h.mutate("5", func(i *restIssue) { i.unlabeled = []string{testLabels.Failed, testLabels.Complete} })
	if st, found, err := c.PriorClaimState("5"); err != nil || !found || st != forge.Complete {
		t.Errorf("PriorClaimState = %v, %v, %v; want Complete", st, found, err)
	}

	if got, err := c.ListIssues(forge.Dispatchable); err != nil || len(got) != 2 || got[0].Number != "1" || got[1].Number != "4" {
		t.Errorf("ListIssues(Dispatchable) = %v, %v; want issues 1 and 4", got, err)
	}

	h.backend.labels = []string{"a", "b"}
	if got, err := c.ListLabels(); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("ListLabels = %v, %v; want [a b]", got, err)
	}

}

// Shell completion reads one page of the Dispatchable queue (#7859); the
// narrower bound must reach the Connector rather than fall back to the pool.
func TestExecClient_ListDispatchablePageReadsOnePage(t *testing.T) {
	h, c := routedHarness(t)
	total := forge.ResultPageLimit + 20
	for i := 1; i <= total; i++ {
		h.SeedIssue(forge.Issue{Number: fmt.Sprint(i), Title: "t", Labels: []string{testLabels.Dispatchable}})
	}
	pl, ok := forge.As[forge.DispatchablePageLister](c)
	if !ok {
		t.Fatal("execClient does not resolve as a forge.DispatchablePageLister")
	}
	if got, err := pl.ListDispatchablePage(); err != nil || len(got) != forge.ResultPageLimit {
		t.Errorf("ListDispatchablePage = %d issues, %v; want %d", len(got), err, forge.ResultPageLimit)
	}
	if got, err := c.ListIssues(forge.Dispatchable); err != nil || len(got) != total {
		t.Errorf("ListIssues(Dispatchable) = %d issues, %v; want %d", len(got), err, total)
	}
}

// A Connector that does not declare the capability a read needs makes that
// read unsupported.
func TestExecClient_ConfiguredRowWithoutTheCapabilityIsUnsupported(t *testing.T) {
	for _, tc := range []struct {
		capName string
		read    func(*execClient) error
	}{
		{"forge.probe", func(c *execClient) error { _, err := c.Probe(); return err }},
		{"forge.branchProtection", func(c *execClient) error {
			_, err := c.BranchProtected("main")
			return err
		}},
		{"forge.autoMerge", func(c *execClient) error { _, err := c.CanAutoMerge(); return err }},
		{connectortracker.CapCount, func(c *execClient) error { _, err := c.CountReady(false); return err }},
		{connectortracker.CapRemovedLabels, func(c *execClient) error {
			_, _, err := c.PriorClaimState("7")
			return err
		}},
		{connectortracker.CapLabels, func(c *execClient) error { _, err := c.ListLabels(); return err }},
		{"forge.reviewThreads", func(c *execClient) error {
			_, err := c.PRReview("https://github.com/owner/repo/pull/1")
			return err
		}},
		{"forge.securityAlerts", func(c *execClient) error {
			_, err := c.SecurityAlerts(forge.AlertKindDependency)
			return err
		}},
	} {
		t.Run(tc.capName, func(t *testing.T) {
			_, c := routedHarness(t)
			withoutCapability(t, tc.capName)

			err := tc.read(c)

			if !errors.Is(err, backendkit.ErrUnsupported) {
				t.Errorf("a Connector without %s: err = %v, want backendkit.ErrUnsupported", tc.capName, err)
			}
		})
	}
}

func TestUnsupportedWithout_MapsOnlyAMissingCapability(t *testing.T) {
	boom, missing := errors.New("boom"), errors.New("missing")
	if err := unsupportedWithout(boom, "read", missing); !errors.Is(err, boom) || errors.Is(err, backendkit.ErrUnsupported) {
		t.Errorf("a failed read = %v, want it passed through, not unsupported", err)
	}
	if err := unsupportedWithout(fmt.Errorf("wrapped: %w", missing), "read", boom, missing); !errors.Is(err, backendkit.ErrUnsupported) {
		t.Errorf("a Connector lacking the capability = %v, want backendkit.ErrUnsupported", err)
	}
	if err := unsupportedWithout(nil, "read", missing); err != nil {
		t.Errorf("nil = %v, want nil", err)
	}
}

// TestConnector_DedupScanOf500IssuesFitsUnderTheInterpreter is the #7091 shape:
// the Filer's closed labeled scan reads 500 issues with bodies, about 3 MB over
// five pages, through the Connector under the launcher's interpreter (LoadNetwork).
// The Connector's call budget must not charge the time its http_requests wait,
// and its response-byte credit must cover the time the interpreter spends parsing.
func TestConnector_DedupScanOf500IssuesFitsUnderTheInterpreter(t *testing.T) {
	const (
		label   = "agent-review-finding"
		count   = 500
		bodyLen = 6000
	)
	h := newComposedHarness(t)
	for n := range count {
		num := fmt.Sprint(1000 + n)
		h.SeedIssue(forge.Issue{Number: num, Title: "finding " + num, Body: num + ":" + strings.Repeat("x", bodyLen), Labels: []string{label}})
		h.mutate(num, func(i *restIssue) { i.closed, i.closedAt = true, "2026-01-01T00:00:00Z" })
	}
	l, ok := forge.As[forge.LabeledBacklogLister](h.tr)
	if !ok {
		t.Fatal("Connector tracker does not serve ListIssuesWithLabels")
	}
	start := time.Now()
	got, err := l.ListIssuesWithLabels(forge.IssueClosed, []string{label})
	t.Logf("scan of %d issues took %s", len(got), time.Since(start))
	if err != nil || len(got) != count {
		t.Fatalf("closed scan = %d issues, %v; want %d", len(got), err, count)
	}
	for _, iss := range got {
		if len(iss.Body) != len(iss.Number)+len(":")+bodyLen || !strings.HasPrefix(iss.Body, iss.Number+":") {
			t.Fatalf("issue %s body is %d bytes; want it intact", iss.Number, len(iss.Body))
		}
	}
}

// A Connector that does not declare tracker.subIssues answers "no siblings
// known", not an error.
func TestExecClient_SubIssuesOfWithoutTheCapability(t *testing.T) {
	_, c := routedHarness(t)
	withoutCapability(t, connectortracker.CapSubIssues)

	got, err := c.SubIssuesOf("2")
	if err != nil || got.Parent != nil || len(got.Siblings) != 0 {
		t.Errorf("SubIssuesOf = %+v, %v; want the zero SubIssues and no error", got, err)
	}
}

// The sweep and doctor resolve the security-alert reader off the Code Forge the
// launcher builds, not off the generically composed forge, so the execClient
// must forward it and keep the Connector's refusal class readable.
func TestStrategy_CodeForgeServesSecurityAlerts(t *testing.T) {
	e := newRoutedContractEnv(t)
	e.h.backend.mu.Lock()
	e.h.backend.alerts = []any{map[string]any{
		"number": 1, "created_at": "2026-01-02T03:04:05Z", "html_url": e.h.backend.web + "/security/dependabot/1",
		"dependency":             map[string]any{"package": map[string]string{"ecosystem": "npm", "name": "lodash"}, "manifest_path": "package-lock.json"},
		"security_advisory":      map[string]any{"ghsa_id": "GHSA-aaaa-bbbb-cccc", "severity": "moderate", "summary": "s"},
		"security_vulnerability": map[string]any{"vulnerable_version_range": "< 4.17.21", "first_patched_version": map[string]string{"identifier": "4.17.21"}},
	}}
	e.h.backend.mu.Unlock()

	reader := forge.ResolveCodeForge(e.cf).SecurityAlertReader
	if reader == nil {
		t.Fatal("the launcher's Code Forge resolves no SecurityAlertReader")
	}
	got, err := reader.SecurityAlerts(forge.AlertKindDependency)
	if err != nil || len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("alerts = %+v, err = %v, want alert 1", got, err)
	}

	for msg, want := range map[string]connectorhost.Class{
		"Dependabot alerts are disabled for this repository.": connectorhost.NotEnabled,
		"Resource not accessible by integration":              connectorhost.PermissionDenied,
	} {
		e.h.backend.mu.Lock()
		e.h.backend.alertsRefusal = msg
		e.h.backend.mu.Unlock()
		if _, err := reader.SecurityAlerts(forge.AlertKindDependency); connectorhost.ErrorClass(err) != want {
			t.Errorf("403 %q = %v (class %q), want class %q", msg, err, connectorhost.ErrorClass(err), want)
		}
	}
}
