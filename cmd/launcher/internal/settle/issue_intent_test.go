package settle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dedupmarker"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/signalwire"
)

// withEmptyMarker is the body a term-less intent actually files: the
// launcher appends its own marker line unconditionally, empty when the
// intent carried no usable dedup term (issue #3609).
func withEmptyMarker(body string) string {
	return body + "\n\n" + dedupmarker.Bare
}

// filedURLs returns filed's successful entries' URLs in payload order.
func filedURLs(filed []filedIntent) []string {
	var urls []string
	for _, f := range filed {
		if !f.Failed {
			urls = append(urls, f.URL)
		}
	}
	return urls
}

// A Class outside signalwire.ValidClass's shape skips the whole intent
// ("invalid_class", issue #3992) rather than being silently cleared while the
// intent files anyway (issue #3880). It is Box-supplied text interpolated
// unescaped into host-authored strings, so both carriers reject it.
func TestParseIssueIntent_ClassMustBeALowercaseSlug(t *testing.T) {
	cases := []struct {
		name   string
		class  string
		wantOK bool
	}{
		{"plain slug", "error-handling", true},
		{"single char", "a", true},
		{"digits and hyphens", "a1-b2", true},
		{"empty stays empty", "", true},
		{"uppercase rejected", "Error-Handling", false},
		{"leading hyphen rejected", "-error", false},
		{"embedded space rejected", "error handling", false},
		{"embedded newline rejected", "error\nhandling", false},
		{"backtick rejected", "error`handling", false},
		{"markdown-ish rejected", "**bold**", false},
		{"too long rejected", strings.Repeat("a", signalwire.MaxClassLen+1), false},
		{"exactly max length kept", strings.Repeat("a", signalwire.MaxClassLen), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// json.Marshal, not concatenation, so a class with a newline or
			// quote still produces well-formed JSON: the test is about the
			// shape check, not JSON escaping.
			payload, err := json.Marshal(map[string]string{"title": "t", "body": "b", "class": tc.class})
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			in, rej := parseIssueIntent(string(payload))
			if !tc.wantOK {
				if rej == nil {
					t.Fatalf("parseIssueIntent(%q) rej = nil, want an invalid_class reject", payload)
				}
				if rej.Status != "invalid_class" {
					t.Errorf("rej.Status = %q, want %q", rej.Status, "invalid_class")
				}
				return
			}
			if rej != nil {
				t.Fatalf("parseIssueIntent(%q) rej = %v, want nil", payload, rej)
			}
			if in.Class != tc.class {
				t.Errorf("Class = %q, want %q", in.Class, tc.class)
			}
		})
	}
}

// TestParseIssueIntent_ConcurrenceIsBoundedAndBacktickNeutralized: Concurrence
// is Box-supplied prose too, interpolated into the same host-authored
// promotion note as Class, so it gets the same treatment: capped length and
// no backticks that could open/close a markdown code span in that note.
func TestParseIssueIntent_ConcurrenceIsBoundedAndBacktickNeutralized(t *testing.T) {
	// family (a ZWJ emoji sequence) and eCombining (base rune plus
	// combining mark) are each one multi-rune grapheme cluster. Placed
	// straddling the maxConcurrenceLen boundary, a rune-boundary cut would
	// split them; the "past limit" cases pin that no part of a cluster
	// past the limit leaks.
	const family = "👩‍👩‍👧‍👦"
	const eCombining = "é"

	cases := []struct {
		name        string
		concurrence string
		want        string
	}{
		{"plain text kept", "looks good", "looks good"},
		{"backtick neutralized", "agreed, `rm -rf /` is safe", "agreed, 'rm -rf /' is safe"},
		{"exactly max length kept", strings.Repeat("a", maxConcurrenceLen), strings.Repeat("a", maxConcurrenceLen)},
		{"too long truncated to max graphemes", strings.Repeat("a", maxConcurrenceLen+50), strings.Repeat("a", maxConcurrenceLen)},
		{
			"emoji ZWJ sequence as last kept grapheme stays whole",
			strings.Repeat("a", maxConcurrenceLen-1) + family,
			strings.Repeat("a", maxConcurrenceLen-1) + family,
		},
		{
			"emoji ZWJ sequence past limit dropped whole",
			strings.Repeat("a", maxConcurrenceLen) + family,
			strings.Repeat("a", maxConcurrenceLen),
		},
		{
			"combining mark sequence as last kept grapheme stays whole",
			strings.Repeat("a", maxConcurrenceLen-1) + eCombining,
			strings.Repeat("a", maxConcurrenceLen-1) + eCombining,
		},
		{
			"combining mark sequence past limit dropped whole",
			strings.Repeat("a", maxConcurrenceLen) + eCombining,
			strings.Repeat("a", maxConcurrenceLen),
		},
		{
			"single grapheme cluster over byte cap dropped whole, fails closed to empty",
			"a" + strings.Repeat("\u0301", 100000),
			"",
		},
		{
			"oversized cluster after short clusters truncates to the last kept boundary",
			"ok " + "a" + strings.Repeat("\u0301", 100000),
			"ok ",
		},
		{
			"byte cap reached before grapheme cap, multibyte clusters",
			strings.Repeat(family, 100),
			strings.Repeat(family, maxConcurrenceBytes/len(family)),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Called directly: some cases flood past Validate's 64KB
			// MaxBodyBytes bound (issue #3992) on purpose to pin
			// sanitizeConcurrence's own fail-closed behavior, and would never
			// reach it through parseIssueIntent.
			if got := sanitizeConcurrence(tc.concurrence); got != tc.want {
				t.Errorf("sanitizeConcurrence(%q) = %q, want %q", tc.name, got, tc.want)
			}

			payload, err := json.Marshal(map[string]string{"title": "t", "body": "b", "concurrence": tc.concurrence})
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			in, rej := parseIssueIntent(string(payload))
			if len(tc.concurrence) > signalwire.MaxBodyBytes {
				if rej == nil {
					t.Fatalf("parseIssueIntent(%q) rej = nil, want an oversize reject", payload)
				}
				return
			}
			if rej != nil {
				t.Fatalf("parseIssueIntent(%q) rej = %v, want nil", payload, rej)
			}
			if in.Concurrence != tc.want {
				t.Errorf("Concurrence = %q, want %q", in.Concurrence, tc.want)
			}
			if again := sanitizeConcurrence(in.Concurrence); again != in.Concurrence {
				t.Errorf("sanitizeConcurrence not idempotent: %q -> %q", in.Concurrence, again)
			}
		})
	}
}

// captureStdout runs fn with os.Stdout redirected to a pipe and returns
// everything fn wrote, matching the capture idiom already used elsewhere in
// this package (settle_entry_test.go).
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	fn()
	w.Close()
	os.Stdout = old
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return string(captured)
}

// lineContaining returns the single line of captured output containing
// substr, failing the test if none or more than one line matches -- so an
// assertion can pin a claim (e.g. a key and a reference) to the one line
// that's supposed to carry it, not the whole capture.
func lineContaining(t *testing.T, output, substr string) string {
	t.Helper()
	var matches []string
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, substr) {
			matches = append(matches, line)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("lineContaining(%q) matched %d lines, want 1: %v", substr, len(matches), matches)
	}
	return matches[0]
}

// Pins the 1-to-many host-mediated issue-filing relay (issue #2018): every
// decoded SPINDRIFT_ISSUE_INTENT payload is filed through the tracker's
// HostPostedIssueFiler with the caller-supplied provenance label, never the
// payload's own "labels" field (issue #1949's do-not-trust-the-agent-target
// invariant, extended from destination repo to labels).
func TestFileIssueIntents_FilesEachIntentWithHostDerivedLabels(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body","labels":["evil-label"]}`,
			`{"title":"second bug","body":"second body"}`,
		},
	}

	urls := filedURLs(fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", ""))

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2", fc.PostIssueCalls)
	}
	want0 := forge.PostIssueCall{Title: "first bug", Body: withEmptyMarker("first body"), Labels: []string{"agent-review-finding"}}
	if fc.PostIssueCalls[0].Title != want0.Title || fc.PostIssueCalls[0].Body != want0.Body {
		t.Errorf("PostIssueCalls[0] = %+v, want title/body %+v", fc.PostIssueCalls[0], want0)
	}
	if len(fc.PostIssueCalls[0].Labels) != 1 || fc.PostIssueCalls[0].Labels[0] != want0.Labels[0] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", fc.PostIssueCalls[0].Labels, want0.Labels)
	}
	for _, l := range fc.PostIssueCalls[0].Labels {
		if l == "evil-label" {
			t.Errorf("PostIssueCalls[0].Labels leaked the payload's own label: %v", fc.PostIssueCalls[0].Labels)
		}
	}
	want1 := forge.PostIssueCall{Title: "second bug", Body: withEmptyMarker("second body"), Labels: []string{"agent-review-finding"}}
	if fc.PostIssueCalls[1].Title != want1.Title || fc.PostIssueCalls[1].Body != want1.Body {
		t.Errorf("PostIssueCalls[1] = %+v, want title/body %+v", fc.PostIssueCalls[1], want1)
	}
	if len(fc.PostIssueCalls[1].Labels) != 1 || fc.PostIssueCalls[1].Labels[0] != want1.Labels[0] {
		t.Errorf("PostIssueCalls[1].Labels = %v, want %v", fc.PostIssueCalls[1].Labels, want1.Labels)
	}
	if len(urls) != 2 || urls[0] != fc.PostIssueURL || urls[1] != fc.PostIssueURL {
		t.Errorf("returned urls = %v, want [%s %s]", urls, fc.PostIssueURL, fc.PostIssueURL)
	}
}

