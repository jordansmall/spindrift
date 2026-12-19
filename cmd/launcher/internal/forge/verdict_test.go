package forge_test

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
)

// TestFamilyLabels verifies the single label-family switch (issue #3872):
// LabelsConfigured passes the caller's configured labels through unchanged,
// LabelsResearch always returns the fixed research family regardless of what
// configured carries, and LabelsNone (the butler, ADR 0056) always returns
// the zero DispatchLabels -- it carries no lifecycle labels of its own.
func TestFamilyLabels(t *testing.T) {
	configured := forge.DispatchLabels{
		Dispatchable: "ready-for-agent",
		InProgress:   "agent-in-progress",
		Complete:     "agent-complete",
		Failed:       "agent-failed",
	}
	if got := forge.FamilyLabels(dispatchkind.LabelsConfigured, configured); got != configured {
		t.Errorf("FamilyLabels(LabelsConfigured, %+v) = %+v, want it unchanged", configured, got)
	}
	want := forge.ResearchDispatchLabels()
	if got := forge.FamilyLabels(dispatchkind.LabelsResearch, configured); got != want {
		t.Errorf("FamilyLabels(LabelsResearch, %+v) = %+v, want %+v", configured, got, want)
	}
	if got := forge.FamilyLabels(dispatchkind.LabelsNone, configured); got != (forge.DispatchLabels{}) {
		t.Errorf("FamilyLabels(LabelsNone, %+v) = %+v, want the zero value", configured, got)
	}
}

// TestFamilyLabelsUnknownFamilyPanics guards against a new
// dispatchkind.LabelFamily value silently borrowing work's labels: it must be
// wired into FamilyLabels explicitly instead. The zero value counts as
// unknown too, so a Descriptor that omits Labels panics as well.
func TestFamilyLabelsUnknownFamilyPanics(t *testing.T) {
	for _, f := range []dispatchkind.LabelFamily{0, 99} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("FamilyLabels(%d) did not panic", f)
				}
			}()
			forge.FamilyLabels(f, forge.DispatchLabels{})
		}()
	}
}

