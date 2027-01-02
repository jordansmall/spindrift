package oci

import (
	"os"
	"testing"
)

// ociAdapter.Run reaps the temp dir that other packages' tests share when
// `go test ./...` runs them in parallel; point it somewhere private (issue
// #4658). TMPDIR itself stays put: lengthening it pushes the socket tests'
// paths past the unix socket limit. A re-exec'd helper child skips the temp
// dir, since it may never reach RemoveAll; add each new helper's env var to
// the check below.
func TestMain(m *testing.M) {
	if os.Getenv(hostModeEnv) != "" {
		serveHostMode()
	}
	if os.Getenv(imageLockHolderHelperEnv) != "" || os.Getenv(fakeRuntimeEnv) != "" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "spindrift-runner-test-")
	if err != nil {
		panic(err)
	}
	rebaseTempRoot = func() string { return dir }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
