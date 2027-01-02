package github

import (
	"errors"
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/git"
	"spindrift.dev/launcher/internal/gitexec"
)

// coreGit is the plumbing a routed row composes over the Connector's clone
// URL: the stock git adapter, except that Rebase honours SYNC_METHOD. It keeps
// the validated URL and credential so core's own clones (the Box's mirror, the
// sync) use exactly what Compose vetted.
type coreGit struct {
	forge.CodeForge
	e        *execClient
	cloneURL string
	remote   gitexec.Remote
}

// clone is the clone step syncBranch takes. Its error is plain, so settle
// reads a stalled clone as a failed sync, not a retryable push.
func (g *coreGit) clone(dir string) error {
	return g.remote.Clone("rebase", dir, gitexec.CloneAllBranches)
}

// Rebase syncs head onto core's base branch, which RebasePRHead checks against
// the PR's reported base when the Connector reports one.
func (g *coreGit) Rebase(head string) error {
	base := g.e.baseBranch
	for _, ref := range []string{head, base} {
		if ref == "" || strings.HasPrefix(ref, "-") {
			return fmt.Errorf("github: rebase: invalid git ref %q", ref)
		}
	}
	return g.e.syncBranch(head, base, g.clone, g.remote)
}

// seedMirror refreshes dir into a bare mirror of every branch of the
// Connector's repository, HEAD at the base, for the Box's mirror. The pins are
// command-scope, so nothing persists into a repo the Box mounts.
func (g *coreGit) seedMirror(dir string) error {
	return g.remote.RefreshMirror(dir, g.e.baseBranch)
}

// forgeWrite runs fn over the Connector's full Code Forge, with core's own git
// doing every git operation. Nothing native sits under it: a surface the
// Connector does not declare must fail with errNoCapability, never reach gh.
func (e *execClient) forgeWrite(verb string, fn func(forge.CodeForge, forge.Capabilities) error) error {
	return e.forgeGit(verb, func(cf forge.CodeForge, caps forge.Capabilities, _ *coreGit) error {
		return fn(cf, caps)
	})
}

// forgeGit is forgeWrite for the callers that also run git of their own over
// the clone URL Compose validated.
func (e *execClient) forgeGit(verb string, fn func(forge.CodeForge, forge.Capabilities, *coreGit) error) error {
	return e.connectorOp(connectorforge.ErrNotForge, verb, func(routed backendrows.Row, spec connectorruntime.SessionSpec) error {
		if _, err := requireRemoteOnGHHost(routed); err != nil {
			return err
		}
		// The composed forge reads the token at each use; an unset one fails here
		// by name instead.
		if _, err := e.connectors.GitCredential(routed).Get(); err != nil {
			return err
		}
		c, err := e.composedView(routed, spec)
		if err != nil {
			return err
		}
		return fn(c.cf, c.caps, c.git)
	})
}

// composedForge is the full Code Forge over the session and the plumbing it was
// composed with.
type composedForge struct {
	cf   forge.CodeForge
	caps forge.Capabilities
	git  *coreGit
}

// composedView is the full Code Forge, composed by the first write that needs
// it. Its credential reads the row's source at each use, so a rotated token
// reaches the next git call.
func (e *execClient) composedView(row backendrows.Row, spec connectorruntime.SessionSpec) (composedForge, error) {
	return memo(&e.mu, &e.composed, func() bool { return e.composed.cf != nil }, func() (composedForge, error) {
		var plumbing *coreGit
		cf, err := e.connectors.CodeForge(row, connectorruntime.ForgeSpec{
			SessionSpec: spec,
			// The Routes name only api.github.com; git and the web are on the row's
			// declared Git remote, which core derives the clone URL and web host from.
			WebBase: row.GitRemote,
			Base:    e.baseBranch,
			Plumbing: func(cloneURL string, cred gitexec.Credential) forge.CodeForge {
				plumbing = &coreGit{
					CodeForge: git.NewGitClient(cloneURL, e.baseBranch, e.userName, e.userEmail, git.WithCredential(cred)),
					e:         e, cloneURL: cloneURL,
					remote: gitexec.NewRemote("github", cloneURL, cred, gitexec.CloneTimeout),
				}
				return plumbing
			},
		})
		if err != nil {
			return composedForge{}, err
		}
		return composedForge{cf: cf, caps: forge.ResolveCodeForge(cf), git: plumbing}, nil
	})
}

// prWrite is forgeWrite for the writes on forge.PRForge.
func (e *execClient) prWrite(verb string, fn func(forge.PRForge) error) error {
	return e.forgeWrite(verb, func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.PRForge == nil {
			return fmt.Errorf("%w: forge.prs", errNoCapability)
		}
		return fn(caps.PRForge)
	})
}

// ledgerSite is the butler Ledger's remote under a routed row: the
// clone URL Compose validated and the row's credential, so the Ledger's git
// carries no gh credential helper. The credential is a source, read by each
// Ledger git call: the site outlives a token refresh.
func (e *execClient) ledgerSite(row backendrows.Row) (backendkit.LedgerSite, error) {
	var site backendkit.LedgerSite
	err := e.forgeGit("reach the Ledger", func(_ forge.CodeForge, _ forge.Capabilities, g *coreGit) error {
		// forgeGit already resolved the credential once, so an unset one fails
		// here at build; each Ledger git call resolves it afresh.
		site = backendkit.LedgerSite{URL: g.cloneURL, Credential: e.connectors.GitCredential(row)}
		return nil
	})
	return site, err
}

// ErrRoutedMergeMethod is why a routed github row refuses a MERGE_METHOD
// other than rebase: the Connector always merges by rebase, so honouring the
// knob is impossible and ignoring it would be silent.
var ErrRoutedMergeMethod = errors.New("MERGE_METHOD must be rebase or unset: the github Connector merges by rebase only")

// requireRouteAndMergeMethod routes first, so a client with no row reports
// ErrNoRoute, not its merge method.
func (e *execClient) requireRouteAndMergeMethod() error {
	if _, err := routeRow(e.connectors); err != nil {
		return err
	}
	return checkRoutedMergeMethod(e.mergeMethod)
}

func checkRoutedMergeMethod(method string) error {
	if method != "" && method != "rebase" {
		return fmt.Errorf("%w (got %q)", ErrRoutedMergeMethod, method)
	}
	return nil
}
