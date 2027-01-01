package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/term"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/connectorsetup"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/secretcmd"
)

// MODEL must match the fixture's schema default and not regress to opus-4-8
// or an older release (issue #2240). SCOUT_MODEL, REVIEW_MODEL, FILER_MODEL and
// WORKER_MODEL are generated into the fixture (defaultmodels_gen_test.go) and
// must be asserted too (issue #2514).
func TestSchemaFlags_DefaultModelsMatchFixture(t *testing.T) {
	for env, want := range expectedDefaultModels {
		t.Run(env, func(t *testing.T) {
			for _, e := range inputdoc.SchemaFlags {
				if e.Env == env {
					if e.Dflt != want {
						t.Errorf("%s default = %q, want %q", env, e.Dflt, want)
					}
					return
				}
			}
			t.Fatalf("%s entry not found in inputdoc.SchemaFlags", env)
		})
	}
}

// Issue #2145 slice A made bwrap-unshare-net a presence-style bool, not a
// string.
func TestSchemaFlags_BwrapUnshareNetIsBool(t *testing.T) {
	for _, e := range inputdoc.SchemaFlags {
		if e.Flag == "bwrap-unshare-net" {
			if e.Kind != "bool" {
				t.Errorf("bwrap-unshare-net kind = %q, want %q", e.Kind, "bool")
			}
			return
		}
	}
	t.Fatal("bwrap-unshare-net entry not found in inputdoc.SchemaFlags")
}

// The settingsPath comes from spindriftPromptDir in lib/env-schema.nix,
// which declares flakeOption = true with nixSubPath = "promptDir" (issue
// #2200 slice 1).
func TestSchemaFlags_PromptDirSettingsPath(t *testing.T) {
	for _, e := range inputdoc.SchemaFlags {
		if e.Env == "SPINDRIFT_PROMPT_DIR" {
			if e.SettingsPath != "agents.promptDir" {
				t.Errorf("SPINDRIFT_PROMPT_DIR settingsPath = %q, want %q", e.SettingsPath, "agents.promptDir")
			}
			return
		}
	}
	t.Fatal("SPINDRIFT_PROMPT_DIR entry not found in inputdoc.SchemaFlags")
}

// A Driver-valued knob's settingsPath is its placed path (lib/driver-map.nix
// placedPath, ADR 0064), not the deprecated top-level agents.models.* one
// (issue #6141).
func TestSchemaFlags_ModelSettingsPathIsPlaced(t *testing.T) {
	const want = "agents.drivers.<name>.models.default"
	for _, e := range inputdoc.SchemaFlags {
		if e.Env == "MODEL" {
			if e.SettingsPath != want {
				t.Errorf("MODEL settingsPath = %q, want %q", e.SettingsPath, want)
			}
			return
		}
	}
	t.Fatal("MODEL entry not found in inputdoc.SchemaFlags")
}

// Issue #2146 slice 1 converted these five knobs from strings to
// presence-style bools.
func TestSchemaFlags_GenericBoolsAreBool(t *testing.T) {
	envs := []string{
		"AUTO_FORMAT",
		"AUTO_LINT",
		"LOCAL_ISSUE_REFERENCE",
		"PREFLIGHT_STALE_BASE",
		"JIRA_INCLUDE_COMMENTS",
	}
	for _, env := range envs {
		env := env
		t.Run(env, func(t *testing.T) {
			for _, e := range inputdoc.SchemaFlags {
				if e.Env == env {
					if e.Kind != "bool" {
						t.Errorf("%s kind = %q, want %q", env, e.Kind, "bool")
					}
					return
				}
			}
			t.Fatalf("%s entry not found in inputdoc.SchemaFlags", env)
		})
	}
}

// Issue #2147 slice 1 made CONTINUOUS_DISPATCH a presence-style bool with
// --continuous as a schema alias.
func TestSchemaFlags_ContinuousDispatchIsBoolAlias(t *testing.T) {
	for _, e := range inputdoc.SchemaFlags {
		if e.Env == "CONTINUOUS_DISPATCH" {
			if e.Kind != "bool" {
				t.Errorf("CONTINUOUS_DISPATCH kind = %q, want %q", e.Kind, "bool")
			}
			if e.Alias != "continuous" {
				t.Errorf("CONTINUOUS_DISPATCH alias = %q, want %q", e.Alias, "continuous")
			}
			return
		}
	}
	t.Fatalf("CONTINUOUS_DISPATCH entry not found in inputdoc.SchemaFlags")
}

// A later slice of issue #2520 sources a generic Go guard from this choices
// field instead of a hand-typed value list, so the entry must carry the
// schema's enum verbatim.
func TestSchemaFlags_MergeModeChoices(t *testing.T) {
	want := []string{"immediate", "auto", "manual"}
	for _, e := range inputdoc.SchemaFlags {
		if e.Env == "MERGE_MODE" {
			if !slices.Equal(e.Choices, want) {
				t.Errorf("MERGE_MODE choices = %v, want %v", e.Choices, want)
			}
			return
		}
	}
	t.Fatal("MERGE_MODE entry not found in inputdoc.SchemaFlags")
}

func TestExtractInputFlag_Present(t *testing.T) {
	path, remaining, err := extractInputFlag([]string{"--repo-slug", "o/r", "--input", "/nix/store/x.json", "dispatch"})
	if err != nil {
		t.Fatalf("extractInputFlag: %v", err)
	}
	if path != "/nix/store/x.json" {
		t.Errorf("path = %q, want /nix/store/x.json", path)
	}
	want := []string{"--repo-slug", "o/r", "dispatch"}
	if strings.Join(remaining, ",") != strings.Join(want, ",") {
		t.Errorf("remaining = %v, want %v", remaining, want)
	}
}

func TestExtractInputFlag_Absent(t *testing.T) {
	path, remaining, err := extractInputFlag([]string{"dispatch", "42"})
	if err != nil {
		t.Fatalf("extractInputFlag: %v", err)
	}
	if path != "" {
		t.Errorf("path = %q, want empty", path)
	}
	if strings.Join(remaining, ",") != "dispatch,42" {
		t.Errorf("remaining = %v, want [dispatch 42]", remaining)
	}
}

func TestExtractInputFlag_MissingValue(t *testing.T) {
	_, _, err := extractInputFlag([]string{"--input"})
	if err == nil {
		t.Fatal("want error for --input with no value")
	}
}

