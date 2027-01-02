package github

import (
	"fmt"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsandbox"
	"spindrift.dev/launcher/internal/credsource"
	"spindrift.dev/launcher/internal/forge"
)

// connectorOptions carries the transport the host-side Connector loads send
// with and its PublicForTest. It is a test seam, zero in production.
var connectorOptions backendrows.Options

// introspectToken is the Strategy's IntrospectToken, answered by the github
// row's Connector; without a routed row it fails with ErrNoRoute.
func introspectToken(rt *connectorruntime.Runtime, token, repoSlug string) (forge.TokenIntrospection, error) {
	if rt == nil {
		return forge.TokenIntrospection{}, fmt.Errorf("github: %w", connectorruntime.ErrNoRuntime)
	}
	row, err := routeRow(rt)
	if err != nil {
		return forge.TokenIntrospection{}, err
	}
	got, err := introspect(rt.Sandbox(), row, connectorOptions, token, repoSlug)
	return got, noteRouted("introspect the token", err)
}

// introspect loads row's Connector with token as its credential, never the
// host's own, and reads the grant through it. The load is a runtime of its own,
// as a session keeps the Options of the call that opened it.
func introspect(sandbox connectorsandbox.Loader, row backendrows.Row, o backendrows.Options, token, repoSlug string) (got forge.TokenIntrospection, err error) {
	row, target, err := routeTarget(row, repoSlug)
	if err != nil {
		return got, err
	}
	rt := connectorruntime.New(backendrows.NewSet(row), map[string]credsource.Row{row.Name: {Secret: credsource.Static(token)}}, sandbox)
	defer func() { _ = rt.Close() }()
	// introspectToken notes a failure once, under its own verb.
	conn, err := rt.Connector(row, connectorruntime.SessionSpec{Target: target, Record: backend.GitHub.Name, Options: o, NotesOperations: true})
	if err == nil {
		got, err = connectorforge.IntrospectToken(conn, connectorforge.Target{API: target.API, Repo: repoSlug}, token)
	}
	return got, unsupportedWithout(err, "introspect the token", connectorforge.ErrNoTokenGrant)
}
