package github

import (
	"fmt"

	"spindrift.dev/launcher/internal/forge"
)

// RelayBundle imports ref from the bundle in outboxDir into a fresh clone and
// force-pushes it to origin. A missing bundle returns forge.ErrBundleNotFound,
// the benign "Box wrote nothing" case; a bundle that is present but unreadable
// or fails `git bundle verify` returns an error so a broken hand-off blocks
// the seam (issue #2096).
func (c *execClient) RelayBundle(outboxDir, ref string) error {
	return c.forgeWrite("relay a bundle", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.BundleRelay == nil {
			return fmt.Errorf("%w: forge.draftPRs", errNoCapability)
		}
		return caps.BundleRelay.RelayBundle(outboxDir, ref)
	})
}

// CommitSubjects returns the bundle's one-line commit subjects for ref
// relative to base, oldest first, for settle's PR-intent fallback
// (issue #2447). It never checks anything out or pushes, so it cannot mutate
// the remote.
func (c *execClient) CommitSubjects(outboxDir, base, ref string) (subjects []string, err error) {
	err = c.forgeWrite("read a bundle's commit subjects", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.BundleCommitSubjects == nil {
			return fmt.Errorf("%w: forge.draftPRs", errNoCapability)
		}
		var serr error
		subjects, serr = caps.BundleCommitSubjects.CommitSubjects(outboxDir, base, ref)
		return serr
	})
	return subjects, err
}

var _ forge.BundleCommitSubjects = (*execClient)(nil)
var _ forge.BundleRelay = (*execClient)(nil)
