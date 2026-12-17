package connectorforge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/forge"
)

const depAlert = `{"id":"7","kind":"dependency","severity":"high","createdAt":"2026-12-01T10:00:00Z","url":"https://h/a/7",` +
	`"dependency":{"ecosystem":"go","package":"x/y","manifestPath":"go.mod","vulnerableRange":"<1.2.3","patchedVersion":"1.2.3",` +
	`"advisoryId":"GHSA-1","weaknessIds":["CWE-79"],"fixPR":{"number":"12","checks":"passing"}}}`

func TestSecurityAlertsAnswers(t *testing.T) {
	t.Parallel()
	var method string
	var sent []byte
	call := func(_ context.Context, m string, params, result any) error {
		method = m
		sent, _ = json.Marshal(params)
		return json.Unmarshal([]byte(`{"alerts":[`+depAlert+`]}`), result)
	}
	got, err := securityAlerts(checked(call), []string{capSecurityAlerts}, testTarget, "dependency")
	if err != nil {
		t.Fatal(err)
	}
	want := forge.SecurityAlert{
		ID: "7", Kind: "dependency", Severity: "high", URL: "https://h/a/7",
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
	got, err := securityAlerts(checked(grantCall(`{"alerts":[]}`)), []string{capSecurityAlerts}, testTarget, "dependency")
	if err != nil || len(got) != 0 {
		t.Fatalf("securityAlerts = %+v, %v", got, err)
	}
}

func TestSecurityAlertsUnadvertisedIsErrNoSecurityAlerts(t *testing.T) {
	t.Parallel()
	call := func(context.Context, string, any, any) error {
		t.Fatal("called a Connector that does not declare forge.securityAlerts")
		return nil
	}
	_, err := securityAlerts(checked(call), []string{capProbe}, testTarget, "dependency")
	if !errors.Is(err, ErrNoSecurityAlerts) {
		t.Fatalf("err = %v, want ErrNoSecurityAlerts", err)
	}
}

func TestSecurityAlertsRefusalsKeepTheirClass(t *testing.T) {
	t.Parallel()
	for _, class := range []connectorhost.Class{connectorhost.PermissionDenied, connectorhost.NotEnabled} {
		call := func(context.Context, string, any, any) error {
			return &connectorhost.CallError{Class: class, Message: "refused"}
		}
		_, err := securityAlerts(checked(call), []string{capSecurityAlerts}, testTarget, "dependency")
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
		"other kind":           `{"alerts":[{"id":"1","kind":"code","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u"}]}`,
		"empty id":             `{"alerts":[{"id":"","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u",` + dep + `}]}`,
		"control character id": `{"alerts":[{"id":"1\n2","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u",` + dep + `}]}`,
		"bad createdAt":        `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"yesterday","url":"u",` + dep + `}]}`,
		"empty createdAt":      `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"","url":"u",` + dep + `}]}`,
		"missing dependency":   `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u"}]}`,
		"bad severity":         `{"alerts":[{"id":"1","kind":"dependency","severity":"moderate","createdAt":"2026-12-01T10:00:00Z","url":"u",` + dep + `}]}`,
		"bad fixPR checks":     `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u",` + depFix("7", "green") + `}]}`,
		"empty fixPR number":   `{"alerts":[{"id":"1","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u",` + depFix("", "passing") + `}]}`,
		"second alert bad":     `{"alerts":[` + depAlert + `,{"id":"","kind":"dependency","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u",` + dep + `}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := securityAlerts(checked(grantCall(raw)), []string{capSecurityAlerts}, testTarget, "dependency")
			if !errors.Is(err, ErrAnswer) {
				t.Errorf("err = %v, want ErrAnswer", err)
			}
		})
	}
}

func TestSecurityAlertsRefusesADependencyBlockOnACodeAlert(t *testing.T) {
	t.Parallel()
	raw := `{"alerts":[{"id":"1","kind":"code","severity":"","createdAt":"2026-12-01T10:00:00Z","url":"u",` +
		`"dependency":{"ecosystem":"go","package":"p","manifestPath":"m","vulnerableRange":"r","advisoryId":"a","weaknessIds":[]}}]}`
	_, err := securityAlerts(checked(grantCall(raw)), []string{capSecurityAlerts}, testTarget, "code")
	if !errors.Is(err, ErrAnswer) {
		t.Errorf("err = %v, want ErrAnswer", err)
	}
}
