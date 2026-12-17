package main

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/inputdoc"
)

// swappedKnobsKind is a Ledger-keyed row whose knobs name other Butler env
// vars than the Butler row's own, so a read that goes through the typed
// Butler* fields instead of the row's names gives a different answer.
func swappedKnobsKind() *dispatchkind.Descriptor {
	k := *dispatchkind.Butler
	k.Knobs.Units = "BUTLER_CLAIM_TIMEOUT"
	k.Knobs.MaxPatchesPerDay = "BUTLER_MAX_SWEEPS_PER_DAY"
	return &k
}

func TestLedgerKnobNamesResolve(t *testing.T) {
	var k inputdoc.Knobs
	for _, d := range dispatchkind.All {
		if !d.Keying.LedgerKeyed() {
			continue
		}
		for _, name := range []string{d.Knobs.Units, d.Knobs.Every, d.Knobs.Classes, d.Knobs.PatchClasses} {
			if _, ok := k.StringValue(name); !ok {
				t.Errorf("kind %s: knob %q is not a string knob", d.Name, name)
			}
		}
		for _, name := range []string{
			d.Knobs.MaxSweepsPerDay, d.Knobs.MaxFindingsPerDay, d.Knobs.MaxFindingsPerSweep,
			d.Knobs.DailyTokenCeiling, d.Knobs.MaxPromotionsPerDay, d.Knobs.MaxPatchesPerDay,
		} {
			if _, ok := k.IntValue(name); !ok {
				t.Errorf("kind %s: knob %q is not an int knob", d.Name, name)
			}
		}
	}
}

func TestButlerBudgets_ReadsTheKindRow(t *testing.T) {
	cfg := config{
		Knobs:        inputdoc.Knobs{ButlerMaxSweepsPerDay: 7, ButlerMaxPatchesPerDay: 3},
		dispatchKind: swappedKnobsKind(),
	}
	b := butlerBudgets(cfg)
	if b.MaxPatchesPerDay != 7 || b.MaxSweepsPerDay != 7 {
		t.Errorf("budgets = %+v, want MaxPatchesPerDay 7 (via the row's name) and MaxSweepsPerDay 7", b)
	}
}

func TestButlerPreflight_ReadsTheKindRow(t *testing.T) {
	cfg := config{
		Knobs:        inputdoc.Knobs{CodeForge: "local", ButlerClaimTimeout: "named-by-row"},
		dispatchKind: swappedKnobsKind(),
	}
	_, err := butlerPreflight(cfg, "other", true, nil, choreCatalog{})
	want := `chore "other" is not enabled (BUTLER_CLAIM_TIMEOUT="named-by-row")`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want it to contain %s", err, want)
	}
}
