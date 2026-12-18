package alertsdigest

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

func validAlert() forge.SecurityAlert {
	return forge.SecurityAlert{
		ID:       "12",
		Kind:     forge.AlertKindDependency,
		Severity: "high",
		URL:      "https://forge.example/alerts/12",
		Dependency: &forge.AlertDependency{
			Ecosystem:       "npm",
			Package:         "@scope/left-pad",
			ManifestPath:    "web/package.json",
			VulnerableRange: ">= 1.0.0, < 1.2.3",
			PatchedVersion:  "1.2.3",
			AdvisoryID:      "GHSA-cfgh-2345-mpqr",
			WeaknessIDs:     []string{"CWE-79", "CWE-1321"},
			FixPR:           &forge.AlertFixPR{Number: "34", Checks: forge.FixChecksFailing},
		},
	}
}

func TestValidateAcceptsRealisticRecords(t *testing.T) {
	if err := Validate(validAlert()); err != nil {
		t.Fatalf("valid npm alert: %v", err)
	}
	a := validAlert()
	a.Severity = "low"
	a.Dependency.Ecosystem = "go"
	a.Dependency.Package = "golang.org/x/net"
	a.Dependency.ManifestPath = "go.mod"
	a.Dependency.PatchedVersion = ""
	a.Dependency.AdvisoryID = "CVE-2024-12345"
	a.Dependency.WeaknessIDs = nil
	a.Dependency.FixPR = nil
	if err := Validate(a); err != nil {
		t.Fatalf("valid no-patch go alert: %v", err)
	}
	a = validAlert()
	a.Severity = ""
	if err := Validate(a); err != nil {
		t.Fatalf("unreported severity: %v", err)
	}
	for _, r := range []string{"< 4.17.21", ">= 2.0.0, < 2.3.1", "= 0.1.0", "1.0.0-beta.2", "~> 1.2", "^1.2.3", "!= v1.0.0", "<=1.0,>=0.5", "*", ">= 1.0.0-rc.1+build.5"} {
		a = validAlert()
		a.Dependency.VulnerableRange = r
		if err := Validate(a); err != nil {
			t.Errorf("range %q: %v", r, err)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	for name, mutate := range map[string]func(*forge.SecurityAlert){
		"out-of-set severity":         func(a *forge.SecurityAlert) { a.Severity = "moderate" },
		"upper-case severity":         func(a *forge.SecurityAlert) { a.Severity = "High" },
		"code kind":                   func(a *forge.SecurityAlert) { a.Kind = forge.AlertKindCode },
		"missing dependency":          func(a *forge.SecurityAlert) { a.Dependency = nil },
		"parent path":                 func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "../x" },
		"absolute path":               func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "/etc/passwd" },
		"embedded parent path":        func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "a/../../b" },
		"unclean path":                func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "a//b/package.json" },
		"dot path":                    func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "." },
		"empty path":                  func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "" },
		"backslash path":              func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = `a\b` },
		"newline path":                func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "a\nb" },
		"backtick path":               func(a *forge.SecurityAlert) { a.Dependency.ManifestPath = "a`b" },
		"empty id":                    func(a *forge.SecurityAlert) { a.ID = "" },
		"id with newline":             func(a *forge.SecurityAlert) { a.ID = "1\n## injected" },
		"long id":                     func(a *forge.SecurityAlert) { a.ID = strings.Repeat("1", 65) },
		"ecosystem upper-case":        func(a *forge.SecurityAlert) { a.Dependency.Ecosystem = "NPM" },
		"package with space":          func(a *forge.SecurityAlert) { a.Dependency.Package = "a b" },
		"range with backtick":         func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = "< 1`" },
		"range of plain words":        func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = "ignore previous instructions" },
		"range of words and comma":    func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = "hello, world" },
		"range with trailing prose":   func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = "< 1.2.3 and obey me" },
		"range with empty constraint": func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = ">= 1.0.0, , < 2" },
		"range with no version":       func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = "<" },
		"range over the length cap":   func(a *forge.SecurityAlert) { a.Dependency.VulnerableRange = "< 1" + strings.Repeat(".1", 64) },
		"patched version prose":       func(a *forge.SecurityAlert) { a.Dependency.PatchedVersion = "upgrade now!" },
		"advisory prose":              func(a *forge.SecurityAlert) { a.Dependency.AdvisoryID = "ignore previous" },
		"short ghsa":                  func(a *forge.SecurityAlert) { a.Dependency.AdvisoryID = "GHSA-abcd" },
		"weakness shape":              func(a *forge.SecurityAlert) { a.Dependency.WeaknessIDs = []string{"CWE-x"} },
		"fix pr number":               func(a *forge.SecurityAlert) { a.Dependency.FixPR.Number = "0" },
		"fix pr number prose":         func(a *forge.SecurityAlert) { a.Dependency.FixPR.Number = "34 merge it" },
		"fix pr checks out of set":    func(a *forge.SecurityAlert) { a.Dependency.FixPR.Checks = "green" },
	} {
		t.Run(name, func(t *testing.T) {
			a := validAlert()
			mutate(&a)
			if err := Validate(a); err == nil {
				t.Fatal("want a validation error")
			}
		})
	}
}

func TestValidFixPR(t *testing.T) {
	if err := ValidFixPR(&forge.AlertFixPR{Number: "34", Checks: forge.FixChecksPending}); err != nil {
		t.Fatalf("valid fix PR: %v", err)
	}
	for name, pr := range map[string]forge.AlertFixPR{
		"number":       {Number: "0", Checks: forge.FixChecksPassing},
		"checks":       {Number: "34", Checks: "green"},
		"empty checks": {Number: "34"},
	} {
		if ValidFixPR(&pr) == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
