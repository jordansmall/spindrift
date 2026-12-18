package connectorforge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

const depAlert = `{"id":"7","kind":"dependency","severity":"high","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` +
	`"dependency":{"ecosystem":"go","package":"x/y","manifestPath":"go.mod","vulnerableRange":"<1.2.3","patchedVersion":"1.2.3",` +
	`"advisoryId":"GHSA-1","weaknessIds":["CWE-79"],"fixPR":{"number":"12","checks":"passing"}}}`

// alertReader composes a PR forge declaring caps over the stub guest call and
// returns its SecurityAlertReader, absent when caps leaves the op undeclared.
func alertReader(call guestCall, caps ...string) (forge.SecurityAlertReader, bool) {
	p := pushOnlyOver(auditStub{}, call, retry.Clock{}, testTarget)
	return forge.AsCodeForge[forge.SecurityAlertReader](composePR(p, caps, testWebHost, ""))
}

func alertsOf(call guestCall, kind string) ([]forge.SecurityAlert, error) {
	r, ok := alertReader(call, capSecurityAlerts)
	if !ok {
		return nil, errors.New("composed forge has no SecurityAlertReader")
	}
	return r.SecurityAlerts(kind)
}

func TestSecurityAlertsAnswers(t *testing.T) {
	t.Parallel()
	var method string
	var sent []byte
	call := func(_ context.Context, m string, params, result any) error {
		method = m
		sent, _ = json.Marshal(params)
		return json.Unmarshal([]byte(`{"alerts":[`+depAlert+`]}`), result)
	}
	got, err := alertsOf(call, "dependency")
	if err != nil {
		t.Fatal(err)
	}
	want := forge.SecurityAlert{
		ID: "7", Kind: "dependency", Severity: "high", URL: "https://github.com/o/r/security/dependabot/7",
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Dependency: &forge.AlertDependency{
			Ecosystem: "go", Package: "x/y", ManifestPath: "go.mod", VulnerableRange: "<1.2.3", PatchedVersion: "1.2.3",
			AdvisoryID: "GHSA-1", WeaknessIDs: []string{"CWE-79"}, FixPR: &forge.AlertFixPR{Number: "12", Checks: "passing"},
		},
	}
	if len(got) != 1 || !got[0].CreatedAt.Equal(want.CreatedAt) {
		t.Fatalf("securityAlerts = %+v", got)
	}
	got[0].CreatedAt = want.CreatedAt
	if g, _ := json.Marshal(got[0]); string(g) != mustJSON(want) {
		t.Errorf("alert = %s, want %s", g, mustJSON(want))
	}
	if method != "forge.securityAlerts" {
		t.Errorf("method = %q", method)
	}
	if w := `{"target":{"api":"` + testTarget.API + `","repo":"` + testTarget.Repo + `"},"kind":"dependency"}`; string(sent) != w {
		t.Errorf("params = %s, want %s", sent, w)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestSecurityAlertsNoAlertsIsEmptyNotAnError(t *testing.T) {
	t.Parallel()
	got, err := alertsOf(grantCall(`{"alerts":[]}`), "dependency")
	if err != nil || len(got) != 0 {
		t.Fatalf("securityAlerts = %+v, %v", got, err)
	}
}

func TestSecurityAlertsUndeclaredIsAnAbsentInterface(t *testing.T) {
	t.Parallel()
	call := func(context.Context, string, any, any) error {
		t.Fatal("called a Connector that does not declare forge.securityAlerts")
		return nil
	}
	if _, ok := alertReader(call, capProbe); ok {
		t.Fatal("composed forge exposes SecurityAlertReader without declaring forge.securityAlerts")
	}
}

func TestSecurityAlertsRefusalsKeepTheirClass(t *testing.T) {
	t.Parallel()
	for _, class := range []connectorhost.Class{connectorhost.PermissionDenied, connectorhost.NotEnabled} {
		call := func(context.Context, string, any, any) error {
			return &connectorhost.CallError{Class: class, Message: "refused"}
		}
		_, err := alertsOf(call, "dependency")
		if got := connectorhost.ErrorClass(err); got != class {
			t.Errorf("ErrorClass = %q, want %q (err %v)", got, class, err)
		}
	}
}

func depFix(number, checks string) string {
	return `"dependency":{"ecosystem":"go","package":"p","manifestPath":"m","vulnerableRange":"r","advisoryId":"a","weaknessIds":[],` +
		`"fixPR":{"number":"` + number + `","checks":"` + checks + `"}}`
}

func TestSecurityAlertsRefusesAMalformedAnswer(t *testing.T) {
	t.Parallel()
	const dep = `"dependency":{"ecosystem":"go","package":"p","manifestPath":"m","vulnerableRange":"r","advisoryId":"a","weaknessIds":[]}`
	for name, raw := range map[string]string{
		"other kind":           `{"alerts":[{"id":"1","kind":"code","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7"}]}`,
		"empty id":             `{"alerts":[{"id":"","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` + dep + `}]}`,
		"control character id": `{"alerts":[{"id":"1\n2","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` + dep + `}]}`,
		"bad createdAt":        `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"yesterday","url":"https://github.com/o/r/security/dependabot/7",` + dep + `}]}`,
		"empty createdAt":      `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"","url":"https://github.com/o/r/security/dependabot/7",` + dep + `}]}`,
		"missing dependency":   `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7"}]}`,
		"bad severity":         `{"alerts":[{"id":"1","kind":"dependency","severity":"moderate","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` + dep + `}]}`,
		"bad fixPR checks":     `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` + depFix("7", "green") + `}]}`,
		"empty fixPR number":   `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` + depFix("", "passing") + `}]}`,
		"foreign host url":     urlAlert("https://evil.example/o/r/security/dependabot/7"),
		"other repo url":       urlAlert("https://github.com/o/other/security/dependabot/7"),
		"http url":             urlAlert("http://github.com/o/r/security/dependabot/7"),
		"empty url":            urlAlert(""),
		"second alert bad":     `{"alerts":[` + depAlert + `,{"id":"","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` + dep + `}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := alertsOf(grantCall(raw), "dependency")
			if !errors.Is(err, ErrAnswer) {
				t.Errorf("err = %v, want ErrAnswer", err)
			}
		})
	}
}

// urlAlert is a dependency alert, valid but for its url.
func urlAlert(u string) string {
	return strings.Replace(`{"alerts":[`+depAlert+`]}`, `"url":"https://github.com/o/r/security/dependabot/7"`, `"url":"`+u+`"`, 1)
}

func TestSecurityAlertsRefusesAControlCharacterInADependencyField(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"ecosystem", "package", "manifestPath", "vulnerableRange", "patchedVersion", "advisoryId"} {
		t.Run(field, func(t *testing.T) {
			raw := strings.Replace(`{"alerts":[`+depAlert+`]}`, `"`+field+`":"`, `"`+field+`":"a\u001b`, 1)
			if _, err := alertsOf(grantCall(raw), "dependency"); !errors.Is(err, ErrAnswer) {
				t.Errorf("err = %v, want ErrAnswer", err)
			}
		})
	}
	t.Run("weaknessIds", func(t *testing.T) {
		raw := strings.Replace(`{"alerts":[`+depAlert+`]}`, `"CWE-79"`, `"CWE-79\n"`, 1)
		if _, err := alertsOf(grantCall(raw), "dependency"); !errors.Is(err, ErrAnswer) {
			t.Errorf("err = %v, want ErrAnswer", err)
		}
	})
}

func TestSecurityAlertsAllowsAnAbsentPatchedVersion(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(`{"alerts":[`+depAlert+`]}`, `"patchedVersion":"1.2.3",`, ``, 1)
	if _, err := alertsOf(grantCall(raw), "dependency"); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestSecurityAlertsRefusesADependencyBlockOnACodeAlert(t *testing.T) {
	t.Parallel()
	raw := `{"alerts":[{"id":"1","kind":"code","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/dependabot/7",` +
		`"dependency":{"ecosystem":"go","package":"p","manifestPath":"m","vulnerableRange":"r","advisoryId":"a","weaknessIds":[]}}]}`
	_, err := alertsOf(grantCall(raw), "code")
	if !errors.Is(err, ErrAnswer) {
		t.Errorf("err = %v, want ErrAnswer", err)
	}
}

const codeAlert = `{"id":"3","kind":"code","severity":"medium","createdAt":"2026-12-01T10:00:00Z","url":"https://github.com/o/r/security/code-scanning/3",` +
	`"code":{"ruleId":"go/sql-injection","tool":"CodeQL","path":"db/q.go","line":42,"message":"first line\n\tsecond line"}}`

func TestSecurityAlertsAnswersACodeAlert(t *testing.T) {
	t.Parallel()
	got, err := alertsOf(grantCall(`{"alerts":[`+codeAlert+`]}`), "code")
	if err != nil || len(got) != 1 {
		t.Fatalf("securityAlerts = %+v, %v", got, err)
	}
	want := &forge.AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/q.go", Line: 42, Message: "first line\n\tsecond line"}
	if got[0].Dependency != nil || got[0].Code == nil || *got[0].Code != *want {
		t.Errorf("alert = %+v, code %+v, want code %+v", got[0], got[0].Code, want)
	}
}

func TestSecurityAlertsRefusesAMalformedCodeAlert(t *testing.T) {
	t.Parallel()
	with := func(old, new string) string {
		return `{"alerts":[` + strings.Replace(codeAlert, old, new, 1) + `]}`
	}
	for name, raw := range map[string]string{
		"missing code block":   `{"alerts":[` + strings.Replace(codeAlert, `,"code":{"ruleId":"go/sql-injection","tool":"CodeQL","path":"db/q.go","line":42,"message":"first line\n\tsecond line"}`, ``, 1) + `]}`,
		"dependency block too": with(`"code":{`, `"dependency":{"ecosystem":"go","package":"p","manifestPath":"m","vulnerableRange":"r","advisoryId":"a","weaknessIds":[]},"code":{`),
		"empty ruleId":         with(`"go/sql-injection"`, `""`),
		"control ruleId":       with(`"go/sql-injection"`, `"go/\u001b"`),
		"empty tool":           with(`"CodeQL"`, `""`),
		"control tool":         with(`"CodeQL"`, `"Code\nQL"`),
		"control path":         with(`"db/q.go"`, `"db/\u0000q.go"`),
		"negative line":        with(`"line":42`, `"line":-1`),
		"control in message":   with(`first line`, `first\u001b[31m line`),
		"form feed in message": with(`first line`, `first\f line`),
		"bare CR in message":   with(`first line`, `first\rspoofed line`),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := alertsOf(grantCall(raw), "code"); !errors.Is(err, ErrAnswer) {
				t.Errorf("err = %v, want ErrAnswer", err)
			}
		})
	}
}

func TestSecurityAlertsAllowsCRLFLineEndingsInACodeMessage(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(`{"alerts":[`+codeAlert+`]}`, `first line\n\tsecond line`, `first line\r\n\tsecond line\r\n`, 1)
	got, err := alertsOf(grantCall(raw), "code")
	if err != nil || len(got) != 1 || got[0].Code.Message != "first line\r\n\tsecond line\r\n" {
		t.Errorf("securityAlerts = %+v, %v, want the CRLF message kept", got, err)
	}
}

func TestSecurityAlertsAllowsAnEmptyCodePathAndMessage(t *testing.T) {
	t.Parallel()
	raw := strings.NewReplacer(`"path":"db/q.go"`, `"path":""`, `"line":42`, `"line":0`, `"message":"first line\n\tsecond line"`, `"message":""`).Replace(`{"alerts":[` + codeAlert + `]}`)
	if _, err := alertsOf(grantCall(raw), "code"); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}
