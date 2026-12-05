package bwrap

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/runner"
)

func TestRun_InterceptRefusesBeforeRendering(t *testing.T) {
	for _, tc := range []struct {
		name    string
		network runner.BwrapNetwork
		host    string
		want    string
	}{
		{"bad route host", runner.BwrapNetwork{Isolate: true, Pasta: true}, "a b", `route host "a b"`},
		{"host network", runner.BwrapNetwork{}, "api.example.com", `network mode "host"`},
		{"none network", runner.BwrapNetwork{Isolate: true}, "api.example.com", `network mode "none"`},
	} {
		a := &bwrapAdapter{network: tc.network}
		err := a.Run(runner.Box{Name: "b", Intercept: runner.Intercept{RouteHosts: []string{tc.host}}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Run = %v, want error containing %q", tc.name, err, tc.want)
		}
	}
}

func TestInterceptHosts(t *testing.T) {
	got := interceptHosts(runner.Intercept{RouteHosts: []string{"a.example", "b.example"}})
	want := "127.0.0.1 localhost\n::1 localhost\n127.0.0.1 a.example\n127.0.0.1 b.example\n"
	if got != want {
		t.Errorf("interceptHosts = %q, want %q", got, want)
	}
}
