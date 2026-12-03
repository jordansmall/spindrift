package promptassembly

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/driver"
)

func appendToFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatalf("WriteString: %v", err)
	}
}

// The fixture rows the mechanism tests run against. They stand in for the
// generated table so no test names a row a later release deletes.
const (
	fixtureRemovedName   = "FIXTURE_REMOVED_STEP"
	fixtureRemovedNumber = 9001
	fixtureRemovedToken  = "${" + fixtureRemovedName + "}"

	fixtureReadGithubName  = "FIXTURE_READ_GITHUB_STEP"
	fixtureReadNumber      = 9002
	fixtureReadGithubToken = "${" + fixtureReadGithubName + "}"
	fixtureReadSlotName    = "FIXTURE_READ_STEP"
	fixtureReadSlotToken   = "${" + fixtureReadSlotName + "}"
)

var (
	fixtureRemovedIssue = "#" + strconv.Itoa(fixtureRemovedNumber)
	fixtureReadIssue    = "#" + strconv.Itoa(fixtureReadNumber)
)

// withRemovedFragmentVars swaps the generated removedFragmentVars for rows
// until the test ends. No test that swaps the table runs in parallel, so the
// swap cannot race another reader.
func withRemovedFragmentVars(t *testing.T, rows ...removedFragmentVar) {
	t.Helper()
	orig := removedFragmentVars
	removedFragmentVars = rows
	t.Cleanup(func() { removedFragmentVars = orig })
}

// withFixtureRemovedVars installs one removed row plus the deprecated
// per-backend fills of the FIXTURE_READ issue-read family.
func withFixtureRemovedVars(t *testing.T) {
	t.Helper()
	withRemovedFragmentVars(t,
		removedFragmentVar{fixtureRemovedName, fixtureRemovedNumber, severityRemoved, ""},
		removedFragmentVar{fixtureReadGithubName, fixtureReadNumber, severityDeprecated, fixtureReadSlotName},
		removedFragmentVar{"FIXTURE_READ_LOCAL_STEP", fixtureReadNumber, severityDeprecated, fixtureReadSlotName},
		removedFragmentVar{"FIXTURE_READ_FORGEJO_STEP", fixtureReadNumber, severityDeprecated, fixtureReadSlotName})
}

// issueReadFamily builds a fixture issue-read family for one slot: the shared
// tracker-axis slot row and its unreadable arm. pre is the var stem
// ("FIXTURE_READ"), stem the fragment stem ("issue-read"); bodies are markers
// keyed by pre so each family's output is distinguishable.
func issueReadFamily(pre, stem, slotGate string) ([]FragmentRow, map[string]string) {
	rows := []FragmentRow{
		{Axis: "tracker", Shared: true, Gate: slotGate, Fragment: stem + ".md", Var: pre + "_STEP"},
		{Gate: "ISSUE_TRACKER_LINKS_UNREADABLE", Fragment: stem + "-unreadable.md", Var: pre + "_STEP"},
	}
	files := map[string]string{
		"fragments/" + stem + ".md":            "TRACKER-ARM[" + pre + "]\n",
		"fragments/" + stem + "-unreadable.md": "NO-CLIENT-ARM[" + pre + "]\n",
	}
	return rows, files
}

// removedVarFixture is removedVarRegistry under the fixture removed-var rows.
func removedVarFixture(t *testing.T) (Registry, Env) {
	t.Helper()
	withFixtureRemovedVars(t)
	return removedVarRegistry(t)
}

// removedVarRegistry is a synthetic registry whose issue prompt splices one
// plain fragment (fragments/x.md) and the work issue-read family, with stub
// templates for every prompt file the tests below append a stale token to.
// It leaves removedFragmentVars alone, so a caller picks the rows in force.
func removedVarRegistry(t *testing.T) (Registry, Env) {
	t.Helper()
	rows, files := issueReadFamily("FIXTURE_READ", "issue-read", "ISSUE_TRACKER_LINKS_READABLE")
	rows = append(rows, FragmentRow{Fragment: "x.md", Var: "X_STEP"})
	files["fragments/x.md"] = "x-body\n"
	files["issue-prompt.md"] = "issue ${X_STEP} ${FIXTURE_READ_STEP}\n"
	for _, name := range []string{"worker-prompt.md", "scout-prompt.md", "fix-prompt.md"} {
		files[name] = "stub\n"
	}
	files["butler-prompt.md"] = "butler ${CHORE_PROMPT}\n"
	files["chores/bugs.md"] = "chore\n"
	return syntheticRegistry(t, rows, files)
}

