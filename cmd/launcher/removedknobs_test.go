package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
)

// Aliases, so a fixture row stays assignable to the generated table's element
// type.
type (
	removedKnob   = struct{ env, message string }
	removedChoice = struct{ env, value, message string }
)

func TestRemovedKnobsCheck_PassesWhenUnset(t *testing.T) {
	if _, err := removedKnobsCheck().Probe(); err != nil {
		t.Fatalf("Probe() err = %v, want nil with no removed knob set", err)
	}
}

// withRemovedKnobRows swaps in fixture rows for the test, so a mechanism test
// names no row of the generated table.
func withRemovedKnobRows(t *testing.T, rows ...removedKnob) {
	t.Helper()
	old := removedKnobs
	removedKnobs = rows
	t.Cleanup(func() { removedKnobs = old })
}

// Every row rejects whichever source sets it. Set-but-empty counts: an explicit
// `KNOB=` in an env file is still a stale setting.
func TestRemovedKnobsCheck_RejectsEveryRow(t *testing.T) {
	for _, row := range removedKnobs {
		assertRejected := func(t *testing.T) {
			t.Helper()
			_, err := removedKnobsCheck().Probe()
			if err == nil || !strings.Contains(err.Error(), row.message) {
				t.Errorf("Probe() err = %v, want it to contain %q", err, row.message)
			}
		}
		t.Run(row.env, func(t *testing.T) {
			t.Run("env set but empty", func(t *testing.T) {
				t.Setenv(row.env, "")
				assertRejected(t)
			})
			t.Run("env set", func(t *testing.T) {
				t.Setenv(row.env, "x")
				assertRejected(t)
			})
			t.Run("input document", func(t *testing.T) {
				useDoc(t, &inputdoc.Document{Settings: map[string]string{row.env: "x"}})
				assertRejected(t)
			})
		})
	}
}

// Both dispatch (validate) and `spindrift doctor` (validateConfig) must see
// the rejection.
func TestRemovedKnob_FailsDispatchAndDoctorValidation(t *testing.T) {
	const want = "FIXTURE_KNOB was removed: a fixture knob; delete the setting"
	withRemovedKnobRows(t, removedKnob{"FIXTURE_KNOB", want})
	t.Setenv("FIXTURE_KNOB", "true")
	c := minimalValidConfig()
	for name, err := range map[string]error{"validate": validate(c), "validateConfig": validateConfig(c)} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s() err = %v, want it to contain %q", name, err, want)
		}
	}
}

// Rejections from every set row reach the Consumer in one joined error.
func TestRemovedKnobsCheck_JoinsEveryRejection(t *testing.T) {
	withRemovedKnobRows(t,
		removedKnob{"FIXTURE_ONE", "FIXTURE_ONE was removed"},
		removedKnob{"FIXTURE_TWO", "FIXTURE_TWO was removed"},
	)
	t.Setenv("FIXTURE_ONE", "x")
	t.Setenv("FIXTURE_TWO", "x")
	_, err := removedKnobsCheck().Probe()
	if want := "FIXTURE_ONE was removed; FIXTURE_TWO was removed"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Probe() err = %v, want it to contain %q", err, want)
	}
}

// removedChoiceRows is every (knob, removed value, message) row of the flag
// table, in a stable order.
func removedChoiceRows() (rows []removedChoice) {
	for _, f := range inputdoc.SchemaFlags {
		for _, value := range slices.Sorted(maps.Keys(f.RemovedChoices)) {
			rows = append(rows, removedChoice{f.Env, value, f.RemovedChoices[value]})
		}
	}
	return rows
}

