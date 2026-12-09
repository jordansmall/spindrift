package connectorforge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

func TestServerVersionAnswers(t *testing.T) {
	t.Parallel()
	var method string
	var sent []byte
	call := func(_ context.Context, m string, params, result any) error {
		method = m
		sent, _ = json.Marshal(params)
		return json.Unmarshal([]byte(`{"version":"15.0.1+gitea-1.22.0","major":15}`), result)
	}
	got, err := serverVersion(checked(call), []string{capServerVersion}, testTarget)
	if err != nil || got != (forge.ServerVersion{Version: "15.0.1+gitea-1.22.0", Major: 15}) {
		t.Fatalf("serverVersion = %+v, %v", got, err)
	}
	if method != "forge.serverVersion" {
		t.Errorf("method = %q", method)
	}
	if want := `{"target":{"api":"` + testTarget.API + `","repo":"` + testTarget.Repo + `"}}`; string(sent) != want {
		t.Errorf("params = %s, want %s", sent, want)
	}
}

func TestServerVersionUnadvertisedIsErrNoServerVersion(t *testing.T) {
	t.Parallel()
	call := func(context.Context, string, any, any) error {
		t.Fatal("called a Connector that does not declare forge.serverVersion")
		return nil
	}
	_, err := serverVersion(checked(call), []string{capProbe}, testTarget)
	if !errors.Is(err, ErrNoServerVersion) {
		t.Fatalf("err = %v, want ErrNoServerVersion", err)
	}
}

func TestServerVersionPassesTheConnectorsErrorThrough(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	call := func(context.Context, string, any, any) error { return boom }
	_, err := serverVersion(checked(call), []string{capServerVersion}, testTarget)
	if !errors.Is(err, boom) || errors.Is(err, ErrNoServerVersion) {
		t.Fatalf("err = %v, want the Connector's own error", err)
	}
}

func TestServerVersionRefusesAMalformedAnswer(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{
		"empty version":    `{"version":"","major":15}`,
		"missing version":  `{"major":15}`,
		"negative major":   `{"version":"15.0.0","major":-1}`,
		"overlong version": `{"version":"` + strings.Repeat("1", maxVersionLen+1) + `","major":15}`,
		"escape sequence":  `{"version":"14.0.0\u001b]0;pwned\u0007\u001b[2J","major":14}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := serverVersion(checked(grantCall(raw)), []string{capServerVersion}, testTarget)
			if !errors.Is(err, ErrAnswer) {
				t.Errorf("err = %v, want ErrAnswer", err)
			}
		})
	}
}
