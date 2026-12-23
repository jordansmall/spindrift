package doctor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
)

func decodeRuntimeResult(t *testing.T, results []Result) (raw string, doc RuntimeResult) {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteRuntimeResult(&buf, RuntimeResultOf(results)); err != nil {
		t.Fatal(err)
	}
	raw = buf.String()
	if strings.Count(raw, "\n") != 1 || !strings.HasSuffix(raw, "\n") {
		t.Fatalf("want exactly one newline-terminated line, got %q", raw)
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	if doc.V != 1 {
		t.Errorf("v = %d, want 1", doc.V)
	}
	return raw, doc
}

func TestWriteRuntimeResult_Outcomes(t *testing.T) {
	req := func(name, remedy string) Check { return Check{Name: name, Tier: Required, Remedy: remedy} }
	adv := func(name, remedy string) Check { return Check{Name: name, Tier: Advisory, Remedy: remedy} }
	said := Check{Name: "said", Tier: Required, Remedy: "unused", SuccessMsg: func(o any) string { return fmt.Sprintf("said %v", o) }}
	results := []Result{
		{Check: req("ok", "unused")},
		{Check: said, Output: "hi"},
		{Check: req("broken", "fix it"), Err: errors.New("boom")},
		{Check: req("same", "boom2"), Err: errors.New("boom2")},
		{Check: adv("soft", "try"), Err: errors.New("meh")},
		{Check: req("degraded", "retry"), Err: fmt.Errorf("probe unsure: %w", ErrDegraded)},
		{Check: req("later", "fill in"), Err: fmt.Errorf("gap: %w", ErrPending)},
		{Check: req("nope", "unused"), Err: fmt.Errorf("no cli: %w", backendkit.ErrUnsupported)},
	}
	raw, doc := decodeRuntimeResult(t, results)
	if doc.Pass {
		t.Errorf("pass = true, want false: a Required failure is blocking")
	}
	want := []RuntimeRow{
		{"ok", OutcomePass, "", ""},
		{"said", OutcomePass, "said hi", ""},
		{"broken", OutcomeFail, "boom", "fix it"},
		{"same", OutcomeFail, "boom2", ""},
		{"soft", OutcomeAdvisory, "meh", "try"},
		{"degraded", OutcomeAdvisory, "probe unsure", "retry"},
		{"later", OutcomePending, "gap", "fill in"},
		{"nope", OutcomeUnsupported, "no cli", ""},
	}
	if len(doc.Rows) != len(want) {
		t.Fatalf("rows = %+v, want %+v", doc.Rows, want)
	}
	for i := range want {
		if doc.Rows[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, doc.Rows[i], want[i])
		}
	}
	for _, key := range []string{`"name"`, `"outcome"`, `"output"`, `"remedy"`} {
		if strings.Count(raw, key) != len(want) {
			t.Errorf("key %s not present in every row: %s", key, raw)
		}
	}
}

func TestWriteRuntimeResult_PassesWithoutBlockingRow(t *testing.T) {
	_, doc := decodeRuntimeResult(t, []Result{
		{Check: Check{Name: "a", Tier: Required}},
		{Check: Check{Name: "b", Tier: Advisory}, Err: errors.New("soft")},
	})
	if !doc.Pass {
		t.Error("pass = false, want true: no blocking row")
	}
}

func TestWriteRuntimeResult_EmptyRowsIsArray(t *testing.T) {
	for _, in := range [][]Result{nil, {}} {
		var buf bytes.Buffer
		if err := WriteRuntimeResult(&buf, RuntimeResultOf(in)); err != nil {
			t.Fatal(err)
		}
		if want := `{"v":1,"pass":true,"rows":[]}` + "\n"; buf.String() != want {
			t.Errorf("got %q, want %q", buf.String(), want)
		}
	}
}

func TestRuntimeOutcomes_MatchEveryClassification(t *testing.T) {
	_, doc := decodeRuntimeResult(t, []Result{
		{Check: Check{Name: "a", Tier: Required}},
		{Check: Check{Name: "b", Tier: Required}, Err: errors.New("x")},
		{Check: Check{Name: "c", Tier: Advisory}, Err: errors.New("x")},
		{Check: Check{Name: "d", Tier: Required}, Err: fmt.Errorf("x: %w", ErrPending)},
		{Check: Check{Name: "e", Tier: Required}, Err: fmt.Errorf("x: %w", backendkit.ErrUnsupported)},
	})
	seen := map[Outcome]bool{}
	for _, r := range doc.Rows {
		seen[r.Outcome] = true
	}
	for _, o := range RuntimeOutcomes() {
		if !seen[o] {
			t.Errorf("RuntimeOutcomes lists %q but no row classifies as it", o)
		}
	}
	if len(RuntimeOutcomes()) != len(seen) {
		t.Errorf("RuntimeOutcomes = %v, rows yield %v", RuntimeOutcomes(), seen)
	}
}
