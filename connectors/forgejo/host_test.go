package main

import (
	"os"
	"testing"

	"spindrift.dev/sdk/connector"
)

// host admits only what the Connector's declared Route table lets through, as
// core's network host does.
var host *connector.FakeHost

func TestMain(m *testing.M) {
	os.Exit(connector.RunWithFakeHost(m, &host, "forgejo", ftgt.API, ftgt.Repo))
}
