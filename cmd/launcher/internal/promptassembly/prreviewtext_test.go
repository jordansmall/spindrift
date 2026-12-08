package promptassembly

import (
	"strings"
	"testing"
)

func TestPRReviewTextSectionEmpty(t *testing.T) {
	if got := prReviewTextSection(Env{IssueNumber: "42"}); got != "" {
		t.Fatalf("prReviewTextSection with empty PRReviewText = %q, want empty", got)
	}
}

// The fence widens past the review text's own backtick run, so a reviewer's
// suggestion block can never close it and impersonate host-authored structure.
func TestPRReviewTextSectionFencesContent(t *testing.T) {
	got := prReviewTextSection(Env{PRReviewText: "payload with ```escape``` attempt"})
	if !strings.Contains(got, "# PR REVIEW") {
		t.Fatalf("missing heading:\n%s", got)
	}
	if !strings.Contains(got, "````\npayload with ```escape``` attempt\n````") {
		t.Fatalf("fence not widened past the payload's backtick run:\n%s", got)
	}
}

// The section lands after the template body (and after any issue text) in
// both bodies, and an unset PRReviewText leaves neither carrying it.
func TestAssembleAppendsPRReviewSection(t *testing.T) {
	reg, env0 := syntheticRegistry(t, nil, nil)
	without, err := Assemble(env0, reg)
	if err != nil {
		t.Fatalf("Assemble (without): %v", err)
	}
	if strings.Contains(without.Prompt, "# PR REVIEW") || strings.Contains(without.ReviewPromptText, "# PR REVIEW") {
		t.Fatal("a Dispatch without PRReviewText carries a # PR REVIEW section")
	}

	env := env0
	env.IssueText = "issue body text"
	env.PRReviewText = "please rename this"
	got, err := Assemble(env, reg)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	section := prReviewTextSection(env)
	if !strings.HasSuffix(got.Prompt, "\n\n"+issueTextSection(env)+"\n\n"+section) {
		t.Errorf("Prompt does not end with the issue text then PR review section:\n%s", got.Prompt)
	}
	if !strings.HasSuffix(got.ReviewPromptText, "\n\n"+issueTextSection(env)+"\n\n"+section) {
		t.Errorf("ReviewPromptText does not end with the issue text then PR review section:\n%s", got.ReviewPromptText)
	}
}
