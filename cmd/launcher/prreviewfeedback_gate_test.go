package main

import (
	"strings"
	"testing"
)

// mkHarness's prReviewFeedbackOk assert proves the knob against the baked
// CODE_FORGE; this gate backstops a runtime override (env or
// --pr-review-feedback), so the cases need only the registry's row bits.
func TestPRReviewFeedbackGate_Table(t *testing.T) {
	cases := []struct {
		name      string
		knob      bool
		codeForge string
		wantErr   bool
	}{
		{"knob on github passes", true, "github", false},
		{"knob on forgejo rejects", true, "forgejo", true},
		{"knob on git rejects", true, "git", true},
		{"knob on local rejects", true, "local", true},
		{"knob on unregistered forge rejects", true, "bogus-forge", true},
		{"knob off forgejo is a no-op", false, "forgejo", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := minimalValidConfig()
			c.PrReviewFeedback = tc.knob
			c.CodeForge = tc.codeForge

			err := checkPRReviewFeedbackGate(c)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("checkPRReviewFeedbackGate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("checkPRReviewFeedbackGate() = nil, want an error")
			}
			for _, s := range []string{"PR_REVIEW_FEEDBACK", `CODE_FORGE="` + tc.codeForge + `"`} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q should contain %q", err.Error(), s)
				}
			}
		})
	}
}
