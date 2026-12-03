package settle

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
)

// flakeLanderCases are the rows where a no-op fix pass's single CI re-run goes
// green, and the neighbours that must file nothing. Every row runs on the
// issue-filer tracker shape, since a bare Fake cannot file.
func flakeLanderCases() []prCase {
	entry := forge.FailureDetailEntry{Name: "flake check + main set (x86_64-linux)", State: "FAILURE", Log: flakeGoLog}
	detail := renderFlake(entry)
	fc0 := parseFlakeChecks(detail)[0]
	flipThenMerge := []string{"MarkReady:" + testPR, "Merge:" + testPR}
	rerunComment := "fix pass 1 produced no new commit; re-running failed CI jobs once"
	withDetail := func(fc *forge.Fake) {
		fc.SetFailureDetail(testPR, detail)
		fc.PostIssueURL = "https://example.test/o/r/issues/42"
	}
	noFiling := func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
		t.Helper()
		if len(fc.PostIssueCalls) != 0 {
			t.Errorf("PostIssue calls = %+v, want none", fc.PostIssueCalls)
		}
	}
	// greenRerun is the happy row's flow with a variant fake and outcome check:
	// the best-effort rows must land exactly as it does.
	greenRerun := func(name string, shape prShape, setup func(*forge.Fake), check checkFn) prCase {
		return prCase{
			name: name, shape: shape, maxFix: 3, rerun: true,
			checks: []forge.RollupState{red, red, forge.StatePending, green, green},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				withDetail(fc)
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 8))
				setup(fc)
			},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantComments: []string{rerunComment},
			check:        check,
		}
	}
	seedFinding := func(fc *forge.Fake) {
		fc.SetIssue(forge.Issue{Number: "7", Labels: []string{"agent-flake-finding"}, Body: flakeBody([]flakeCheck{fc0}, "https://example.test/pr/0", "sha-0")})
	}
	commentsOn7 := func(fc *forge.Fake) []string {
		var on7 []string
		for _, cc := range fc.CommentCalls {
			if cc.Num == "7" {
				on7 = append(on7, cc.Body)
			}
		}
		return on7
	}
	repeatComments := []string{rerunComment, "This flake happened again"}
	attempted := func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
		t.Helper()
		if len(fc.PostIssueCalls) != 1 {
			t.Errorf("PostIssue calls = %+v, want one attempt", fc.PostIssueCalls)
		}
	}
	twoLegs := renderFlake(
		forge.FailureDetailEntry{Name: "flake check + main set (x86_64-linux)", State: "FAILURE", Log: flakeGoLog},
		forge.FailureDetailEntry{Name: "flake check + main set (aarch64-darwin)", State: "FAILURE", Log: flakeGoLog},
	)
	bothLegs := []string{"x86_64-linux", "aarch64-darwin"}
	twoLegFiled := greenRerun("one flake on two legs files one finding naming both", shapeGithubFiler, func(fc *forge.Fake) {
		fc.SetFailureDetail(testPR, twoLegs)
	}, func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
		t.Helper()
		if len(fc.PostIssueCalls) != 1 {
			t.Fatalf("PostIssue calls = %+v, want exactly one", fc.PostIssueCalls)
		}
		for _, w := range bothLegs {
			if !strings.Contains(fc.PostIssueCalls[0].Body, w) {
				t.Errorf("flake finding body lacks leg %q:\n%s", w, fc.PostIssueCalls[0].Body)
			}
		}
	})
	filedStatuses := []Status{detailOnly, detailOnly, StatusCIRerun, detailOnly, StatusVerifiedMerged}
	filedStep := []Step{stepAt(testPR, detailOnly, "~~ filed flake finding for")}
	twoLegFiled.wantStatuses, twoLegFiled.wantStepsLike = filedStatuses, filedStep
	twoLegSeeded := greenRerun("one flake on two legs comments once on the open finding naming both", shapeGithubFiler, func(fc *forge.Fake) {
		fc.SetFailureDetail(testPR, twoLegs)
		seedFinding(fc)
	}, func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
		t.Helper()
		noFiling(t, fc, nil)
		on7 := commentsOn7(fc)
		if len(on7) != 1 {
			t.Fatalf("comments on issue 7 = %q, want exactly one", on7)
		}
		for _, w := range bothLegs {
			if !strings.Contains(on7[0], w) {
				t.Errorf("flake comment lacks leg %q:\n%s", w, on7[0])
			}
		}
	})
	twoLegSeeded.wantComments = repeatComments
	movedHead := greenRerun("a head that moves before filing files no flake finding", shapeGithubFiler, func(fc *forge.Fake) {
		// before, after and confirm agree; the filer's own read sees a new commit.
		fc.SetHeadCommitSHAs(testPR, []string{"sha-1", "sha-1", "sha-1", "sha-2"})
	}, noFiling)
	postFails := greenRerun("a failing PostIssue leaves the landing untouched", shapeGithubFiler, func(fc *forge.Fake) {
		fc.PostIssueErr = errors.New("tracker down")
	}, attempted)
	unusableURL := greenRerun("an unusable filed URL leaves the landing untouched", shapeGithubFiler, func(fc *forge.Fake) {
		fc.PostIssueErr = fmt.Errorf("filed: %w", forge.ErrFiledUnusableURL)
	}, attempted)
	noFiler := greenRerun("a tracker that cannot file host-side leaves the landing untouched", shapeGithub, func(*forge.Fake) {}, noFiling)
	commentFails := greenRerun("a failing comment on the open finding leaves the landing untouched", shapeGithubFiler, func(fc *forge.Fake) {
		seedFinding(fc)
		fc.CommentErr = errors.New("comment refused")
	}, func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
		t.Helper()
		noFiling(t, fc, nil)
		if n := len(commentsOn7(fc)); n != 1 {
			t.Errorf("comment attempts on issue 7 = %d, want 1", n)
		}
	})
	commentFails.wantComments = repeatComments
	return []prCase{
		twoLegFiled, twoLegSeeded, movedHead, postFails, unusableURL, noFiler, commentFails,
		{
			name: "a re-run that goes green files one flake finding", shape: shapeGithubFiler, maxFix: 3, rerun: true,
			checks: []forge.RollupState{red, red, forge.StatePending, green, green},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				withDetail(fc)
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 8))
			},
			wantStatuses: filedStatuses, wantStepsLike: filedStep,
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantComments: []string{rerunComment},
			check: func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
				t.Helper()
				if len(fc.PostIssueCalls) != 1 {
					t.Fatalf("PostIssue calls = %+v, want exactly one", fc.PostIssueCalls)
				}
				call := fc.PostIssueCalls[0]
				if !slices.Equal(call.Labels, []string{"agent-flake-finding"}) {
					t.Errorf("flake finding labels = %v, want only agent-flake-finding", call.Labels)
				}
				for _, w := range []string{"flake check + main set", "x86_64-linux", "TestLander", "--- FAIL: TestLander", testPR, "sha-1"} {
					if !strings.Contains(call.Body, w) {
						t.Errorf("flake finding body lacks %q:\n%s", w, call.Body)
					}
				}
			},
		},
		{
			name: "a green after a never-started re-run files no flake finding", shape: shapeGithubFiler, maxFix: 3, rerun: true,
			checks: []forge.RollupState{red, forge.StatePending, green, green},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				withDetail(fc)
				fc.SetNeverStarted(testPR, "flake check + main set (x86_64-linux)")
			},
			wantStatuses: []Status{detailOnly, StatusCIRerun, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantReruns: 1,
			wantComments: []string{"never started; re-running failed CI jobs (re-run 1 of 3)"},
			check:        noFiling,
		},
		{
			name: "a repeat flake comments on the open finding instead of filing", shape: shapeGithubFiler, maxFix: 3, rerun: true,
			checks: []forge.RollupState{red, red, forge.StatePending, green, green},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				withDetail(fc)
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 8))
				fc.SetIssue(forge.Issue{Number: "7", Labels: []string{"agent-flake-finding"}, Body: flakeBody([]flakeCheck{fc0}, "https://example.test/pr/0", "sha-0")})
			},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantComments: []string{rerunComment, "This flake happened again"},
			check: func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
				t.Helper()
				noFiling(t, fc, nil)
				var on7 []string
				for _, cc := range fc.CommentCalls {
					if cc.Num == "7" {
						on7 = append(on7, cc.Body)
					}
				}
				if len(on7) != 1 || !strings.Contains(on7[0], "--- FAIL: TestLander") {
					t.Errorf("comments on issue 7 = %q, want one holding the excerpt", on7)
				}
			},
		},
		{
			name: "a re-run that is also red files no flake finding", shape: shapeGithubFiler, maxFix: 3, rerun: true,
			checks: []forge.RollupState{red, forge.StatePending, red, red},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				withDetail(fc)
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 6))
			},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, detailOnly, StatusFixNoOp, StatusFailed},
			want:         settledAs(dispatchrecord.ReasonFixNoOp, "fix-no-op: fix pass 2 produced no new commit"),
			wantPRClosed: true, wantLabels: []string{"agent-failed"}, wantNoLabels: complete, wantFixes: 2, wantReruns: 1,
			wantComments: []string{
				rerunComment,
				"fix pass 2 produced no new commit after CI was already re-run once at this head — aborting self-heal",
			},
			check: noFiling,
		},
		{
			name: "a fix pass that pushes a commit files no flake finding", shape: shapeGithubFiler, maxFix: 3, rerun: true,
			checks: []forge.RollupState{red, green, green},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				withDetail(fc)
				fc.SetHeadCommitSHAs(testPR, []string{"sha-a", "sha-b", "sha-b", "sha-b"})
			},
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
			check: noFiling,
		},
	}
}
