package bindregistry

import (
	"errors"
	"fmt"
	"io"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrymanifest"
)

// WarnStaleLockfiles warns on w about any git-tracked lockfile in workDir still
// naming the run's Forwarder URL. It parses REGISTRY_PROXY_MANIFEST directly
// because resolving the readiness gate can spawn a Forwarder.
func WarnStaleLockfiles(w io.Writer, workDir string, rows []ecosystem.Strategy, getenv func(string) string) {
	if _, err := registrymanifest.Parse(getenv(registrymanifest.EnvVar)); err != nil {
		if errors.Is(err, registrymanifest.ErrAbsent) {
			return
		}
		fmt.Fprintln(w, "==> WARNING: REGISTRY_PROXY_MANIFEST is malformed, skipping the lockfile Forwarder-URL scan: "+err.Error())
		return
	}

	hits, err := ScanLockfilesForForwarder(workDir, ForwarderPort, rows)
	if err != nil {
		fmt.Fprintln(w, "==> WARNING: lockfile Forwarder-URL scan failed, skipping: "+err.Error())
		return
	}

	for _, hit := range hits {
		fmt.Fprintln(w, "==> WARNING: "+hit.Ecosystem+" lockfile "+hit.Path+" still names the registry proxy Forwarder URL "+hit.MatchedURL+" — this will ship in the PR (issue #3199)")
	}
}
