//go:build integration

package promptassembly

import (
	"testing"

	"spindrift.dev/launcher/internal/seamtest"
)

// These tests are guards over the production rows and shipped prompts, so
// they read the Nix-rendered registry and prompts tree from the seam fixtures
// rather than a committed copy (a synthetic registry would make them vacuous).

// seamPrompts returns the Nix-rendered prompts dir and fragment registry,
// skipping the test when the seam fixtures are absent.
func seamPrompts(t *testing.T) (string, Registry) {
	t.Helper()
	reg, err := LoadRegistryFile(seamtest.Path(t, "fragments-registry.json"))
	if err != nil {
		t.Fatalf("LoadRegistryFile: %v", err)
	}
	return seamtest.Path(t, "prompts"), reg
}

func seamEnv(prompts string) Env {
	env := coveredEnv()
	env.PromptsDir = prompts
	return env
}

func TestAssembleNoDeprecationWarningFromShippedPrompts(t *testing.T) {
	prompts, reg := seamPrompts(t)
	env := seamEnv(prompts)
	result, err := Assemble(env, reg)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	warnings, err := Validate(env, result, nil)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none for the shipped prompts", warnings)
	}
}
