package main

import (
	"errors"
	"os"
	"testing"

	"spindrift.dev/sdk/connector"
)

// host admits only what the Connector's declared Route table lets through, as
// core's network host does.
var host *connector.FakeHost

func TestMain(m *testing.M) {
	os.Exit(connector.RunWithFakeHost(m, &host, "jira", site, "ENG"))
}

// dialFails makes every admitted request fail at the transport.
func dialFails(t *testing.T) {
	t.Helper()
	host.Serve(t, func(connector.Request) (connector.Response, error) {
		return connector.Response{}, errors.New("dial")
	})
}