// withRemovedChoice adds a fixture removed choice to a real knob's row, so a
// mechanism test names no removed choice of the generated table. The real rows
// stay: setKnob, loadConfig and choiceKnobRegistry read them.
func withRemovedChoice(t *testing.T, env, value, message string) {
	t.Helper()
	orig := inputdoc.SchemaFlags
	t.Cleanup(func() { inputdoc.SchemaFlags = orig })
	rows := slices.Clone(orig)
	i := slices.IndexFunc(rows, func(f inputdoc.FlagEntry) bool { return f.Env == env })
	if i < 0 {
		t.Fatalf("withRemovedChoice: %s is not a schema knob", env)
	}
	rows[i].RemovedChoices = maps.Clone(rows[i].RemovedChoices)
	if rows[i].RemovedChoices == nil {
		rows[i].RemovedChoices = map[string]string{}
	}
	rows[i].RemovedChoices[value] = message
	inputdoc.SchemaFlags = rows
}

// runnableConfig resolves the config from whatever source the test set up and
// fills in the launch-time fields a valid dispatch needs.
func runnableConfig(t *testing.T) config {
	t.Helper()
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
	c := loadConfig(nil)
	c.runtime = "echo"
	c.GhToken, c.RepoSlug, c.GitUserName, c.GitUserEmail = "ghp_test", "owner/repo", "bot", "bot@example.com"
	return c
}

// A removed choice is rejected with its migration message from every source
// that can set it, at launch (validate) and in doctor (validateConfig).
func TestRemovedChoices_RejectEveryRow(t *testing.T) {
	for _, row := range removedChoiceRows() {
		entry, ok := inputdoc.SchemaFlag(row.env)
		if !ok {
			t.Fatalf("removed choice row %s=%s has no schema flag", row.env, row.value)
		}
		t.Run(row.env+"="+row.value, func(t *testing.T) {
			assertRejected := func(t *testing.T, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), row.message) {
					t.Errorf("err = %v, want it to contain %q", err, row.message)
				}
			}
			assertLaunchRejects := func(t *testing.T) {
				t.Helper()
				c := runnableConfig(t)
				assertRejected(t, validate(c))
				assertRejected(t, validateConfig(c))
			}
			t.Run("env", func(t *testing.T) {
				t.Setenv(row.env, row.value)
				assertLaunchRejects(t)
			})
			t.Run("input document", func(t *testing.T) {
				useDoc(t, &inputdoc.Document{Settings: map[string]string{row.env: row.value}})
				_, err := removedKnobsCheck().Probe()
				assertRejected(t, err)
				assertLaunchRejects(t)
			})
			if entry.Flag != "" {
				t.Run("flag", func(t *testing.T) {
					setKnob(t, row.env, row.value)
					assertLaunchRejects(t)
				})
			}
			if entry.DeprecatedAlias != "" {
				t.Run("deprecated flag alias", func(t *testing.T) {
					restoreLauncherInput(t)
					testFlagArgs = append(slices.Clone(testFlagArgs), "--"+entry.DeprecatedAlias, row.value)
					resolveTestInput(t)
					assertLaunchRejects(t)
				})
			}
			t.Run("validateChoice", func(t *testing.T) {
				assertRejected(t, validateChoice(row.env, row.value))
			})
		})
	}
}

// Every declared choice of every choice knob stays valid, whether or not the
// knob has removed choices.
func TestDeclaredChoices_PassEveryRow(t *testing.T) {
	for _, f := range inputdoc.SchemaFlags {
		for _, choice := range f.Choices {
			t.Run(f.Env+"="+choice, func(t *testing.T) {
				t.Setenv(f.Env, choice)
				if _, err := removedKnobsCheck().Probe(); err != nil {
					t.Errorf("Probe() err = %v, want nil", err)
				}
				if err := validateChoice(f.Env, choice); err != nil {
					t.Errorf("validateChoice() = %v, want nil", err)
				}
			})
		}
	}
}

// A value that was never a choice keeps the generic invalid-choice error
// rather than a migration message.
func TestValidateChoice_UnknownValueKeepsGenericError(t *testing.T) {
	for _, row := range inputdoc.SchemaFlags {
		if len(row.Choices) == 0 {
			continue
		}
		t.Run(row.Env, func(t *testing.T) {
			err := validateChoice(row.Env, "never-a-choice")
			if err == nil || !strings.Contains(err.Error(), "is not valid") {
				t.Errorf("validateChoice() = %v, want the generic invalid-choice error", err)
			}
		})
	}
}