func TestParseFlags_SetEnv(t *testing.T) {
	remaining, err := parseResolved(t, []string{"--issue-number", "215"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("expected no remaining args, got %v", remaining)
	}
	if got := resolvedKnob("ISSUE_NUMBER"); got != "215" {
		t.Errorf("ISSUE_NUMBER = %q, want %q", got, "215")
	}
}

func TestParseFlags_FlagWinsOverDocument(t *testing.T) {
	useDoc(t, &inputdoc.Document{Settings: map[string]string{"ISSUE_NUMBER": "1"}})
	_, err := parseResolved(t, []string{"--issue-number", "999"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := resolvedKnob("ISSUE_NUMBER"); got != "999" {
		t.Errorf("ISSUE_NUMBER = %q, want %q (flag must win over the document)", got, "999")
	}
}

// An explicit empty --merge-guard-paths disables the guard (#5077): it must
// resolve to "" through the real schema table, not collapse into the default.
func TestParseFlags_MergeGuardPathsEmptyDisablesGuard(t *testing.T) {
	useDoc(t, &inputdoc.Document{Settings: map[string]string{"MERGE_GUARD_PATHS": "foo/**"}})
	if _, err := parseResolved(t, []string{"--merge-guard-paths", ""}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := loadConfig(nil).MergeGuardPaths; got != "" {
		t.Errorf("mergeGuardPaths = %q, want empty (guard disabled)", got)
	}
}

func TestParseFlags_RepoSlugFlagWinsOverDocument(t *testing.T) {
	useDoc(t, &inputdoc.Document{Settings: map[string]string{"REPO_SLUG": "doc-org/doc-repo"}})
	_, err := parseResolved(t, []string{"--repo-slug", "flag-org/flag-repo"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := resolvedKnob("REPO_SLUG"); got != "flag-org/flag-repo" {
		t.Errorf("REPO_SLUG = %q, want %q (flag must win over the document)", got, "flag-org/flag-repo")
	}
}

func TestParseFlags_UnknownFlag(t *testing.T) {
	_, err := parseResolved(t, []string{"--not-a-schema-flag", "value"})
	if err == nil {
		t.Fatal("expected error for unknown flag, got nil")
	}
}

func TestParseFlags_PassthroughPositional(t *testing.T) {
	remaining, err := parseResolved(t, []string{"build", "--max-jobs", "2", "extra"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 2 || remaining[0] != "build" || remaining[1] != "extra" {
		t.Errorf("remaining = %v, want [build extra]", remaining)
	}
}

func TestParseFlags_DoubleDash(t *testing.T) {
	remaining, err := parseResolved(t, []string{"--", "--not-parsed"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 1 || remaining[0] != "--not-parsed" {
		t.Errorf("remaining = %v, want [--not-parsed]", remaining)
	}
}

func TestParseFlags_MissingValue(t *testing.T) {
	_, err := parseResolved(t, []string{"--issue-number"})
	if err == nil {
		t.Fatal("expected error when flag value is missing, got nil")
	}
}

// --verbose must survive the global flag pass to reach doctorFlagArgs
// (issue #3777); without a passthrough entry parseFlags would reject it as
// an unknown flag before the doctor verb handler ever sees it.
func TestParseFlags_VerbosePassesThrough(t *testing.T) {
	remaining, err := parseResolved(t, []string{"doctor", "--verbose"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 2 || remaining[0] != "doctor" || remaining[1] != "--verbose" {
		t.Errorf("remaining = %v, want [doctor --verbose]", remaining)
	}
}

// --butler must survive the global flag pass to reach doctorFlagArgs (issue
// #3920), same as --verbose (issue #3777): without a passthrough entry
// parseFlags would reject it as an unknown flag before the doctor verb
// handler ever sees it.
func TestParseFlags_ButlerPassesThrough(t *testing.T) {
	remaining, err := parseResolved(t, []string{"doctor", "--butler"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 2 || remaining[0] != "doctor" || remaining[1] != "--butler" {
		t.Errorf("remaining = %v, want [doctor --butler]", remaining)
	}
}

// --verbose and --butler are independent doctor flags, so both must survive
// the global flag pass together, in either order.
func TestParseFlags_VerboseAndButlerPassThrough(t *testing.T) {
	remaining, err := parseResolved(t, []string{"doctor", "--verbose", "--butler"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"doctor", "--verbose", "--butler"}
	if len(remaining) != len(want) {
		t.Fatalf("remaining = %v, want %v", remaining, want)
	}
	for i := range want {
		if remaining[i] != want[i] {
			t.Errorf("remaining = %v, want %v", remaining, want)
		}
	}
}

// --butler is scoped to doctor, just like --verbose (issue #3777); every
// other verb hits the ordinary unknown-flag error.
func TestParseFlags_ButlerRejectedUnlessAfterDoctor(t *testing.T) {
	cases := [][]string{
		{"dispatch", "--butler"},
		{"--butler", "doctor"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, err := parseResolved(t, args)
			if err == nil || !strings.Contains(err.Error(), "unknown flag: --butler") {
				t.Errorf("parseResolved(t, %v) err = %v, want unknown flag: --butler", args, err)
			}
		})
	}
}

// parseFlags verb-scopes "--verbose" to doctor; every other verb hits the
// unknown-flag error whether --verbose trails or leads it (no verb seen yet).
// The bare "-v" has no "--" prefix, so parseFlags forwards it as a positional:
// doctorFlagArgs accepts it, while other verbs reject it their own way, e.g. as
// a bogus issue ID (issue #3777).
func TestParseFlags_VerboseRejectedUnlessAfterDoctor(t *testing.T) {
	cases := [][]string{
		{"dispatch", "--verbose"},
		{"recover", "--verbose"},
		{"--verbose", "doctor"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, err := parseResolved(t, args)
			if err == nil || !strings.Contains(err.Error(), "unknown flag: --verbose") {
				t.Errorf("parseResolved(t, %v) err = %v, want unknown flag: --verbose", args, err)
			}
		})
	}
}

// A dispatch-only boolean ahead of the verb (e.g. --no-build) must not
// confuse the --verbose verb guard into reading remaining[0] as the verb
// (issue #3777).
func TestParseFlags_VerboseAfterLeadingDispatchFlag(t *testing.T) {
	remaining, err := parseResolved(t, []string{"--no-build", "doctor", "--verbose"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 3 || remaining[0] != "--no-build" || remaining[1] != "doctor" || remaining[2] != "--verbose" {
		t.Errorf("remaining = %v, want [--no-build doctor --verbose]", remaining)
	}
}

// doctorFlagArgs is doctor's own arg parser (issues #3777, #3920): --verbose
// or -v requests the full report, --butler additionally validates the
// butler config; anything else, flag or positional, is a usage error naming
// the bad token, since doctor takes no positionals.
func TestDoctorFlagArgs(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		wantVerbose bool
		wantButler  bool
		wantBad     string
		wantOK      bool
	}{
		{"long flag", []string{"--verbose"}, true, false, "", true},
		{"short flag", []string{"-v"}, true, false, "", true},
		{"butler flag", []string{"--butler"}, false, true, "", true},
		{"both flags", []string{"--verbose", "--butler"}, true, true, "", true},
		{"no args", nil, false, false, "", true},
		{"bogus flag", []string{"--bogus"}, false, false, "--bogus", false},
		{"positional", []string{"foo"}, false, false, "foo", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, bad, ok := doctorFlagArgs(tc.args)
			verbose, butler := opts.verbose, opts.selects(butlerDoctorFlag)
			if verbose != tc.wantVerbose || butler != tc.wantButler || bad != tc.wantBad || ok != tc.wantOK {
				t.Errorf("doctorFlagArgs(%v) = (%v, %v, %q, %v), want (%v, %v, %q, %v)",
					tc.args, verbose, butler, bad, ok, tc.wantVerbose, tc.wantButler, tc.wantBad, tc.wantOK)
			}
		})
	}
}

// DEPS_POLL_SECS and DEPS_WAIT_SECS configured the in-process
// dependency-wave poll that #522/#524 deleted, so they must not survive in
// the schema-generated flag table (ADR 0019).
func TestSchemaFlags_ExcludesRemovedDepsKnobs(t *testing.T) {
	for _, removed := range []string{"DEPS_POLL_SECS", "DEPS_WAIT_SECS"} {
		for _, entry := range inputdoc.SchemaFlags {
			if entry.Env == removed {
				t.Errorf("removed knob %s must not appear in inputdoc.SchemaFlags", removed)
			}
		}
	}
}

func TestParseFlags_SecretsExcluded(t *testing.T) {
	secrets := []string{"GH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}
	for _, env := range secrets {
		for _, entry := range inputdoc.SchemaFlags {
			if entry.Env == env {
				t.Errorf("secret knob %s must not appear in inputdoc.SchemaFlags (would expose secrets in ps output)", env)
			}
		}
	}
}

func TestParseFlags_MultipleFlags(t *testing.T) {
	_, err := parseResolved(t, []string{"--issue-number", "215", "--max-jobs", "1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := resolvedKnob("ISSUE_NUMBER"); got != "215" {
		t.Errorf("ISSUE_NUMBER = %q, want %q", got, "215")
	}
	if got := resolvedKnob("MAX_JOBS"); got != "1" {
		t.Errorf("MAX_JOBS = %q, want %q", got, "1")
	}
}

// A bare bool-kind flag sets its env var to "1" and does not consume the
// next arg (issue #2145 slice B).
func TestParseFlags_BoolFlag_BarePresence(t *testing.T) {
	remaining, err := parseResolved(t, []string{"dispatch", "--bwrap-unshare-net"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := resolvedKnob("BWRAP_UNSHARE_NET"); got != "1" {
		t.Errorf("BWRAP_UNSHARE_NET = %q, want %q", got, "1")
	}
	if len(remaining) != 1 || remaining[0] != "dispatch" {
		t.Errorf("remaining = %v, want [dispatch]", remaining)
	}
}

// The equals form takes strconv.ParseBool spellings, plus "" as off
// (issue #2145 slice B).
func TestParseFlags_BoolFlag_EqualsForms(t *testing.T) {
	cases := []struct {
		arg  string
		want string
	}{
		{"--bwrap-unshare-net=1", "1"},
		{"--bwrap-unshare-net=true", "1"},
		{"--bwrap-unshare-net=True", "1"},
		{"--bwrap-unshare-net=0", ""},
		{"--bwrap-unshare-net=false", ""},
		{"--bwrap-unshare-net=False", ""},
		{"--bwrap-unshare-net=FALSE", ""},
		{"--bwrap-unshare-net=", ""},
	}
	for _, c := range cases {
		t.Run(c.arg, func(t *testing.T) {
			_, err := parseResolved(t, []string{c.arg})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := resolvedKnob("BWRAP_UNSHARE_NET"); got != c.want {
				t.Errorf("BWRAP_UNSHARE_NET = %q, want %q", got, c.want)
			}
		})
	}
}

// A value ParseBool rejects is an error naming the typed flag, not a silent
// "on"; the knob stays unset.
func TestParseFlags_BoolFlag_InvalidValueErrors(t *testing.T) {
	cases := []struct{ arg, env, wantErr string }{
		{"--bwrap-unshare-net=no", "BWRAP_UNSHARE_NET", `flag --bwrap-unshare-net: invalid boolean value "no"`},
		{"--bwrap-unshare-net=yes", "BWRAP_UNSHARE_NET", `flag --bwrap-unshare-net: invalid boolean value "yes"`},
		{"--continuous=no", "CONTINUOUS_DISPATCH", `flag --continuous: invalid boolean value "no"`},
	}
	for _, c := range cases {
		t.Run(c.arg, func(t *testing.T) {
			_, err := parseResolved(t, []string{c.arg})
			if err == nil || err.Error() != c.wantErr {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			if got := resolvedKnob(c.env); got != "" {
				t.Errorf("%s = %q, want it unset", c.env, got)
			}
		})
	}
}

// A token following a bare bool-kind flag is never swallowed as its value.
// It survives as a normal positional arg (issue #2145 slice B).
func TestParseFlags_BoolFlag_SpaceSeparatedIsPositional(t *testing.T) {
	remaining, err := parseResolved(t, []string{"dispatch", "--bwrap-unshare-net", "1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := resolvedKnob("BWRAP_UNSHARE_NET"); got != "1" {
		t.Errorf("BWRAP_UNSHARE_NET = %q, want %q", got, "1")
	}
	found := false
	for _, r := range remaining {
		if r == "1" {
			found = true
		}
	}
	if !found {
		t.Errorf("remaining = %v, want it to contain %q (must not be swallowed as flag value)", remaining, "1")
	}
}

func TestPrintVersion_Format(t *testing.T) {
	var buf bytes.Buffer
	printVersion(&buf)
	got := buf.String()
	if !strings.HasPrefix(got, "spindrift ") {
		t.Errorf("printVersion must start with 'spindrift ', got: %q", got)
	}
	if !strings.Contains(got, "(rev ") {
		t.Errorf("printVersion must contain '(rev ...)', got: %q", got)
	}
}

func TestPrintHelp_UsageLineNamesSpindrift(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	if !strings.Contains(buf.String(), "Usage: spindrift [flags] <subcommand>") {
		t.Errorf("help must contain a usage line naming spindrift, got:\n%s", buf.String())
	}
}

func TestPrintHelp_Concise_PointsToFullReference(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	out := buf.String()
	if !strings.Contains(out, "man spindrift") {
		t.Errorf("concise help must point to 'man spindrift', got:\n%s", out)
	}
	if !strings.Contains(out, "--help --all") {
		t.Errorf("concise help must point to '--help --all', got:\n%s", out)
	}
}

// --repo-slug is required unless the run is fully local (CODE_FORGE=local
// and ISSUE_TRACKER=local both set), so its help text must not print an
// unconditional "(required)" (issue #1895).
func TestPrintHelp_RepoSlugNotesLocalExemption(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	out := buf.String()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "--repo-slug") {
			if strings.Contains(line, "(required)") {
				t.Errorf("--repo-slug help must not say unconditional '(required)', got: %q", line)
			}
			if !strings.Contains(line, "local") {
				t.Errorf("--repo-slug help must note the fully-local exemption, got: %q", line)
			}
			return
		}
	}
	t.Fatal("help output missing --repo-slug line")
}

func TestPrintHelp_Concise_OmitsRareFlags(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	out := buf.String()
	for _, rare := range []string{"--transient-backoff-secs", "--hold-jitter-secs", "--deps-poll-secs"} {
		if strings.Contains(out, rare) {
			t.Errorf("concise help should omit rare flag %s; it belongs in --help --all/man, got:\n%s", rare, out)
		}
	}
}

func TestPrintHelp_ShowsDispatchSubcommand(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	out := buf.String()
	if !strings.Contains(out, "dispatch") {
		t.Errorf("help output must show 'dispatch' subcommand, got:\n%s", out)
	}
}

// --continuous is a schema-backed bool alias, so parseFlags consumes it and
// sets CONTINUOUS_DISPATCH directly instead of passing it through to the
// verb handler for hand-rolled extraction (issues #2033 and #2147).
func TestParseFlags_ContinuousAlias(t *testing.T) {
	remaining, err := parseResolved(t, []string{"dispatch", "--continuous"})
	if err != nil {
		t.Fatalf("parseFlags with --continuous: unexpected error: %v", err)
	}
	if got := resolvedKnob("CONTINUOUS_DISPATCH"); got != "1" {
		t.Errorf("CONTINUOUS_DISPATCH = %q, want %q", got, "1")
	}
	if len(remaining) != 1 || remaining[0] != "dispatch" {
		t.Errorf("remaining = %v, want [dispatch] (flag consumed, not passed through)", remaining)
	}
}

func TestParseFlags_ContinuousDispatchBareAlias(t *testing.T) {
	remaining, err := parseResolved(t, []string{"dispatch", "--continuous-dispatch"})
	if err != nil {
		t.Fatalf("parseFlags with --continuous-dispatch: unexpected error: %v", err)
	}
	if got := resolvedKnob("CONTINUOUS_DISPATCH"); got != "1" {
		t.Errorf("CONTINUOUS_DISPATCH = %q, want %q", got, "1")
	}
	if len(remaining) != 1 || remaining[0] != "dispatch" {
		t.Errorf("remaining = %v, want [dispatch] (flag consumed, not passed through)", remaining)
	}
}

// The listing is pinned byte-for-byte so a change to printSubcommands, such
// as its column-width constant, cannot silently misalign the output the way
// a hand-picked width once did (issue #1575).
func TestPrintSubcommands_ExactOutput(t *testing.T) {
	want := "Subcommands:\n" +
		"  dispatch [--no-build] [--yes] [--continuous] [issue...]                                                                                        dispatch agents in waves; an issue list dispatches exactly those (bypasses label/barrier gates)\n" +
		"  research [--no-build] [--yes] [--continuous] [--self-contained] [issue...]                                                                     advise-only research dispatch: drains agent-research (or an issue list) and posts a verdict comment; never merges, never promotes\n" +
		"  butler [--chore <name>] [--no-build]                                                                                                           one-shot butler sweep of the first due opted-in Chore (BUTLER_CHORES order), or only the one named by --chore, else no work: claims its Ledger, runs one read-only Box, and files findings; promotes a finding or opens a patch PR for it only through opt-in host-side gates (both off by default)\n" +
		"  security [--source <name>] [--no-build]                                                                                                        one-shot security sweep of the first due opted-in source (SECURITY_SOURCES order), or only the one named by --source, else no work: claims its Ledger, runs one read-only Box that triages the source's forge alerts, and files findings; refuses when SECURITY_SOURCES is empty\n" +
		"  preview [issue...]                                                                                                                             dry-run: show what dispatch would pick up, in order\n" +
		"  demand [--include-stranded] [--answer-cache]                                                                                                   print one JSON record of how many issues each kind would take now, then exit; --include-stranded also counts stranded agent-in-progress issues in the recover count; --answer-cache replays answers the tracker or forge says are unchanged, and Security sources not yet due, from .spindrift/demand-answer-cache.json\n" +
		"  build                                                                                                                                          realize the agent image without running any agent\n" +
		"  recover [issue | --include-stranded]                                                                                                           run the merge gate for one issue; with none, recover one eligible agent-failed issue; --include-stranded (no issue) also adopts stranded agent-in-progress issues\n" +
		"  doctor [--verbose|-v] [--butler] [--research] [--security] [--require-runtime] [--require-cgroup-delegation] [--runtime-only]                  check configuration validity, forge credentials, repository connectivity, and label presence; distinct exit code per failure class (see docs/reference.md); also stops orphaned Connector sandboxes\n" +
		"  reconcile                                                                                                                                      bookkeeping sweep: record PRs merged after settle for stats; on a local tracker, also close issues whose recorded landing PR merged\n" +
		"  late-merges                                                                                                                                    record PRs merged after settle for stats, at most once per 15 minutes across processes sharing the directory; exits non-zero only when the sweep could not run\n" +
		"  stats [--json] [--reingest] [--root <dir>]... [--since <time>] [--kind <kind>] [--include-inferred=false] [--by <dimension>[,<dimension>...]]  summarise Dispatch cost per pass role from the logs under .spindrift (notional API-equivalent USD), across one or more --root checkouts; --json emits one Dispatch Record per line\n" +
		"  registry discover <repo-dir> <routes-file> [--force]                                                                                           discover registry routes from a Target repo checkout and write the routes file (ADR 0045)\n" +
		"  connectors accept [<baseline-file>]                                                                                                            write every Connector's current grant (Routes, credential, scheme, base, Git remote, axes) into the Route baseline file, default ./spindrift-connector-routes.json (ADR 0073)\n"

	var buf bytes.Buffer
	printSubcommands(&buf)
	if got := buf.String(); got != want {
		t.Errorf("printSubcommands output =\n%s\nwant:\n%s", got, want)
	}
}

// The research dispatch kind (ADR 0022) must be discoverable beside
// dispatch.
func TestPrintHelp_ShowsResearchSubcommand(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	out := buf.String()
	if !strings.Contains(out, "research") {
		t.Errorf("help output must show 'research' subcommand, got:\n%s", out)
	}
}

func TestPrintHelpFull_ContainsLabelEntry(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	if !strings.Contains(out, "--label") {
		t.Error("full help output missing --label flag")
	}
	if !strings.Contains(out, "issues carrying this label are dispatchable") {
		t.Error("full help output missing label doc string")
	}
}

// The doc strings come from lib/env-schema.nix and must spell out the
// fully-local exemption (issue #1895). Matching on each line's leading
// env/flag token, not a bare substring, keeps only GH_TOKEN's own two
// rendered lines in scope and skips docs that merely mention "GH_TOKEN" in
// prose (issue #380).
func TestPrintHelpFull_RepoSlugAndGhTokenNoteLocalExemption(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "--repo-slug":
			if !strings.Contains(line, "local") {
				t.Errorf("REPO_SLUG doc must note the fully-local exemption, got: %q", line)
			}
		case "GH_TOKEN", "--gh-token-file":
			if !strings.Contains(line, "required when CODE_FORGE or ISSUE_TRACKER is github") {
				t.Errorf("GH_TOKEN doc must state it is required only with a github CODE_FORGE or ISSUE_TRACKER, got: %q", line)
			}
		}
	}
}

func TestPrintHelpFull_GroupsFlags(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	for _, g := range []string{"issues", "agents", "infra"} {
		if !strings.Contains(out, g) {
			t.Errorf("full help output missing group heading %q, got:\n%s", g, out)
		}
	}
}

// A knob whose group is absent from inputdoc.GroupOrder drops out of the full
// reference silently.
func TestPrintHelpFull_CoversEverySchemaFlag(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	for _, e := range inputdoc.SchemaFlags {
		if !strings.Contains(out, "--"+e.Flag) {
			t.Errorf("full help output missing flag --%s (group %q not rendered?)", e.Flag, e.Group)
		}
	}
}

// A presence-style bool flag takes no following value, so it renders
// labelled "bool" with no value placeholder (issue #2145).
func TestPrintHelpFull_BoolFlagNoValuePlaceholder(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	var line string
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "--bwrap-unshare-net") {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatal("full help output missing --bwrap-unshare-net")
	}
	if !strings.Contains(line, "bool") {
		t.Errorf("bool flag line should be labelled bool, got: %q", line)
	}
	if strings.ContainsAny(line, "<>") {
		t.Errorf("bool flag line must carry no <value> placeholder, got: %q", line)
	}
}

// The full help and the man page group flags by this field.
func TestSchemaFlags_AllHaveGroup(t *testing.T) {
	for _, e := range inputdoc.SchemaFlags {
		if e.Group == "" {
			t.Errorf("flag --%s has no group; add `group = ...` to its lib/env-schema.nix entry", e.Flag)
		}
	}
}

// printHelpFull drops the flags of any group missing from inputdoc.GroupOrder.
func TestGroupOrder_CoversEverySchemaGroup(t *testing.T) {
	known := map[string]bool{}
	for _, g := range inputdoc.GroupOrder {
		known[g] = true
	}
	for _, e := range inputdoc.SchemaFlags {
		if e.Group != "" && !known[e.Group] {
			t.Errorf("flag --%s has group %q missing from inputdoc.GroupOrder", e.Flag, e.Group)
		}
	}
}

func TestParseFlags_AliasSetEnv(t *testing.T) {
	remaining, err := parseResolved(t, []string{"--issue", "42"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("expected no remaining args, got %v", remaining)
	}
	if got := resolvedKnob("ISSUE_NUMBER"); got != "42" {
		t.Errorf("ISSUE_NUMBER = %q, want %q (alias must set same env var)", got, "42")
	}
}

// A deprecated old flag name resolves to the same env var as its renamed
// canonical flag (ADR 0037 Pass 2), for both a value-taking and a
// presence-style bool knob.
func TestParseFlags_DeprecatedAliasSetsSameEnv(t *testing.T) {
	// --merge-mode is the deprecated name of the canonical --merge-policy.
	if _, err := parseResolved(t, []string{"--merge-mode", "auto"}); err != nil {
		t.Fatalf("parseFlags --merge-mode: %v", err)
	}
	if got := resolvedKnob("MERGE_MODE"); got != "auto" {
		t.Errorf("MERGE_MODE = %q, want %q (deprecated alias must set same env var)", got, "auto")
	}
	// --local-issue-reference is the deprecated name of --local-reference.
	if _, err := parseResolved(t, []string{"--local-issue-reference"}); err != nil {
		t.Fatalf("parseFlags --local-issue-reference: %v", err)
	}
	if got := resolvedKnob("LOCAL_ISSUE_REFERENCE"); got != "1" {
		t.Errorf("LOCAL_ISSUE_REFERENCE = %q, want %q", got, "1")
	}
}

func TestParseFlags_NewCanonicalFlagResolves(t *testing.T) {
	if _, err := parseResolved(t, []string{"--merge-policy", "immediate"}); err != nil {
		t.Fatalf("parseFlags --merge-policy: %v", err)
	}
	if got := resolvedKnob("MERGE_MODE"); got != "immediate" {
		t.Errorf("MERGE_MODE = %q, want %q", got, "immediate")
	}
}

func TestPrintHelpFull_MarksDeprecatedAlias(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	if !strings.Contains(out, "--merge-policy, --merge-mode (deprecated)") {
		t.Errorf("full help must show canonical flag and mark the old name deprecated; got:\n%s", out)
	}
}

func TestPrintHelpFull_ShowsAlias(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	if !strings.Contains(out, "--issue-number, --issue") {
		t.Errorf("full help output missing alias display; want --issue-number, --issue in:\n%s", out)
	}
}

func TestParseFlags_FileFlag_ReadsToken(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte("secret-value"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "")
	_, _, err := parseFlags([]string{"--gh-token-file", tokenFile})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "secret-value" {
		t.Errorf("GH_TOKEN = %q, want %q", got, "secret-value")
	}
}

func TestParseFlags_FileFlag_WinsOverEnv(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte("file-value"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "env-value")
	_, _, err := parseFlags([]string{"--gh-token-file", tokenFile})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "file-value" {
		t.Errorf("GH_TOKEN = %q, want %q (file flag must win over env)", got, "file-value")
	}
}

func TestParseFlags_FileFlag_MissingFile(t *testing.T) {
	_, _, err := parseFlags([]string{"--gh-token-file", "/nonexistent/path/token.txt"})
	if err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
	if !strings.Contains(err.Error(), "/nonexistent/path/token.txt") {
		t.Errorf("error should mention the path, got: %v", err)
	}
}

func TestParseFlags_FileFlag_MissingValue(t *testing.T) {
	_, _, err := parseFlags([]string{"--gh-token-file"})
	if err == nil {
		t.Fatal("expected error when file flag has no path argument, got nil")
	}
}

func TestPrintHelpFull_SecretKnobEnvOnly(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	if !strings.Contains(out, "GH_TOKEN") {
		t.Error("full help output missing GH_TOKEN env-only listing")
	}
	if !strings.Contains(out, "env-only") {
		t.Error("full help output missing 'env-only' marker for secret knobs")
	}
}

func TestParseFlags_FileFlag_StripsNewline(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte("stripped-value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "")
	_, _, err := parseFlags([]string{"--gh-token-file", tokenFile})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "stripped-value" {
		t.Errorf("GH_TOKEN = %q, want %q (trailing newline must be stripped)", got, "stripped-value")
	}
}

func TestParseFlags_CmdFlag_RunsCommand(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "rbw get spindrift-pat" {
			t.Fatalf("secretCmdRunner called with %q, want %q", cmd, "rbw get spindrift-pat")
		}
		return "cmd-value\n", nil
	}
	t.Setenv("GH_TOKEN", "")
	_, _, err := parseFlags([]string{"--gh-token-cmd", "rbw get spindrift-pat"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "cmd-value" {
		t.Errorf("GH_TOKEN = %q, want %q", got, "cmd-value")
	}
}

func TestParseFlags_CmdEnv_RunsCommand(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "rbw get spindrift-pat" {
			t.Fatalf("secretCmdRunner called with %q, want %q", cmd, "rbw get spindrift-pat")
		}
		return "env-cmd-value\n", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "rbw get spindrift-pat")
	_, _, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "env-cmd-value" {
		t.Errorf("GH_TOKEN = %q, want %q", got, "env-cmd-value")
	}
}

func TestParseFlags_CmdFlag_WinsOverCmdEnv(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		switch cmd {
		case "flag-cmd":
			return "flag-value", nil
		case "env-cmd":
			return "env-value", nil
		}
		t.Fatalf("secretCmdRunner called with unexpected cmd %q", cmd)
		return "", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "env-cmd")
	_, _, err := parseFlags([]string{"--gh-token-cmd", "flag-cmd"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "flag-value" {
		t.Errorf("GH_TOKEN = %q, want %q (flag must win over env)", got, "flag-value")
	}
}

func TestParseFlags_CmdEnv_WinsOverFileFlag(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		return "cmd-value", nil
	}
	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte("file-value"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "env-cmd")
	_, _, err := parseFlags([]string{"--gh-token-file", tokenFile})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "cmd-value" {
		t.Errorf("GH_TOKEN = %q, want %q (cmd env must win over file flag)", got, "cmd-value")
	}
}

func TestParseFlags_CmdFlagAndFileFlag_IsConfigError(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		t.Fatal("secretCmdRunner should not be called when the flags conflict")
		return "", nil
	}
	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte("file-value"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "")
	_, _, err := parseFlags([]string{"--gh-token-cmd", "some-cmd", "--gh-token-file", tokenFile})
	if err == nil {
		t.Fatal("expected error when both --gh-token-cmd and --gh-token-file are supplied, got nil")
	}
	if !strings.Contains(err.Error(), "--gh-token-cmd") || !strings.Contains(err.Error(), "--gh-token-file") {
		t.Errorf("error should name both conflicting flags, got: %v", err)
	}
}

func TestParseFlags_CmdFlag_EmptyOutputIsError(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		return "", nil
	}
	t.Setenv("GH_TOKEN", "")
	_, _, err := parseFlags([]string{"--gh-token-cmd", "some-cmd"})
	if err == nil {
		t.Fatal("expected error for empty command output, got nil")
	}
	if !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Errorf("error should name GH_TOKEN, got: %v", err)
	}
}

func TestParseFlags_CmdFlag_NonZeroExitIsError(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		return "partial-secret-leak", errors.New("exit status 1")
	}
	t.Setenv("GH_TOKEN", "")
	_, _, err := parseFlags([]string{"--gh-token-cmd", "some-cmd"})
	if err == nil {
		t.Fatal("expected error for a failing command, got nil")
	}
	if !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Errorf("error should name GH_TOKEN, got: %v", err)
	}
	if strings.Contains(err.Error(), "partial-secret-leak") {
		t.Errorf("error must not leak command output, got: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "" {
		t.Errorf("GH_TOKEN = %q, want empty after a failing command", got)
	}
}

// The error names the knob, the real exit code and a tool-agnostic unlock
// hint, never the command string, stdout or stderr (issue #1972).
func TestResolveSecretCmd_NonZeroExit_NamesExitCodeAndUnlockHint(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		err := exec.Command("sh", "-c", "exit 42").Run()
		return "", err
	}
	_, err := resolveSecretCmd("GH_TOKEN", "rbw get spindrift-gh-token")
	if err == nil {
		t.Fatal("expected error for a failing command, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "GH_TOKEN") {
		t.Errorf("error should name GH_TOKEN, got: %v", msg)
	}
	if !strings.Contains(msg, "42") {
		t.Errorf("error should include the exit code 42, got: %v", msg)
	}
	if !strings.Contains(msg, "unlock") {
		t.Errorf("error should include the unlock remediation hint, got: %v", msg)
	}
}

// Issue #1972: an empty result must still name the knob and the unlock hint.
func TestResolveSecretCmd_EmptyOutput_NamesUnlockHint(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		return "", nil
	}
	_, err := resolveSecretCmd("GH_TOKEN", "rbw get spindrift-gh-token")
	if err == nil {
		t.Fatal("expected error for empty command output, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "GH_TOKEN") {
		t.Errorf("error should name GH_TOKEN, got: %v", msg)
	}
	if !strings.Contains(msg, "unlock") {
		t.Errorf("error should include the unlock remediation hint, got: %v", msg)
	}
}

// resolveSecretCmd has the command string and its captured stdout to hand
// when it builds the message, and must put neither in the error (issue
// #1972's exposure model).
func TestResolveSecretCmd_NonZeroExit_NeverLeaksCommandOrOutput(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		return "partial-secret-leak", errors.New("exit status 1: some vault diagnostic on stderr")
	}
	_, err := resolveSecretCmd("GH_TOKEN", "rbw get spindrift-gh-token --verbose")
	if err == nil {
		t.Fatal("expected error for a failing command, got nil")
	}
	msg := err.Error()
	if strings.Contains(msg, "partial-secret-leak") {
		t.Errorf("error must not leak captured stdout, got: %v", msg)
	}
	if strings.Contains(msg, "rbw get spindrift-gh-token --verbose") {
		t.Errorf("error must not leak the command string, got: %v", msg)
	}
	if strings.Contains(msg, "vault diagnostic on stderr") {
		t.Errorf("error must not leak stderr diagnostics, got: %v", msg)
	}
}

// A signal-killed command reports ExitCode() == -1, a sentinel rather than a
// real exit code; printing it would mislead the operator (issue #1972).
func TestResolveSecretCmd_SignalKilled_OmitsFabricatedExitCode(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		err := exec.Command("sh", "-c", "kill -9 $$").Run()
		return "", err
	}
	_, err := resolveSecretCmd("GH_TOKEN", "rbw get spindrift-gh-token")
	if err == nil {
		t.Fatal("expected error for a signal-killed command, got nil")
	}
	msg := err.Error()
	if strings.Contains(msg, "-1") {
		t.Errorf("error must not print the ExitCode() sentinel -1 as a real exit code, got: %v", msg)
	}
	if !strings.Contains(msg, "GH_TOKEN") {
		t.Errorf("error should name GH_TOKEN, got: %v", msg)
	}
	if !strings.Contains(msg, "unlock") {
		t.Errorf("error should include the unlock remediation hint, got: %v", msg)
	}
}

func TestParseFlags_CmdFlag_MissingValue(t *testing.T) {
	_, _, err := parseFlags([]string{"--gh-token-cmd"})
	if err == nil {
		t.Fatal("expected error when cmd flag has no command argument, got nil")
	}
}

// resolveGlobalSecretCmd runs the same two-step sequence main() runs.
// applySecretCmdFallback must run after launcherInput is in place, so it is not
// folded into parseFlags. Callers that need a document must useDoc it first.
func resolveGlobalSecretCmd(t *testing.T, args []string) error {
	t.Helper()
	if _, err := parseResolved(t, args); err != nil {
		return err
	}
	return applySecretCmdFallback()
}

// --secret-cmd is a templated fallback below every per-secret form: {name}
// substitutes secretcmd.Template, and it fires only for a secret the run requires.
// The fixture pre-satisfies the Claude/Anthropic pair and leaves the Jira and
// Box tokens unneeded, so only GH_TOKEN should reach secretCmdRunner.
func TestParseFlags_GlobalSecretCmd_RunsTemplate(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "rbw get spindrift-gh-token" {
			t.Fatalf("secretCmdRunner called with %q, want %q", cmd, "rbw get spindrift-gh-token")
		}
		return "templated-value\n", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("JIRA_TOKEN", "")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "templated-value" {
		t.Errorf("GH_TOKEN = %q, want %q", got, "templated-value")
	}
}

func TestParseFlags_GlobalSecretCmd_LosesToPerSecretCmdFlag(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "per-secret-cmd" {
			t.Fatalf("secretCmdRunner called with %q, want %q", cmd, "per-secret-cmd")
		}
		return "per-secret-value", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	if err := resolveGlobalSecretCmd(t, []string{"--gh-token-cmd", "per-secret-cmd", "--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "per-secret-value" {
		t.Errorf("GH_TOKEN = %q, want %q (per-secret --gh-token-cmd must win over --secret-cmd)", got, "per-secret-value")
	}
}

func TestParseFlags_GlobalSecretCmd_LosesToCmdEnv(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "per-secret-env-cmd" {
			t.Fatalf("secretCmdRunner called with %q, want %q", cmd, "per-secret-env-cmd")
		}
		return "per-secret-env-value", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "per-secret-env-cmd")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "per-secret-env-value" {
		t.Errorf("GH_TOKEN = %q, want %q (GH_TOKEN_CMD must win over --secret-cmd)", got, "per-secret-env-value")
	}
}

func TestParseFlags_GlobalSecretCmd_LosesToFileFlag(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		t.Fatal("secretCmdRunner should not be called when --gh-token-file is set")
		return "", nil
	}
	tokenFile := filepath.Join(t.TempDir(), "token.txt")
	if err := os.WriteFile(tokenFile, []byte("file-value"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	if err := resolveGlobalSecretCmd(t, []string{"--gh-token-file", tokenFile, "--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "file-value" {
		t.Errorf("GH_TOKEN = %q, want %q (--gh-token-file must win over --secret-cmd)", got, "file-value")
	}
}

// A direct env value is the lowest of the four per-secret forms and still
// outranks the template.
func TestParseFlags_GlobalSecretCmd_LosesToDirectEnv(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		t.Fatal("secretCmdRunner should not be called when GH_TOKEN is already set directly")
		return "", nil
	}
	t.Setenv("GH_TOKEN", "direct-value")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "direct-value" {
		t.Errorf("GH_TOKEN = %q, want %q (direct env must win over --secret-cmd)", got, "direct-value")
	}
}

func TestParseFlags_GlobalSecretCmdEnv_RunsTemplate(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "rbw get spindrift-gh-token" {
			t.Fatalf("secretCmdRunner called with %q, want %q", cmd, "rbw get spindrift-gh-token")
		}
		return "env-templated-value", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	t.Setenv("SECRET_CMD", "rbw get spindrift-{name}")
	if err := resolveGlobalSecretCmd(t, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "env-templated-value" {
		t.Errorf("GH_TOKEN = %q, want %q", got, "env-templated-value")
	}
}

func TestParseFlags_GlobalSecretCmdFlag_WinsOverEnv(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		switch cmd {
		case "rbw get flag-spindrift-gh-token":
			return "flag-templated-value", nil
		case "rbw get env-spindrift-gh-token":
			t.Fatal("SECRET_CMD env template must not run when --secret-cmd flag is set")
		}
		t.Fatalf("secretCmdRunner called with unexpected cmd %q", cmd)
		return "", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	t.Setenv("SECRET_CMD", "rbw get env-spindrift-{name}")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get flag-spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "flag-templated-value" {
		t.Errorf("GH_TOKEN = %q, want %q (--secret-cmd flag must win over SECRET_CMD env)", got, "flag-templated-value")
	}
}

// The template fallback is gated per knob: JIRA_TOKEN is required only when
// ISSUE_TRACKER=jira.
func TestParseFlags_GlobalSecretCmd_SkipsJiraWhenTrackerNotJira(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if strings.Contains(cmd, "jira") {
			t.Fatalf("secretCmdRunner should not be called for JIRA_TOKEN when ISSUE_TRACKER is not jira, got %q", cmd)
		}
		return "value", nil
	}
	t.Setenv("JIRA_TOKEN", "")
	setKnob(t, "ISSUE_TRACKER", "github")
	t.Setenv("GH_TOKEN", "already-set")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "already-set")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("JIRA_TOKEN"); got != "" {
		t.Errorf("JIRA_TOKEN = %q, want empty (not required when ISSUE_TRACKER != jira)", got)
	}
}

func TestParseFlags_GlobalSecretCmd_AppliesToJiraWhenTrackerIsJira(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd == "rbw get spindrift-jira-token" {
			return "jira-value", nil
		}
		return "value", nil
	}
	t.Setenv("JIRA_TOKEN", "")
	setKnob(t, "ISSUE_TRACKER", "jira")
	t.Setenv("GH_TOKEN", "already-set")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "already-set")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("JIRA_TOKEN"); got != "jira-value" {
		t.Errorf("JIRA_TOKEN = %q, want %q", got, "jira-value")
	}
}

// A backend registered under another name that shares a stock TokenEnvVar,
// on either the tracker or the code forge axis, must still mark that secret
// required, or applySecretCmdFallback skips the vault fetch and validate()
// then rejects the run over a token nothing asked for. A name in no row
// yields TokenEnvVar "", which must match no knob.
func TestParseFlags_GlobalSecretCmd_RequirednessKeysOffTokenEnvVar(t *testing.T) {
	tests := []struct {
		name      string
		extraRow  *backendkit.Strategy
		env       map[string]string
		secretEnv string
		want      string
	}{
		{
			name: "tracker shares JIRA_TOKEN under a different name",
			extraRow: &backendkit.Strategy{Descriptor: backend.Descriptor{
				Name:           "my-jira-clone",
				ValidAsTracker: true,
				TokenEnvVar:    backend.Jira.TokenEnvVar,
			}},
			env:       map[string]string{"ISSUE_TRACKER": "my-jira-clone"},
			secretEnv: "JIRA_TOKEN",
			want:      "jira-value",
		},
		{
			name: "tracker shares FORGEJO_TOKEN under a different name",
			extraRow: &backendkit.Strategy{Descriptor: backend.Descriptor{
				Name:           "my-forgejo-clone",
				ValidAsTracker: true,
				TokenEnvVar:    backend.Forgejo.TokenEnvVar,
			}},
			env:       map[string]string{"ISSUE_TRACKER": "my-forgejo-clone"},
			secretEnv: "FORGEJO_TOKEN",
			want:      "forgejo-value",
		},
		{
			name:      "code forge claims FORGEJO_TOKEN while the tracker does not",
			env:       map[string]string{"CODE_FORGE": "forgejo", "ISSUE_TRACKER": "github"},
			secretEnv: "FORGEJO_TOKEN",
			want:      "forgejo-value",
		},
		{
			name:      "unregistered tracker name matches no knob",
			env:       map[string]string{"ISSUE_TRACKER": "not-a-registered-backend"},
			secretEnv: "JIRA_TOKEN",
			want:      "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.extraRow != nil {
				withExtraStrategies(t, *tc.extraRow)
			}
			orig := secretCmdRunner
			t.Cleanup(func() { secretCmdRunner = orig })
			secretCmdRunner = func(cmd string) (string, error) {
				switch cmd {
				case "rbw get spindrift-jira-token":
					return "jira-value", nil
				case "rbw get spindrift-forgejo-token":
					return "forgejo-value", nil
				}
				return "value", nil
			}
			t.Setenv(tc.secretEnv, "")
			t.Setenv("GH_TOKEN", "already-set")
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "already-set")
			for k, v := range tc.env {
				setKnob(t, k, v)
			}
			if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := os.Getenv(tc.secretEnv); got != tc.want {
				t.Errorf("%s = %q, want %q", tc.secretEnv, got, tc.want)
			}
		})
	}
}

// CODE_FORGE and ISSUE_TRACKER may be set only through the Consumer flake's
// settings (ADR 0020), which reach the launcher as the document rather than env
// or flag. A fallback reading only the ambient default misses a secret the
// run needs, JIRA_TOKEN here.
func TestApplySecretCmdFallback_UsesDocumentSettings(t *testing.T) {
	useDoc(t, &inputdoc.Document{Settings: map[string]string{"ISSUE_TRACKER": "jira"}})

	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd == "rbw get spindrift-jira-token" {
			return "jira-value", nil
		}
		return "value", nil
	}
	t.Setenv("JIRA_TOKEN", "")
	t.Setenv("GH_TOKEN", "already-set")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "already-set")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("JIRA_TOKEN"); got != "jira-value" {
		t.Errorf("JIRA_TOKEN = %q, want %q (ISSUE_TRACKER=jira set only via the document)", got, "jira-value")
	}
}

// A fully-local pairing set only through the document must not force a
// GH_TOKEN vault lookup. Artifacts carries the FULLY_LOCAL bit nix bakes
// alongside that Settings pairing, so the fixture models a real document:
// secretRequiredThisRun trusts the forwarded artifact only when Settings
// still matches the resolved pairing (ADR 0020; issue #2527).
func TestApplySecretCmdFallback_SkipsGhTokenWhenDocumentIsFullyLocal(t *testing.T) {
	useDoc(t, &inputdoc.Document{
		Settings:  map[string]string{"CODE_FORGE": "local", "ISSUE_TRACKER": "local"},
		Artifacts: mustArtifacts(map[string]string{"FULLY_LOCAL": "true"}),
	})

	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if strings.Contains(cmd, "gh-token") {
			t.Fatalf("secretCmdRunner should not be called for GH_TOKEN in a fully-local run, got %q", cmd)
		}
		return "value", nil
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "already-set")
	if err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "" {
		t.Errorf("GH_TOKEN = %q, want empty (not required when CODE_FORGE and ISSUE_TRACKER are both local)", got)
	}
}

// A pure-Forgejo run never reaches GitHub, so the global template must not
// look up GH_TOKEN there; any pairing that still reaches GitHub must (#3325).
func TestSecretRequiredThisRun_GhTokenFollowsPairing(t *testing.T) {
	for _, tc := range []struct {
		name, forge, tracker string
		want                 bool
	}{
		{"pure forgejo", "forgejo", "forgejo", false},
		{"pure github", "github", "github", true},
		{"forgejo tracker, github forge", "github", "forgejo", true},
		{"github tracker, forgejo forge", "forgejo", "github", true},
		{"fully local", "local", "local", false},
		{"local forge, forgejo tracker", "local", "forgejo", false},
		{"local forge, jira tracker", "local", "jira", false},
		{"local forge, github tracker", "local", "github", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setKnob(t, "CODE_FORGE", tc.forge)
			setKnob(t, "ISSUE_TRACKER", tc.tracker)
			if got := secretRequiredThisRun("GH_TOKEN", nil); got != tc.want {
				t.Errorf("secretRequiredThisRun(GH_TOKEN) with %s/%s = %v, want %v", tc.forge, tc.tracker, got, tc.want)
			}
		})
	}
}

// A backend's own token is required exactly when a selected backend names it
// as its TokenEnvVar, however novel the name: the default arm reads the rows,
// not a list of known tokens.
func TestSecretRequiredThisRun_NovelRowTokenFollowsSelection(t *testing.T) {
	row := fakeGitlabRow()
	row.TokenEnvVar = "NOVEL_FORGE_TOKEN"
	withExtraStrategies(t, row)

	for _, tc := range []struct {
		name, forge, tracker string
		want                 bool
	}{
		{"selected as forge", "gitlab", "github", true},
		{"selected as tracker", "github", "gitlab", true},
		{"not selected", "github", "github", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setKnob(t, "CODE_FORGE", tc.forge)
			setKnob(t, "ISSUE_TRACKER", tc.tracker)
			if got := secretRequiredThisRun("NOVEL_FORGE_TOKEN", nil); got != tc.want {
				t.Errorf("secretRequiredThisRun(NOVEL_FORGE_TOKEN) with %s/%s = %v, want %v", tc.forge, tc.tracker, got, tc.want)
			}
		})
	}
	if secretRequiredThisRun("", nil) {
		t.Error("secretRequiredThisRun(\"\") = true, want false")
	}
}

