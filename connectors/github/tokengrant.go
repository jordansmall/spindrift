package main

import (
	"strings"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

// notIntrospectableReason is the Connector write gate's explanation for a
// GitHub token whose grants cannot be determined. Core renders it verbatim.
const notIntrospectableReason = "e.g. a fine-grained PAT, whose granted permissions GitHub exposes no endpoint to introspect"

// writeScopes are the classic/OAuth scopes granting repository write access;
// classic tokens have no read-only variant of repo access.
var writeScopes = map[string]bool{"repo": true, "public_repo": true}

// viewerQuery is the cheapest authenticated read; only its X-OAuth-Scopes
// response header is used.
const viewerQuery = `{viewer{login}}`

// tokenGrant reports what the token the host attached may do. The host sends
// only the token's prefix up to its first "_", so a fine-grained PAT
// (github_pat_...) arrives as "github_". Classic and OAuth tokens signal write
// capability in X-OAuth-Scopes, read over the already-declared `POST /graphql`.
// Any other shape, an App installation token (ghs_) included, is not
// introspectable.
func tokenGrant(t forge.Target, prefix string) (forge.Grant, error) {
	switch prefix {
	case "ghp_", "gho_":
		if err := graphql(t.API, viewerQuery, map[string]any{}, nil); err != nil {
			return forge.Grant{}, err
		}
		// Absent or empty scopes grant nothing, so neither is an error.
		value, _ := connector.ResponseHeader("X-OAuth-Scopes")
		var scopes []string
		write := false
		for _, s := range strings.Split(value, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			scopes = append(scopes, s)
			write = write || writeScopes[s]
		}
		return forge.Grant{Introspectable: true, WriteCapable: write, Scopes: scopes}, nil
	}
	return forge.Grant{Reason: notIntrospectableReason}, nil
}
