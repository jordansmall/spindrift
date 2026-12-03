package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	bakedOpencodeConfig = `{"formatter":false,"lsp":false}`
	wadsworthProviders  = `{"wadsworth":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://10.0.1.68:8080/v1"},"models":{"glm-5.3-flash":{"limit":{"context":131072,"output":16384}}}}}`
)

func opencodeMergeFixture(t *testing.T, providers string) *fixture {
	t.Helper()
	f := newFixture(t)
	f.useDriver("opencode")
	f.knobs["OPENCODE_CONFIG_CONTENT"] = bakedOpencodeConfig
	if providers != "" {
		f.knobs["OPENCODE_PROVIDERS_CONTENT"] = providers
	}
	return f
}

func TestDriverEnvMerge_ProvidersLandUnderProviderWithPinsIntact(t *testing.T) {
	f := opencodeMergeFixture(t, wadsworthProviders)
	f.run()
	var got struct {
		Formatter *bool           `json:"formatter"`
		LSP       *bool           `json:"lsp"`
		Provider  json.RawMessage `json:"provider"`
	}
	if err := json.Unmarshal([]byte(f.knobs["OPENCODE_CONFIG_CONTENT"]), &got); err != nil {
		t.Fatalf("OPENCODE_CONFIG_CONTENT not JSON: %v", err)
	}
	if got.Formatter == nil || *got.Formatter || got.LSP == nil || *got.LSP {
		t.Errorf("formatter/lsp pins lost: %s", f.knobs["OPENCODE_CONFIG_CONTENT"])
	}
	if string(got.Provider) != wadsworthProviders {
		t.Errorf("provider = %s, want %s", got.Provider, wadsworthProviders)
	}
}

func TestDriverEnvMerge_UnsetKnobLeavesConfigByteIdentical(t *testing.T) {
	for _, knob := range []string{"", "  "} {
		f := opencodeMergeFixture(t, "")
		if knob != "" {
			f.knobs["OPENCODE_PROVIDERS_CONTENT"] = knob
		}
		f.run()
		if got := f.knobs["OPENCODE_CONFIG_CONTENT"]; got != bakedOpencodeConfig {
			t.Errorf("knob %q: OPENCODE_CONFIG_CONTENT = %q, want baked value", knob, got)
		}
	}
}

func TestDriverEnvMerge_InvalidKnobIsFatalAndNeverEchoed(t *testing.T) {
	for name, content := range map[string]string{
		"not json":   `{"apiKey":"s3cret-key"`,
		"array":      `["s3cret-key"]`,
		"null":       `null`,
		"scalar":     `"s3cret-key"`,
		"bare words": `s3cret-key`,
	} {
		t.Run(name, func(t *testing.T) {
			f := opencodeMergeFixture(t, content)
			_, err := run(f.in, f.env, f.d)
			if err == nil || !strings.Contains(err.Error(), "OPENCODE_PROVIDERS_CONTENT") {
				t.Fatalf("error = %v, want one naming OPENCODE_PROVIDERS_CONTENT", err)
			}
			if strings.Contains(err.Error(), "s3cret-key") {
				t.Errorf("error echoes the knob's content: %v", err)
			}
			if len(f.calls) != 0 {
				t.Errorf("orchestrator ran %d times with a broken config", len(f.calls))
			}
		})
	}
}

func TestDriverEnvMerge_DriverWithoutMergesIgnoresTheKnob(t *testing.T) {
	f := newFixture(t)
	f.knobs["OPENCODE_PROVIDERS_CONTENT"] = `not json`
	f.knobs["OPENCODE_CONFIG_CONTENT"] = bakedOpencodeConfig
	f.run()
	if got := f.knobs["OPENCODE_CONFIG_CONTENT"]; got != bakedOpencodeConfig {
		t.Errorf("OPENCODE_CONFIG_CONTENT = %q", got)
	}
}
