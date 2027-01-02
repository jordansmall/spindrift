package main

import (
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/inputdoc"
)

func TestDefaultDispatchLabelsMatchEnvSchemaDefaults(t *testing.T) {
	defaults := map[string]string{}
	for _, e := range inputdoc.SchemaFlags {
		defaults[e.Env] = e.Dflt
	}
	l := defaultDispatchLabels
	for _, c := range []struct{ env, got string }{
		{"LABEL", l.Dispatchable},
		{"IN_PROGRESS_LABEL", l.InProgress},
		{"COMPLETE_LABEL", l.Complete},
		{"FAILED_LABEL", l.Failed},
	} {
		want, ok := defaults[c.env]
		if !ok {
			t.Fatalf("no %s row in inputdoc.SchemaFlags", c.env)
		}
		if c.got != want {
			t.Errorf("defaultDispatchLabels for %s = %q, lib/env-schema.nix default is %q", c.env, c.got, want)
		}
	}
	// Ambiguous has no env knob; lib/labels.nix is its only source.
	if _, ok := doctor.TriageLabelMeta[l.Ambiguous]; !ok {
		t.Errorf("defaultDispatchLabels.Ambiguous %q is not a lib/labels.nix label", l.Ambiguous)
	}
}
