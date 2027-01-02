package main

// choiceKnobRow is one entry in the ordered choice-knob registry.
type choiceKnobRow struct {
	Env   string
	Value func(c config) string
	// AfterCrossKnobChecks marks the one row (BOX_FORGE_AND_ISSUE_ACCESS) that
	// validate() must check after its cross-knob checks rather than before.
	AfterCrossKnobChecks bool
}

// choiceKnobRegistry is the binary's only enumeration of the choice knobs
// validateChoice checks, so validate() and validateConfig() cannot drift. The
// daemon re-checks the one knob that rides its environment into a child
// (validateSignalCarrier, daemon/main.go).
var choiceKnobRegistry = []choiceKnobRow{
	{Env: "MERGE_MODE", Value: func(c config) string { return c.MergeMode }},
	{Env: "MERGE_METHOD", Value: func(c config) string { return c.MergeMethod }},
	{Env: "SYNC_METHOD", Value: func(c config) string { return c.SyncMethod }},
	{Env: "OVERLAP_GATE", Value: func(c config) string { return c.OverlapGate }},
	{Env: "NETWORK_MODE", Value: func(c config) string { return c.NetworkMode }},
	{Env: "BOX_SIGNAL_CARRIER", Value: func(c config) string { return c.SignalCarrier }},
	{
		Env:                  "BOX_FORGE_AND_ISSUE_ACCESS",
		Value:                func(c config) string { return c.BoxForgeAndIssueAccess },
		AfterCrossKnobChecks: true,
	},
}

// splitChoiceKnobRegistry partitions registry into its pre- and
// post-cross-knob-check rows, preserving registry order within each.
func splitChoiceKnobRegistry(registry []choiceKnobRow) (before, after []choiceKnobRow) {
	for _, r := range registry {
		if r.AfterCrossKnobChecks {
			after = append(after, r)
		} else {
			before = append(before, r)
		}
	}
	return before, after
}

// walkChoiceKnobRegistry runs each row through validateChoice, stopping at the
// first failure unless collectAll: validate() fails fast, validateConfig joins
// every invalid knob.
func walkChoiceKnobRegistry(c config, rows []choiceKnobRow, collectAll bool) []error {
	var errs []error
	for _, r := range rows {
		if err := validateChoice(r.Env, r.Value(c)); err != nil {
			errs = append(errs, err)
			if !collectAll {
				return errs
			}
		}
	}
	return errs
}

func validateChoiceKnobsFailFast(c config, rows []choiceKnobRow) error {
	errs := walkChoiceKnobRegistry(c, rows, false)
	if len(errs) == 0 {
		return nil
	}
	return errs[0]
}

func validateChoiceKnobsErrors(c config, rows []choiceKnobRow) []error {
	return walkChoiceKnobRegistry(c, rows, true)
}
