package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
)

func TestRemovedKnobsCheck_PassesWhenUnset(t *testing.T) {
	if _, err := removedKnobsCheck().Probe(); err != nil {
		t.Fatalf("Probe() err = %v, want nil with no removed knob set", err)
	}
}

// withRemovedKnobRows swaps in fixture rows for the test, so a mechanism test
// names no row of the generated table.
func withRemovedKnobRows(t *testing.T, rows ...struct{ env, message string }) {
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
	withRemovedKnobRows(t, struct{ env, message string }{"FIXTURE_KNOB", want})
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
		struct{ env, message string }{"FIXTURE_ONE", "FIXTURE_ONE was removed"},
		struct{ env, message string }{"FIXTURE_TWO", "FIXTURE_TWO was removed"},
	)
	t.Setenv("FIXTURE_ONE", "x")
	t.Setenv("FIXTURE_TWO", "x")
	_, err := removedKnobsCheck().Probe()
	if want := "FIXTURE_ONE was removed; FIXTURE_TWO was removed"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Probe() err = %v, want it to contain %q", err, want)
	}
}

// assertReadWriteRemovedErr pins the migration pointer a removed
// BOX_FORGE_AND_ISSUE_ACCESS=read-write value must carry, not the generic
// "must be read-only" choice error.
func assertReadWriteRemovedErr(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want the read-write removal rejection")
	}
	for _, want := range []string{"BOX_FORGE_AND_ISSUE_ACCESS=read-write was removed", "#6901", "host-mediated", "MIGRATING.md"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err, want)
		}
	}
}

// read-only stays a valid, silent setting: only the removed value is rejected.
func TestRemovedKnobsCheck_BoxAccessValue(t *testing.T) {
	t.Run("read-only passes", func(t *testing.T) {
		t.Setenv("BOX_FORGE_AND_ISSUE_ACCESS", "read-only")
		if _, err := removedKnobsCheck().Probe(); err != nil {
			t.Errorf("Probe() err = %v, want nil for an explicit read-only", err)
		}
	})
	t.Run("read-write in env fails", func(t *testing.T) {
		t.Setenv("BOX_FORGE_AND_ISSUE_ACCESS", "read-write")
		_, err := removedKnobsCheck().Probe()
		assertReadWriteRemovedErr(t, err)
	})
	t.Run("read-write in the input document fails", func(t *testing.T) {
		useDoc(t, &inputdoc.Document{Settings: map[string]string{"BOX_FORGE_AND_ISSUE_ACCESS": "read-write"}})
		_, err := removedKnobsCheck().Probe()
		assertReadWriteRemovedErr(t, err)
	})
}

// Launch time: dispatch (validate) and doctor (validateConfig) both reject
// read-write whichever tier supplied it, and the flag's deprecated alias too.
func TestValidate_RejectsReadWriteBoxAccess(t *testing.T) {
	cases := map[string]func(t *testing.T){
		"env": func(t *testing.T) { t.Setenv("BOX_FORGE_AND_ISSUE_ACCESS", "read-write") },
		"document": func(t *testing.T) {
			useDoc(t, &inputdoc.Document{Settings: map[string]string{"BOX_FORGE_AND_ISSUE_ACCESS": "read-write"}})
		},
		"flag": func(t *testing.T) {
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
			setKnob(t, "BOX_FORGE_AND_ISSUE_ACCESS", "read-write")
		},
		"deprecated flag alias": func(t *testing.T) {
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
			restoreLauncherInput(t)
			testFlagArgs = append(slices.Clone(testFlagArgs), "--box-forge-and-issue-access", "read-write")
			resolveTestInput(t)
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			set(t)
			c := loadConfig(nil)
			c.runtime = "echo"
			c.GhToken, c.RepoSlug, c.GitUserName, c.GitUserEmail = "ghp_test", "owner/repo", "bot", "bot@example.com"
			assertReadWriteRemovedErr(t, validate(c))
			assertReadWriteRemovedErr(t, validateConfig(c))
		})
	}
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
	t.Setenv("BOX_FORGE_AND_ISSUE_ACCESS", "read-write")
	c := loadConfig(nil)
	c.BoxForgeAndIssueAccess = "read-write"
	err := validateConfigChecks(c, nil)
	if n := strings.Count(fmt.Sprint(err), "BOX_FORGE_AND_ISSUE_ACCESS=read-write was removed"); n != 1 {
		t.Fatalf("validateConfigChecks() names the removal %d times, want once: %v", n, err)
	}
}

// Doctor names a removed choice once, not from both the row and the walk. The
// flag makes the resolved config read-write, so the walk really sees it.
func TestValidateConfig_ReportsRemovedChoiceOnce(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
	t.Setenv("BOX_FORGE_AND_ISSUE_ACCESS", "read-write")
	setKnob(t, "BOX_FORGE_AND_ISSUE_ACCESS", "read-write")
	c := loadConfig(nil)
	if c.BoxForgeAndIssueAccess != "read-write" {
		t.Fatalf("BoxForgeAndIssueAccess = %q, want read-write", c.BoxForgeAndIssueAccess)
	}
	c.runtime = "echo"
	c.GhToken, c.RepoSlug, c.GitUserName, c.GitUserEmail = "ghp_test", "owner/repo", "bot", "bot@example.com"
	err := validateConfig(c)
	if n := strings.Count(fmt.Sprint(err), "BOX_FORGE_AND_ISSUE_ACCESS=read-write was removed"); n != 1 {
		t.Fatalf("validateConfig() names the removal %d times, want once: %v", n, err)
	}
}

func TestValidateChoice_BoxAccessReadWriteIsRemoved(t *testing.T) {
	assertReadWriteRemovedErr(t, validateChoice("BOX_FORGE_AND_ISSUE_ACCESS", "read-write"))
	if err := validateChoice("BOX_FORGE_AND_ISSUE_ACCESS", "read-only"); err != nil {
		t.Errorf("validateChoice(read-only) = %v, want nil", err)
	}
	// A value that was never valid keeps the generic choice error.
	if err := validateChoice("BOX_FORGE_AND_ISSUE_ACCESS", "bogus"); err == nil || strings.Contains(err.Error(), "removed") {
		t.Errorf("validateChoice(bogus) = %v, want the generic invalid-choice error", err)
	}
}

// A row needs only env and message: an env-only knob (one a Connector module
// declared, with no flake option) is caught here from the environment or the
// input document; mkHarness's `defaults` key also rejects it.
func TestRemovedKnobsCheck_RejectsEnvOnlyRow(t *testing.T) {
	want := "FIXTURE_ENV_ONLY was removed: a fixture knob with no flake option; delete the setting"
	withRemovedKnobRows(t, struct{ env, message string }{"FIXTURE_ENV_ONLY", want})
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
