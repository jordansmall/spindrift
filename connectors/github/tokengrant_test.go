package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

func TestTokenGrantOAuthScopes(t *testing.T) {
	for name, tc := range map[string]struct {
		prefix, header string
		present, write bool
		scopes         []string
	}{
		"classic repo":          {"ghp_", "read:org, repo", true, true, []string{"read:org", "repo"}},
		"classic public_repo":   {"ghp_", "public_repo", true, true, []string{"public_repo"}},
		"oauth public_repo":     {"gho_", "public_repo", true, true, []string{"public_repo"}},
		"classic read only":     {"ghp_", "read:org", true, false, []string{"read:org"}},
		"no scopes":             {"ghp_", "", true, false, nil},
		"header absent":         {"ghp_", "", false, false, nil},
		"similar scope is not":  {"gho_", "repo:status, repository_hooks", true, false, []string{"repo:status", "repository_hooks"}},
		"scope list is trimmed": {"gho_", "  notifications ,repo  ", true, true, []string{"notifications", "repo"}},
	} {
		t.Run(name, func(t *testing.T) {
			resp := ok(`{"data":{"viewer":{"login":"bot"}}}`)
			if tc.present {
				resp.Header = map[string]string{"X-OAuth-Scopes": tc.header}
			}
			got := stub(t, map[string]connector.Response{graphqlURL: resp})
			g, err := tokenGrant(ftgt, tc.prefix)
			if want := (forge.Grant{Introspectable: true, WriteCapable: tc.write, Scopes: tc.scopes}); err != nil || !reflect.DeepEqual(g, want) {
				t.Fatalf("tokenGrant = %+v, %v; want %+v", g, err, want)
			}
			if len(*got) != 1 || (*got)[0].Method != "POST" || !strings.Contains((*got)[0].Body, "viewer") {
				t.Errorf("requests %+v; want one POST /graphql viewer query", *got)
			}
		})
	}
}

func TestTokenGrantNotIntrospectableMakesNoRequest(t *testing.T) {
	for _, prefix := range []string{"github_", "", "xyz_", "ghu_", "ghs_"} {
		got := stub(t, nil)
		g, err := tokenGrant(ftgt, prefix)
		if err != nil || !reflect.DeepEqual(g, forge.Grant{Reason: notIntrospectableReason}) {
			t.Errorf("%q: tokenGrant = %+v, %v; want not introspectable with the reason", prefix, g, err)
		}
		if len(*got) != 0 {
			t.Errorf("%q: sent %+v, want no request", prefix, *got)
		}
	}
}

func TestTokenGrantNon2xxIsAnError(t *testing.T) {
	for _, prefix := range []string{"ghp_", "gho_"} {
		stub(t, map[string]connector.Response{
			graphqlURL: {Status: 401, Body: []byte("{}")},
		})
		_, err := tokenGrant(ftgt, prefix)
		var ce *connector.Error
		if err == nil || !errors.As(err, &ce) || ce.Class != connector.Auth {
			t.Errorf("%q: err = %v, want an auth-class error", prefix, err)
		}
	}
}
