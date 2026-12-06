package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const gluedVerdictReason = "the VERDICT: token must start its own line, with no text or formatting before it"

// reviewTextCall renders one review-shaped invocation's log: the text as an
// assistant event plus the result event whose text the restate quotes.
func reviewTextCall(text string) string {
	return streamJSONOutcomeLine(text) + streamJSONFinalResult(text)
}

// runVerdictRestate drives implement, review, restates..., land through the
// split review flow with a fake driver-exec whose call n prints calls[n]
// (call 1 is the implement pass), returning stdout, the call count, and the
// first restate pass's prompt-file content.
func runVerdictRestate(t *testing.T, retries int, calls map[int]string) (stdout string, nCalls int, restatePrompt string) {
	t.Helper()
	stdout, nCalls, prompts := runVerdictRestatePrompts(t, retries, calls)
	return stdout, nCalls, prompts[3]
}

// runVerdictRestatePrompts is runVerdictRestate returning every restate
// pass's prompt-file content keyed by driver-exec call number.
func runVerdictRestatePrompts(t *testing.T, retries int, calls map[int]string) (stdout string, nCalls int, prompts map[int]string) {
	t.Helper()
	drivers := testDrivers(t)
	chdirToFreshGitRepo(t)
	dir := t.TempDir()
	callLog := filepath.Join(dir, "calls.log")
	promptCopy := filepath.Join(dir, "restate-prompt.txt")
	var cases strings.Builder
	for n, out := range calls {
		if out == failedCall {
			fmt.Fprintf(&cases, "  %d) exit 1 ;;\n", n)
			continue
		}
		fmt.Fprintf(&cases, "  %d) printf '%%s' '%s' >> \"$DRIVER_LOG_PATH\" ;;\n", n, out)
	}
	body := fmt.Sprintf(`: > "$DRIVER_LOG_PATH"
n=$(wc -l < "%s")
if [ "$n" -ge 3 ]; then
  prev=""; for a in "$@"; do [ "$prev" = "--prompt-file" ] && cp "$a" "%s.$n"; prev="$a"; done
fi
case "$n" in
%sesac
exit 0
`, callLog, promptCopy, cases.String())
	writeFakeDriverExec(t, dir, callLog, body)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	promptFile := filepath.Join(dir, "prompt.txt")
	reviewPromptFile := filepath.Join(dir, "review-prompt.txt")
	for path, content := range map[string]string{promptFile: "ORIGINAL PROMPT", reviewPromptFile: "REVIEW PROMPT"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	rc, err := run(config{
		drivers:             drivers,
		promptFile:          promptFile,
		reviewPromptFile:    reviewPromptFile,
		logPath:             filepath.Join(dir, "stream.log"),
		stateFile:           filepath.Join(dir, "run-state.json"),
		maxReviewRounds:     3,
		maxSlices:           10,
		markerFormatRetries: retries,
	}, &out)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rc != 0 {
		t.Errorf("exit code = %d, want 0", rc)
	}
	logged, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatal(err)
	}
	prompts = map[int]string{}
	for n := range calls {
		if b, err := os.ReadFile(fmt.Sprintf("%s.%d", promptCopy, n)); err == nil {
			prompts[n] = string(b)
		}
	}
	return out.String(), strings.Count(string(logged), "\n"), prompts
}

// failedCall makes runVerdictRestate's fake driver-exec exit 1 for that call.
const failedCall = "exit 1"

const landCall = `{"type":"result","subtype":"success","is_error":false,"result":"SPINDRIFT_OUTCOME issue=7 landing=agent/issue-7 status=ready note=done nonce=abc"}` + "\n"

