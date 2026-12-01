package main

import "testing"

// TestFilerPromptReportShapeContract pins filer-prompt.md's QUEUED
// report-shape prose (issue #3726): QUEUED must cover both signal
// carriers — a SPINDRIFT_ISSUE_INTENT marker line under the log carrier, and
// an accepted `driver-exec signal issue-intent` call under the socket
// carrier — since this text is ungated and read under either carrier as-is.
func TestFilerPromptReportShapeContract(t *testing.T) {
	assertPromptClauses(t, "filer-prompt.md", []promptClause{
		{
			name:   "QUEUED covers the log-carrier SPINDRIFT_ISSUE_INTENT line",
			clause: "a `SPINDRIFT_ISSUE_INTENT` line under the `log` carrier",
		},
		{
			name:   "QUEUED covers a socket-carrier driver-exec signal issue-intent call the socket accepted",
			clause: "a `driver-exec signal issue-intent` call the socket accepted",
		},
		{
			name:   "QUEUED is for an intent handed to the launcher's relay, not filed until relayed",
			clause: "`QUEUED` is for an intent you handed to the launcher's relay",
		},
	})
}

// TestFilerPromptSiteKeyRuleContract pins filer-prompt.md's step 2 site-key
// rule (issue #4108): a finding naming a symbol keys on `file:Symbol`, never a
// line or range, naming the code it is about rather than where it was noticed.
// It also pins the in-batch dedup instruction, since the host catches only
// exact keys and overlapping ranges. Issue #3812 adds the fallback to the
// nearest enclosing symbol, a bare line key only when none encloses the site,
// and why: a line key goes stale.
func TestFilerPromptSiteKeyRuleContract(t *testing.T) {
	assertPromptClauses(t, "filer-prompt.md", []promptClause{
		{
			name:   "a symbol keys on file:Symbol, never a line or range, even when the finding also cites lines",
			clause: "never a line or line range, even when the finding also cites lines",
		},
		{
			name:   "key on the code the finding is about, not the test file/line where it was noticed",
			clause: "Key on the code the finding is about (the symbol under test), not the test file or line where the defect was noticed",
		},
		{
			name:   "no named symbol falls back to the nearest enclosing function, method, type, or test",
			clause: "else the nearest enclosing symbol (function, method, type, or test) the site sits inside",
		},
		{
			name:   "a Markdown site keys on the heading anchor, never a line or free word",
			clause: "A Markdown site has no symbol: key it `path/to/file.md:<anchor>`, the anchor of the nearest heading above it (lowercased, punctuation dropped but hyphens and underscores kept, then each run of spaces and hyphens folded to one hyphen, a repeated heading taking a `-1`, `-2` suffix: `#### The pi Driver` is `the-pi-driver`) — never a line number or a free word. Text above a file's first heading keys on the bare path `path/to/file.md`.",
		},
		{
			name:   "a line key is the fallback only when no symbol encloses the site",
			clause: "Fall back to `path/to/file.go:<line>` only when no symbol encloses the site",
		},
		{
			name:   "a line key is brittle across runs because matching is exact",
			clause: "a line key is brittle across runs, since matching is exact",
		},
		{
			name:   "a test function is the enclosing symbol only when the finding is about the test itself",
			clause: "a test function is the enclosing symbol only when the finding is about the test itself",
		},
		{
			name:   "dedup the batch against itself before filing",
			clause: "Dedup the batch against itself first: two findings sharing a site key, or naming the same symbol, are one finding — file it once",
		},
	})
}

// TestFilerPromptBoxAchievableCriteriaContract pins filer-prompt.md's step 4
// rule that every acceptance criterion be achievable inside a Box (issue
// #4161): #3232's criterion demanded an authenticated `claude` run, which the
// Claude driver's credential scrub hook makes impossible in its Box.
func TestFilerPromptBoxAchievableCriteriaContract(t *testing.T) {
	assertPromptClauses(t, "filer-prompt.md", []promptClause{
		{
			name:   "every acceptance criterion must be achievable inside a Box",
			clause: "Every criterion must be achievable inside a Box",
		},
		{
			name:   "the scrub hook is the reason a credentialed criterion cannot be met in a Box",
			clause: "the env-credential scrub hook unsets the model credentials before every Bash call",
		},
		{
			name:   "the rule covers anything needing scrubbed credentials, not just a capture",
			clause: "or anything else needing credentials the Box scrubs, can never be met there",
		},
		{
			name:   "a criterion needing scrubbed credentials becomes a human-supplied input",
			clause: "make it a human-supplied input (\"a human supplies <X>; apply it if provided\")",
		},
		{
			name:   "otherwise the criterion is left out and the body says why",
			clause: "or leave it out and say why in the body",
		},
		{
			name:   "an outside-this-Box qualifier on the finding is carried through",
			clause: "Carry through any \"outside this Box\" qualifier the finding already carries",
		},
	})
}

// TestFilerPromptContendedReproCriteriaContract pins filer-prompt.md's step 4
// rule for intermittent, timing-dependent, or load-dependent findings (issue
// #7701): #7100 asked for "passes under 12-way parallel execution", which the
// Box forbids, so the agent widened a bound to close green.
func TestFilerPromptContendedReproCriteriaContract(t *testing.T) {
	assertPromptClauses(t, "filer-prompt.md", []promptClause{
		{
			name:   "the rule targets intermittent, timing-dependent, or load-dependent failures",
			clause: "a finding about an intermittent, timing-dependent, or load-dependent failure",
		},
		{
			name:   "the criteria are written around the CHECK guidance's single-copy recipe",
			clause: "write the criteria around the single-copy recipe from the CHECK guidance",
		},
		{
			name:   "the recipe must reproduce the failure before the fix",
			clause: "Require that the recipe reproduces the failure before the fix",
		},
		{
			name:   "the recipe must pass after the fix at a repeat count the filer states",
			clause: "it passes after the fix at a repeat count you state",
		},
		{
			name:   "the filer names the bound and its enforcing layer, else the PR must",
			clause: "Name the bound that fired and the layer enforcing it when the finding shows them; otherwise require the PR to name them",
		},
		{
			name:   "a parallel-stress-copies criterion is never written",
			clause: "Never write a criterion that requires parallel stress copies",
		},
	})
}
