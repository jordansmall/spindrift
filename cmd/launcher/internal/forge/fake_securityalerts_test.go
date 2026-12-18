package forge

import (
	"errors"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
)

func TestFakeSecurityAlertsServesTheWantedKind(t *testing.T) {
	f := NewFake()
	var r SecurityAlertReader = f
	dep := SecurityAlert{ID: "1", Kind: AlertKindDependency, Dependency: &AlertDependency{Package: "p"}}
	code := SecurityAlert{ID: "2", Kind: AlertKindCode, Code: &AlertCode{RuleID: "r", Tool: "t", Path: "p.go", Line: 3, Message: "m"}}
	f.SetSecurityAlerts(dep, code)
	got, err := r.SecurityAlerts(AlertKindDependency)
	if err != nil || len(got) != 1 || got[0].ID != "1" || got[0].Dependency.Package != "p" {
		t.Fatalf("SecurityAlerts(dependency) = %+v, %v", got, err)
	}
	if got, err := r.SecurityAlerts(AlertKindCode); err != nil || len(got) != 1 || got[0].ID != "2" || got[0].Code.Line != 3 || got[0].Dependency != nil {
		t.Fatalf("SecurityAlerts(code) = %+v, %v", got, err)
	}
}

func TestFakeSecurityAlertsRefusalKeepsItsClass(t *testing.T) {
	for _, class := range []connectorhost.Class{connectorhost.PermissionDenied, connectorhost.NotEnabled} {
		f := NewFake()
		f.SetSecurityAlerts(SecurityAlert{ID: "1", Kind: AlertKindDependency})
		f.SetSecurityAlertsRefusal(class)
		_, err := f.SecurityAlerts(AlertKindDependency)
		if got := connectorhost.ErrorClass(err); got != class {
			t.Errorf("ErrorClass = %q, want %q (err %v)", got, class, err)
		}
	}
}

func TestFakeSecurityAlertsErrorForFailsOnlyThatKind(t *testing.T) {
	f := NewFake()
	f.SetSecurityAlerts(SecurityAlert{ID: "1", Kind: AlertKindDependency})
	boom := errors.New("boom")
	f.SetSecurityAlertsErrorFor(AlertKindCode, boom)
	if _, err := f.SecurityAlerts(AlertKindCode); !errors.Is(err, boom) || connectorhost.ErrorClass(err) != "" {
		t.Errorf("SecurityAlerts(code) err = %v, want the plain scripted error", err)
	}
	if got, err := f.SecurityAlerts(AlertKindDependency); err != nil || len(got) != 1 {
		t.Errorf("SecurityAlerts(dependency) = %+v, %v, want it served", got, err)
	}
}

func TestFakeSecurityAlertsCrossTheConnector(t *testing.T) {
	f := NewFake()
	crossings := observeCrossings(t, f)
	if _, err := f.SecurityAlerts(AlertKindDependency); err != nil {
		t.Fatal(err)
	}
	got := crossings()
	if len(got) != 1 || got[0].Path != pathSecurityAlerts {
		t.Errorf("crossings = %+v, want one on %s", got, pathSecurityAlerts)
	}
}

func TestResolveCodeForgeFindsTheSecurityAlertReader(t *testing.T) {
	if ResolveCodeForge(NewFake()).SecurityAlertReader == nil {
		t.Error("SecurityAlertReader = nil for a Fake")
	}
}
