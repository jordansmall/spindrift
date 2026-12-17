package inputdoc

import "testing"

// StringValue and IntValue answer by env name from the loaded fields; a
// secret is never readable by name, and a name of the other type class is
// not found.
func TestKnobs_ValueAccessorsResolveByEnvName(t *testing.T) {
	k := Knobs{ButlerChores: "docs", ButlerMaxPromotionsPerDay: 7}

	if got, ok := k.StringValue("BUTLER_CHORES"); !ok || got != "docs" {
		t.Errorf("StringValue(BUTLER_CHORES) = %q, %v; want docs, true", got, ok)
	}
	if got, ok := k.IntValue("BUTLER_MAX_PROMOTIONS_PER_DAY"); !ok || got != 7 {
		t.Errorf("IntValue(BUTLER_MAX_PROMOTIONS_PER_DAY) = %d, %v; want 7, true", got, ok)
	}
	if _, ok := k.IntValue("BUTLER_CHORES"); ok {
		t.Error("IntValue answered a string member")
	}
	if _, ok := k.StringValue("BUTLER_MAX_PROMOTIONS_PER_DAY"); ok {
		t.Error("StringValue answered an int member")
	}
	if _, ok := k.StringValue("NO_SUCH_KNOB"); ok {
		t.Error("StringValue answered an unknown name")
	}
	k.AnthropicAPIKey, k.XaiAPIKey = "secret", "secret"
	for _, s := range SecretKnobs {
		if _, ok := k.StringValue(s.Env); ok {
			t.Errorf("StringValue answered secret %s", s.Env)
		}
	}
}