// A payload that fails to decode as the issue-intent JSON shape, or carries a
// blank title, is skipped rather than filed or aborting the remaining
// well-formed intents.
func TestFileIssueIntents_MalformedPayloadSkipped(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`not valid json`,
			`{"title":"","body":"blank title"}`,
			`{"title":"good one","body":"body"}`,
		},
	}

	urls := filedURLs(fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", ""))

	if len(fc.PostIssueCalls) != 1 || fc.PostIssueCalls[0].Title != "good one" {
		t.Fatalf("PostIssueCalls = %+v, want exactly the well-formed intent", fc.PostIssueCalls)
	}
	if len(urls) != 1 {
		t.Errorf("urls = %v, want exactly 1", urls)
	}
}

// A tracker that doesn't implement forge.HostPostedIssueFiler degrades each
// relayed finding to a Failed entry with its body kept, and warns once naming
// the tracker and the missing capability, rather than dropping the finding
// silently (issue #6343). Filing still never errors the settle.
func TestFileIssueIntents_TrackerWithoutHostPostedIssueFilerDegrades(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first","body":"first body"}`,
			`{"title":"second","body":"second body"}`,
		},
	}

	var got []filedIntent
	stderr := captureStderr(t, func() {
		got = fileIssueIntentsDetailed(StdoutProgress{}, fc, "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 0 {
		t.Errorf("PostIssueCalls = %+v, want none", fc.PostIssueCalls)
	}
	want := []filedIntent{
		{Title: "first", Failed: true, Body: "first body"},
		{Title: "second", Failed: true, Body: "second body"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("filed = %+v, want %+v", got, want)
	}
	if n := strings.Count(stderr, "HostPostedIssueFiler"); n != 1 {
		t.Errorf("stderr = %q, want exactly one warning naming HostPostedIssueFiler", stderr)
	}
	if !strings.Contains(stderr, "forge.Fake") {
		t.Errorf("stderr = %q, want the warning to name the tracker type", stderr)
	}
}

// Exercises the relay (issue #2018) against a real *local.LocalTracker rather
// than the fake: fileIssueIntentsDetailed type-asserts its it parameter, and
// a real adapter is the only way to prove that assertion reaches a tracker
// that writes to disk.
func TestFileIssueIntents_RealLocalTracker_FilesIssueOnDisk(t *testing.T) {
	dir := t.TempDir()
	lt := local.NewLocalTracker(dir, testDispatchLabels)

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body","labels":["evil-label"]}`,
			`{"title":"second bug","body":"second body"}`,
		},
	}

	urls := filedURLs(fileIssueIntentsDetailed(StdoutProgress{}, lt, "1", result, "agent-review-finding", ""))

	if len(urls) != 2 {
		t.Fatalf("urls = %v, want 2", urls)
	}
	wantSlugs := []string{"local:first-bug", "local:second-bug"}
	for i, want := range wantSlugs {
		if urls[i] != want {
			t.Errorf("urls[%d] = %q, want %q", i, urls[i], want)
		}
	}

	// Read back through the tracker's own read path: the labels on disk must
	// be the host-derived ones, never the payload's own "labels" field
	// (issue #1949).
	iss0, err := lt.Issue(strings.TrimPrefix(urls[0], "local:"))
	if err != nil {
		t.Fatalf("Issue(%s): %v", urls[0], err)
	}
	if iss0.Title != "first bug" || iss0.Body != withEmptyMarker("first body") {
		t.Errorf("iss0 = %+v, want title %q body %q", iss0, "first bug", withEmptyMarker("first body"))
	}
	foundLabel, leakedLabel := false, false
	for _, l := range iss0.Labels {
		if l == "agent-review-finding" {
			foundLabel = true
		}
		if l == "evil-label" {
			leakedLabel = true
		}
	}
	if !foundLabel {
		t.Errorf("iss0.Labels = %v, want %q", iss0.Labels, "agent-review-finding")
	}
	if leakedLabel {
		t.Errorf("iss0.Labels = %v, leaked the payload's own label", iss0.Labels)
	}

	iss1, err := lt.Issue(strings.TrimPrefix(urls[1], "local:"))
	if err != nil {
		t.Fatalf("Issue(%s): %v", urls[1], err)
	}
	if iss1.Title != "second bug" || iss1.Body != withEmptyMarker("second body") {
		t.Errorf("iss1 = %+v, want title %q body %q", iss1, "second bug", withEmptyMarker("second body"))
	}
}

// The provenance label comes from the caller, not from a label baked into
// the routine. "some-other-caller-label" is a deliberate placeholder, not
// ADR 0041's real "agent-research-finding". ResearchSettle.Settle passes its
// own label through this seam, so fileIssueIntentsDetailed is a package-level
// function, not a *Settle method.
func TestFileIssueIntents_ArbitraryProvenanceLabel(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/55"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"research finding","body":"body"}`,
		},
	}

	urls := filedURLs(fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "some-other-caller-label", ""))

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	if len(fc.PostIssueCalls[0].Labels) != 1 || fc.PostIssueCalls[0].Labels[0] != "some-other-caller-label" {
		t.Errorf("PostIssueCalls[0].Labels = %v, want [some-other-caller-label]", fc.PostIssueCalls[0].Labels)
	}
	if len(urls) != 1 || urls[0] != fc.PostIssueURL {
		t.Errorf("urls = %v, want [%s]", urls, fc.PostIssueURL)
	}
}

// The full Settle entry point, not just the fileIssueIntentsDetailed helper the
// tests above call directly, drives the filing relay on the "ready" outcome
// path. Issue #2019 wired #2018's dormant fileIssueIntents into Settle.Settle.
func TestSettle_FilesIssueIntents_OnReadyOutcome(t *testing.T) {
	const issNum = "2019"
	const prURL = "https://github.com/owner/repo/pull/2019"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.SetCheckStates(prURL, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/77"

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "ready", Note: "ok"},
		},
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"fix(auth): validate token expiry","body":"body"}`,
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	s.Settle(dispatch.NewFake(), issNum, 0, result)

	if len(fc.PostIssueCalls) != 1 || fc.PostIssueCalls[0].Title != "fix(auth): validate token expiry" {
		t.Errorf("PostIssueCalls = %+v, want exactly the one intent filed", fc.PostIssueCalls)
	}
	// Guards gate.go's Config.FindingLabel read: unlike the direct
	// fileIssueIntentsDetailed calls above, this test drives the real work path
	// from Settle.Settle through gate.go.
	if len(fc.PostIssueCalls) == 1 && (len(fc.PostIssueCalls[0].Labels) != 1 || fc.PostIssueCalls[0].Labels[0] != "agent-review-finding") {
		t.Errorf("PostIssueCalls[0].Labels = %v, want [agent-review-finding]", fc.PostIssueCalls[0].Labels)
	}
}

// Filing fires on the "blocked" path too, not only "ready". The relay is
// best-effort and orthogonal to whether this run's own PR ever went green.
func TestSettle_FilesIssueIntents_OnBlockedOutcome(t *testing.T) {
	const issNum = "2019"
	const prURL = "https://github.com/owner/repo/pull/2019"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/78"

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "blocked", Note: "tests failing"},
		},
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"fix(auth): validate token expiry","body":"body"}`,
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	s.Settle(dispatch.NewFake(), issNum, 0, result)

	if len(fc.PostIssueCalls) != 1 {
		t.Errorf("PostIssueCalls = %+v, want exactly 1", fc.PostIssueCalls)
	}
	// Guards gate.go's Config.FindingLabel read on the blocked path too. See
	// the matching assertion in TestSettle_FilesIssueIntents_OnReadyOutcome.
	if len(fc.PostIssueCalls) == 1 && (len(fc.PostIssueCalls[0].Labels) != 1 || fc.PostIssueCalls[0].Labels[0] != "agent-review-finding") {
		t.Errorf("PostIssueCalls[0].Labels = %v, want [agent-review-finding]", fc.PostIssueCalls[0].Labels)
	}
}

// A Box log carrying no SPINDRIFT_ISSUE_INTENT line at all (nothing to file)
// drives no PostIssue call through Settle.
func TestSettle_NoIssueIntentsFound_NoFilingAttempted(t *testing.T) {
	const issNum = "2019"
	const prURL = "https://github.com/owner/repo/pull/2019"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.SetCheckStates(prURL, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "ready", Note: "ok"},
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	s.Settle(dispatch.NewFake(), issNum, 0, result)

	if len(fc.PostIssueCalls) != 0 {
		t.Errorf("PostIssueCalls = %+v, want none", fc.PostIssueCalls)
	}
}

// fileIssueIntentsDetailed reports failures as filedIntent entries too,
// never dropping them. fc.PostIssueErr scripts every PostIssue call on a
// fake uniformly, so each case needs its own fake.
func TestFileIssueIntentsDetailed_ReturnsSuccessAndFailureEntries(t *testing.T) {
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body"}`,
			`{"title":"second bug","body":"second body"}`,
		},
	}

	t.Run("all success", func(t *testing.T) {
		fc := forge.NewFake(testDispatchLabels)
		fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

		detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

		if len(detailed) != 2 {
			t.Fatalf("detailed = %+v, want 2 entries", detailed)
		}
		for i, d := range detailed {
			if d.Failed {
				t.Errorf("detailed[%d].Failed = true, want false", i)
			}
			if d.URL != fc.PostIssueURL {
				t.Errorf("detailed[%d].URL = %q, want %q", i, d.URL, fc.PostIssueURL)
			}
		}
	})

	t.Run("all failure", func(t *testing.T) {
		fc := forge.NewFake(testDispatchLabels)
		fc.PostIssueErr = errFake

		detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

		if len(detailed) != 2 {
			t.Fatalf("detailed = %+v, want 2 entries", detailed)
		}
		wantBodies := []string{"first body", "second body"}
		for i, d := range detailed {
			if !d.Failed {
				t.Errorf("detailed[%d].Failed = false, want true", i)
			}
			if d.URL != "" {
				t.Errorf("detailed[%d].URL = %q, want empty", i, d.URL)
			}
			if d.Body != wantBodies[i] {
				t.Errorf("detailed[%d].Body = %q, want %q", i, d.Body, wantBodies[i])
			}
		}
	})
}