func TestParseVerdict(t *testing.T) {
	vl := forge.ResearchVerdictLabels()
	cases := []struct {
		status string
		want   forge.Verdict
		wantOK bool
	}{
		{"recommend", forge.Recommend, true},
		{"reject", forge.Reject, true},
		{"unclear", forge.Unclear, true},
		{"blocked", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := vl.Parse(c.status)
		if ok != c.wantOK {
			t.Errorf("Parse(%q) ok = %v, want %v", c.status, ok, c.wantOK)
			continue
		}
		if ok && got != c.want {
			t.Errorf("Parse(%q) = %v, want %v", c.status, got, c.want)
		}
	}
}

// The compiled-default verdict set matches ADR 0022.
func TestResearchVerdictLabels_DefaultSet(t *testing.T) {
	vl := forge.ResearchVerdictLabels()

	for _, c := range []struct {
		status string
		want   forge.Verdict
	}{
		{"recommend", forge.Recommend},
		{"reject", forge.Reject},
		{"unclear", forge.Unclear},
	} {
		got, ok := vl.Parse(c.status)
		if !ok || got != c.want {
			t.Errorf("Parse(%q) = %v, %v, want %v, true", c.status, got, ok, c.want)
		}
	}

	wantLabels := map[forge.Verdict]string{
		forge.Recommend: "agent-research-recommend",
		forge.Reject:    "agent-research-reject",
		forge.Unclear:   "agent-research-unclear",
	}
	for verdict, want := range wantLabels {
		if got := vl.Label(verdict); got != want {
			t.Errorf("Label(%v) = %q, want %q", verdict, got, want)
		}
	}

	for _, status := range []string{"blocked", "bogus"} {
		if _, ok := vl.Parse(status); ok {
			t.Errorf("Parse(%q) ok = true, want false", status)
		}
	}
}

// TestParseResearchVerdicts_Corpus runs the case file shared with
// nix/checks/research-verdicts.nix, so ParseResearchVerdicts and
// lib/research-verdicts.nix's parse agree on every row. A row with default set
// expects the compiled-in registry instead of spelling it out.
func TestParseResearchVerdicts_Corpus(t *testing.T) {
	data, err := os.ReadFile("testdata/research-verdict-cases.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	type entry struct {
		Verdict     string `json:"verdict"`
		Label       string `json:"label"`
		Description string `json:"description"`
	}
	var rows []struct {
		Name    string  `json:"name"`
		Input   string  `json:"input"`
		Default bool    `json:"default"`
		Want    []entry `json:"want"`
		Error   string  `json:"error"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("corpus is empty")
	}

	toEntries := func(vl forge.VerdictLabels) []entry {
		var out []entry
		for _, e := range vl.Entries() {
			out = append(out, entry{string(e.Verdict), e.Label, e.Description})
		}
		return out
	}
	for _, c := range rows {
		t.Run(c.Name, func(t *testing.T) {
			vl, err := forge.ParseResearchVerdicts(c.Input)
			if c.Error != "" {
				if err == nil {
					t.Fatalf("ParseResearchVerdicts(%q) err = nil, want an error containing %q", c.Input, c.Error)
				}
				if !strings.Contains(err.Error(), c.Error) {
					t.Fatalf("ParseResearchVerdicts(%q) err = %q, want it to contain %q", c.Input, err.Error(), c.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseResearchVerdicts(%q) err = %v, want nil", c.Input, err)
			}
			want := c.Want
			if c.Default {
				want = toEntries(forge.ResearchVerdictLabels())
			}
			if got := toEntries(vl); !reflect.DeepEqual(got, want) {
				t.Fatalf("ParseResearchVerdicts(%q) = %+v, want %+v", c.Input, got, want)
			}
			if !c.Default && !slices.ContainsFunc(want, func(e entry) bool { return e.Verdict == "recommend" }) {
				if _, ok := vl.Parse("recommend"); ok {
					t.Fatal("Parse(recommend) ok = true, want false (not part of the custom set)")
				}
			}
		})
	}
}

const verdictPromptTemplate = "Verdicts:\n<!-- RESEARCH_VERDICT_BULLETS -->\n\n" +
	"1. **Verdict** — `<RESEARCH_VERDICT_ENUM>`, plus a rationale.\n" +
	"SPINDRIFT_OUTCOME status=<${RESEARCH_STATUS_ENUM}> note=<x>\n"

func TestRenderPromptDefaultSet(t *testing.T) {
	got := forge.ResearchVerdictLabels().RenderPrompt(verdictPromptTemplate)
	want := "Verdicts:\n" +
		"- `recommend` — true and worth its cost, now enriched with real context; promote it.\n" +
		"- `reject` — false positive, not worth doing, or a duplicate. Name the duplicate issue by number in your rationale; duplicate is a reason under `reject`, not a separate verdict.\n" +
		"- `unclear` — relevance can't be determined without a human's answer.\n\n" +
		"1. **Verdict** — `recommend` / `reject` / `unclear`, plus a rationale.\n" +
		"SPINDRIFT_OUTCOME status=<recommend|reject|unclear> note=<x>\n"
	if got != want {
		t.Errorf("RenderPrompt =\n%s\nwant\n%s", got, want)
	}
}

func TestRenderPromptCustomSet(t *testing.T) {
	labels, err := forge.ParseResearchVerdicts(`[{"verdict":"accept","label":"l-a","description":"take it"},{"verdict":"decline","label":"l-d"}]`)
	if err != nil {
		t.Fatalf("ParseResearchVerdicts: %v", err)
	}
	got := labels.RenderPrompt(verdictPromptTemplate)
	want := "Verdicts:\n" +
		"- `accept` — take it\n" +
		"- `decline` — \n\n" +
		"1. **Verdict** — `accept` / `decline`, plus a rationale.\n" +
		"SPINDRIFT_OUTCOME status=<accept|decline> note=<x>\n"
	if got != want {
		t.Errorf("RenderPrompt =\n%s\nwant\n%s", got, want)
	}
}

func TestRenderPromptNoMarkersIsNoOp(t *testing.T) {
	text := "plain prompt with status=<recommend|reject|unclear> and `reject`\n"
	if got := forge.ResearchVerdictLabels().RenderPrompt(text); got != text {
		t.Errorf("RenderPrompt changed marker-free text:\n%s", got)
	}
	if forge.HasVerdictTargets(text) {
		t.Error("HasVerdictTargets = true for marker-free text")
	}
	if !forge.HasVerdictTargets(verdictPromptTemplate) {
		t.Error("HasVerdictTargets = false for a templated prompt")
	}
}

func TestRenderPromptIdempotent(t *testing.T) {
	labels := forge.ResearchVerdictLabels()
	once := labels.RenderPrompt(verdictPromptTemplate)
	if twice := labels.RenderPrompt(once); twice != once {
		t.Errorf("second RenderPrompt changed the text:\n%s", twice)
	}
	if forge.HasVerdictTargets(once) {
		t.Error("rendered text still carries a target")
	}
}