// ANTHROPIC_API_KEY sorts before CLAUDE_CODE_OAUTH_TOKEN in inputdoc.SecretKnobs, so
// the fallback pass must see every per-secret resolution parseFlags already
// made before it decides the pair is unsatisfied.
func TestParseFlags_GlobalSecretCmd_ExplicitClaudeCmdPreemptsAnthropicFallback(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd == "claude-cmd" {
			return "claude-value", nil
		}
		if strings.Contains(cmd, "anthropic-api-key") {
			t.Fatalf("secretCmdRunner should not be called for ANTHROPIC_API_KEY when --claude-code-oauth-token-cmd already satisfies the pair, got %q", cmd)
		}
		return "value", nil
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GH_TOKEN", "already-set")
	args := []string{"--claude-code-oauth-token-cmd", "claude-cmd", "--secret-cmd", "rbw get spindrift-{name}"}
	if err := resolveGlobalSecretCmd(t, args); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); got != "claude-value" {
		t.Errorf("CLAUDE_CODE_OAUTH_TOKEN = %q, want %q", got, "claude-value")
	}
	if got := os.Getenv("ANTHROPIC_API_KEY"); got != "" {
		t.Errorf("ANTHROPIC_API_KEY = %q, want empty (CLAUDE_CODE_OAUTH_TOKEN already satisfies the pair)", got)
	}
}

