package git

import (
	"spindrift.dev/launcher/internal/gitexec"
)

// SeedMirror makes dir a bare mirror of every branch on remoteURL, HEAD at
// baseBranch, for a Box to clone without a credential. All heads, so an agent
// branch already on the remote reaches the Box for branch recovery. A userinfo
// token in remoteURL never reaches argv or the mirror's config.
func SeedMirror(remoteURL, baseBranch, dir string) error {
	cleanURL, cred := gitexec.SplitCredential(remoteURL)
	return gitexec.NewRemote("git", cleanURL, cred, gitexec.CloneTimeout).RefreshMirror(dir, baseBranch)
}