// An unusable-URL error means the tracker did file the issue, so its dedup
// keys are indexed like a success: a second same-keyed intent in the run is
// skipped, not filed again. The first is Unusable, not Failed: it exists on
// the tracker, so a human must not be invited to refile it.
func TestFileIssueIntentsDetailed_UnusableFiledURLIndexesKeysAndRefusesRefiling(t *testing.T) {
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body","dedupTerms":["site-a"]}`,
			`{"title":"second bug","body":"second body","dedupTerms":["site-a"]}`,
		},
	}
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueErr = fmt.Errorf("%w: url %q", forge.ErrFiledUnusableURL, "http://elsewhere/1")

	detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly one: the issue was filed", fc.PostIssueCalls)
	}
	if len(detailed) != 2 || !detailed[0].Unusable || detailed[0].Failed || detailed[0].URL != "" || !detailed[1].Skipped {
		t.Errorf("detailed = %+v, want [unusable no url, skipped]", detailed)
	}
}

// An unusable-URL filing exists on the tracker wearing its extra labels, so
// onFiled still runs, with a zero ref, to commit the callback's spend.
func TestFileIssueIntentsDetailedFunc_UnusableFilingCallsOnFiledWithZeroRef(t *testing.T) {
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents:      []string{`{"title":"first bug","body":"first body"}`},
	}
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueErr = fmt.Errorf("%w: url %q", forge.ErrFiledUnusableURL, "http://elsewhere/1")

	var refs []forge.IssueRef
	decorate := func(issueIntent) (string, []string, func(forge.IssueRef)) {
		return "", nil, func(ref forge.IssueRef) { refs = append(refs, ref) }
	}
	detailed := fileIssueIntentsDetailedFunc(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", DedupPolicy{}, decorate)

	if len(detailed) != 1 || !detailed[0].Unusable {
		t.Fatalf("detailed = %+v, want one unusable", detailed)
	}
	if len(refs) != 1 || refs[0] != (forge.IssueRef{}) {
		t.Errorf("onFiled refs = %+v, want exactly one zero ref", refs)
	}
}

// A non-empty bodyBacklink is appended to the posted issue's body, for example
// a research-settle caller (issue #2590) attributing a filed issue back to the
// research run that found it. The Body reported on failure stays the intent's
// own original body.
func TestFileIssueIntentsDetailed_AppendsBacklinkToPostedBody(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "Filed from research on #99")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	want := withEmptyMarker("first body" + "\n\n" + "Filed from research on #99")
	if fc.PostIssueCalls[0].Body != want {
		t.Errorf("PostIssueCalls[0].Body = %q, want %q", fc.PostIssueCalls[0].Body, want)
	}
}

// An empty bodyBacklink adds no backlink separator, only the dedup marker
// line every filing carries.
func TestFileIssueIntentsDetailed_EmptyBacklinkLeavesBodyUnchanged(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	if fc.PostIssueCalls[0].Body != withEmptyMarker("first body") {
		t.Errorf("PostIssueCalls[0].Body = %q, want %q", fc.PostIssueCalls[0].Body, withEmptyMarker("first body"))
	}
}

// Mirrors TestFileIssueIntents_MalformedPayloadSkipped on the detailed return
// value: a malformed or blank-title payload never had a title to file or
// degrade with, so it produces no filedIntent entry at all, not even a Failed
// one.
func TestFileIssueIntentsDetailed_MalformedPayloadSkipped(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`not valid json`,
			`{"title":"","body":"blank title"}`,
			`{"title":"good one","body":"body"}`,
		},
	}

	detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(detailed) != 1 || detailed[0].Title != "good one" {
		t.Fatalf("detailed = %+v, want exactly the well-formed intent", detailed)
	}
}

// A payload's optional "type" field, when it names one of the closed set of
// recognized finding types (issue #2594 / ADR 0041), is ensure-created and
// applied alongside the caller's provenanceLabel: provenance first, type
// second.
func TestFileIssueIntentsDetailed_RecognizedTypeAppliesMappedLabel(t *testing.T) {
	for _, typ := range []string{"bug", "enhancement", "chore"} {
		t.Run(typ, func(t *testing.T) {
			fc := forge.NewFake(testDispatchLabels)
			fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
			fc.Labels = []string{"agent-review-finding"}

			result := dispatch.Result{
				IssueIntentsFound: true,
				IssueIntents: []string{
					`{"title":"t","body":"b","type":"` + typ + `"}`,
				},
			}

			fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

			if len(fc.PostIssueCalls) != 1 {
				t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
			}
			want := []string{"agent-review-finding", typ}
			got := fc.PostIssueCalls[0].Labels
			if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
				t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
			}

			if len(fc.CreateLabelCalls) != 1 {
				t.Fatalf("CreateLabelCalls = %+v, want 1", fc.CreateLabelCalls)
			}
			wantMeta := doctor.FindingTypeLabels[typ]
			gotCall := fc.CreateLabelCalls[0]
			if gotCall.Name != typ || gotCall.Description != wantMeta.Description || gotCall.Color != wantMeta.Color {
				t.Errorf("CreateLabelCalls[0] = %+v, want {%q %q %q}", gotCall, typ, wantMeta.Description, wantMeta.Color)
			}
		})
	}
}

// AC1 of issue #2594 on the research-path provenance label, rather than the
// work-path one every other type-label test in this file uses.
func TestFileIssueIntentsDetailed_ResearchProvenanceWithTypeLabel(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"bug"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-research-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	want := []string{"agent-research-finding", "bug"}
	got := fc.PostIssueCalls[0].Labels
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
	}
}

// A payload that omits the "type" key entirely files with only the provenance
// label: no CreateLabel call, no type label appended.
func TestFileIssueIntentsDetailed_AbsentTypeFilesUntyped(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.Labels = []string{"agent-review-finding"}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	want := []string{"agent-review-finding"}
	got := fc.PostIssueCalls[0].Labels
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
	}
	if len(fc.CreateLabelCalls) != 0 {
		t.Errorf("CreateLabelCalls = %+v, want none", fc.CreateLabelCalls)
	}
}

// A "type" value outside the closed set never rejects or skips the payload. It
// still files, just without a type label.
func TestFileIssueIntentsDetailed_UnknownTypeFilesUntyped(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.Labels = []string{"agent-review-finding"}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"feature"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	want := []string{"agent-review-finding"}
	got := fc.PostIssueCalls[0].Labels
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
	}
	if len(fc.CreateLabelCalls) != 0 {
		t.Errorf("CreateLabelCalls = %+v, want none", fc.CreateLabelCalls)
	}
}

// A Box smuggling a real dispatch label such as "ready-for-agent" through the
// "type" field never gets that label applied: the closed map (issue #2594's
// host-side type to label mapping) never echoes an arbitrary caller-supplied
// token back as a label, only its own three mapped tokens.
func TestFileIssueIntentsDetailed_UnrecognizedTypeCannotSmuggleADispatchLabel(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"ready-for-agent"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	for _, l := range fc.PostIssueCalls[0].Labels {
		if l == "ready-for-agent" {
			t.Fatalf("PostIssueCalls[0].Labels = %v, leaked a smuggled dispatch label", fc.PostIssueCalls[0].Labels)
		}
	}
	want := []string{"agent-review-finding"}
	got := fc.PostIssueCalls[0].Labels
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
	}
}

// ensureTypeLabel skips CreateLabel when ListLabels already reports the mapped
// label present. The label still gets applied to the filed issue, just without
// a redundant create call.
func TestFileIssueIntentsDetailed_LabelAlreadyExistsSkipsCreate(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.Labels = []string{"agent-review-finding", "bug"}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"bug"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.CreateLabelCalls) != 0 {
		t.Errorf("CreateLabelCalls = %+v, want none", fc.CreateLabelCalls)
	}
	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	found := false
	for _, l := range fc.PostIssueCalls[0].Labels {
		if l == "bug" {
			found = true
		}
	}
	if !found {
		t.Errorf("PostIssueCalls[0].Labels = %v, want to include %q", fc.PostIssueCalls[0].Labels, "bug")
	}
}

// A CreateLabel failure only drops the type label, not the whole filing. The
// issue still files successfully with just the provenance label.
func TestFileIssueIntentsDetailed_LabelCreateFailureFilesUntypedNonFatally(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.CreateLabelErr = errFake

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"bug"}`,
		},
	}

	detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(detailed) != 1 || detailed[0].Failed || detailed[0].URL == "" {
		t.Fatalf("detailed = %+v, want a single successful entry", detailed)
	}
	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	want := []string{"agent-review-finding"}
	got := fc.PostIssueCalls[0].Labels
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
	}
}

// The hoisted ListLabels error branch is non-fatal: with existingLabels
// unusable, ensureTypeLabel falls through to CreateLabel, which still succeeds
// and gets the type label applied.
func TestFileIssueIntentsDetailed_ListLabelsErrSkipsPreCheckButCreateSucceeds(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.ListLabelsErr = errFake

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"bug"}`,
		},
	}

	detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(detailed) != 1 || detailed[0].Failed || detailed[0].URL == "" {
		t.Fatalf("detailed = %+v, want a single successful entry", detailed)
	}
	if len(fc.CreateLabelCalls) != 2 {
		t.Fatalf("CreateLabelCalls = %+v, want provenance and type", fc.CreateLabelCalls)
	}
	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	found := false
	for _, l := range fc.PostIssueCalls[0].Labels {
		if l == "bug" {
			found = true
		}
	}
	if !found {
		t.Errorf("PostIssueCalls[0].Labels = %v, want to include %q", fc.PostIssueCalls[0].Labels, "bug")
	}
}

