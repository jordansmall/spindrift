package oci

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/runner"
)

func TestRun_InterceptRejectsBadRouteHostBeforeRendering(t *testing.T) {
	a := &ociAdapter{}
	err := a.Run(runner.Box{Name: "b", Intercept: runner.Intercept{RouteHosts: []string{"a:443"}}})
	if err == nil || !strings.Contains(err.Error(), `route host "a:443"`) {
		t.Errorf("Run = %v, want error naming the route host", err)
	}
}
