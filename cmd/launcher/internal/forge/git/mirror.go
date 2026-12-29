package git

import (
	"spindrift.dev/launcher/internal/gitexec"
)

// SeedMirror makes dir a bare mirror of every branch on remoteURL, HEAD at
// baseBranch: the per-Pass mirror a read-only Box clones from (issue #6898),
// because that Box holds no credential for the remote. All heads, not just the
// base, so an agent branch already on the remote reaches the Box for branch
// recovery. A userinfo token in remoteURL is presented out of band, never on
// argv or in the mirror's config.
func SeedMirror(remoteURL, baseBranch, dir string) error {
	cleanURL, cred := gitexec.SplitCredential(remoteURL)
	return gitexec.NewRemote("git", cleanURL, cred, gitexec.CloneTimeout).RefreshMirror(dir, baseBranch)
}