// An OAuth-only vault has no anthropic-api-key item. The Claude pair is one
// unit, so a failed ANTHROPIC_API_KEY fetch must not abort before the OAuth
// item is tried, and a failed first half must not report when the second
// succeeds. Under opencode the template always tries OPENCODE_AUTH_CONTENT but
// a miss errors only when a visible tier (MODEL or a per-tier *_MODEL) is
// github-copilot/.
func TestApplySecretCmdFallback_DriverCredentials(t *testing.T) {
	const tmpl = "rbw get spindrift-{name}"
	claudePairNames := []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}
	tests := []struct {
		name          string
		driver        string
		docDriver     string
		model         string
		tiers         map[string]string
		failItems     []string
		wantOAuth     string
		wantAPIKey    string
		wantOpencode  string
		wantCalls     []string
		wantErrNaming []string
	}{
		{
			name:      "OAuth-only vault",
			failItems: []string{"anthropic-api-key"},
			wantOAuth: "value-claude-code-oauth-token",
			wantCalls: []string{"rbw get spindrift-claude-code-oauth-token"},
		},
		{
			name:       "API-key-only vault",
			failItems:  []string{"claude-code-oauth-token"},
			wantAPIKey: "value-anthropic-api-key",
			wantCalls: []string{
				"rbw get spindrift-claude-code-oauth-token",
				"rbw get spindrift-anthropic-api-key",
			},
		},
		{
			name:      "both fail",
			failItems: []string{"claude-code-oauth-token", "anthropic-api-key"},
			wantCalls: []string{
				"rbw get spindrift-claude-code-oauth-token",
				"rbw get spindrift-anthropic-api-key",
			},
			wantErrNaming: claudePairNames,
		},
		{
			name:      "both present fetches only OAuth",
			wantOAuth: "value-claude-code-oauth-token",
			wantCalls: []string{"rbw get spindrift-claude-code-oauth-token"},
		},
		{
			name:      "claude never fetches the opencode credential even when the vault lacks it",
			failItems: []string{"opencode-auth-content"},
			wantOAuth: "value-claude-code-oauth-token",
			wantCalls: []string{"rbw get spindrift-claude-code-oauth-token"},
		},
		{
			name:         "opencode github-copilot sources only the auth content",
			driver:       "opencode",
			model:        "github-copilot/gpt-5",
			wantOpencode: "value-opencode-auth-content",
			wantCalls:    []string{"rbw get spindrift-opencode-auth-content"},
		},
		{
			name:         "opencode set only in the document sources only the auth content",
			docDriver:    "opencode",
			model:        "github-copilot/gpt-5",
			wantOpencode: "value-opencode-auth-content",
			wantCalls:    []string{"rbw get spindrift-opencode-auth-content"},
		},
		{
			name:          "opencode github-copilot vault miss is an error",
			driver:        "opencode",
			model:         "github-copilot/gpt-5",
			failItems:     []string{"opencode-auth-content"},
			wantCalls:     []string{"rbw get spindrift-opencode-auth-content"},
			wantErrNaming: []string{"OPENCODE_AUTH_CONTENT"},
		},
		{
			name:         "opencode with a non-copilot model still sources the auth content best-effort",
			driver:       "opencode",
			model:        "anthropic/claude-sonnet-5",
			wantOpencode: "value-opencode-auth-content",
			wantCalls:    []string{"rbw get spindrift-opencode-auth-content"},
		},
		{
			name:      "opencode with a non-copilot model skips a vault miss silently",
			driver:    "opencode",
			model:     "anthropic/claude-sonnet-5",
			failItems: []string{"opencode-auth-content", "claude-code-oauth-token", "anthropic-api-key"},
			wantCalls: []string{"rbw get spindrift-opencode-auth-content"},
		},
		{
			name:         "opencode set only in the document with a non-copilot model sources best-effort",
			docDriver:    "opencode",
			model:        "anthropic/claude-sonnet-5",
			wantOpencode: "value-opencode-auth-content",
			wantCalls:    []string{"rbw get spindrift-opencode-auth-content"},
		},
		{
			name:         "opencode with a copilot reviewer tier sources the auth content",
			driver:       "opencode",
			model:        "anthropic/claude-sonnet-5",
			tiers:        map[string]string{"REVIEW_MODEL": "github-copilot/gpt-5"},
			failItems:    []string{"claude-code-oauth-token", "anthropic-api-key"},
			wantOpencode: "value-opencode-auth-content",
			wantCalls:    []string{"rbw get spindrift-opencode-auth-content"},
		},
		{
			name:          "opencode with a copilot reviewer tier and a vault miss is an error",
			driver:        "opencode",
			model:         "anthropic/claude-sonnet-5",
			tiers:         map[string]string{"REVIEW_MODEL": "github-copilot/gpt-5"},
			failItems:     []string{"opencode-auth-content"},
			wantCalls:     []string{"rbw get spindrift-opencode-auth-content"},
			wantErrNaming: []string{"OPENCODE_AUTH_CONTENT"},
		},
		{
			name:          "opencode with a copilot worker tier and a vault miss is an error",
			driver:        "opencode",
			model:         "anthropic/claude-sonnet-5",
			tiers:         map[string]string{"WORKER_MODEL": "github-copilot/gpt-5"},
			failItems:     []string{"opencode-auth-content"},
			wantCalls:     []string{"rbw get spindrift-opencode-auth-content"},
			wantErrNaming: []string{"OPENCODE_AUTH_CONTENT"},
		},
		{
			name:          "opencode with a copilot scout tier and a vault miss is an error",
			driver:        "opencode",
			model:         "anthropic/claude-sonnet-5",
			tiers:         map[string]string{"SCOUT_MODEL": "github-copilot/gpt-5"},
			failItems:     []string{"opencode-auth-content"},
			wantCalls:     []string{"rbw get spindrift-opencode-auth-content"},
			wantErrNaming: []string{"OPENCODE_AUTH_CONTENT"},
		},
		{
			name:          "opencode with a copilot filer tier and a vault miss is an error",
			driver:        "opencode",
			model:         "anthropic/claude-sonnet-5",
			tiers:         map[string]string{"FILER_MODEL": "github-copilot/gpt-5"},
			failItems:     []string{"opencode-auth-content"},
			wantCalls:     []string{"rbw get spindrift-opencode-auth-content"},
			wantErrNaming: []string{"OPENCODE_AUTH_CONTENT"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			orig := secretCmdRunner
			t.Cleanup(func() { secretCmdRunner = orig })
			var calls []string
			secretCmdRunner = func(cmd string) (string, error) {
				calls = append(calls, cmd)
				for _, item := range tc.failItems {
					if strings.HasSuffix(cmd, "-"+item) {
						return "", errors.New("exit status 1")
					}
				}
				return "value-" + strings.TrimPrefix(cmd, "rbw get spindrift-"), nil
			}
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
			t.Setenv("ANTHROPIC_API_KEY", "")
			t.Setenv("OPENCODE_AUTH_CONTENT", "")
			t.Setenv("GH_TOKEN", "already-set")
			t.Setenv("DRIVER", tc.driver)
			setKnob(t, "MODEL", tc.model)
			// Pin every tier so schema defaults never decide the verdict.
			for _, tier := range []string{"REVIEW_MODEL", "WORKER_MODEL", "SCOUT_MODEL", "FILER_MODEL"} {
				v, ok := tc.tiers[tier]
				if !ok {
					v = "anthropic/claude-sonnet-5"
				}
				setKnob(t, tier, v)
			}
			if tc.docDriver != "" {
				setArtifact(t, "DRIVER", tc.docDriver)
			}
			err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", tmpl})
			if (err != nil) != (len(tc.wantErrNaming) > 0) {
				t.Fatalf("err = %v, want error naming %v", err, tc.wantErrNaming)
			}
			if err != nil {
				for _, want := range tc.wantErrNaming {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not name %s", err, want)
					}
				}
				if strings.Contains(err.Error(), "rbw get") {
					t.Errorf("error %q leaks the command string", err)
				}
				if !strings.Contains(err.Error(), secretcmd.UnlockHint) {
					t.Errorf("error %q lacks the unlock hint", err)
				}
			}
			if !slices.Equal(calls, tc.wantCalls) {
				t.Errorf("runner calls = %q, want %q", calls, tc.wantCalls)
			}
			if got := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); got != tc.wantOAuth {
				t.Errorf("CLAUDE_CODE_OAUTH_TOKEN = %q, want %q", got, tc.wantOAuth)
			}
			if got := os.Getenv("ANTHROPIC_API_KEY"); got != tc.wantAPIKey {
				t.Errorf("ANTHROPIC_API_KEY = %q, want %q", got, tc.wantAPIKey)
			}
			if got := os.Getenv("OPENCODE_AUTH_CONTENT"); got != tc.wantOpencode {
				t.Errorf("OPENCODE_AUTH_CONTENT = %q, want %q", got, tc.wantOpencode)
			}
		})
	}
}