// The hoisted ListLabels call misses the label (empty or stale), CreateLabel
// then fails because it already exists, and ensureLabel's re-list reveals it
// was there all along: the label must still be applied, not dropped.
func TestFileIssueIntentsDetailed_CreateLabelFailsButLabelAlreadyExists_StillApplied(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.LabelsSeq = [][]string{{"agent-review-finding"}, {"bug"}}
	fc.CreateLabelErr = errFake

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"bug"}`,
		},
	}

	fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	found := false
	for _, l := range fc.PostIssueCalls[0].Labels {
		if l == "bug" {
			found = true
		}
	}
	if !found {
		t.Errorf("PostIssueCalls[0].Labels = %v, want to include %q despite the CreateLabel error", fc.PostIssueCalls[0].Labels, "bug")
	}
}

// The worst case, both the hoisted ListLabels call and the CreateLabel call
// failing, still degrades to an untyped but successful filing rather than
// failing the issue.
func TestFileIssueIntentsDetailed_ListLabelsErrAndCreateLabelErr_DropsLabelNonFatally(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/99"
	fc.ListLabelsErr = errFake
	fc.CreateLabelErr = errFake

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"t","body":"b","type":"bug"}`,
		},
	}

	detailed := fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")

	if len(detailed) != 1 || detailed[0].Failed || detailed[0].URL == "" {
		t.Fatalf("detailed = %+v, want a single successful entry", detailed)
	}
	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	want := []string{"agent-review-finding"}
	got := fc.PostIssueCalls[0].Labels
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("PostIssueCalls[0].Labels = %v, want %v", got, want)
	}
}

// A filing failure (PostIssue error) never changes the run's own landing
// decision, AC5's best-effort guarantee: the "ready" outcome still merges
// through selfHeal even though the relay itself failed.
func TestSettle_IssueIntentFilingFailure_DoesNotBlockOutcome(t *testing.T) {
	const issNum = "2019"
	const prURL = "https://github.com/owner/repo/pull/2019"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.SetCheckStates(prURL, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	fc.PostIssueErr = errFake
	fc.CreateDraftPRURL = prURL

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "ready", Note: "ok"},
		},
		PRIntent:          "feat: work\n\nbody",
		PRIntentFound:     true,
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"fix(auth): validate token expiry","body":"body"}`,
		},
	}

	d := dispatch.NewFake()
	d.UsageReportBody = "## Run usage\n\ncost: 0.10"
	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	s.Settle(d, issNum, 0, result)

	if len(fc.PostIssueCalls) != 1 {
		t.Errorf("PostIssueCalls = %+v, want the failed attempt recorded", fc.PostIssueCalls)
	}
	if len(fc.CommentCalls) != 1 || fc.CommentCalls[0].Body != d.UsageReportBody {
		t.Errorf("a failed issue-intent file must not block the run's own ready/merge flow; CommentCalls = %+v", fc.CommentCalls)
	}
}

// The work path (Settle.Settle via gate.go, not a direct
// fileIssueIntentsDetailed call) prints the filed= tally line even when the
// run carried no issue intents at all (issue #3608): "reached filing, filed
// nothing" must still show up in the transcript.
func TestSettle_ReportsFiledTally_NoIntents(t *testing.T) {
	const issNum = "3608"
	const prURL = "https://github.com/owner/repo/pull/3608"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "blocked", Note: "tests failing"},
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	stdout := captureStdout(t, func() {
		s.Settle(dispatch.NewFake(), issNum, 0, result)
	})

	if !strings.Contains(stdout, "    #3608  filed=ok:0,failed:0,skipped:0,unusable:0\n") {
		t.Errorf("stdout = %q, want it to contain the zero filed= tally", stdout)
	}
}

// The work path's filed= tally line counts two successfully filed intents as
// ok:2,failed:0,skipped:0,unusable:0 (issue #3608).
func TestSettle_ReportsFiledTally_AllOK(t *testing.T) {
	const issNum = "3608"
	const prURL = "https://github.com/owner/repo/pull/3608"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/78"

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "blocked", Note: "tests failing"},
		},
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body"}`,
			`{"title":"second bug","body":"second body"}`,
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	stdout := captureStdout(t, func() {
		s.Settle(dispatch.NewFake(), issNum, 0, result)
	})

	if !strings.Contains(stdout, "    #3608  filed=ok:2,failed:0,skipped:0,unusable:0\n") {
		t.Errorf("stdout = %q, want it to contain the all-ok filed= tally", stdout)
	}
}

// The work path (Settle.Settle via gate.go) posts a standalone "## Skipped
// (deduplicated)" comment when a finding dedups against the open backlog:
// the work path has no filed-issues comment to append it to, so a dedup skip
// needs its own post to be visible anywhere but stdout (issue #3811).
func TestSettle_WorkPath_AllDedupedPostsSkippedComment(t *testing.T) {
	const issNum = "3811"
	const prURL = "https://github.com/owner/repo/pull/3811"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding of the same bug",
		Body:   "earlier body\n\n<!-- spindrift-dedup: race in settle -->",
		Labels: []string{"agent-review-finding"},
	})

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "blocked", Note: "tests failing"},
		},
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a retry of the same finding","body":"new body","dedupTerms":["Race in Settle"]}`,
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	captureStdout(t, func() {
		s.Settle(dispatch.NewFake(), issNum, 0, result)
	})

	var skipComment string
	for _, c := range fc.CommentCalls {
		if strings.Contains(c.Body, "## Skipped (deduplicated)") {
			skipComment = c.Body
		}
	}
	if skipComment == "" {
		t.Fatalf("CommentCalls = %+v, want one carrying a Skipped (deduplicated) section", fc.CommentCalls)
	}
	if !strings.Contains(skipComment, "#501") {
		t.Errorf("skip comment = %q, want it to name the matched backlog issue #501", skipComment)
	}
}

// A work-path run whose intents all file successfully posts no skipped
// comment at all: nothing was deduplicated, so there is nothing to
// acknowledge (issue #3811).
func TestSettle_WorkPath_AllFiledPostsNoSkippedComment(t *testing.T) {
	const issNum = "3811"
	const prURL = "https://github.com/owner/repo/pull/3811"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "blocked", Note: "tests failing"},
		},
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a genuinely new finding","body":"new body"}`,
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	captureStdout(t, func() {
		s.Settle(dispatch.NewFake(), issNum, 0, result)
	})

	for _, c := range fc.CommentCalls {
		if strings.Contains(c.Body, "## Skipped (deduplicated)") {
			t.Errorf("CommentCalls = %+v, want no Skipped (deduplicated) section (nothing was deduped)", fc.CommentCalls)
		}
	}
}

// The work path's filed= tally line counts two failed PostIssue calls as
// ok:0,failed:2,skipped:0,unusable:0 (issue #3608): a run that tried and failed to file must not
// read as a quiet run.
func TestSettle_ReportsFiledTally_AllFailed(t *testing.T) {
	const issNum = "3608"
	const prURL = "https://github.com/owner/repo/pull/3608"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.PostIssueErr = errFake

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "blocked", Note: "tests failing"},
		},
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first bug","body":"first body"}`,
			`{"title":"second bug","body":"second body"}`,
		},
	}

	s := newTestSettle(baseConfig(), fc.AsIssueFiler(), fc)
	stdout := captureStdout(t, func() {
		s.Settle(dispatch.NewFake(), issNum, 0, result)
	})

	if !strings.Contains(stdout, "    #3608  filed=ok:0,failed:2,skipped:0,unusable:0\n") {
		t.Errorf("stdout = %q, want it to contain the all-failed filed= tally", stdout)
	}
}

// A nil filed slice tallies to the zero value, not an error (issue #3608):
// a run that never reached filing must tally the same as one that filed
// zero intents.
func TestTallyFiled_Zero(t *testing.T) {
	got := tallyFiled(nil)
	if got != (filedTally{}) {
		t.Errorf("tallyFiled(nil) = %+v, want zero value", got)
	}
	if got.String() != "ok:0,failed:0,skipped:0,unusable:0" {
		t.Errorf("String() = %q, want %q", got.String(), "ok:0,failed:0,skipped:0,unusable:0")
	}
}

// All-success filings tally entirely into ok (issue #3608).
func TestTallyFiled_AllOK(t *testing.T) {
	filed := []filedIntent{
		{Title: "a", URL: "https://example/1"},
		{Title: "b", URL: "https://example/2"},
	}
	got := tallyFiled(filed)
	if got.String() != "ok:2,failed:0,skipped:0,unusable:0" {
		t.Errorf("String() = %q, want %q", got.String(), "ok:2,failed:0,skipped:0,unusable:0")
	}
}

// All-failed filings tally entirely into failed (issue #3608).
func TestTallyFiled_AllFailed(t *testing.T) {
	filed := []filedIntent{
		{Title: "a", Failed: true, Body: "body a"},
		{Title: "b", Failed: true, Body: "body b"},
	}
	got := tallyFiled(filed)
	if got.String() != "ok:0,failed:2,skipped:0,unusable:0" {
		t.Errorf("String() = %q, want %q", got.String(), "ok:0,failed:2,skipped:0,unusable:0")
	}
}