func TestReviewPassRestatesGluedVerdictThenApproves(t *testing.T) {
	glued := "Done.VERDICT: APPROVE\\n\\n## Blocking\\n- none"
	stdout, nCalls, prompt := runVerdictRestate(t, 2, map[int]string{
		2: reviewTextCall(glued),
		3: reviewTextCall("VERDICT: APPROVE\\n\\n## Blocking\\n- none"),
		4: landCall,
	})
	if nCalls != 4 {
		t.Errorf("driver-exec calls = %d, want 4 (implement, review, restate, land)", nCalls)
	}
	if got := strings.Count(stdout, `"op":"marker_retry"`); got != 1 {
		t.Errorf("marker_retry ops = %d, want 1:\n%s", got, stdout)
	}
	for _, want := range []string{`"marker":"review-verdict"`, `"attempt":1`, gluedVerdictReason} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, `"reason":"no verdict;`) {
		t.Errorf("run took the no-verdict stop after a successful restate:\n%s", stdout)
	}
	if !strings.Contains(stdout, `"reason":"outcome reached"`) {
		t.Errorf("stdout missing the land pass reaching its outcome:\n%s", stdout)
	}
	// The restate is not a pass: implement, review, and land are passes 1-3.
	if got := strings.Count(stdout, `"op":"pass_start"`); got != 3 {
		t.Errorf("pass_start ops = %d, want 3", got)
	}
	for _, want := range []string{"Done.VERDICT: APPROVE", gluedVerdictReason, "formatting-only"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("restate prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestReviewPassRestateExhaustedFallsBackToNoVerdictCap(t *testing.T) {
	bad := reviewTextCall("VERDICT: LGTM\\nfine")
	stdout, nCalls, _ := runVerdictRestate(t, 2, map[int]string{2: bad, 3: bad, 4: bad, 5: landCall})
	if nCalls != 5 {
		t.Errorf("driver-exec calls = %d, want 5 (implement, review, 2 restates, terminal land)", nCalls)
	}
	if got := strings.Count(stdout, `"op":"marker_retry"`); got != 2 {
		t.Errorf("marker_retry ops = %d, want 2:\n%s", got, stdout)
	}
	if !strings.Contains(stdout, `"attempt":2`) {
		t.Errorf("stdout missing attempt 2:\n%s", stdout)
	}
	if !strings.Contains(stdout, `"reason":"no verdict;`) {
		t.Errorf("stdout missing the no-verdict cap after the restates ran out:\n%s", stdout)
	}
}

func TestReviewPassNoRestateWhenRetriesZero(t *testing.T) {
	bad := reviewTextCall("Done.VERDICT: APPROVE")
	stdout, nCalls, _ := runVerdictRestate(t, 0, map[int]string{2: bad, 3: landCall})
	if nCalls != 3 {
		t.Errorf("driver-exec calls = %d, want 3 (implement, review, terminal land)", nCalls)
	}
	if strings.Contains(stdout, `"op":"marker_retry"`) {
		t.Errorf("marker_retry emitted with retries off:\n%s", stdout)
	}
}

// A review message with no verdict-shaped line records no decision. A restate
// session has no review context, so it must not be asked to invent one.
func TestReviewPassNoRestateWithoutVerdictShapedLine(t *testing.T) {
	for name, text := range map[string]string{
		"empty":         "",
		"findings only": "The change looks sound and no issues were found.",
	} {
		t.Run(name, func(t *testing.T) {
			stdout, nCalls, _ := runVerdictRestate(t, 2, map[int]string{2: reviewTextCall(text), 3: landCall})
			if nCalls != 3 {
				t.Errorf("driver-exec calls = %d, want 3 (implement, review, terminal land)", nCalls)
			}
			if strings.Contains(stdout, `"op":"marker_retry"`) {
				t.Errorf("marker_retry emitted for a message with no verdict-shaped line:\n%s", stdout)
			}
			if !strings.Contains(stdout, `"reason":"no verdict;`) {
				t.Errorf("stdout missing the no-verdict stop:\n%s", stdout)
			}
		})
	}
}

// A restate that produces no verdict-shaped line stops the retries even with
// attempts left.
func TestReviewPassRestateStopsWhenRestateHasNoVerdictLine(t *testing.T) {
	stdout, nCalls, _ := runVerdictRestate(t, 3, map[int]string{
		2: reviewTextCall("Done.VERDICT: APPROVE"),
		3: reviewTextCall("Sorry, nothing to add."),
		4: landCall,
	})
	if nCalls != 4 {
		t.Errorf("driver-exec calls = %d, want 4 (implement, review, one restate, terminal land)", nCalls)
	}
	if got := strings.Count(stdout, `"op":"marker_retry"`); got != 1 {
		t.Errorf("marker_retry ops = %d, want 1:\n%s", got, stdout)
	}
}

func TestReviewPassRestateNonZeroExitIsLoggedAndStops(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	realStderr := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = realStderr })
	var stderr bytes.Buffer
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = stderr.ReadFrom(r)
	}()
	stdout, nCalls, _ := runVerdictRestate(t, 3, map[int]string{
		2: reviewTextCall("Done.VERDICT: APPROVE"),
		3: failedCall,
		4: landCall,
	})
	os.Stderr = realStderr
	w.Close()
	<-drained
	if nCalls != 4 {
		t.Errorf("driver-exec calls = %d, want 4 (implement, review, failed restate, terminal land)", nCalls)
	}
	if got := strings.Count(stdout, `"op":"marker_retry"`); got != 1 {
		t.Errorf("marker_retry ops = %d, want 1:\n%s", got, stdout)
	}
	if !strings.Contains(stderr.String(), "verdict restate attempt 1 exited 1") {
		t.Errorf("stderr missing the restate failure diagnostic:\n%s", stderr.String())
	}
}

