package driver

import (
	"strings"
	"testing"
)

func TestEnvMergeApply(t *testing.T) {
	m := EnvMerge{Env: "PROVIDERS", Into: "CONFIG", Key: "provider"}
	got, err := m.Apply(`{"lsp":false}`, `{"a":{"b":1}}`)
	if err != nil || got != `{"lsp":false,"provider":{"a":{"b":1}}}` {
		t.Errorf("Apply = %q, %v", got, err)
	}
	if got, err := m.Apply("", `{}`); err != nil || got != `{"provider":{}}` {
		t.Errorf("empty into: Apply = %q, %v", got, err)
	}
	for _, bad := range []string{`null`, `[1]`, `"x"`, `{"k":"s3cret"`} {
		if _, err := m.Apply(`{}`, bad); err == nil || !strings.Contains(err.Error(), "PROVIDERS") || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("content %q: err = %v", bad, err)
		}
	}
	if _, err := m.Apply(`[]`, `{}`); err == nil || !strings.Contains(err.Error(), "CONFIG") {
		t.Errorf("bad into: err = %v", err)
	}
}