const fixtureRemovedChoice = "fixture-removed"

// withFixtureRemovedMergeMode makes fixtureRemovedChoice a removed MERGE_MODE
// choice: a real choice-registry knob with a flag.
func withFixtureRemovedMergeMode(t *testing.T) (message string) {
	t.Helper()
	message = "MERGE_MODE=" + fixtureRemovedChoice + " was removed: a fixture choice; see MIGRATING.md"
	withRemovedChoice(t, "MERGE_MODE", fixtureRemovedChoice, message)
	return message
}

// The doctor's choice walk skips only a removed value the removed-knobs row
// already reported, not every choice set in the environment.
func TestValidateConfig_ReportsInvalidChoiceFromEnv(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
	t.Setenv("MERGE_MODE", "bogus")
	c := loadConfig(nil)
	c.runtime = "echo"
	c.GhToken, c.RepoSlug, c.GitUserName, c.GitUserEmail = "ghp_test", "owner/repo", "bot", "bot@example.com"
	c.MergeMode = "bogus"
	if err := validateConfig(c); err == nil || !strings.Contains(err.Error(), `MERGE_MODE="bogus" is not valid`) {
		t.Fatalf("validateConfig() = %v, want the MERGE_MODE choice rejection", err)
	}
}

// Without the removed-knobs row in the checks, the walk is the only reporter
// and must still reject an env-set removed choice, once.
func TestValidateConfigChecks_WithoutRemovedKnobsRowStillRejects(t *testing.T) {
	message := withFixtureRemovedMergeMode(t)
	t.Setenv("MERGE_MODE", fixtureRemovedChoice)
	c := loadConfig(nil)
	c.MergeMode = fixtureRemovedChoice
	err := validateConfigChecks(c, nil)
	if n := strings.Count(fmt.Sprint(err), message); n != 1 {
		t.Fatalf("validateConfigChecks() names the removal %d times, want once: %v", n, err)
	}
}

// Doctor names a removed choice once, not from both the row and the walk. The
// flag makes the resolved config carry the value, so the walk really sees it.
func TestValidateConfig_ReportsRemovedChoiceOnce(t *testing.T) {
	message := withFixtureRemovedMergeMode(t)
	t.Setenv("MERGE_MODE", fixtureRemovedChoice)
	setKnob(t, "MERGE_MODE", fixtureRemovedChoice)
	c := runnableConfig(t)
	if c.MergeMode != fixtureRemovedChoice {
		t.Fatalf("MergeMode = %q, want %q", c.MergeMode, fixtureRemovedChoice)
	}
	err := validateConfig(c)
	if n := strings.Count(fmt.Sprint(err), message); n != 1 {
		t.Fatalf("validateConfig() names the removal %d times, want once: %v", n, err)
	}
}

// A row needs only env and message: an env-only knob (one a Connector module
// declared, with no flake option) is caught here from the environment or the
// input document; mkHarness's `defaults` key also rejects it.
func TestRemovedKnobsCheck_RejectsEnvOnlyRow(t *testing.T) {
	want := "FIXTURE_ENV_ONLY was removed: a fixture knob with no flake option; delete the setting"
	withRemovedKnobRows(t, removedKnob{"FIXTURE_ENV_ONLY", want})
	assertRejected := func(t *testing.T) {
		t.Helper()
		if _, err := removedKnobsCheck().Probe(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Probe() err = %v, want it to contain %q", err, want)
		}
	}

	t.Run("env", func(t *testing.T) {
		t.Setenv("FIXTURE_ENV_ONLY", "")
		assertRejected(t)
	})
	t.Run("document", func(t *testing.T) {
		useDoc(t, &inputdoc.Document{Settings: map[string]string{"FIXTURE_ENV_ONLY": "x"}})
		assertRejected(t)
	})
}
