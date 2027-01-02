package git

import (
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/bundlerelay"
	"spindrift.dev/launcher/internal/gitexec"
)

// RelayBundle imports ref from outboxDir/seambundle.FileName into a fresh
// clone of the remote and force-pushes it with the host credential. Git has
// no PRs, so gitClient deliberately implements neither forge.DraftPRCreator
// nor forge.BundleCommitSubjects.
func (g *gitClient) RelayBundle(outboxDir, ref string) error {
	return bundlerelay.Relay("git", outboxDir, ref, g.remote, func(dir string) error {
		return g.cloneErr(g.remote.Clone("relay bundle", dir, gitexec.ClonePlain))
	})
}

var _ forge.BundleRelay = (*gitClient)(nil)