// assembleValidate runs Assemble then Validate with no marker rows, so the
// only possible Validate error is the removed-var reject.
func assembleValidate(t *testing.T, reg Registry, env Env) error {
	t.Helper()
	result, err := Assemble(env, reg)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	_, err = Validate(env, result, nil)
	return err
}

func requireErrContains(t *testing.T, err error, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestAssembleValidateRejectsRemovedFragmentVar(t *testing.T) {
	cases := []struct {
		name   string
		file   string
		agents bool
		output string
	}{
		{"base template", "issue-prompt.md", false, "prompt"},
		{"worker agent prompt", "worker-prompt.md", true, `agent "worker" prompt`},
		{"review prompt", "review-prompt.md", false, "review prompt"},
		{"fragment", "fragments/x.md", false, "prompt"},
		{"agent prompt", "scout-prompt.md", true, `agent "scout" prompt`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg, env := removedVarFixture(t)
			if tc.agents {
				agent := strings.TrimSuffix(tc.file, "-prompt.md")
				env.AgentsJSONTemplate = `{"` + agent + `":{"model":"x"}}`
				env.AgentsPromptFiles = `{"` + agent + `":"` + tc.file + `"}`
			}
			appendToFile(t, filepath.Join(env.PromptsDir, tc.file), "\nstale "+fixtureRemovedToken+"\n")

			err := assembleValidate(t, reg, env)
			if err == nil {
				t.Fatal("Validate() error = nil, want removed-var reject")
			}
			requireErrContains(t, err, tc.output, fixtureRemovedToken, fixtureRemovedIssue, "MIGRATING.md")
		})
	}
}

// The on-disk agent-file path renders prompts separately from renderAgentsJSON
// and must reject a removed token too.
func TestAssembleValidateRejectsRemovedFragmentVarInAgentFile(t *testing.T) {
	dir := t.TempDir()
	writeAgentFile(t, filepath.Join(dir, "scout.md"), "scout")
	reg, env := removedVarFixture(t)
	env.DriverAgentFilesDir = dir
	env.AgentsPromptFiles = `{"scout":"scout-prompt.md"}`
	appendToFile(t, filepath.Join(env.PromptsDir, "scout-prompt.md"), "\nstale "+fixtureRemovedToken+"\n")

	err := assembleValidate(t, reg, env)
	if err == nil {
		t.Fatal("Validate() error = nil, want removed-var reject")
	}
	requireErrContains(t, err, `agent "scout" prompt`, fixtureRemovedToken, fixtureRemovedIssue, "MIGRATING.md")
}

// The chore prompt is a Consumer-overridable file embedded through the
// CHORE_PROMPT var, so it is operator-authored despite arriving as a var.
func TestAssembleValidateRejectsRemovedFragmentVarInChoreFile(t *testing.T) {
	reg, env := removedVarFixture(t)
	butler := butlerEnv()
	butler.PromptsDir = env.PromptsDir
	appendToFile(t, filepath.Join(butler.PromptsDir, "chores", butler.ChoreName+".md"), "\nstale "+fixtureRemovedToken+"\n")

	err := assembleValidate(t, reg, butler)
	if err == nil {
		t.Fatal("Validate() error = nil, want removed-var reject")
	}
	requireErrContains(t, err, fixtureRemovedToken, fixtureRemovedIssue)
}

func TestWriteAssemblyRemovedVarInOverrideIsValidateError(t *testing.T) {
	reg, env := removedVarFixture(t)
	appendToFile(t, filepath.Join(env.PromptsDir, "issue-prompt.md"), "\n"+fixtureRemovedToken+"\n")
	out := writeTestOutputs(t)

	_, err := WriteAssembly(env, reg, driver.NewSet(), nil, testPassthrough(), out, &strings.Builder{})
	var ve *ValidateError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want *ValidateError", err)
	}
	if !strings.Contains(err.Error(), fixtureRemovedToken) {
		t.Errorf("err = %q, want it to name %s", err, fixtureRemovedToken)
	}
	if _, statErr := os.Stat(out.Prompt); !os.IsNotExist(statErr) {
		t.Errorf("prompt file exists (stat err = %v), want absent", statErr)
	}
}

// Untrusted issue and CI text that merely quotes a removed token must not
// wedge the dispatch.
func TestAssembleValidateAllowsRemovedVarInUntrustedText(t *testing.T) {
	cases := []struct {
		name string
		set  func(*Env)
	}{
		{"issue text", func(e *Env) { e.IssueText = "try " + fixtureRemovedToken + " here" }},
		{"issue title", func(e *Env) { e.IssueTitle = "drop " + fixtureRemovedToken }},
		{"ci failure summary", func(e *Env) {
			e.FixPass = 1
			e.CIFailureSummary = "log: " + fixtureRemovedToken + " unresolved"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg, env := removedVarFixture(t)
			tc.set(&env)
			if err := assembleValidate(t, reg, env); err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
		})
	}
}