// An Unusable filing exists on the tracker, so it tallies apart from failed.
func TestTallyFiled_UnusableCountsApartFromFailed(t *testing.T) {
	got := tallyFiled([]filedIntent{{Title: "a", Unusable: true, Body: "body a"}})
	if got.String() != "ok:0,failed:0,skipped:0,unusable:1" {
		t.Errorf("String() = %q, want %q", got.String(), "ok:0,failed:0,skipped:0,unusable:1")
	}
}

// A mix of successes and failures splits across both counters (issue #3608).
func TestTallyFiled_Mixed(t *testing.T) {
	filed := []filedIntent{
		{Title: "a", URL: "https://example/1"},
		{Title: "b", Failed: true, Body: "body b"},
		{Title: "c", URL: "https://example/3"},
	}
	got := tallyFiled(filed)
	if got.String() != "ok:2,failed:1,skipped:0,unusable:0" {
		t.Errorf("String() = %q, want %q", got.String(), "ok:2,failed:1,skipped:0,unusable:0")
	}
}

// reportFiled prints even at the zero tally, on purpose (issue #3608): a run
// that reached filing but filed nothing must read differently in the
// transcript than a run that never reached filing at all (no line printed).
func TestReportFiled_ZeroTallyStillPrints(t *testing.T) {
	stdout := captureStdout(t, func() {
		reportFiled(StdoutProgress{}, "42", nil)
	})
	want := "    #42  filed=ok:0,failed:0,skipped:0,unusable:0\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

// reportFiled's mixed-tally line matches the surrounding status-output
// convention (four leading spaces, "#<num>", two spaces, then the field; see
// research.go's landing/status/note line).
func TestReportFiled_MixedTally(t *testing.T) {
	filed := []filedIntent{
		{Title: "a", URL: "https://example/1"},
		{Title: "b", Failed: true, Body: "body b"},
	}
	stdout := captureStdout(t, func() {
		reportFiled(StdoutProgress{}, "7", filed)
	})
	want := "    #7  filed=ok:1,failed:1,skipped:0,unusable:0\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

// Two intents that share a dedup term but differ in title and body prose are
// the same finding site described two ways (issue #3609): the first files,
// the second is skipped rather than filed as a near-duplicate, the tally
// counts both, and the skip line names what it matched.
func TestFileIssueIntentsDetailed_Dedup_SameSiteDifferentProseWithinRun(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first phrasing of the bug","body":"body one","dedupTerms":["race in settle"]}`,
			`{"title":"second phrasing of the same bug","body":"body two","dedupTerms":["Race In Settle"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly 1 (the second is a dedup skip)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:1,failed:0,skipped:1,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:1,failed:0,skipped:1,unusable:0")
	}
	if !strings.Contains(stdout, `skipped duplicate issue-intent: "second phrasing of the same bug"`) {
		t.Errorf("stdout = %q, want a skip line naming the second intent", stdout)
	}
}

// The dedup match reference is carried on the filedIntent itself, not just
// printed to stdout (issue #3811), so a verdict-comment renderer can name
// what an intra-run skip matched.
func TestFileIssueIntentsDetailed_Dedup_SkipCarriesDupRef(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first phrasing of the bug","body":"body one","dedupTerms":["race in settle"]}`,
			`{"title":"second phrasing of the same bug","body":"body two","dedupTerms":["Race In Settle"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(filed) != 2 {
		t.Fatalf("filed = %+v, want 2 entries", filed)
	}
	skip := filed[1]
	if !skip.Skipped {
		t.Fatalf("filed[1] = %+v, want Skipped", skip)
	}
	if !strings.Contains(skip.DupRef, "first phrasing of the bug") {
		t.Errorf("DupRef = %q, want it to name the intra-run match", skip.DupRef)
	}
}

// One intent can be covered by both kinds of reference at once: a backlog
// issue holds one of its sites and a peer this run filed holds the other. The
// skip's DupRef then names both, and the rendered skipped section carries
// them through (issue #3831).
func TestFileIssueIntentsDetailed_Dedup_MixedKindDupRef(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding covering site a",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site a -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	const peerTitle = "peer finding at site b"
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"` + peerTitle + `","body":"body one","dedupTerms":["site b"]}`,
			`{"title":"a finding spanning both sites","body":"body two","dedupTerms":["site a","site b"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(filed) != 2 {
		t.Fatalf("filed = %+v, want 2 entries", filed)
	}
	if filed[0].Skipped {
		t.Fatalf("filed[0] = %+v, want the peer filed", filed[0])
	}
	skip := filed[1]
	if !skip.Skipped {
		t.Fatalf("filed[1] = %+v, want Skipped (every site is covered)", skip)
	}
	peerRef := `this run's "` + peerTitle + `"`
	if !strings.Contains(skip.DupRef, "#501") || !strings.Contains(skip.DupRef, peerRef) {
		t.Errorf("DupRef = %q, want it to name both #501 and %s", skip.DupRef, peerRef)
	}

	section := buildSkippedIssuesSection(filed)
	// #501 leads only because matchDedup walks covered in sorted key
	// order ("site a" < "site b"), not because of its kind.
	bullet := "- **a finding spanning both sites** — already tracked: #501, " + peerRef
	if !strings.Contains(section, "## Skipped (deduplicated)") || !strings.Contains(section, bullet) {
		t.Errorf("section = %q, want the bullet %q", section, bullet)
	}
}

// Two dedup keys naming overlapping line ranges in the same file
// ("...bundlerelay.go:80-83" and "...bundlerelay.go:80") are the same site
// spelled at different granularity: the second must skip against the first,
// within one run (issue #4108).
func TestFileIssueIntentsDetailed_Dedup_LineOverlapWithinRun(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first finding at the site","body":"body one","dedupTerms":["cmd/launcher/internal/forge/bundlerelay/bundlerelay.go:80-83"]}`,
			`{"title":"second finding at the same site","body":"body two","dedupTerms":["cmd/launcher/internal/forge/bundlerelay/bundlerelay.go:80"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly 1 (the second overlaps the first's line range)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:1,failed:0,skipped:1,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:1,failed:0,skipped:1,unusable:0")
	}
	if len(filed) != 2 {
		t.Fatalf("filed = %+v, want 2 entries", filed)
	}
	skip := filed[1]
	if !skip.Skipped {
		t.Fatalf("filed[1] = %+v, want Skipped", skip)
	}
	if want := `this run's "first finding at the site"`; skip.DupRef != want {
		t.Errorf("DupRef = %q, want %q", skip.DupRef, want)
	}
}

// applyRunLineOverlap must be transitive within one run: an aliased key
// joins runKeys too, so a third key that only overlaps the alias -- not the
// original run key -- still chains onto the same ref instead of filing a
// second time (issue #4108). In this order "...x.go:83" overlaps only the
// "...x.go:80-83" alias, never the filed "...x.go:80".
func TestFileIssueIntentsDetailed_Dedup_LineOverlapChainsAcrossRun(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"finding at line 80 alone","body":"body one","dedupTerms":["pkg/x.go:80"]}`,
			`{"title":"finding at lines 80-83","body":"body two","dedupTerms":["pkg/x.go:80-83"]}`,
			`{"title":"finding at line 83 alone","body":"body three","dedupTerms":["pkg/x.go:83"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly 1 (the second and third both alias the first)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:1,failed:0,skipped:2,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:1,failed:0,skipped:2,unusable:0")
	}
	for i, f := range filed[1:] {
		if want := `this run's "finding at line 80 alone"`; !f.Skipped || f.DupRef != want {
			t.Errorf("filed[%d] = %+v, want Skipped with DupRef %q", i+1, f, want)
		}
	}
}

// An intent carrying one aliased key plus one new, non-overlapping key must
// still file: a partial overlap, not a skip (issue #4108).
func TestFileIssueIntentsDetailed_Dedup_LineOverlapPartialWithinRunStillFiles(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"finding at lines 80-83","body":"body one","dedupTerms":["pkg/x.go:80-83"]}`,
			`{"title":"finding at line 80 and elsewhere","body":"body two","dedupTerms":["pkg/x.go:80","pkg/y.go:5"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2 (partial overlap still files)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:2,failed:0,skipped:0,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:2,failed:0,skipped:0,unusable:0")
	}
}

// Two line-site keys in the same file that do NOT overlap ("...x.go:80-83"
// and "...x.go:90") both file: line-overlap aliasing must not widen into a
// whole-file match.
func TestFileIssueIntentsDetailed_Dedup_NonOverlappingLinesBothFile(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"finding at lines 80-83","body":"body one","dedupTerms":["pkg/x.go:80-83"]}`,
			`{"title":"finding at line 90","body":"body two","dedupTerms":["pkg/x.go:90"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2 (non-overlapping line ranges are distinct sites)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:2,failed:0,skipped:0,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:2,failed:0,skipped:0,unusable:0")
	}
}

// The same line range in two different files must never alias: the file
// prefix, not just the numeric range, has to match.
func TestFileIssueIntentsDetailed_Dedup_SameLinesDifferentFilesBothFile(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"finding in file a","body":"body one","dedupTerms":["pkg/a.go:80-83"]}`,
			`{"title":"finding in file b","body":"body two","dedupTerms":["pkg/b.go:80-83"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2 (different files, never aliased)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:2,failed:0,skipped:0,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:2,failed:0,skipped:0,unusable:0")
	}
}

// The in-run line-overlap backstop must never reach into the backlog: two
// findings a few lines apart in a long-lived file still both file, even
// though the backlog issue's marker names a line range overlapping the new
// intent's (issue #4108) -- only a within-run repeat is aliased.
func TestFileIssueIntentsDetailed_Dedup_LineOverlapExcludesBacklog(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding at the same site",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: pkg/x.go:80-83 -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a new finding at an overlapping line","body":"new body","dedupTerms":["pkg/x.go:80"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly 1 (backlog overlap must not suppress the filing)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:1,failed:0,skipped:0,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:1,failed:0,skipped:0,unusable:0")
	}
}

// An open backlog issue carrying the dedup marker for a term is an exact
// retry of an already-filed finding, even under completely different prose
// (issue #3609): the intent is skipped and the skip line names the matched
// issue.
func TestFileIssueIntentsDetailed_Dedup_ExactRetryMatchesBacklogMarker(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier, differently worded finding",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: race in settle -->",
		Labels: []string{"agent-review-finding"},
	})

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"A brand new title for the retry","body":"new body","dedupTerms":["Race in Settle"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 0 {
		t.Fatalf("PostIssueCalls = %+v, want none (dedup match against the backlog)", fc.PostIssueCalls)
	}
	if len(filed) != 1 || !filed[0].Skipped {
		t.Fatalf("filed = %+v, want one skipped entry", filed)
	}
	line := lineContaining(t, stdout, "skipped duplicate issue-intent")
	if !strings.Contains(line, "already tracked: #501") {
		t.Errorf("skip line = %q, want it to name #501", line)
	}
}

