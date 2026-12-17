package main

import (
	"testing"

	"spindrift.dev/sdk/connector"
)

func TestSecurityAlertsAreNotEnabledForEveryKind(t *testing.T) {
	for _, kind := range []string{"dependency", "code"} {
		t.Run(kind, func(t *testing.T) {
			got, err := securityAlerts(ftgt, kind)
			wantClass(t, err, connector.NotEnabled)
			if got != nil {
				t.Fatalf("alerts = %+v, want none", got)
			}
		})
	}
}