// A fresh restate session has no review context, so a rejected BLOCK must not
// come back as an accepted APPROVE.
func TestReviewPassRestateCannotFlipPinnedVerdict(t *testing.T) {
	blocked := "Done.VERDICT: BLOCK\\n- bug"
	t.Run("flipped to APPROVE is dropped", func(t *testing.T) {
		stdout, nCalls, prompt := runVerdictRestate(t, 2, map[int]string{
			2: reviewTextCall(blocked),
			3: reviewTextCall("VERDICT: APPROVE\\n- none"),
			4: landCall,
		})
		if nCalls != 4 {
			t.Errorf("driver-exec calls = %d, want 4 (implement, review, one restate, terminal land)", nCalls)
		}
		if !strings.Contains(stdout, `"reason":"no verdict;`) {
			t.Errorf("stdout missing the no-verdict cap after the flipped restate:\n%s", stdout)
		}
		if !strings.Contains(prompt, "is exactly VERDICT: BLOCK,") {
			t.Errorf("restate prompt does not pin BLOCK:\n%s", prompt)
		}
	})
	t.Run("kept BLOCK is accepted", func(t *testing.T) {
		stdout, _, _ := runVerdictRestate(t, 2, map[int]string{
			2: reviewTextCall(blocked),
			3: reviewTextCall("VERDICT: BLOCK\\n- bug"),
			4: landCall,
		})
		if !strings.Contains(stdout, `"op":"verdict","verdict":"BLOCK"`) {
			t.Errorf("matching restate's BLOCK was not taken as the verdict:\n%s", stdout)
		}
	})
}

// Every restate prompt carries the original review's final message in its
// fence; only the quoted rejected line follows the latest attempt, so a second
// restate cannot reproduce the first restate's output instead of the review.
func TestReviewPassSecondRestateFencesOriginalReview(t *testing.T) {
	original := "Done.VERDICT: BLOCK\\n- original finding"
	_, nCalls, prompts := runVerdictRestatePrompts(t, 2, map[int]string{
		2: reviewTextCall(original),
		3: reviewTextCall("Again.VERDICT: BLOCK\\n- restated finding"),
		4: reviewTextCall("Third.VERDICT: BLOCK\\n- restated finding"),
		5: landCall,
	})
	if nCalls != 5 {
		t.Fatalf("driver-exec calls = %d, want 5 (implement, review, two restates, land)", nCalls)
	}
	second := prompts[4]
	for _, want := range []string{"original finding", "Again.VERDICT: BLOCK", "is exactly VERDICT: BLOCK,"} {
		if !strings.Contains(second, want) {
			t.Errorf("second restate prompt missing %q:\n%s", want, second)
		}
	}
	if strings.Contains(second, "restated finding") {
		t.Errorf("second restate prompt fences the first restate's output, not the original review:\n%s", second)
	}
}
