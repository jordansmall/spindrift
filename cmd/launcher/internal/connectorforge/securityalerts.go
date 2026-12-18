package connectorforge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"spindrift.dev/launcher/internal/connectorprotocol"
	"spindrift.dev/launcher/internal/connectorwire"
	"spindrift.dev/launcher/internal/forge"
)

type securityAlertsParams struct {
	Target Target `json:"target"`
	Kind   string `json:"kind"`
}

// SecurityAlerts asks the Connector for the open security alerts of kind. A
// forge's refusal comes back as the Connector's own class error
// (connectorhost.PermissionDenied or connectorhost.NotEnabled).
func (l securityAlertsLayer) SecurityAlerts(kind string) ([]forge.SecurityAlert, error) {
	var res wireSecurityAlerts
	if err := l.f.call(context.Background(), "forge.securityAlerts", securityAlertsParams{l.f.target, kind}, &res); err != nil {
		return nil, err
	}
	out := make([]forge.SecurityAlert, 0, len(res.Alerts))
	for _, a := range res.Alerts {
		// checkSecurityAlerts has already vetted createdAt.
		created, _ := time.Parse(time.RFC3339, a.CreatedAt)
		alert := forge.SecurityAlert{ID: a.ID, Kind: a.Kind, Severity: a.Severity, CreatedAt: created, URL: a.URL}
		if d := a.Dependency; d != nil {
			dep := forge.AlertDependency{
				Ecosystem: d.Ecosystem, Package: d.Package, ManifestPath: d.ManifestPath,
				VulnerableRange: d.VulnerableRange, PatchedVersion: d.PatchedVersion,
				AdvisoryID: d.AdvisoryID, WeaknessIDs: slices.Clone(d.WeaknessIDs),
			}
			if f := d.FixPR; f != nil {
				dep.FixPR = &forge.AlertFixPR{Number: f.Number, Checks: f.Checks}
			}
			alert.Dependency = &dep
		}
		if c := a.Code; c != nil {
			code := forge.AlertCode(*c)
			alert.Code = &code
		}
		out = append(out, alert)
	}
	return out, nil
}

func (t *reads) checkSecurityAlerts(kind string, r wireSecurityAlerts) error {
	for i, a := range r.Alerts {
		switch {
		case a.Kind != kind:
			return fmt.Errorf("%w: forge.securityAlerts asked for kind %q, alert %d is %q", ErrAnswer, kind, i, a.Kind)
		case !connectorwire.CleanText(a.ID):
			return fmt.Errorf("%w: forge.securityAlerts alert %d has an empty id or one with a control character", ErrAnswer, i)
		case !validRFC3339(a.CreatedAt):
			return fmt.Errorf("%w: forge.securityAlerts alert %d createdAt is not RFC3339", ErrAnswer, i)
		case t.ownRunLink(a.URL) == "":
			return fmt.Errorf("%w: forge.securityAlerts alert %d url is not a plain https URL under the target repository", ErrAnswer, i)
		case (a.Kind == forge.AlertKindDependency) != (a.Dependency != nil):
			return fmt.Errorf("%w: forge.securityAlerts alert %d of kind %q has the wrong dependency block", ErrAnswer, i, a.Kind)
		case (a.Kind == forge.AlertKindCode) != (a.Code != nil):
			return fmt.Errorf("%w: forge.securityAlerts alert %d of kind %q has the wrong code block", ErrAnswer, i, a.Kind)
		case !slices.Contains(connectorprotocol.WireEnums["securityAlert.severity"], a.Severity):
			return fmt.Errorf("%w: forge.securityAlerts alert %d has unknown severity %q", ErrAnswer, i, a.Severity)
		}
		if a.Dependency != nil && hasControl(a.Dependency) {
			return fmt.Errorf("%w: forge.securityAlerts alert %d dependency has a control character", ErrAnswer, i)
		}
		if c := a.Code; c != nil && !codeClean(c) {
			return fmt.Errorf("%w: forge.securityAlerts alert %d code block has an empty ruleId or tool, a control character, or a negative line", ErrAnswer, i)
		}
		if a.Dependency == nil || a.Dependency.FixPR == nil {
			continue
		}
		switch f := a.Dependency.FixPR; {
		case !connectorwire.CleanText(f.Number):
			return fmt.Errorf("%w: forge.securityAlerts alert %d fixPR has an empty number or one with a control character", ErrAnswer, i)
		case !slices.Contains(connectorprotocol.WireEnums["alertFixPR.checks"], f.Checks):
			return fmt.Errorf("%w: forge.securityAlerts alert %d fixPR has unknown checks %q", ErrAnswer, i, f.Checks)
		}
	}
	return nil
}

// hasControl reports a control character in a dependency text field. Empty is
// allowed: patchedVersion is absent when no fix exists.
func hasControl(d *wireAlertDependency) bool {
	for _, s := range append([]string{d.Ecosystem, d.Package, d.ManifestPath, d.VulnerableRange, d.PatchedVersion, d.AdvisoryID}, d.WeaknessIDs...) {
		if anyControl(s) {
			return true
		}
	}
	return false
}

// anyControl reports any control character in s, with no allowance.
func anyControl(s string) bool { return strings.IndexFunc(s, unicode.IsControl) >= 0 }

// codeClean vets a code block. Path and message may be empty. The message is
// the forge's analysis text, so a newline, tab or a CRLF pair (from
// Windows-built SARIF tools) passes where no other control character does; a
// bare carriage return would let one line overwrite another on a terminal.
func codeClean(c *wireAlertCode) bool {
	return connectorwire.CleanText(c.RuleID) && connectorwire.CleanText(c.Tool) && !anyControl(c.Path) && c.Line >= 0 &&
		!anyControl(strings.NewReplacer("\r\n", "", "\n", "", "\t", "").Replace(c.Message))
}

func validRFC3339(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}