// Under pi each Provider key is its own rule: the template fetches every
// Provider's key, a miss errors only when a visible tier selects that
// Provider, and a miss for a Provider no tier uses is tolerated.
func TestApplySecretCmdFallback_PiProviderKeys(t *testing.T) {
	rules, ok := driver.NewSet().CredentialRules("pi")
	if !ok || len(rules) == 0 {
		t.Fatal("pi Driver has no credential rules")
	}
	var piKeys []string
	for _, r := range rules {
		piKeys = append(piKeys, r.Env...)
	}
	tests := []struct {
		name          string
		model         string
		reviewModel   string
		failItems     []string
		wantErrNaming []string
	}{
		{
			name:  "openai tier fetches every Provider key the vault holds",
			model: "openai/gpt-5",
		},
		{
			name:      "a miss for a Provider no tier uses is tolerated",
			model:     "openai/gpt-5",
			failItems: []string{"gemini-api-key", "groq-api-key"},
		},
		{
			name:          "a miss for the selected Provider is an error",
			model:         "openai/gpt-5",
			failItems:     []string{"openai-api-key"},
			wantErrNaming: []string{"OPENAI_API_KEY"},
		},
		{
			name:          "a later tier selects its own Provider",
			model:         "openai/gpt-5",
			reviewModel:   "google/gemini-3",
			failItems:     []string{"gemini-api-key"},
			wantErrNaming: []string{"GEMINI_API_KEY"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			orig := secretCmdRunner
			t.Cleanup(func() { secretCmdRunner = orig })
			secretCmdRunner = func(cmd string) (string, error) {
				for _, item := range tc.failItems {
					if strings.HasSuffix(cmd, "-"+item) {
						return "", errors.New("exit status 1")
					}
				}
				return "value-" + strings.TrimPrefix(cmd, "rbw get spindrift-"), nil
			}
			for _, k := range piKeys {
				t.Setenv(k, "")
			}
			t.Setenv("GH_TOKEN", "already-set")
			t.Setenv("DRIVER", "pi")
			setKnob(t, "MODEL", tc.model)
			review := tc.reviewModel
			if review == "" {
				review = tc.model
			}
			setKnob(t, "REVIEW_MODEL", review)
			for _, tier := range []string{"WORKER_MODEL", "SCOUT_MODEL", "FILER_MODEL"} {
				setKnob(t, tier, tc.model)
			}
			err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"})
			if (err != nil) != (len(tc.wantErrNaming) > 0) {
				t.Fatalf("err = %v, want error naming %v", err, tc.wantErrNaming)
			}
			for _, want := range tc.wantErrNaming {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %s", err, want)
				}
			}
			// An error stops the walk at the first miss, so set-ness is only
			// asserted on a clean run.
			if err == nil {
				for _, k := range piKeys {
					want := !slices.Contains(tc.failItems, strings.ToLower(strings.ReplaceAll(k, "_", "-")))
					if got := os.Getenv(k) != ""; got != want {
						t.Errorf("%s set = %v, want %v", k, got, want)
					}
				}
			}
		})
	}
}

func TestParseFlags_GlobalSecretCmd_FailureIsError(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		return "partial-secret-leak", errors.New("exit status 1")
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	err := resolveGlobalSecretCmd(t, []string{"--secret-cmd", "rbw get spindrift-{name}"})
	if err == nil {
		t.Fatal("expected error for a failing templated command, got nil")
	}
	if !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Errorf("error should name GH_TOKEN, got: %v", err)
	}
	if strings.Contains(err.Error(), "partial-secret-leak") {
		t.Errorf("error must not leak command output, got: %v", err)
	}
}

func TestParseFlags_GlobalSecretCmd_MissingValue(t *testing.T) {
	_, _, err := parseFlags([]string{"--secret-cmd"})
	if err == nil {
		t.Fatal("expected error when --secret-cmd has no command argument, got nil")
	}
}

func TestParseFlags_NoCmdOrFile_LeavesDirectEnv(t *testing.T) {
	t.Setenv("GH_TOKEN", "direct-value")
	t.Setenv("GH_TOKEN_CMD", "")
	_, _, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := os.Getenv("GH_TOKEN"); got != "direct-value" {
		t.Errorf("GH_TOKEN = %q, want %q (direct env must be left untouched)", got, "direct-value")
	}
}

// Both seams are package vars, so all four combinations run here without a
// real TTY (issue #2559).
func TestIsInteractiveTTY_Composition(t *testing.T) {
	origStdin, origStderr := isStdinTTY, isStderrTTY
	t.Cleanup(func() { isStdinTTY, isStderrTTY = origStdin, origStderr })

	for _, tc := range []struct {
		stdin, stderr, want bool
	}{
		{false, false, false},
		{false, true, false},
		{true, false, false},
		{true, true, true},
	} {
		isStdinTTY = func() bool { return tc.stdin }
		isStderrTTY = func() bool { return tc.stderr }
		if got := isInteractiveTTY(); got != tc.want {
			t.Errorf("isInteractiveTTY() with stdin=%v stderr=%v = %v, want %v", tc.stdin, tc.stderr, got, tc.want)
		}
	}
}

// /dev/null is a character device, so the old os.ModeCharDevice check
// wrongly treated it as an interactive TTY (issue #2559). This runs the real
// call isStdinTTY and isStderrTTY wrap against a real non-tty descriptor;
// faking those package vars would prove nothing about the regression.
func TestTermIsTerminal_DevNull_NotATTY(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer f.Close()
	if term.IsTerminal(f.Fd()) {
		t.Error("want /dev/null to not be reported as a TTY (regression: os.ModeCharDevice used to wrongly treat it as one)")
	}
}

// Every other test here fakes secretCmdRunner, so this one runs the
// production implementation to prove the seam is wired to something real.
func TestSecretCmdRunner_Default_RunsRealCommand(t *testing.T) {
	out, err := secretCmdRunner("printf real-value")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "real-value" {
		t.Errorf("secretCmdRunner(%q) = %q, want %q", "printf real-value", out, "real-value")
	}
}

// When the launcher's own stdin and stderr are TTYs the secret command
// inherits them as raw file descriptors, so a vault tool's prompt and stdin
// read both work while stdout is still captured as the secret (issue #1971).
func TestSecretCmdRunner_Interactive_PassesStdinAndStderr(t *testing.T) {
	origInteractive := isInteractiveTTY
	isInteractiveTTY = func() bool { return true }
	t.Cleanup(func() { isInteractiveTTY = origInteractive })

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stdinW.WriteString("unlock-me\n"); err != nil {
		t.Fatal(err)
	}
	stdinW.Close()
	origStdin := os.Stdin
	os.Stdin = stdinR
	t.Cleanup(func() { os.Stdin = origStdin })

	stderrFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = stderrFile
	t.Cleanup(func() { os.Stderr = origStderr })

	out, err := secretCmdRunner(`read line; printf "vault prompt\n" >&2; printf "secret-for-%s" "$line"`)
	stderrFile.Close()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "secret-for-unlock-me" {
		t.Errorf("secretCmdRunner output = %q, want %q", out, "secret-for-unlock-me")
	}

	stderrOut, err := os.ReadFile(stderrFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stderrOut), "vault prompt") {
		t.Errorf("stderr passthrough missing prompt, got %q", stderrOut)
	}
	if strings.Contains(string(stderrOut), "secret-for") {
		t.Errorf("secret leaked into passed-through stderr, got %q", stderrOut)
	}
}

// Without a TTY, a command that reads stdin gets an immediate EOF instead of
// blocking the run, and its stderr never reaches the launcher's own stderr.
// Behaviour must stay as it was before the TTY gate existed (issue #1971).
func TestSecretCmdRunner_NonInteractive_NoStdinAttached_NoHang(t *testing.T) {
	origInteractive := isInteractiveTTY
	isInteractiveTTY = func() bool { return false }
	t.Cleanup(func() { isInteractiveTTY = origInteractive })

	stderrFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = stderrFile
	t.Cleanup(func() { os.Stderr = origStderr })

	done := make(chan struct{})
	var out string
	var runErr error
	go func() {
		out, runErr = secretCmdRunner(`read line; printf "vault diagnostic\n" >&2; printf "value"`)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("secretCmdRunner hung waiting on stdin in non-interactive mode")
	}
	stderrFile.Close()

	if runErr != nil {
		t.Fatalf("unexpected error: %v", runErr)
	}
	if out != "value" {
		t.Errorf("secretCmdRunner output = %q, want %q", out, "value")
	}
	stderrOut, err := os.ReadFile(stderrFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(stderrOut) != 0 {
		t.Errorf("command stderr leaked to launcher stderr, got %q", stderrOut)
	}
}

func TestPrintHelpFull_ShowsSecretFileFlags(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	for _, want := range []string{"--gh-token-file", "--anthropic-api-key-file", "--claude-code-oauth-token-file"} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %s", want)
		}
	}
}

func TestPrintHelpFull_ShowsSecretCmdFlags(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	for _, want := range []string{"--gh-token-cmd", "--anthropic-api-key-cmd", "--claude-code-oauth-token-cmd"} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %s", want)
		}
	}
}

func TestPrintHelpFull_ShowsGlobalSecretCmd(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	for _, want := range []string{"--secret-cmd", "SECRET_CMD", "{name}"} {
		if !strings.Contains(out, want) {
			t.Errorf("help output missing %s, got:\n%s", want, out)
		}
	}
}

