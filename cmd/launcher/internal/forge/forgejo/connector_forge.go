package forgejo

import (
	"errors"
	"fmt"
	"net/http"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/git"
	"spindrift.dev/launcher/internal/gitexec"
)

// ErrMergeMethod is why a forgejo row refuses a MERGE_METHOD
// other than rebase: the Connector always merges by rebase, so honouring the
// knob is impossible and ignoring it would be silent.
var ErrMergeMethod = errors.New("MERGE_METHOD must be rebase or unset: the forgejo Connector merges by rebase only")

// connectorClient is the transport the Connector's requests go over; nil means
// the default client. A test seam, as a real host reaches the real instance.
var connectorClient *http.Client

// ErrNoConnectorRow is why neither forgejo's Code Forge nor its issue tracker
// can be built without a forgejo backend row: both run only through the
// Connector.
var ErrNoConnectorRow = errors.New("forgejo runs only through its Connector, which needs a forgejo backend row with a usable base")

// connectorRow is the forgejo backend row of rt that both halves are built from.
// Otherwise it returns ErrNoConnectorRow, wrapping the row set's base error
// when that is why the row is absent.
func connectorRow(rt *connectorruntime.Runtime) (backendrows.Row, error) {
	if row, ok := rt.Row(backend.Forgejo.Name); ok {
		return row, nil
	}
	if baseErr := rt.BaseError(backend.Forgejo.Name); baseErr != nil {
		return backendrows.Row{}, fmt.Errorf("%w: %w", ErrNoConnectorRow, baseErr)
	}
	return backendrows.Row{}, ErrNoConnectorRow
}

// connectorSession is the row, routed to the repo, and the session spec that the
// forge and the version read both open their Connector with. Sharing it keeps
// them in one session, so the version read loads no second Connector.
func connectorSession(row backendrows.Row, s backendkit.Shared, k Knobs) (backendrows.Row, connectorruntime.SessionSpec) {
	row.Routes = connectortracker.Routes(row.Routes, s.RepoSlug)
	return row, sessionSpec(s, k)
}

// newConnectorCodeForge composes the Code Forge from row's Connector and the
// capabilities its handshake advertises, with core's own git doing every git
// operation. Every failure is returned as is: the forge never falls back to a
// native adapter. The Connector and core's git both read FORGEJO_TOKEN at each
// use, so a token rotated mid-run reaches the next request and the next push.
// The runtime reloads a dead Connector, so the forge may live as long as a
// daemon, and it shares the Connector with the tracker of the same row. A
// failed load or compose, and each failed Connector call of the built forge,
// is recorded in the connectorrecord .log.
func newConnectorCodeForge(row backendrows.Row, s backendkit.Shared, k Knobs) (forge.CodeForge, error) {
	if s.MergeMethod != "" && s.MergeMethod != "rebase" {
		return nil, fmt.Errorf("%w (got %q)", ErrMergeMethod, s.MergeMethod)
	}
	row, spec := connectorSession(row, s, k)
	return s.Connectors.CodeForge(row, connectorruntime.ForgeSpec{
		SessionSpec: spec,
		WebBase:     row.GitRemote,
		Base:        s.BaseBranch,
		Plumbing: func(cloneURL string, cred gitexec.Credential) forge.CodeForge {
			return git.NewGitClient(cloneURL, s.BaseBranch, s.GitUserName, s.GitUserEmail, git.WithCredential(cred))
		},
	})
}

// serverVersion is the Strategy's ServerVersion: the instance's version read
// through the row's Connector, in the session the forge and the version read
// share so it loads no second Connector. A Connector that does not declare
// forge.serverVersion returns connectorforge.ErrNoServerVersion.
func serverVersion(s backendkit.Shared, l backendkit.Lookup) (forge.ServerVersion, error) {
	k, err := ReadKnobs(l)
	if err != nil {
		return forge.ServerVersion{}, err
	}
	if s.Connectors == nil {
		return forge.ServerVersion{}, fmt.Errorf("forgejo: %w", connectorruntime.ErrNoRuntime)
	}
	row, err := connectorRow(s.Connectors)
	if err != nil {
		return forge.ServerVersion{}, err
	}
	row, spec := connectorSession(row, s, k)
	conn, err := s.Connectors.Connector(row, spec)
	if err != nil {
		return forge.ServerVersion{}, err
	}
	return connectorforge.ServerVersion(conn, connectorforge.Target{API: spec.Target.API, Repo: spec.Target.Repo})
}
