package butler

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/signalwire"
)

const codeSource = "code"

// securityCodeAlert is a code alert carrying the URL a finding must link; a
// code alert needs a decision from the moment it appears.
func securityCodeAlert(id string) forge.SecurityAlert {
	a := codeAlertAt(id, time.Minute)
	a.URL = "https://forge.test/o/r/security/code-scanning/" + id
	return a
}

// newCodeSecurityRunner is the Security runner over the code source alone,
// with classes as its SECURITY_SOURCE_CLASSES and perDay promotions a day.
func newCodeSecurityRunner(t *testing.T, fake *forge.Fake, classes string, perDay int) *Runner {
	t.Helper()
	chores, err := chore.LoadSources(chore.Knobs{Chores: codeSource, Classes: classes, SeverityPriorities: defaultSeverityPriorities})
	if err != nil {
		t.Fatal(err)
	}
	r := newSecurityRunner(t, securityBackend(t), fake)
	r.policy.Chores = chores
	r.policy.PromotionMaxFiles = 3
	r.policy.Budgets.MaxPromotionsPerDay = perDay
	return r
}

func codeIntent(t *testing.T, class, path string, concurrence string, cites ...string) string {
	t.Helper()
	raw, err := json.Marshal(signalwire.IssueIntent{Title: class + " " + path, Body: "finding in " + path, Type: "bug", Class: class, Cites: cites, DedupTerms: []string{path + ":" + class}, Concurrence: concurrence})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func sweepCode(t *testing.T, r *Runner, intents ...string) (boxInput string) {
	t.Helper()
	r.newBox = func(c dispatch.Chore) dispatch.Dispatcher {
		boxInput = c.Input
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(intents...))
		return d
	}
	out, err := r.Sweep([]string{codeSource})
	if err != nil || out.Kind != Swept {
		t.Fatalf("Sweep = %+v, %v, want Swept", out, err)
	}
	return boxInput
}

func TestSecurityCodeSweepFilesAFindingNamingRulePathLineAndLinkingTheAlert(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityCodeAlert("1"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r := newCodeSecurityRunner(t, fake, "", 5)

	input := sweepCode(t, r, codeIntent(t, "code-fix", "db/query.go", "agreed", "1"))

	for _, want := range []string{"- rule: go/sql-injection", "- path: db/query.go", "- line: 12"} {
		if !strings.Contains(input, want) {
			t.Errorf("Box input missing %q:\n%s", want, input)
		}
	}
	if len(fake.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %d, want 1", len(fake.PostIssueCalls))
	}
	call := fake.PostIssueCalls[0]
	if !slices.Contains(call.Labels, "agent-security-finding") {
		t.Errorf("labels = %q, want agent-security-finding", call.Labels)
	}
	// Default settings: the code source's allow-list is empty, so even an
	// agreed code-fix with budget to spare stays off the work path.
	if labelled(call) {
		t.Errorf("labels = %q: a code finding carries no dispatch label by default", call.Labels)
	}
	if !strings.Contains(call.Body, "https://forge.test/o/r/security/code-scanning/1") {
		t.Errorf("body does not link the alert:\n%s", call.Body)
	}
}

func TestSecurityCodeSweepPromotesCodeFixButNeverFalsePositive(t *testing.T) {
	t.Parallel()
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityCodeAlert("1"), securityCodeAlert("2"))
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r := newCodeSecurityRunner(t, fake, "code=code-fix", 5)
	var boxed dispatch.Chore
	r.newBox = func(c dispatch.Chore) dispatch.Dispatcher {
		boxed = c
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(
			codeIntent(t, "code-fix", "db/query.go", "agreed", "1"),
			codeIntent(t, "false-positive", "db/other.go", "agreed", "2"),
		))
		return d
	}
	if out, err := r.Sweep([]string{codeSource}); err != nil || out.Filed != 2 {
		t.Fatalf("Sweep = %+v, %v, want 2 filed", out, err)
	}
	if want := []string{"code-fix"}; !slices.Equal(boxed.PromotionClasses, want) {
		t.Errorf("Box was offered promotion classes %v, want %v", boxed.PromotionClasses, want)
	}
	if len(fake.PostIssueCalls) != 2 || !labelled(fake.PostIssueCalls[0]) || labelled(fake.PostIssueCalls[1]) {
		t.Fatalf("PostIssueCalls = %+v, want the code-fix labelled and the false-positive not", fake.PostIssueCalls)
	}
}

func TestSecurityCodeFindingCarriesThePriorityOfItsSeverity(t *testing.T) {
	t.Parallel()
	for severity, want := range map[string][]string{"high": {"agent-priority-high"}, "critical": {"agent-priority-critical"}, "": nil} {
		t.Run("severity "+severity, func(t *testing.T) {
			t.Parallel()
			fake := forge.NewFake()
			a := securityCodeAlert("1")
			a.Severity = severity
			fake.SetSecurityAlerts(a)
			fake.PostIssueURL = "https://forge.test/o/r/issues/41"
			r := newCodeSecurityRunner(t, fake, "", 0)
			sweepCode(t, r, codeIntent(t, "code-fix", "db/query.go", "agreed", "1"))
			if len(fake.PostIssueCalls) != 1 {
				t.Fatalf("PostIssueCalls = %d, want 1", len(fake.PostIssueCalls))
			}
			if got := priorityLabels(fake.PostIssueCalls[0]); !slices.Equal(got, want) {
				t.Errorf("priority labels = %q, want %q", got, want)
			}
		})
	}
}