// Two genuinely distinct findings that happen to share a formulaic title
// (e.g. a conventional-commit prefix) but carry different -- or no -- dedup
// terms both file: the title is not a dedup key (issue #3609), so prose
// alone never merges unrelated findings, whether the match would be against
// the open backlog or, as here, within one run.
func TestFileIssueIntentsDetailed_Dedup_SharedTitleDifferentTermsBothFile(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "77",
		Title:  "test: cover the error path in the settle loop",
		Body:   "a pre-existing finding body with no marker at all",
		Labels: []string{"agent-research-finding"},
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"test: cover the error path in the settle loop","body":"new body","dedupTerms":["a different site"]}`,
			`{"title":"test: cover the error path in the settle loop","body":"another new body"}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-research-finding", "")
	})

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2 (title never keys dedup)", fc.PostIssueCalls)
	}
	if len(filed) != 2 || filed[0].Skipped || filed[1].Skipped {
		t.Fatalf("filed = %+v, want two non-skipped entries", filed)
	}
}

// Two genuinely distinct findings -- different dedup terms, different titles
// -- both file, and none is suppressed (issue #3609).
func TestFileIssueIntentsDetailed_Dedup_DistinctFindingsBothFile(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"first distinct bug","body":"body one","dedupTerms":["site one"]}`,
			`{"title":"second distinct bug","body":"body two","dedupTerms":["site two"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:2,failed:0,skipped:0,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:2,failed:0,skipped:0,unusable:0")
	}
}

// A two-site intent must still file when only one of its sites is already
// tracked -- the other site would otherwise never be tracked at all (issue
// #3808). The filed body's marker carries both terms, since the finding
// itself is still the full two-site one.
func TestFileIssueIntentsDetailed_Dedup_PartialOverlapStillFiles(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding covering only site a",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site a -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding spanning two sites","body":"new body","dedupTerms":["site a","site b"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly 1 (partial overlap must still file)", fc.PostIssueCalls)
	}
	if len(filed) != 1 || filed[0].Skipped {
		t.Fatalf("filed = %+v, want one non-skipped entry", filed)
	}
	body := fc.PostIssueCalls[0].Body
	if !strings.Contains(body, "site a") || !strings.Contains(body, "site b") {
		t.Errorf("filed body = %q, want the marker to carry both site a and site b", body)
	}
	line := lineContaining(t, stdout, "partial dedup overlap")
	if !strings.Contains(line, `#1  filing issue-intent "a finding spanning two sites" despite partial dedup overlap`) ||
		!strings.Contains(line, "site a") || !strings.Contains(line, "#501") {
		t.Errorf("partial-overlap line = %q, want it naming site a and #501", line)
	}
}

// A docs-drift finding keys both a code site and a doc site. Reusing the
// canonical heading-anchor doc term beside the same code term is fully
// covered by the open issue and skipped; a differently named doc term is
// only a partial overlap and still files.
func TestFileIssueIntentsDetailed_Dedup_DocSiteNamedDifferentlyAcrossSweeps(t *testing.T) {
	const codeSite = "connectors/pi/streamfilter.go:newStreamFilter"
	const docSite = "docs/reference.md:the-pi-driver"
	tests := []struct {
		name        string
		docTerm     string
		wantSkipped bool
	}{
		{"canonical heading anchor reused is fully covered", docSite, true},
		{"non-canonical doc term still files", "docs/reference.md:1320", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := forge.NewFake(testDispatchLabels)
			fc.SetIssue(forge.Issue{
				Number: "501",
				Title:  "docs drift: pi stream filter",
				Body: "first sweep's finding\n\n<!-- spindrift-dedup: chore=docs-drift, " +
					codeSite + ", " + docSite + " -->",
				Labels: []string{"agent-butler-finding"},
			})
			fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

			result := dispatch.Result{
				IssueIntentsFound: true,
				IssueIntents: []string{`{"title":"docs drift: pi stream filter","body":"new body","dedupTerms":["chore=docs-drift","` +
					codeSite + `","` + tt.docTerm + `"]}`},
			}

			var filed []filedIntent
			stdout := captureStdout(t, func() {
				filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-butler-finding", "")
			})

			wantPosts := 0
			if !tt.wantSkipped {
				wantPosts = 1
			}
			if len(fc.PostIssueCalls) != wantPosts {
				t.Fatalf("PostIssueCalls = %+v, want %d", fc.PostIssueCalls, wantPosts)
			}
			if len(filed) != 1 || filed[0].Skipped != tt.wantSkipped {
				t.Fatalf("filed = %+v, want one entry with Skipped=%v", filed, tt.wantSkipped)
			}
			if !tt.wantSkipped {
				line := lineContaining(t, stdout, "partial dedup overlap")
				if !strings.Contains(line, "#501") {
					t.Errorf("partial-overlap line = %q, want it naming #501", line)
				}
			}
		})
	}
}

// The covered sites of a partial overlap can be tracked by two different
// backlog issues, and the line then names every one of them -- with the
// covered keys bracketed, so the two lists it joins stay apart (issue #3808).
func TestFileIssueIntentsDetailed_Dedup_PartialOverlapNamesEveryCoveringIssue(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding covering site a",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site a -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.SetIssue(forge.Issue{
		Number: "502",
		Title:  "An earlier finding covering site b",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site b -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding spanning three sites","body":"new body","dedupTerms":["site a","site b","site c"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want exactly 1 (site c is tracked nowhere)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:1,failed:0,skipped:0,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:1,failed:0,skipped:0,unusable:0")
	}
	line := lineContaining(t, stdout, "partial dedup overlap")
	if !strings.Contains(line, "already tracked: [site a, site b] via #501, #502") {
		t.Errorf("partial-overlap line = %q, want it naming both covered sites and both covering issues", line)
	}
}

