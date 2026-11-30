package backendrows_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/connectorhost"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBaselineMatchesGolden(t *testing.T) {
	t.Parallel()
	got, err := backendrows.Baseline(readTestdata(t, "baseline-rows.json"))
	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	if want := readTestdata(t, "baseline.golden.json"); !bytes.Equal(got, want) {
		t.Errorf("baseline differs from testdata/baseline.golden.json\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestBaselineRefusesAnEmptyDocument(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "[]", "null"} {
		if got, err := backendrows.Baseline(json.RawMessage(raw)); err == nil {
			t.Errorf("Baseline(%q) = %s, want an error", raw, got)
		}
	}
}

// What Baseline writes must read back as an accepted baseline that diffs clean
// against the rows it came from, in the shape lib's Nix reader decodes.
func TestBaselineRoundTripsToNoChangeAndNoWidening(t *testing.T) {
	t.Parallel()
	raw := readTestdata(t, "baseline-rows.json")
	out, err := backendrows.Baseline(raw)
	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	var rows []backendrows.Row
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	var entries map[string]map[string]json.RawMessage
	if err := json.Unmarshal(out, &entries); err != nil {
		t.Fatalf("written file is not JSON: %v", err)
	}
	for _, row := range rows {
		entry, ok := entries[row.Name]
		if !ok {
			t.Fatalf("no entry for %q", row.Name)
		}
		var routes []connectorhost.Route
		if err := json.Unmarshal(entry["routes"], &routes); err != nil {
			t.Fatalf("%s routes: %v", row.Name, err)
		}
		delete(entry, "routes")
		grantJSON, _ := json.Marshal(entry)
		var grant backendrows.Grant
		dec := json.NewDecoder(bytes.NewReader(grantJSON))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&grant); err != nil {
			t.Fatalf("%s grant: %v", row.Name, err)
		}
		row.AcceptedRoutes, row.AcceptedGrant = routes, &grant
		if c := row.GrantChanges(); len(c) != 0 {
			t.Errorf("%s: grant changes %v, want none", row.Name, c)
		}
		if w := row.Widening(); len(w) != 0 {
			t.Errorf("%s: widening %v, want none", row.Name, w)
		}
	}
}

func TestMergeBaselineWithNoFileMatchesBaseline(t *testing.T) {
	t.Parallel()
	row := backendrows.Row{Name: "zeta", CredentialEnv: "ZETA_TOKEN", Routes: []connectorhost.Route{{Method: "GET", Host: "api.zeta.example", Path: "/v1"}}}
	raw, _ := json.Marshal([]backendrows.Row{row})
	want, err := backendrows.Baseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, existing := range []string{"", "  \n"} {
		got, err := backendrows.MergeBaseline([]byte(existing), row)
		if err != nil {
			t.Fatalf("MergeBaseline(%q): %v", existing, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("MergeBaseline(%q) = %s, want %s", existing, got, want)
		}
	}
}

// Another Connector's entry survives untouched; this Connector's entry is
// inserted in key order or replaces its own.
func TestMergeBaselineKeepsOtherEntriesAndReplacesOwn(t *testing.T) {
	t.Parallel()
	existing := []byte(`{
  "jira": {"credentialEnv": "JIRA_API_TOKEN", "routes": []},
  "zeta": {"credentialEnv": "STALE", "routes": []}
}
`)
	row := backendrows.Row{Name: "fixture", CredentialEnv: "FIXTURE_TOKEN", Routes: []connectorhost.Route{{Method: "GET", Host: "h", Path: "/p"}}}
	got, err := backendrows.MergeBaseline(existing, row)
	if err != nil {
		t.Fatal(err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(got, &entries); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, got)
	}
	if string(entries["jira"]) != `{"credentialEnv": "JIRA_API_TOKEN", "routes": []}` || string(entries["zeta"]) != `{"credentialEnv": "STALE", "routes": []}` {
		t.Errorf("other entries changed:\n%s", got)
	}
	if !bytes.Contains(entries["fixture"], []byte(`"credentialEnv": "FIXTURE_TOKEN"`)) {
		t.Errorf("fixture entry missing:\n%s", got)
	}
	if i, j := bytes.Index(got, []byte(`"fixture"`)), bytes.Index(got, []byte(`"jira"`)); i > j {
		t.Errorf("keys not sorted:\n%s", got)
	}

	row.Name, row.CredentialEnv = "zeta", "ZETA_TOKEN"
	got, err = backendrows.MergeBaseline(existing, row)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte("STALE")) || !bytes.Contains(got, []byte("ZETA_TOKEN")) {
		t.Errorf("own entry not replaced:\n%s", got)
	}
}

func TestMergeBaselineRefusesANonObjectFile(t *testing.T) {
	t.Parallel()
	for _, existing := range []string{"[]", "null", "{", `"x"`} {
		if got, err := backendrows.MergeBaseline([]byte(existing), backendrows.Row{Name: "x"}); err == nil {
			t.Errorf("MergeBaseline(%q) = %s, want an error", existing, got)
		}
	}
}

func TestMergeBaselineMalformedJSONCarriesTheParseError(t *testing.T) {
	t.Parallel()
	_, err := backendrows.MergeBaseline([]byte("{"), backendrows.Row{Name: "x"})
	var syn *json.SyntaxError
	if !errors.As(err, &syn) {
		t.Errorf("err = %v, want it to wrap the JSON parse error", err)
	}
}
