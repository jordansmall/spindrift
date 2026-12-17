package connectorforge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorprotocol"
	"spindrift.dev/launcher/internal/connectorwire"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

// ErrNoSecurityAlerts marks a Connector that does not declare
// "forge.securityAlerts": its forge's alerts are unknown, which is not an
// empty list.
var ErrNoSecurityAlerts = errors.New("connector does not declare forge.securityAlerts")

type securityAlertsParams struct {
	Target Target `json:"target"`
	Kind   string `json:"kind"`
}

// SecurityAlerts asks c for the open security alerts of kind on t. It returns
// ErrNoSecurityAlerts when c does not declare "forge.securityAlerts"; a
// forge's refusal comes back as the Connector's own class error
// (connectorhost.PermissionDenied or connectorhost.NotEnabled).
func SecurityAlerts(c *connectorhost.Connector, t Target, kind string) ([]forge.SecurityAlert, error) {
	return securityAlerts(newPushOnly(c.Call, c.Capabilities, c, t, retry.Clock{}).call, c.Capabilities, t, kind)
}

func securityAlerts(call guestCall, caps []string, t Target, kind string) ([]forge.SecurityAlert, error) {
	if !slices.Contains(caps, capSecurityAlerts) {
		return nil, ErrNoSecurityAlerts
	}
	var res wireSecurityAlerts
	if err := call(context.Background(), "forge.securityAlerts", securityAlertsParams{t, kind}, &res); err != nil {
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
		out = append(out, alert)
	}
	return out, nil
}

func checkSecurityAlerts(kind string, r wireSecurityAlerts) error {
	for i, a := range r.Alerts {
		switch {
		case a.Kind != kind:
			return fmt.Errorf("%w: forge.securityAlerts asked for kind %q, alert %d is %q", ErrAnswer, kind, i, a.Kind)
		case !connectorwire.CleanText(a.ID):
			return fmt.Errorf("%w: forge.securityAlerts alert %d has an empty id or one with a control character", ErrAnswer, i)
		case !validRFC3339(a.CreatedAt):
			return fmt.Errorf("%w: forge.securityAlerts alert %d createdAt is not RFC3339", ErrAnswer, i)
		case (a.Kind == forge.AlertKindDependency) != (a.Dependency != nil):
			return fmt.Errorf("%w: forge.securityAlerts alert %d of kind %q has the wrong dependency block", ErrAnswer, i, a.Kind)
		case !slices.Contains(connectorprotocol.WireEnums["securityAlert.severity"], a.Severity):
			return fmt.Errorf("%w: forge.securityAlerts alert %d has unknown severity %q", ErrAnswer, i, a.Severity)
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

func validRFC3339(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}
