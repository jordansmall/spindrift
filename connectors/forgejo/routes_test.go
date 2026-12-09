package main

import (
	"errors"
	"testing"

	"spindrift.dev/sdk/connector"
)

// The write Routes under /pulls, /issues and the version read are exact: each
// admits the path the Connector sends and nothing a subtree root would.
func TestWriteRoutesAdmitOnlyWhatTheConnectorSends(t *testing.T) {
	admitted := []struct{ method, path string }{
		{"POST", "/pulls"},
		{"PATCH", "/pulls/7"},
		{"POST", "/pulls/7/merge"},
		{"POST", "/pulls/7/comments/42/replies"},
		{"POST", "/pulls/7/reviews/3/comments"},
		{"POST", "/issues"},
		{"POST", "/issues/7/comments"},
		{"PATCH", "/issues/7"},
		{"PUT", "/issues/7/labels"},
	}
	for _, c := range admitted {
		if err := host.Admit(connector.Request{Method: c.method, URL: repoAPI + c.path}); err != nil {
			t.Errorf("%s %s: %v, want admitted", c.method, c.path, err)
		}
	}
	if err := host.Admit(connector.Request{Method: "GET", URL: ftgt.API + "/api/v1/version"}); err != nil {
		t.Errorf("GET /api/v1/version: %v, want admitted", err)
	}
	refused := []struct{ method, path string }{
		{"POST", "/pulls/comments/42/resolve"},
		{"POST", "/pulls/7/reviews"},
		{"POST", "/pulls/7/reviews/3"},
		{"POST", "/pulls/7/merge/x"},
		{"PATCH", "/pulls"},
		{"PATCH", "/pulls/7/files"},
		{"POST", "/issues/7/labels"},
		{"POST", "/issues/7/comments/9"},
		{"POST", "/issues/7"},
		{"PUT", "/issues"},
		{"PUT", "/issues/7/labels/x"},
		{"PATCH", "/issues"},
		{"PATCH", "/issues/7/comments"},
	}
	for _, c := range refused {
		if err := host.Admit(connector.Request{Method: c.method, URL: repoAPI + c.path}); !errors.Is(err, connector.ErrRouteRefused) {
			t.Errorf("%s %s: %v, want ErrRouteRefused", c.method, c.path, err)
		}
	}
	if err := host.Admit(connector.Request{Method: "GET", URL: ftgt.API + "/api/v1/version/x"}); !errors.Is(err, connector.ErrRouteRefused) {
		t.Errorf("GET /api/v1/version/x: %v, want ErrRouteRefused", err)
	}
}