// A fully-disjoint intent -- no key already tracked -- prints no
// partial-overlap line: that line is reserved for the case where the run
// really is filing on top of an already-covered site (issue #3808).
func TestFileIssueIntentsDetailed_Dedup_DisjointIntentPrintsNoPartialOverlapLine(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding covering an unrelated site",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site z -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a fully distinct finding","body":"new body","dedupTerms":["site a","site b"]}`,
		},
	}

	stdout := captureStdout(t, func() {
		fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if strings.Contains(stdout, "partial dedup overlap") {
		t.Errorf("stdout = %q, want no partial-overlap line for a fully-disjoint intent", stdout)
	}
}

// A two-site intent whose both sites are already tracked -- even by two
// different backlog issues -- is skipped, since every site the finding
// spans is already covered (issue #3808).
func TestFileIssueIntentsDetailed_Dedup_FullOverlapAcrossAllSitesSkips(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding covering site a",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site a -->",
		Labels: []string{"agent-review-finding"},
	})
	fc.SetIssue(forge.Issue{
		Number: "502",
		Title:  "An earlier finding covering site b",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site b -->",
		Labels: []string{"agent-review-finding"},
	})

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding spanning two sites","body":"new body","dedupTerms":["site a","site b"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 0 {
		t.Fatalf("PostIssueCalls = %+v, want none (both sites already tracked)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:0,failed:0,skipped:1,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:0,failed:0,skipped:1,unusable:0")
	}
	line := lineContaining(t, stdout, "skipped duplicate issue-intent")
	if !strings.Contains(line, "already tracked: #501, #502") {
		t.Errorf("skip line = %q, want it to name both #501 and #502", line)
	}
}

// The same full skip when a single backlog issue's marker carries both of
// the finding's sites: coverage is what decides the skip, not how many
// issues supply it, and the skip line then names that one issue once.
func TestFileIssueIntentsDetailed_Dedup_FullOverlapBySingleIssueSkips(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "501",
		Title:  "An earlier finding covering both sites",
		Body:   "some earlier body\n\n<!-- spindrift-dedup: site a, site b -->",
		Labels: []string{"agent-review-finding"},
	})

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding spanning two sites","body":"new body","dedupTerms":["site a","site b"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 0 {
		t.Fatalf("PostIssueCalls = %+v, want none (both sites already tracked)", fc.PostIssueCalls)
	}
	if got := tallyFiled(filed).String(); got != "ok:0,failed:0,skipped:1,unusable:0" {
		t.Errorf("tallyFiled = %q, want %q", got, "ok:0,failed:0,skipped:1,unusable:0")
	}
	line := lineContaining(t, stdout, "skipped duplicate issue-intent")
	if !strings.Contains(line, "already tracked: #501") {
		t.Errorf("skip line = %q, want it to name #501", line)
	}
}

// A finding whose site is already tracked by a CLOSED finding issue is
// skipped exactly like an open match, naming the closed issue as the DupRef
// -- a closed finding was already filed once and must never be refiled just
// because it was since closed (issue #3873).
func TestFileIssueIntentsDetailed_Dedup_ClosedFullOverlapSkips(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"
	filer := fc.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
		issues: map[forge.IssueState][]forge.Issue{
			forge.IssueClosed: {
				{
					Number: "501",
					Title:  "A closed earlier finding covering site a",
					Body:   "some earlier body\n\n<!-- spindrift-dedup: site a -->",
					Labels: []string{"agent-review-finding"},
				},
			},
		},
	}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding on site a","body":"new body","dedupTerms":["site a"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, stub, "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 0 {
		t.Fatalf("PostIssueCalls = %+v, want none (site already tracked by a closed finding)", fc.PostIssueCalls)
	}
	if len(filed) != 1 || !filed[0].Skipped || filed[0].DupRef != "#501" {
		t.Fatalf("filed = %+v, want one skipped entry with DupRef #501", filed)
	}
	line := lineContaining(t, stdout, "skipped duplicate issue-intent")
	if !strings.Contains(line, "already tracked: #501") {
		t.Errorf("skip line = %q, want it to name #501", line)
	}
}

// OnDuplicate is how a caller learns a finding it never sees filed was
// already tracked: it gets the finding and the ref covering each term.
func TestFileIssueIntentsDetailedFunc_DedupPolicyOnDuplicateSeesASkippedFinding(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	filer := fc.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
		issues: map[forge.IssueState][]forge.Issue{
			forge.IssueClosed: {{
				Number: "501",
				Body:   "earlier\n\n<!-- spindrift-dedup: site a -->",
				Labels: []string{"agent-review-finding"},
			}},
		},
	}
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"on site a","body":"new body","cites":["c1"],"dedupTerms":["site a"]}`,
			`{"title":"on site b","body":"other body","dedupTerms":["site b"]}`,
		},
	}
	var gotTitles []string
	var gotRefs []map[string]forge.IssueRef
	policy := DedupPolicy{OnDuplicate: func(f Finding, refs map[string]forge.IssueRef) {
		gotTitles = append(gotTitles, f.Title)
		gotRefs = append(gotRefs, refs)
	}}
	decorate := func(issueIntent) (string, []string, func(forge.IssueRef)) { return "", nil, nil }
	captureStdout(t, func() {
		fileIssueIntentsDetailedFunc(StdoutProgress{}, stub, "1", result, "agent-review-finding", policy, decorate)
	})

	if !slices.Equal(gotTitles, []string{"on site a"}) || len(gotRefs) != 1 || !maps.Equal(gotRefs[0], map[string]forge.IssueRef{"site a": {ID: "501"}}) {
		t.Errorf("OnDuplicate saw titles %q refs %v, want only %q covered by issue 501", gotTitles, gotRefs, "on site a")
	}
}

// A two-site finding where only one site is covered by a closed finding
// still files -- same partial-overlap behaviour as an open match, since the
// uncovered site is tracked nowhere else (issue #3873).
func TestFileIssueIntentsDetailed_Dedup_ClosedPartialOverlapStillFiles(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"
	filer := fc.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
		issues: map[forge.IssueState][]forge.Issue{
			forge.IssueClosed: {
				{
					Number: "501",
					Title:  "A closed earlier finding covering site a",
					Body:   "some earlier body\n\n<!-- spindrift-dedup: site a -->",
					Labels: []string{"agent-review-finding"},
				},
			},
		},
	}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding spanning two sites","body":"new body","dedupTerms":["site a","site b"]}`,
		},
	}

	var filed []filedIntent
	stdout := captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, stub, "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1 (uncovered site b must still file)", fc.PostIssueCalls)
	}
	if len(filed) != 1 || filed[0].Skipped {
		t.Fatalf("filed = %+v, want one non-skipped entry", filed)
	}
	if !strings.Contains(stdout, "partial dedup overlap") || !strings.Contains(stdout, "#501") {
		t.Errorf("stdout = %q, want a partial-overlap line naming #501", stdout)
	}
}

// A filed finding's body actually carries the hidden dedup marker line, and
// the terms recovered from it via parseDedupMarker match the intent's own
// DedupTerms, normalized (issue #3609).
func TestFileIssueIntentsDetailed_Dedup_FiledBodyCarriesMarkerAndRoundTrips(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding with terms","body":"the body","dedupTerms":["Term One","term   two"]}`,
		},
	}

	captureStdout(t, func() {
		fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	body := fc.PostIssueCalls[0].Body
	if !strings.Contains(body, "<!-- spindrift-dedup: ") {
		t.Fatalf("body = %q, want it to carry the dedup marker line", body)
	}
	got := parseDedupMarker(body)
	want := []string{"term one", "term two"}
	if len(got) != len(want) {
		t.Fatalf("parseDedupMarker(body) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("parseDedupMarker(body)[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// An intent whose only dedup term is unusable (a Filer comma-joining two
// sites into one entry) files under an empty marker, and the run warns
// naming the dropped term, so the next run's re-file has an explanation in
// the transcript (issue #3609).
func TestFileIssueIntentsDetailed_Dedup_DroppedTermWarns(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding","body":"the body","dedupTerms":["a, b"]}`,
		},
	}

	var stderr string
	captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
		})
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	body := fc.PostIssueCalls[0].Body
	if got := parseDedupMarker(body); len(got) != 0 {
		t.Errorf("parseDedupMarker(body) = %v, want no keys (only term was unusable)", got)
	}
	if !strings.Contains(stderr, "?? #1") || !strings.Contains(stderr, "a, b") {
		t.Errorf("stderr = %q, want a warning naming issue #1 and the dropped term %q", stderr, "a, b")
	}
}

// An intent with one good term and one unusable term keeps the good term as
// a dedup key (the marker still carries it) and still warns about the
// dropped one -- a partial degradation is still a degradation worth
// surfacing.
func TestFileIssueIntentsDetailed_Dedup_PartialDroppedTermKeepsGoodKeyAndWarns(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding","body":"the body","dedupTerms":["good term","a, b"]}`,
		},
	}

	var stderr string
	captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
		})
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	body := fc.PostIssueCalls[0].Body
	if !strings.Contains(body, "good term") {
		t.Errorf("body = %q, want the good term kept in the marker", body)
	}
	if !strings.Contains(stderr, "?? #1") || !strings.Contains(stderr, "a, b") {
		t.Errorf("stderr = %q, want a warning naming issue #1 and the dropped term %q", stderr, "a, b")
	}
}

// An open issue that shares a title with a new intent but carries neither
// finding provenance label never suppresses filing (issue #3609): dedup only
// ever consults issues fileIssueIntentsDetailed itself filed.
func TestFileIssueIntentsDetailed_Dedup_NonFindingIssueNeverSuppresses(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "9",
		Title:  "Some Ordinary Backlog Title",
		Labels: []string{"bug", "ready-for-agent"},
		Body:   "<!-- spindrift-dedup: race in settle -->",
	})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	// The new intent's own dedup term matches issue #9's marker term
	// exactly -- if isFindingIssue's label check were ever bypassed, this
	// would be suppressed as a duplicate. Filing anyway proves the label
	// check, not an empty key set, is what let it through.
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"Some Ordinary Backlog Title","body":"new body","dedupTerms":["race in settle"]}`,
		},
	}

	var filed []filedIntent
	captureStdout(t, func() {
		filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1 (non-finding issue must not suppress)", fc.PostIssueCalls)
	}
	if len(filed) != 1 || filed[0].Skipped {
		t.Fatalf("filed = %+v, want one non-skipped entry", filed)
	}
}

// combinedBacklogListerFilerStub composes a scriptable LabeledBacklogLister
// with a HostPostedIssueFiler-capable forge.Fake, so a test drives
// fileIssueIntentsDetailed through backlogDedupIndex: err fails both the
// closed and open lookups, and issues scripts a per-state result for the
// closed-match tests (issue #3873).
type combinedBacklogListerFilerStub struct {
	forge.IssueTracker
	forge.HostPostedIssueFiler
	err    error
	issues map[forge.IssueState][]forge.Issue
	calls  int
}

func (s *combinedBacklogListerFilerStub) ListIssuesWithLabels(state forge.IssueState, labels []string) ([]forge.Issue, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.issues[state], nil
}

// A LabeledBacklogLister list failure degrades to intra-run-only dedup
// (empty backlog index) rather than blocking filing: the intent still files,
// and the warning fires (issue #3609).
func TestFileIssueIntentsDetailed_Dedup_ListFailureStillFiles(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"
	filer := fc.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
		err:                  errors.New("boom"),
	}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding","body":"the body","dedupTerms":["race in settle"]}`,
		},
	}

	var filed []filedIntent
	var stderr string
	captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			filed = fileIssueIntentsDetailed(StdoutProgress{}, stub, "1", result, "agent-review-finding", "")
		})
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1 (list failure must not suppress filing)", fc.PostIssueCalls)
	}
	if len(filed) != 1 || filed[0].Skipped {
		t.Fatalf("filed = %+v, want one non-skipped entry", filed)
	}
	if !strings.Contains(stderr, "?? #1") || !strings.Contains(stderr, "boom") {
		t.Errorf("stderr = %q, want the list-failure warning", stderr)
	}
}

