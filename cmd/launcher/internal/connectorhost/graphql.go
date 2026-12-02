package connectorhost

// nix/regen.nix copies this file whole into sdk/connector/graphql_gen.go:
// keep it self-contained and standard-library only.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// maxBodyKeyEcho bounds an unknown body key quoted in a refusal, so a hostile
// body cannot bloat the audit line.
const maxBodyKeyEcho = 256

// graphQLQuery returns the "query" text of a GraphQL POST body, or says why
// the body is not the plain {"query","variables","operationName"} object.
// It is deliberately strict because the server's JSON parser is not Go's: Go
// matches keys case-insensitively and keeps the last duplicate, so a lenient
// decode could judge one query while the server runs another. Any key
// spelling, duplicate or trailing data that could be read two ways is
// refused. The text is compared as is; there is no GraphQL parser here.
func graphQLQuery(body string) (string, error) {
	errShape := errors.New(`body is not a JSON object with a string "query"`)
	dec := json.NewDecoder(strings.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", errShape
	}
	var query string
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return "", errShape
		}
		if key != "query" && key != "variables" && key != "operationName" {
			if len(key) > maxBodyKeyEcho {
				key = key[:maxBodyKeyEcho] + "..."
			}
			return "", fmt.Errorf("body key %q is not allowed", key)
		}
		if seen[key] {
			return "", fmt.Errorf("body key %q is duplicated", key)
		}
		seen[key] = true
		if key == "query" {
			err = dec.Decode(&query)
		} else {
			var skip json.RawMessage
			err = dec.Decode(&skip)
		}
		if err != nil {
			return "", errShape
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return "", errShape
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", errors.New("body has trailing data after the JSON object")
	}
	if !seen["query"] {
		return "", errShape
	}
	return query, nil
}

// matchDocument returns the first name, in sorted order, whose document is
// query, or "" when none is.
func matchDocument(docs map[string]string, query string) string {
	for _, name := range slices.Sorted(maps.Keys(docs)) {
		if docs[name] == query {
			return name
		}
	}
	return ""
}
