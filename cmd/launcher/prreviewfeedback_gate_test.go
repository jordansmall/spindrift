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

// mkHarness's prReviewBotFeedbackOk assert proves the knob against the baked
// PR_REVIEW_FEEDBACK and CODE_FORGE; this gate backstops a runtime override
// of either.
func TestPRReviewBotFeedbackGate_Table(t *testing.T) {
	cases := []struct {
		name      string
		knob      bool
		feedback  bool
		codeForge string
		wantErr   bool
		wantSubs  []string
	}{
		{"knob on feedback on github passes", true, true, "github", false, nil},
		{"knob on feedback off github rejects", true, false, "github", true, []string{"PR_REVIEW_BOT_FEEDBACK", "PR_REVIEW_FEEDBACK"}},
		{"knob on forgejo rejects", true, true, "forgejo", true, []string{"PR_REVIEW_BOT_FEEDBACK", `CODE_FORGE="forgejo"`}},
		{"knob on git rejects", true, true, "git", true, []string{"PR_REVIEW_BOT_FEEDBACK", `CODE_FORGE="git"`}},
		{"knob on local rejects", true, true, "local", true, []string{"PR_REVIEW_BOT_FEEDBACK", `CODE_FORGE="local"`}},
		// checkPRReviewFeedbackGate reports an unregistered forge, so doctor
		// does not list one cause twice.
		{"knob on unregistered forge is left to the feedback gate", true, true, "bogus-forge", false, nil},
		{"knob off forgejo is a no-op", false, false, "forgejo", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := minimalValidConfig()
			c.PrReviewBotFeedback = tc.knob
			c.PrReviewFeedback = tc.feedback
			c.CodeForge = tc.codeForge

			err := checkPRReviewBotFeedbackGate(c)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("checkPRReviewBotFeedbackGate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("checkPRReviewBotFeedbackGate() = nil, want an error")
			}
			for _, s := range tc.wantSubs {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q should contain %q", err.Error(), s)
				}
			}
		})
	}
}