// A pass whose intents carry no dedup terms never builds the backlog index:
// the two list round trips (closed and open) could not match anything, so
// they are not paid (issue #3609).
func TestFileIssueIntentsDetailed_Dedup_NoTermsSkipsBacklogList(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"
	filer := fc.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
	}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding","body":"the body"}`,
			`{"title":"another finding","body":"more body"}`,
		},
	}

	captureStdout(t, func() {
		captureStderr(t, func() {
			fileIssueIntentsDetailed(StdoutProgress{}, stub, "1", result, "agent-review-finding", "")
		})
	})

	if stub.calls != 0 {
		t.Errorf("ListIssuesWithLabels calls = %d, want 0 (no intent carries a dedup key)", stub.calls)
	}
	if len(fc.PostIssueCalls) != 2 {
		t.Fatalf("PostIssueCalls = %+v, want 2", fc.PostIssueCalls)
	}
}

// The backlog index is built at most once even across several key-carrying
// intents -- laziness must not turn the hoist into a per-intent round trip.
// Two ListIssuesWithLabels calls (closed, then open) is that one build, not
// two (issue #3873).
func TestFileIssueIntentsDetailed_Dedup_BacklogListBuiltOnce(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"
	filer := fc.AsIssueFiler()
	stub := &combinedBacklogListerFilerStub{
		IssueTracker:         filer,
		HostPostedIssueFiler: filer.(forge.HostPostedIssueFiler),
	}

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding","body":"the body","dedupTerms":["term one"]}`,
			`{"title":"another finding","body":"more body","dedupTerms":["term two"]}`,
		},
	}

	captureStdout(t, func() {
		captureStderr(t, func() {
			fileIssueIntentsDetailed(StdoutProgress{}, stub, "1", result, "agent-review-finding", "")
		})
	})

	if stub.calls != 2 {
		t.Errorf("ListIssuesWithLabels calls = %d, want 2 (one closed, one open, for the single build)", stub.calls)
	}
}

// An intent that carries no usable dedup key at all warns on stderr in the
// same style as its dropped-term sibling, so "filed without dedup" is
// observable host-side rather than only a prompt-compliance claim (issue
// #3609).
func TestFileIssueIntentsDetailed_Dedup_NoTermsWarns(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a term-less finding","body":"the body"}`,
		},
	}

	var filed []filedIntent
	var stderr string
	captureStdout(t, func() {
		stderr = captureStderr(t, func() {
			filed = fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
		})
	})

	if len(filed) != 1 || filed[0].Failed || filed[0].Skipped {
		t.Fatalf("filed = %+v, want one filed entry (no dedup term is not a filing error)", filed)
	}
	if !strings.Contains(stderr, "?? #1") || !strings.Contains(stderr, "a term-less finding") {
		t.Errorf("stderr = %q, want a warning naming issue #1 and the intent title", stderr)
	}
}

// A finding whose body quotes a marker line in prose, filed by an intent
// with no usable dedup term of its own, indexes under zero keys: the
// launcher appends its own (empty) marker last, so last-wins parsing reads
// the launcher's, never the quote's (issue #3609).
func TestFileIssueIntentsDetailed_Dedup_QuotedMarkerNeverIndexed(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PostIssueURL = "https://github.com/owner/repo/issues/900"

	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents: []string{
			`{"title":"a finding about the marker","body":"the format is:\n\n<!-- spindrift-dedup: quoted, placeholder -->"}`,
		},
	}

	captureStdout(t, func() {
		captureStderr(t, func() {
			fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
		})
	})

	if len(fc.PostIssueCalls) != 1 {
		t.Fatalf("PostIssueCalls = %+v, want 1", fc.PostIssueCalls)
	}
	filedBody := fc.PostIssueCalls[0].Body

	backlog := forge.NewFake()
	backlog.SetIssue(forge.Issue{Number: "7", Labels: []string{dispatchkind.Work.FindingLabel}, Body: filedBody})
	index := backlogDedupIndex(backlog, "100", "", time.Time{})

	if len(index) != 0 {
		t.Errorf("index = %v, want empty (the quoted marker must not become this issue's key set)", index)
	}
}

// The merge gate files under Config.FindingLabel and nothing else: a
// distinctive value lands verbatim, proving the label is read off the config
// in hand rather than looked up by strategy.
func TestSettle_FilesIssueIntents_UsesConfiguredFindingLabel(t *testing.T) {
	const issNum = "2019"
	const prURL = "https://github.com/owner/repo/pull/2019"

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})
	fc.SetCheckStates(prURL, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	fc.PostIssueURL = "https://github.com/owner/repo/issues/77"

	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: prURL, Status: "ready", Note: "ok"},
		},
		IssueIntentsFound: true,
		IssueIntents:      []string{`{"title":"fix(auth): validate token expiry","body":"body"}`},
	}

	cfg := baseConfig()
	cfg.FindingLabel = "custom-finding-label"
	newTestSettle(cfg, fc.AsIssueFiler(), fc).Settle(dispatch.NewFake(), issNum, 0, result)

	if len(fc.PostIssueCalls) != 1 || !slices.Equal(fc.PostIssueCalls[0].Labels, []string{"custom-finding-label"}) {
		t.Errorf("PostIssueCalls = %+v, want one filing labelled [custom-finding-label]", fc.PostIssueCalls)
	}
}

// An issue filed through the Filer relay carries the instance's Issue route
// label next to the provenance label, so it stays inside that instance's
// slice of the Tracker scope (ADR 0075). With no route the labels are
// unchanged.
func TestFileIssueIntents_StampsRouteLabel(t *testing.T) {
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents:      []string{`{"title":"bug","body":"body"}`},
	}
	for name, tc := range map[string]struct {
		route forge.Route
		want  []string
	}{
		"routed": {forge.Route{{Kind: forge.RouteKindLabel, Value: "orders-api"}}, []string{"agent-review-finding", "orders-api"}},
		"unset":  {nil, []string{"agent-review-finding"}},
	} {
		t.Run(name, func(t *testing.T) {
			fc := forge.NewFake(testDispatchLabels)
			fc.Route = tc.route
			fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
			if len(fc.PostIssueCalls) != 1 || !slices.Equal(fc.PostIssueCalls[0].Labels, tc.want) {
				t.Errorf("PostIssueCalls = %+v, want one call with labels %v", fc.PostIssueCalls, tc.want)
			}
		})
	}
}

func TestFileIssueIntents_RealLocalTracker_StampsRouteLabel(t *testing.T) {
	lt := local.NewLocalTracker(t.TempDir(), testDispatchLabels).WithRoute(forge.Route{{Kind: forge.RouteKindLabel, Value: "orders-api"}})
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents:      []string{`{"title":"bug","body":"body"}`},
	}
	urls := filedURLs(fileIssueIntentsDetailed(StdoutProgress{}, lt, "1", result, "agent-review-finding", ""))
	if len(urls) != 1 {
		t.Fatalf("urls = %v, want 1", urls)
	}
	iss, err := lt.Issue(strings.TrimPrefix(urls[0], "local:"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(iss.Labels, "orders-api") || !slices.Contains(iss.Labels, "agent-review-finding") {
		t.Errorf("labels = %v, want the route and provenance labels", iss.Labels)
	}
}

// Every finding class is stamped with the route: review (gate) and research
// file through fileIssueIntentsDetailed, butler and tuning through
// FileButlerFindings, and all four end in the one Filer relay PostIssue.
func TestFindingClasses_StampRouteLabel(t *testing.T) {
	result := dispatch.Result{
		IssueIntentsFound: true,
		IssueIntents:      []string{`{"title":"bug","body":"body"}`},
	}
	route := forge.Route{{Kind: forge.RouteKindLabel, Value: "orders-api"}}
	butlerPlan := func(extra ...string) func([]Finding) func(Finding) Decoration {
		return func([]Finding) func(Finding) Decoration {
			return func(Finding) Decoration { return Decoration{ExtraLabels: extra} }
		}
	}
	research := func(fc *forge.Fake) {
		fc.VerdictLabels = researchVerdictLabels
		fc.SetIssue(forge.Issue{Number: "1", Labels: []string{"agent-research-in-progress"}})
		res := result
		res.Resolved = outcome.Resolved{Found: true, Outcome: outcome.Outcome{Issue: "1", Status: "recommend"}}
		NewResearchSettle(fc.AsIssueFiler(), researchVerdictLabels, "agent-research-finding").
			Settle(dispatch.NewFake(), "1", 0, relayedVerdict(res))
	}
	classes := map[string]struct {
		file func(fc *forge.Fake)
		want []string
	}{
		"review": {func(fc *forge.Fake) {
			fileIssueIntentsDetailed(StdoutProgress{}, fc.AsIssueFiler(), "1", result, "agent-review-finding", "")
		}, []string{"agent-review-finding"}},
		"research": {research, []string{"agent-research-finding"}},
		"butler": {func(fc *forge.Fake) {
			FileButlerFindings(StdoutProgress{}, fc.AsIssueFiler(), "1", result, 0, "agent-butler-finding", DedupPolicy{}, butlerPlan())
		}, []string{"agent-butler-finding"}},
		"tuning": {func(fc *forge.Fake) {
			FileButlerFindings(StdoutProgress{}, fc.AsIssueFiler(), "1", result, 0, "agent-butler-finding", DedupPolicy{}, butlerPlan("agent-tuning-finding"))
		}, []string{"agent-butler-finding", "agent-tuning-finding"}},
	}
	for name, c := range classes {
		for _, routed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/routed=%v", name, routed), func(t *testing.T) {
				fc := forge.NewFake(researchLabels)
				want := c.want
				if routed {
					fc.Route = route
					want = append(slices.Clone(want), "orders-api")
				}
				c.file(fc)
				if len(fc.PostIssueCalls) != 1 || !slices.Equal(fc.PostIssueCalls[0].Labels, want) {
					t.Errorf("PostIssueCalls = %+v, want one call with labels %v", fc.PostIssueCalls, want)
				}
			})
		}
	}
}