func TestAssembleValidateAllowsOtherPassThroughTokens(t *testing.T) {
	reg, env := removedVarFixture(t)
	appendToFile(t, filepath.Join(env.PromptsDir, "issue-prompt.md"),
		"\ntoken ${FORGEJO_TOKEN} home ${HOME} partial ${"+fixtureRemovedName+"_X} $"+fixtureRemovedName+"\n")
	if err := assembleValidate(t, reg, env); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
}

// assembleValidateWarnings is assembleValidate for a run expected to pass,
// returning the Validate warnings.
func assembleValidateWarnings(t *testing.T, reg Registry, env Env) []string {
	t.Helper()
	result, err := Assemble(env, reg)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	warnings, err := Validate(env, result, nil)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	return warnings
}

// A deprecated variable is not removed yet, so it never errors; it warns once,
// naming the replacement, however many times or files reference it.
func TestAssembleValidateWarnsOnceOnDeprecatedFragmentVar(t *testing.T) {
	reg, env := removedVarFixture(t)
	appendToFile(t, filepath.Join(env.PromptsDir, "issue-prompt.md"), "\n"+fixtureReadGithubToken+"\n"+fixtureReadGithubToken+"\n")
	appendToFile(t, filepath.Join(env.PromptsDir, "review-prompt.md"), "\n"+fixtureReadGithubToken+"\n")

	warnings := assembleValidateWarnings(t, reg, env)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %q, want exactly one", warnings)
	}
	for _, want := range []string{fixtureReadGithubToken, fixtureReadSlotToken, fixtureReadIssue, "MIGRATING.md"} {
		if !strings.Contains(warnings[0], want) {
			t.Errorf("warning %q missing %q", warnings[0], want)
		}
	}
}

func TestAssembleValidateDeprecatedAndRemovedVarStillErrors(t *testing.T) {
	reg, env := removedVarFixture(t)
	appendToFile(t, filepath.Join(env.PromptsDir, "issue-prompt.md"), "\n"+fixtureReadGithubToken+"\n"+fixtureRemovedToken+"\n")

	err := assembleValidate(t, reg, env)
	if err == nil {
		t.Fatal("Validate() error = nil, want removed-var reject")
	}
	requireErrContains(t, err, fixtureRemovedToken)
}

func TestWriteAssemblyPrintsDeprecatedVarWarning(t *testing.T) {
	reg, env := removedVarFixture(t)
	appendToFile(t, filepath.Join(env.PromptsDir, "issue-prompt.md"), "\n${FIXTURE_READ_LOCAL_STEP}\n")
	w := new(strings.Builder)

	if _, err := WriteAssembly(env, reg, driver.NewSet(), nil, testPassthrough(), writeTestOutputs(t), w); err != nil {
		t.Fatalf("WriteAssembly: %v", err)
	}
	if !strings.Contains(w.String(), "use ${FIXTURE_READ_STEP} instead") {
		t.Errorf("output = %q, want the deprecation warning", w.String())
	}
}

// Consumer view of the shipped table: a prompt override referencing a removed
// variable is rejected naming it, and one referencing a deprecated variable
// still assembles but warns, naming the slot var that replaces it.
func TestRemovedFragmentVarRowsRejectOrWarnAtAssembly(t *testing.T) {
	for _, r := range removedFragmentVars {
		t.Run(r.name, func(t *testing.T) {
			ref := "${" + r.name + "}"
			reg, env := removedVarRegistry(t)
			appendToFile(t, filepath.Join(env.PromptsDir, "issue-prompt.md"), "\n"+ref+"\n")

			switch r.severity {
			case severityRemoved:
				err := assembleValidate(t, reg, env)
				if err == nil {
					t.Fatalf("Validate() error = nil, want a reject naming %s", ref)
				}
				requireErrContains(t, err, ref, "#"+strconv.Itoa(r.issue), "MIGRATING.md")
			case severityDeprecated:
				warnings := assembleValidateWarnings(t, reg, env)
				want := "use ${" + r.replacement + "} instead"
				found := false
				for _, w := range warnings {
					found = found || (strings.Contains(w, ref) && strings.Contains(w, want))
				}
				if !found {
					t.Errorf("warnings = %q, want one naming %s and %q", warnings, ref, want)
				}
			default:
				t.Fatalf("severity %q is neither removed nor deprecated", r.severity)
			}
		})
	}
}
