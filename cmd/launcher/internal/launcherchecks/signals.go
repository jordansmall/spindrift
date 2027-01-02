package launcherchecks

import "spindrift.dev/launcher/internal/backend"

// SignalsFromRegistry resolves Signals for a CodeForge/IssueTracker pairing from
// the backend registry alone: Quickstart runs before any config document
// loads, so it has no nix-forwarded artifact to trust.
func SignalsFromRegistry(codeForge, issueTracker string) Signals {
	codeForgeRow, _ := backend.ByName(codeForge)
	trackerRow, _ := backend.ByName(issueTracker)
	return Signals{
		InBoxUnreachableTracker: trackerRow.InBoxUnreachableTracker,
		FullyLocal:              codeForgeRow.HostMediatedRemote && trackerRow.InBoxUnreachableTracker,
	}
}
