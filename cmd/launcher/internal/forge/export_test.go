package forge

import (
	"context"
	"os/exec"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
)

// UseRemoteSeam points every Fake at a fake Connector run by a host process
// newCmd starts (once per load), until the test ends. It swaps the
// package-global seam, so no test in this package may run in parallel with it.
func UseRemoteSeam(t *testing.T, newCmd func() *exec.Cmd) {
	t.Helper()
	restore, err := SwapFakeLoader(func(wasm []byte, n connectorhost.Network) (*connectorhost.Connector, error) {
		return connectorhost.LoadNetworkRemote(context.Background(), wasm, n, newCmd())
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
}

// ShortCommit exposes shortCommit to the external tests.
var ShortCommit = shortCommit

// MaxIssueTextBytes and MaxSiblingListBytes expose the ISSUE_TEXT budget and
// the sibling list's share of it to the external tests.
const (
	MaxIssueTextBytes   = maxIssueTextBytes
	MaxSiblingListBytes = maxSiblingListBytes
)