func TestParseFlags_NoBuildPassthrough(t *testing.T) {
	remaining, _, err := parseFlags([]string{"dispatch", "--no-build"})
	if err != nil {
		t.Fatalf("parseFlags with --no-build: unexpected error: %v", err)
	}
	if len(remaining) != 2 || remaining[0] != "dispatch" || remaining[1] != "--no-build" {
		t.Errorf("remaining = %v, want [dispatch --no-build]", remaining)
	}
}

func TestParseFlags_NoBuildWithIssue(t *testing.T) {
	remaining, _, err := parseFlags([]string{"dispatch", "--no-build", "42"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(remaining) != 3 || remaining[1] != "--no-build" || remaining[2] != "42" {
		t.Errorf("remaining = %v, want [dispatch --no-build 42]", remaining)
	}
}

// Each flag is recognised alone (issue #2202 added --self-contained), --force
// aliases --yes, and a repeated flag is accepted silently. All-flag input
// leaves remaining nil, not empty.
func TestParseIssuePositionals_EachFlag(t *testing.T) {
	cases := []struct {
		args []string
		want issueArgs
	}{
		{[]string{"--no-build"}, issueArgs{noBuild: true}},
		{[]string{"--yes"}, issueArgs{yes: true}},
		{[]string{"--force"}, issueArgs{yes: true}},
		{[]string{"--self-contained"}, issueArgs{selfContained: true}},
		{[]string{"--no-build", "123"}, issueArgs{noBuild: true, remaining: []string{"123"}}},
		{[]string{"--self-contained", "42"}, issueArgs{selfContained: true, remaining: []string{"42"}}},
		{[]string{"--yes", "--yes", "42"}, issueArgs{yes: true, remaining: []string{"42"}}},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			if got := parseIssuePositionals(tc.args); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Issue #3054: all three dispatch-family booleans and a numeric issue ID
// must resolve in one pass.
func TestParseIssuePositionals_AllBoolsPlusID(t *testing.T) {
	parsed := parseIssuePositionals([]string{"--no-build", "--yes", "--self-contained", "42"})
	if !parsed.noBuild || !parsed.yes || !parsed.selfContained {
		t.Errorf("noBuild=%v yes=%v selfContained=%v, want all true", parsed.noBuild, parsed.yes, parsed.selfContained)
	}
	if len(parsed.remaining) != 1 || parsed.remaining[0] != "42" {
		t.Errorf("remaining = %v, want [42]", parsed.remaining)
	}
}

func TestParseIssuePositionals_NoBoolsJustID(t *testing.T) {
	parsed := parseIssuePositionals([]string{"42"})
	if parsed.noBuild || parsed.yes || parsed.selfContained {
		t.Errorf("noBuild=%v yes=%v selfContained=%v, want all false", parsed.noBuild, parsed.yes, parsed.selfContained)
	}
	if len(parsed.remaining) != 1 || parsed.remaining[0] != "42" {
		t.Errorf("remaining = %v, want [42]", parsed.remaining)
	}
}

// Pins `spindrift recover --yes 42`, where "--yes" was once mistaken for the
// issue ID (issue #3054).
func TestParseIssuePositionals_BoolBeforeID(t *testing.T) {
	parsed := parseIssuePositionals([]string{"--yes", "42"})
	if !parsed.yes {
		t.Error("want yes=true, got false")
	}
	if len(parsed.remaining) != 1 || parsed.remaining[0] != "42" {
		t.Errorf("remaining = %v, want [42]", parsed.remaining)
	}
}

func TestParseIssuePositionals_IDBeforeBool(t *testing.T) {
	parsed := parseIssuePositionals([]string{"42", "--yes"})
	if !parsed.yes {
		t.Error("want yes=true, got false")
	}
	if len(parsed.remaining) != 1 || parsed.remaining[0] != "42" {
		t.Errorf("remaining = %v, want [42]", parsed.remaining)
	}
}

// Non-numeric positionals pass through unfiltered; parseIssuePositionals's
// doc comment in flags.go says why (issue #3054). A flag-shaped positional,
// such as a slug ID surviving a "--" separator, must also survive verbatim
// (issue #3055), since every issue-taking verb uses remaining unfiltered.
func TestParseIssuePositionals_NonNumericPassedThrough(t *testing.T) {
	parsed := parseIssuePositionals([]string{"--no-build", "foo", "--yes", "42", "bar", "--odd-slug"})
	if !parsed.noBuild || !parsed.yes || parsed.selfContained {
		t.Errorf("noBuild=%v yes=%v selfContained=%v, want noBuild=true yes=true selfContained=false", parsed.noBuild, parsed.yes, parsed.selfContained)
	}
	want := []string{"foo", "42", "bar", "--odd-slug"}
	if len(parsed.remaining) != len(want) {
		t.Fatalf("remaining = %v, want %v", parsed.remaining, want)
	}
	for i, w := range want {
		if parsed.remaining[i] != w {
			t.Errorf("pos %d: got %q, want %q", i, parsed.remaining[i], w)
		}
	}
}

func TestParseFlags_YesPassthrough(t *testing.T) {
	remaining, _, err := parseFlags([]string{"dispatch", "--yes", "42"})
	if err != nil {
		t.Fatalf("parseFlags with --yes: unexpected error: %v", err)
	}
	if len(remaining) != 3 || remaining[1] != "--yes" || remaining[2] != "42" {
		t.Errorf("remaining = %v, want [dispatch --yes 42]", remaining)
	}
}

func TestParseFlags_ForcePassthrough(t *testing.T) {
	remaining, _, err := parseFlags([]string{"dispatch", "--force"})
	if err != nil {
		t.Fatalf("parseFlags with --force: unexpected error: %v", err)
	}
	if len(remaining) != 2 || remaining[1] != "--force" {
		t.Errorf("remaining = %v, want [dispatch --force]", remaining)
	}
}

func TestPrintHelp_ShowsNoBuildFlag(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	if !strings.Contains(buf.String(), "--no-build") {
		t.Error("help output missing --no-build flag")
	}
}

// Issue #2033 added --continuous as the bare-flag alias for
// --continuous-dispatch=1.
func TestPrintHelpFull_ShowsContinuousFlag(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	out := buf.String()
	if !strings.Contains(out, "--continuous ") {
		t.Error("full help output missing --continuous flag")
	}
	if !strings.Contains(out, "--continuous-dispatch") {
		t.Error("full help output's --continuous doc missing a pointer to --continuous-dispatch")
	}
}

// Issue #3793: the Command flags block renders from cliFlags, so every row
// (intercepted included, like the man page) has a described line.
func TestPrintHelpFull_RendersEveryCliFlagRow(t *testing.T) {
	var buf bytes.Buffer
	printHelpFull(&buf)
	lines := strings.Split(buf.String(), "\n")
	for _, f := range cliFlags {
		if f.doc == "" {
			t.Errorf("cliFlags row --%s has no doc", f.flag)
		}
		var line string
		for _, l := range lines {
			if strings.HasPrefix(l, "  --"+f.flag) && strings.Contains(l, f.doc) {
				line = l
				break
			}
		}
		if line == "" {
			t.Errorf("full help has no line carrying --%s and its doc %q", f.flag, f.doc)
			continue
		}
		if verbs := strings.Join(f.verbs, " or "); verbs != "" && !strings.Contains(line, verbs+" subcommand") {
			t.Errorf("--%s line %q missing its %q verb note", f.flag, line, verbs)
		}
	}
}

// Issue #2520 slice 2 added the generic choice-knob guard.
func TestValidateChoice(t *testing.T) {
	t.Run("valid value is a no-op", func(t *testing.T) {
		if err := validateChoice("MERGE_MODE", "auto"); err != nil {
			t.Errorf("validateChoice(MERGE_MODE, auto) = %v, want nil", err)
		}
	})

	t.Run("invalid value names flag, value, and choices", func(t *testing.T) {
		err := validateChoice("MERGE_MODE", "bogus")
		if err == nil {
			t.Fatal("validateChoice(MERGE_MODE, bogus) = nil, want error")
		}
		msg := err.Error()
		for _, want := range []string{"MERGE_MODE", "bogus", "immediate", "auto", "manual"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
	})

	t.Run("unknown env is a no-op", func(t *testing.T) {
		if err := validateChoice("NOT_A_REAL_ENV", "whatever"); err != nil {
			t.Errorf("validateChoice(NOT_A_REAL_ENV, whatever) = %v, want nil", err)
		}
	})

	t.Run("non-choice env is a no-op", func(t *testing.T) {
		// MODEL has no declared choices, so any value is accepted.
		if err := validateChoice("MODEL", "whatever"); err != nil {
			t.Errorf("validateChoice(MODEL, whatever) = %v, want nil", err)
		}
	})

	// Issue #3725: BOX_SIGNAL_CARRIER's two values, "log" and
	// "socket", must both be accepted and any other value rejected naming
	// the knob.
	t.Run("BOX_SIGNAL_CARRIER accepts log", func(t *testing.T) {
		if err := validateChoice("BOX_SIGNAL_CARRIER", "log"); err != nil {
			t.Errorf("validateChoice(BOX_SIGNAL_CARRIER, log) = %v, want nil", err)
		}
	})

	t.Run("BOX_SIGNAL_CARRIER accepts socket", func(t *testing.T) {
		if err := validateChoice("BOX_SIGNAL_CARRIER", "socket"); err != nil {
			t.Errorf("validateChoice(BOX_SIGNAL_CARRIER, socket) = %v, want nil", err)
		}
	})

	t.Run("BOX_SIGNAL_CARRIER rejects an out-of-enum value naming the knob", func(t *testing.T) {
		err := validateChoice("BOX_SIGNAL_CARRIER", "bogus")
		if err == nil {
			t.Fatal("validateChoice(BOX_SIGNAL_CARRIER, bogus) = nil, want error")
		}
		msg := err.Error()
		for _, want := range []string{"BOX_SIGNAL_CARRIER", "bogus", "log", "socket"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
	})
}

func TestSplitVerb(t *testing.T) {
	cases := []struct {
		args     []string
		wantVerb string
		wantRest []string
	}{
		{[]string{"dispatch", "42"}, "dispatch", []string{"42"}},
		{[]string{"--force", "registry", "discover", "a", "b"}, "registry", []string{"discover", "a", "b", "--force"}},
		{[]string{"--yes", "--no-build", "dispatch", "42"}, "dispatch", []string{"42", "--yes", "--no-build"}},
		{[]string{"doctor"}, "doctor", []string{}},
		{[]string{"--no-build"}, "", nil},
		{nil, "", nil},
	}
	for _, tc := range cases {
		verb, rest := splitVerb(tc.args)
		if verb != tc.wantVerb || !slices.Equal(rest, tc.wantRest) {
			t.Errorf("splitVerb(%v) = %q, %v; want %q, %v", tc.args, verb, rest, tc.wantVerb, tc.wantRest)
		}
	}
}

// butler --chore must survive the global flag pass with its value so
// parseButlerArgs sees it (issue #3795); without a cliFlags entry parseFlags
// rejected it as an unknown flag.
func TestParseFlags_ButlerChorePassesThroughWithValue(t *testing.T) {
	remaining, _, err := parseFlags([]string{"butler", "--chore", "bugs"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"butler", "--chore", "bugs"}
	if strings.Join(remaining, " ") != strings.Join(want, " ") {
		t.Errorf("remaining = %v, want %v", remaining, want)
	}
}

// --chore is scoped to the butler verb; elsewhere it stays an unknown flag.
func TestParseFlags_ChoreRejectedUnlessAfterButler(t *testing.T) {
	cases := [][]string{
		{"dispatch", "--chore", "bugs"},
		{"--chore", "bugs", "butler"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, _, err := parseFlags(args)
			if err == nil || !strings.Contains(err.Error(), "unknown flag: --chore") {
				t.Errorf("parseFlags(%v) err = %v, want unknown flag: --chore", args, err)
			}
		})
	}
}

// Every non-intercepted cliFlags entry must be accepted by the parser when
// preceded by its verb, so a table row the parser silently drops fails here
// (issue #3795). Intercepted rows are mainRun's, so parseFlags must reject them.
func TestParseFlags_HonoursEveryCliFlag(t *testing.T) {
	for _, f := range cliFlags {
		t.Run(f.flag, func(t *testing.T) {
			var args []string
			if f.verbs != nil {
				args = append(args, f.verbs[0])
			} else {
				args = append(args, "dispatch")
			}
			args = append(args, "--"+f.flag)
			if f.arg != "" {
				args = append(args, "value")
			}
			remaining, _, err := parseFlags(args)
			if f.intercepted {
				if err == nil || !strings.Contains(err.Error(), "unknown flag: --"+f.flag) {
					t.Fatalf("parseFlags(%v) err = %v, want unknown flag", args, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFlags(%v) err = %v", args, err)
			}
			if f.flag == "secret-cmd" {
				if globalSecretCmdTemplate != "value" {
					t.Errorf("globalSecretCmdTemplate = %q, want value", globalSecretCmdTemplate)
				}
				return
			}
			if strings.Join(remaining, " ") != strings.Join(args, " ") {
				t.Errorf("remaining = %v, want %v", remaining, args)
			}
		})
	}
}

// --all only means something to mainRun's help handling; a verb must not
// swallow it as a parsed flag.
func TestParseFlags_RejectsHelpModifierAll(t *testing.T) {
	for _, args := range [][]string{{"dispatch", "--all"}, {"--all"}} {
		_, _, err := parseFlags(args)
		if err == nil || !strings.Contains(err.Error(), "unknown flag: --all") {
			t.Errorf("parseFlags(%v) err = %v, want unknown flag: --all", args, err)
		}
	}
}

// The same rejection must hold end to end: mainRun only treats --all as a
// help modifier alongside --help.
func TestMainRun_AllWithoutHelpIsUnknownFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"dispatch", "--all"}, &stdout, &stderr)
	if code != 1 {
		t.Errorf("mainRun code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "unknown flag: --all") {
		t.Errorf("stderr missing unknown flag: --all, got:\n%s", stderr.String())
	}
}

// A row's `short` is table data the generated completions and man page
// advertise, but each verb's parser spells its own short form, so the verb's
// parser must treat -<short> exactly like --<flag>. A new short on a verb
// absent from shortParsers fails here until its parser is registered.
func TestCliFlags_ShortFormsMatchVerbParsers(t *testing.T) {
	shortParsers := map[string]func(args []string) string{
		"doctor": func(args []string) string {
			opts, bad, ok := doctorFlagArgs(args)
			return fmt.Sprintf("%+v %q %v", opts, bad, ok)
		},
	}
	for _, f := range cliFlags {
		if f.intercepted || f.short == "" {
			continue
		}
		t.Run(f.flag, func(t *testing.T) {
			if f.verbs == nil {
				t.Fatalf("cliFlags row %q has short %q but no verb: only mainRun-intercepted rows may carry a global short form", f.flag, f.short)
			}
			for _, verb := range f.verbs {
				parse, ok := shortParsers[verb]
				if !ok {
					t.Fatalf("cliFlags row %q has short %q on verb %q, which has no entry in shortParsers: add its flag parser there", f.flag, f.short, verb)
				}
				long, short := parse([]string{"--" + f.flag}), parse([]string{"-" + f.short})
				if long != short {
					t.Errorf("verb %s: -%s parses as %s, but --%s parses as %s", verb, f.short, short, f.flag, long)
				}
			}
		})
	}
}

// mainRunIntercepts and the intercepted rows of lib/cli-flags.nix must name
// each other exactly, so a flag mainRun acts on can't miss completions and the
// man page, nor a row claim interception mainRun doesn't implement.
func TestMainRunIntercepts_MatchCliFlags(t *testing.T) {
	rows := map[string]cliFlag{}
	for _, f := range cliFlags {
		rows[f.flag] = f
	}
	for spelling, name := range mainRunIntercepts {
		f, ok := rows[name]
		if !ok {
			t.Errorf("mainRunIntercepts[%q] = %q: no such cliFlags row", spelling, name)
			continue
		}
		if !f.intercepted {
			t.Errorf("mainRunIntercepts[%q]: row %q is not intercepted", spelling, name)
		}
		if spelling != "--"+f.flag && (f.short == "" || spelling != "-"+f.short) {
			t.Errorf("mainRunIntercepts key %q is neither --%s nor its short form", spelling, f.flag)
		}
	}
	for _, f := range cliFlags {
		if !f.intercepted {
			continue
		}
		if _, ok := mainRunIntercepts["--"+f.flag]; !ok {
			t.Errorf("intercepted row %q: --%s missing from mainRunIntercepts", f.flag, f.flag)
		}
		if f.short != "" {
			if _, ok := mainRunIntercepts["-"+f.short]; !ok {
				t.Errorf("intercepted row %q: -%s missing from mainRunIntercepts", f.flag, f.short)
			}
		}
	}
}

// --research reaches doctorFlagArgs through the global flag pass like
// --butler (issue #4400).
func TestDoctorFlagArgs_Research(t *testing.T) {
	remaining, _, err := parseFlags([]string{"doctor", "--research"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts, bad, ok := doctorFlagArgs(remaining[1:])
	if !ok || bad != "" || !opts.selects(researchDoctorFlag) || opts.selects(butlerDoctorFlag) {
		t.Fatalf("doctorFlagArgs(--research) = (%+v, %q, %v), want research only", opts, bad, ok)
	}
	if _, _, err := parseFlags([]string{"dispatch", "--research"}); err == nil {
		t.Errorf("parseFlags(dispatch --research) = nil error, want unknown flag")
	}
}

// A verb-scoped flag's --flag=value spelling passes through to the verb's
// parser without swallowing the next argument.
func TestParseFlags_VerbFlagEqualsFormPassesThrough(t *testing.T) {
	args := []string{"stats", "--root=/a", "--include-inferred=false", "--since", "2026-10-07", "--json"}
	remaining, _, err := parseFlags(args)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(remaining, args) {
		t.Errorf("remaining = %v, want %v", remaining, args)
	}
	if _, _, err := parseFlags([]string{"dispatch", "--root=/a"}); err == nil {
		t.Error("--root=/a after dispatch: want unknown flag error")
	}
}

// A verb's flags are rejected after another verb.
func TestParseFlags_DriverFlagRejectedAfterDispatch(t *testing.T) {
	if _, _, err := parseFlags([]string{"dispatch", "--driver", "opencode"}); err == nil {
		t.Error("--driver after dispatch: want unknown flag error")
	}
}

// subcommandUsage covers an empty registry usage (no trailing space after
// the verb) and a non-empty one.
func TestSubcommandUsage(t *testing.T) {
	cases := map[string]string{
		"build":      "usage: spindrift build",
		"connectors": "usage: spindrift connectors accept [<baseline-file>]",
		"registry":   "usage: spindrift registry discover <repo-dir> <routes-file> [--force]",
	}
	for name, want := range cases {
		if got := subcommandUsage(name); got != want {
			t.Errorf("subcommandUsage(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSubcommandSynopsis(t *testing.T) {
	want := "spindrift registry discover <repo-dir> <routes-file> [--force]"
	if got := subcommandSynopsis("registry"); got != want {
		t.Errorf("subcommandSynopsis(%q) = %q, want %q", "registry", got, want)
	}
}

// An unregistered verb is a programmer error, so subcommandUsage panics
// rather than falling back to a bare usage line.
func TestSubcommandUsage_UnknownNamePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("subcommandUsage of an unregistered verb did not panic")
		}
	}()
	subcommandUsage("no-such-verb")
}

// Schema flags are returned for Resolve, never written to the process
// environment, and reach loadConfig and the Box env through launcherInput.
func TestParseFlags_SchemaFlagReachesConfigWithoutTouchingEnv(t *testing.T) {
	rest, schemaArgs, err := parseFlags([]string{"dispatch", "--max-jobs", "2", "--model", "flag-model", "--auto-format"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if want := []string{"dispatch"}; !slices.Equal(rest, want) {
		t.Errorf("rest = %v, want %v", rest, want)
	}
	if want := []string{"--max-jobs", "2", "--model", "flag-model", "--auto-format"}; !slices.Equal(schemaArgs, want) {
		t.Errorf("schemaArgs = %v, want %v", schemaArgs, want)
	}
	for _, name := range []string{"MAX_JOBS", "MODEL", "AUTO_FORMAT"} {
		if v, ok := os.LookupEnv(name); ok {
			t.Errorf("%s = %q in the process environment, want parseFlags to leave it alone", name, v)
		}
	}

	if _, err := parseResolved(t, []string{"--max-jobs", "2", "--model", "flag-model"}); err != nil {
		t.Fatal(err)
	}
	if got := loadConfig(nil).MaxJobs; got != 2 {
		t.Errorf("loadConfig().MaxJobs = %d, want 2", got)
	}
	if got := resolveBoxEnvVar("MODEL"); got != "flag-model" {
		t.Errorf("resolveBoxEnvVar(MODEL) = %q, want flag-model", got)
	}
}

// A verb flag's value that spells a schema flag is that verb's argument: only
// tokens parseFlags classified as schema flags reach Resolve (#6707).
func TestParseFlags_VerbFlagValueSpellingSchemaFlagIsNotAKnob(t *testing.T) {
	rest, schemaArgs, err := parseFlags([]string{"butler", "--chore", "--model", "x"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if want := []string{"butler", "--chore", "--model", "x"}; !slices.Equal(rest, want) {
		t.Errorf("rest = %v, want %v (--model is --chore's value)", rest, want)
	}
	if len(schemaArgs) != 0 {
		t.Errorf("schemaArgs = %v, want none", schemaArgs)
	}
	if _, err := parseResolved(t, []string{"butler", "--chore", "--model", "x"}); err != nil {
		t.Fatal(err)
	}
	if got, want := resolvedKnob("MODEL"), inputdoc.SchemaDefault("MODEL"); got != want {
		t.Errorf("MODEL = %q, want the default %q", got, want)
	}
}

// Tokens after "--" are verb arguments and never resolve as knobs (#6707).
func TestParseFlags_TokensAfterDoubleDashNeverResolveAsKnobs(t *testing.T) {
	rest, schemaArgs, err := parseFlags([]string{"dispatch", "--", "--model", "x"})
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if want := []string{"dispatch", "--model", "x"}; !slices.Equal(rest, want) {
		t.Errorf("rest = %v, want %v", rest, want)
	}
	if len(schemaArgs) != 0 {
		t.Errorf("schemaArgs = %v, want none", schemaArgs)
	}
}

// A value flag with no following token is reported by the shared
// inputdoc.CheckSchemaFlags scan; the error text is unchanged.
func TestParseFlags_ValueFlag_MissingValueErrors(t *testing.T) {
	_, err := parseResolved(t, []string{"dispatch", "--base-branch"})
	if want := "flag --base-branch requires a value"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

// A malformed schema flag fails before the bare-invocation help path, so
// `spindrift --continuous=no` exits 1 rather than printing help.
func TestMainRun_BareInvalidBoolFlag_ErrorsBeforeHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := mainRunT(t, []string{"--continuous=no"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1; stdout=%q", code, stdout.String())
	}
	if want := `invalid boolean value "no"`; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
	}
}

// stubSecretCmd stubs secretCmdRunner to record the commands it is asked to
// run, and sets globalSecretCmdTemplate. The returned func yields the commands
// recorded so far.
func stubSecretCmd(t *testing.T, template string, run func(cmd string) (string, error)) func() []string {
	t.Helper()
	origRunner, origTemplate := secretCmdRunner, globalSecretCmdTemplate
	t.Cleanup(func() { secretCmdRunner, globalSecretCmdTemplate = origRunner, origTemplate })
	globalSecretCmdTemplate = template
	var ran []string
	secretCmdRunner = func(cmd string) (string, error) {
		ran = append(ran, cmd)
		return run(cmd)
	}
	return func() []string { return ran }
}

// unsetCredential unsets every form of SHADOW_TEST_TOKEN and stubs
// secretCmdRunner.
func unsetCredential(t *testing.T, template string, run func(cmd string) (string, error)) func() []string {
	t.Helper()
	t.Setenv("SHADOW_TEST_TOKEN", "")
	t.Setenv("SHADOW_TEST_TOKEN_CMD", "")
	return stubSecretCmd(t, template, run)
}

func failingVault(string) (string, error) { return "", errors.New("vault: no such item") }

// rowRuntime builds the runtime mainRun builds over the installed rows, with
// each credential's `_CMD` run through the stubbed secretCmdRunner.
func rowRuntime(t *testing.T) (*connectorruntime.Runtime, error) {
	t.Helper()
	in, err := connectorInput()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := connectorsetup.New(in, connectorsetup.Options{Run: secretCmdRunner, Sandbox: connectorsandboxtest.InProcess()})
	if err == nil {
		t.Cleanup(func() { _ = rt.Close() })
	}
	return rt, err
}

// rowToken is the credential the runtime serves a row to git, "" when unset.
func rowToken(t *testing.T, rt *connectorruntime.Runtime, name string) string {
	t.Helper()
	row, ok := rt.Row(name)
	if !ok {
		t.Fatalf("no %s row", name)
	}
	cred, err := rt.GitCredential(row)()
	if err != nil {
		return ""
	}
	return cred.Password
}

// useCredentialRows installs the rows of doc with SHADOW_TEST_TOKEN unset, and
// stubs secretCmdRunner with run.
func useCredentialRows(t *testing.T, doc, template string, run func(cmd string) (string, error)) func() []string {
	t.Helper()
	useLauncherRows(t, doc)
	return unsetCredential(t, template, run)
}

func credentialRowDoc(name, extra string) string {
	return `[{"name":"` + name + `","module":"/nonexistent.wasm","credentialEnv":"SHADOW_TEST_TOKEN",
"routes":[{"method":"GET","host":"` + name + `.example","path":"/x"}]` + extra + `}]`
}

// A row that is not the active tracker (a jira Connector imported by
// a Consumer on another tracker) must not fetch or fail on the credential.
func TestConnectorRuntime_RowCredentials_TemplateSkipsRowNothingReads(t *testing.T) {
	ran := useCredentialRows(t, credentialRowDoc("jira", ""), "vault get {name}", failingVault)
	setKnob(t, "ISSUE_TRACKER", "local")
	if _, err := rowRuntime(t); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 0 {
		t.Errorf("runner called: %q", got)
	}
}

// jira's tracker is its Connector, so the active jira tracker's credential
// resolves like a routed row's.
func TestConnectorRuntime_RowCredentials_TemplateRunsForJiraRow(t *testing.T) {
	ran := useCredentialRows(t, credentialRowDoc("jira", ""), "vault get {name}", failingVault)
	setKnob(t, "ISSUE_TRACKER", "jira")
	_, err := rowRuntime(t)
	if err == nil || !strings.Contains(err.Error(), "SHADOW_TEST_TOKEN") {
		t.Fatalf("err = %v, want the template failure naming the env var", err)
	}
	if want := []string{"vault get shadow-test-token"}; !reflect.DeepEqual(ran(), want) {
		t.Errorf("ran %q, want %q", ran(), want)
	}
}

// forgejo's Code Forge and issue tracker are both its Connector, so its
// credential resolves for the active forgejo row on either axis.
func TestConnectorRuntime_RowCredentials_TemplateRunsForForgejoRow(t *testing.T) {
	for _, axis := range []struct{ name, forge, tracker string }{
		{"forge", "forgejo", "local"},
		{"tracker", "git", "forgejo"},
	} {
		t.Run(axis.name, func(t *testing.T) {
			ran := useCredentialRows(t, credentialRowDoc("forgejo", ""), "vault get {name}", func(string) (string, error) { return "tok", nil })
			setKnob(t, "CODE_FORGE", axis.forge)
			setKnob(t, "ISSUE_TRACKER", axis.tracker)
			if _, err := rowRuntime(t); err != nil {
				t.Fatal(err)
			}
			if want := []string{"vault get shadow-test-token"}; !reflect.DeepEqual(ran(), want) {
				t.Errorf("ran %q, want %q", ran(), want)
			}
		})
	}
}

func TestConnectorRuntime_RowCredentials_TemplateSkipsInactiveBackend(t *testing.T) {
	ran := useCredentialRows(t, credentialRowDoc("github", ""), "vault get {name}", failingVault)
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "ISSUE_TRACKER", "jira")
	if _, err := rowRuntime(t); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 0 {
		t.Errorf("runner called: %q", got)
	}
}

// A row nothing reads is skipped whole, `_CMD` included: its credential is not
// this run's to fetch.
func TestConnectorRuntime_RowCredentials_ExplicitCmdSkipsUnreadRow(t *testing.T) {
	ran := useCredentialRows(t, credentialRowDoc("jira", ""), "", failingVault)
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "ISSUE_TRACKER", "local")
	t.Setenv("SHADOW_TEST_TOKEN_CMD", "vault get tok")
	if _, err := rowRuntime(t); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 0 {
		t.Errorf("runner called: %q", got)
	}
}

// The Launcher leaves a missing credential to validate and the launch gates, so
// doctor runs without one.
func TestConnectorRuntime_RowCredentials_UnsetReadRowIsNotAnError(t *testing.T) {
	ran := useCredentialRows(t, credentialRowDoc("github", ""), "", failingVault)
	setKnob(t, "CODE_FORGE", "github")
	setKnob(t, "ISSUE_TRACKER", "github")
	if _, err := rowRuntime(t); err != nil {
		t.Fatalf("err = %v, want nil for an unset credential", err)
	}
	if got := ran(); len(got) != 0 {
		t.Errorf("runner called: %q", got)
	}
}

// ISSUE_ROUTE is a flake-baked knob with no flag (noFlag in lib/env-schema.nix):
// a command-line route would override the Consumer's baked slice of the tracker.
func TestParseFlags_IssueRouteIsNotAFlag(t *testing.T) {
	_, err := parseResolved(t, []string{"--issue-route", "label=x", "dispatch"})
	if err == nil || !strings.Contains(err.Error(), "unknown flag: --issue-route") {
		t.Errorf("parseResolved err = %v, want unknown flag: --issue-route", err)
	}
}

// useGithubGHTokenRow installs a github row whose credential is core's GH_TOKEN
// secret knob, with github the active backend and every GH_TOKEN form unset.
func useGithubGHTokenRow(t *testing.T, run func(string) (string, error)) func() []string {
	t.Helper()
	doc := `[{"name":"github","module":"/nonexistent.wasm","credentialEnv":"GH_TOKEN",
"routes":[{"method":"GET","host":"github.example","path":"/x"}]}]`
	useLauncherRows(t, doc)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GH_TOKEN_CMD", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
	ran := stubSecretCmd(t, "", run)
	setKnob(t, "CODE_FORGE", "github")
	setKnob(t, "ISSUE_TRACKER", "github")
	return ran
}

// GH_TOKEN is both a core secret knob and the github row's credential, so
// parseFlags already resolved GH_TOKEN_CMD: the row pass and the template
// fallback must not run the vault command a second time.
func TestGHTokenCmd_GithubRunResolvesOnce(t *testing.T) {
	ran := useGithubGHTokenRow(t, func(string) (string, error) { return "from-cmd\n", nil })
	t.Setenv("GH_TOKEN_CMD", "vault get gh")
	if _, err := parseResolved(t, nil); err != nil {
		t.Fatal(err)
	}
	if err := applySecretCmdFallback(); err != nil {
		t.Fatal(err)
	}
	rt, err := rowRuntime(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := rowToken(t, rt, "github"); got != "from-cmd" {
		t.Errorf("github row credential = %q, want from-cmd", got)
	}
	if want := []string{"vault get gh"}; !reflect.DeepEqual(ran(), want) {
		t.Errorf("ran %q, want exactly %q", ran(), want)
	}
}

func TestSecretCmdTemplate_GithubRunSuppliesGHTokenOnce(t *testing.T) {
	ran := useGithubGHTokenRow(t, func(string) (string, error) { return "from-template\n", nil })
	if _, err := parseResolved(t, []string{"--secret-cmd", "vault get {name}"}); err != nil {
		t.Fatal(err)
	}
	if err := applySecretCmdFallback(); err != nil {
		t.Fatal(err)
	}
	rt, err := rowRuntime(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := rowToken(t, rt, "github"); got != "from-template" {
		t.Errorf("github row credential = %q, want from-template", got)
	}
	if want := []string{"vault get gh-token"}; !reflect.DeepEqual(ran(), want) {
		t.Errorf("ran %q, want exactly %q", ran(), want)
	}
}

// A row may name a core secret knob as its credential (forgejo's FORGEJO_TOKEN,
// issue #7500). parseFlags already ran that knob's `_CMD`, so this pass must
// not run the vault a second time.
func TestConnectorRuntime_RowCredentials_SkipsRowCredentialACoreSecretResolved(t *testing.T) {
	doc := `[{"name":"forgejo","module":"/nonexistent.wasm","credentialEnv":"FORGEJO_TOKEN",
"routes":[{"method":"GET","host":"forgejo.example","path":"/x"}]}]`
	useLauncherRows(t, doc)
	setKnob(t, "CODE_FORGE", "forgejo")
	setKnob(t, "ISSUE_TRACKER", "forgejo")
	t.Setenv("FORGEJO_TOKEN", "already-resolved")
	t.Setenv("FORGEJO_TOKEN_CMD", "vault get forgejo")
	ran := stubSecretCmd(t, "", failingVault)
	if _, err := rowRuntime(t); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 0 {
		t.Errorf("runner called: %q, want none (the core secret pass owns FORGEJO_TOKEN_CMD)", got)
	}
}

// Each shipped row's credential resolves through the launcher's own sequence
// (parseFlags, then the row pass, then the SECRET_CMD fallback) from one
// command, run exactly once.
func TestRowCredentials_ResolveOnceThroughLauncherSequence(t *testing.T) {
	const rows = `[
{"name":"github","module":"/nonexistent.wasm","credentialEnv":"GH_TOKEN",
 "routes":[{"method":"GET","host":"github.example","path":"/x"}]},
{"name":"forgejo","module":"/nonexistent.wasm","credentialEnv":"FORGEJO_TOKEN",
 "routes":[{"method":"GET","host":"forgejo.example","path":"/x"}]},
{"name":"jira","module":"/nonexistent.wasm","credentialEnv":"JIRA_TOKEN",
 "credentialScheme":"basic","identityEnv":"JIRA_EMAIL",
 "routes":[{"method":"GET","host":"jira.example","path":"/x"}]}]`
	cases := []struct {
		name, forge, tracker string
		args                 []string
		env                  map[string]string
		row, wantRan         string
	}{
		{"GH_TOKEN_CMD", "github", "github", nil, map[string]string{"GH_TOKEN_CMD": "vault get gh"}, "github", "vault get gh"},
		{"FORGEJO_TOKEN_CMD", "forgejo", "forgejo", nil, map[string]string{"FORGEJO_TOKEN_CMD": "vault get fj"}, "forgejo", "vault get fj"},
		{"JIRA_TOKEN_CMD", "local", "jira", nil, map[string]string{"JIRA_TOKEN_CMD": "vault get jt"}, "jira", "vault get jt"},
		{"--secret-cmd github", "github", "github", []string{"--secret-cmd", "vault get {name}"}, nil, "github", "vault get gh-token"},
		{"--secret-cmd forgejo", "forgejo", "forgejo", []string{"--secret-cmd", "vault get {name}"}, nil, "forgejo", "vault get forgejo-token"},
		{"--secret-cmd jira", "local", "jira", []string{"--secret-cmd", "vault get {name}"}, nil, "jira", "vault get jira-token"},
		{"SECRET_CMD github", "github", "github", nil, map[string]string{"SECRET_CMD": "vault get {name}"}, "github", "vault get gh-token"},
		{"SECRET_CMD forgejo", "forgejo", "forgejo", nil, map[string]string{"SECRET_CMD": "vault get {name}"}, "forgejo", "vault get forgejo-token"},
		{"SECRET_CMD jira", "local", "jira", nil, map[string]string{"SECRET_CMD": "vault get {name}"}, "jira", "vault get jira-token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useLauncherRows(t, rows)
			for _, env := range []string{"GH_TOKEN", "FORGEJO_TOKEN", "JIRA_TOKEN", "JIRA_EMAIL", "SECRET_CMD"} {
				t.Setenv(env, "")
				t.Setenv(env+"_CMD", "")
			}
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing-value")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			ran := stubSecretCmd(t, "", func(string) (string, error) { return "resolved\n", nil })
			setKnob(t, "CODE_FORGE", tc.forge)
			setKnob(t, "ISSUE_TRACKER", tc.tracker)
			if _, err := parseResolved(t, tc.args); err != nil {
				t.Fatal(err)
			}
			if err := applySecretCmdFallback(); err != nil {
				t.Fatal(err)
			}
			rt, err := rowRuntime(t)
			if err != nil {
				t.Fatal(err)
			}
			if got := rowToken(t, rt, tc.row); got != "resolved" {
				t.Errorf("%s row credential = %q, want resolved", tc.row, got)
			}
			if want := []string{tc.wantRan}; !reflect.DeepEqual(ran(), want) {
				t.Errorf("ran %q, want exactly %q", ran(), want)
			}
		})
	}
}

// GH_TOKEN_REFRESH_FILE reaches the Connector runtime from the Launcher input,
// whether the flag or the document sets it (the environment is no tier): a
// token rewritten into the file is the next git credential of the github row,
// with no GH_TOKEN of its own.
func TestConnectorRuntime_RowCredentials_RefreshFileFromLauncherInputRotatesGitCredential(t *testing.T) {
	for _, tier := range []string{"document", "flag"} {
		t.Run(tier, func(t *testing.T) {
			useGithubGHTokenRow(t, failingVault)
			path := filepath.Join(t.TempDir(), "gh-token")
			var argv []string
			if tier == "document" {
				useDoc(t, &inputdoc.Document{Settings: map[string]string{"GH_TOKEN_REFRESH_FILE": path}})
			} else {
				argv = []string{"--gh-token-refresh-file", path}
			}
			if _, err := parseResolved(t, argv); err != nil {
				t.Fatal(err)
			}
			rt, err := rowRuntime(t)
			if err != nil {
				t.Fatalf("a refresh file stands in for an unset GH_TOKEN: %v", err)
			}
			row, ok := rt.Row("github")
			if !ok {
				t.Fatal("no github row")
			}
			git := rt.GitCredential(row)

			for _, token := range []string{"tok-one", "tok-two"} {
				if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if cred, err := git(); err != nil || cred.Password != token {
					t.Fatalf("after writing %s: GitCredential = (%v, %v), want password %s", token, cred, err, token)
				}
			}
			if os.Getenv("GH_TOKEN") != "" {
				t.Error("GH_TOKEN was exported to the process environment")
			}
		})
	}
}

func TestParseFlags_RecordsSecretKnobCmds(t *testing.T) {
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(string) (string, error) { return "v", nil }

	t.Run("flag form", func(t *testing.T) {
		t.Setenv("GH_TOKEN", "")
		if _, _, err := parseFlags([]string{"--gh-token-cmd", "rbw get pat"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := secretKnobCmds["GH_TOKEN"]; got != "rbw get pat" {
			t.Errorf("secretKnobCmds[GH_TOKEN] = %q, want %q", got, "rbw get pat")
		}
	})

	t.Run("env form", func(t *testing.T) {
		t.Setenv("GH_TOKEN", "")
		t.Setenv("GH_TOKEN_CMD", "rbw get env-pat")
		if _, _, err := parseFlags(nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := secretKnobCmds["GH_TOKEN"]; got != "rbw get env-pat" {
			t.Errorf("secretKnobCmds[GH_TOKEN] = %q, want %q", got, "rbw get env-pat")
		}
	})

	t.Run("file and literal record nothing", func(t *testing.T) {
		tokenFile := filepath.Join(t.TempDir(), "tok")
		if err := os.WriteFile(tokenFile, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GH_TOKEN", "literal")
		if _, _, err := parseFlags([]string{"--gh-token-file", tokenFile}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(secretKnobCmds) != 0 {
			t.Errorf("secretKnobCmds = %v, want empty", secretKnobCmds)
		}
	})

	t.Run("no stale entries across calls", func(t *testing.T) {
		t.Setenv("GH_TOKEN", "")
		if _, _, err := parseFlags([]string{"--gh-token-cmd", "rbw get pat"}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		t.Setenv("GH_TOKEN", "literal")
		if _, _, err := parseFlags(nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(secretKnobCmds) != 0 {
			t.Errorf("secretKnobCmds = %v, want empty on the second call", secretKnobCmds)
		}
	})
}

func TestParseRecoverArgs_IncludeStranded(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		wantFlag  bool
		wantRest  []string
		wantError bool
	}{
		{"queue mode", []string{"--include-stranded"}, true, nil, false},
		{"absent", nil, false, nil, false},
		{"issue number", []string{"42"}, false, []string{"42"}, false},
		{"with an issue number", []string{"42", "--include-stranded"}, false, nil, true},
		{"value false", []string{"--include-stranded=false"}, false, nil, true},
		{"value true", []string{"--include-stranded=true"}, false, nil, true},
		{"repeated", []string{"--include-stranded", "--include-stranded"}, true, nil, false},
		{"repeated beside a value", []string{"--include-stranded", "--include-stranded=true"}, false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed, includeStranded, err := parseRecoverArgs(tc.args)
			if (err != nil) != tc.wantError {
				t.Fatalf("err = %v, want error %v", err, tc.wantError)
			}
			if err != nil {
				return
			}
			if includeStranded != tc.wantFlag || !slices.Equal(parsed.remaining, tc.wantRest) {
				t.Errorf("includeStranded = %v, remaining = %v, want %v, %v", includeStranded, parsed.remaining, tc.wantFlag, tc.wantRest)
			}
		})
	}
}

// --include-stranded is scoped to the demand and recover verbs; every other
// verb, and the flag ahead of its verb, rejects it as unknown.
func TestScanFlags_IncludeStrandedVerbScoped(t *testing.T) {
	for _, verb := range []string{"demand", "recover"} {
		args := []string{verb, "--include-stranded"}
		sc, err := scanFlags(args)
		if err != nil || !slices.Equal(sc.remaining, args) {
			t.Errorf("scanFlags(%v): remaining = %v, err = %v, want the flag left for %s", args, sc.remaining, err, verb)
		}
	}
	for _, args := range [][]string{
		{"dispatch", "--include-stranded"},
		{"research", "--include-stranded"},
		{"preview", "--include-stranded"},
		{"build", "--include-stranded"},
		{"reconcile", "--include-stranded"},
		{"late-merges", "--include-stranded"},
		{"--include-stranded", "demand"},
	} {
		if _, err := scanFlags(args); err == nil || !strings.Contains(err.Error(), "unknown flag: --include-stranded") {
			t.Errorf("scanFlags(%v) err = %v, want unknown flag: --include-stranded", args, err)
		}
	}
}

// --answer-cache is scoped to the demand verb alone; every other verb, recover
// included, and the flag ahead of its verb, rejects it as unknown.
func TestScanFlags_AnswerCacheVerbScoped(t *testing.T) {
	args := []string{"demand", "--answer-cache"}
	sc, err := scanFlags(args)
	if err != nil || !slices.Equal(sc.remaining, args) {
		t.Errorf("scanFlags(%v): remaining = %v, err = %v, want the flag left for demand", args, sc.remaining, err)
	}
	for _, args := range [][]string{
		{"dispatch", "--answer-cache"},
		{"research", "--answer-cache"},
		{"recover", "--answer-cache"},
		{"preview", "--answer-cache"},
		{"--answer-cache", "demand"},
	} {
		if _, err := scanFlags(args); err == nil || !strings.Contains(err.Error(), "unknown flag: --answer-cache") {
			t.Errorf("scanFlags(%v) err = %v, want unknown flag: --answer-cache", args, err)
		}
	}
}
