package settle

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/dedupmarker"
)

// flakeCheck is one failing CI check from a rendered failure detail, as the
// flake finding names it.
type flakeCheck struct {
	// check is the check name without its trailing " (<leg>)", so one test
	// flaking on two platform legs dedups to one issue.
	check string
	// leg is the parenthesised matrix suffix, "" when the name has none.
	leg string
	// test is the failing test the log names, "" when it names none.
	test string
	// excerpt is the entry's rendered block: header line through log.
	excerpt string
}

const (
	flakeTitleMax = 256
	flakeTestMax  = 200
)

var (
	// flakeHeaderRE matches the "<name>: <STATE>" line forge.RenderFailureDetail
	// opens each entry with.
	flakeHeaderRE = regexp.MustCompile(`^.+: [A-Z][A-Z_]*$`)
	flakeLegRE    = regexp.MustCompile(`^(.+) \(([^()]*)\)$`)
	flakeOmitRE   = regexp.MustCompile(`^\[\d+ further failing entries omitted`)
	// Both are unanchored: GitHub prefixes every log line with a timestamp.
	goFailRE   = regexp.MustCompile(`--- FAIL: (\S+)`)
	batsFailRE = regexp.MustCompile(`not ok \d+ +(.+)`)
	// flakeDashRun and the comma are what normalizeDedupTerm drops a term for.
	flakeDashRun = regexp.MustCompile(`-{2,}|,`)
)

// parseFlakeChecks splits a forge.RenderFailureDetail rendering into one
// flakeCheck per entry. A block that does not open with a header line is a log
// line that was exactly "---", so it rejoins the previous entry; the trailing
// omit notice names no check and is skipped.
func parseFlakeChecks(detail string) []flakeCheck {
	parts := strings.Split(detail+"\n", "\n---\n")
	var out []flakeCheck
	for i, part := range parts {
		part = strings.TrimSuffix(part, "\n")
		if part == "" {
			continue
		}
		first, _, _ := strings.Cut(part, "\n")
		if !flakeHeaderRE.MatchString(first) {
			if i == len(parts)-1 && flakeOmitRE.MatchString(part) || len(out) == 0 {
				continue
			}
			out[len(out)-1].excerpt += "\n---\n" + part
			continue
		}
		out = append(out, flakeCheck{excerpt: part})
	}
	for i := range out {
		out[i].fill()
	}
	return out
}

// fill derives check, leg and test from the excerpt.
func (fc *flakeCheck) fill() {
	header, _, _ := strings.Cut(fc.excerpt, "\n")
	name := header[:strings.LastIndex(header, ": ")]
	fc.check = name
	if m := flakeLegRE.FindStringSubmatch(name); m != nil {
		fc.check, fc.leg = strings.TrimSpace(m[1]), m[2]
	}
	fc.test = failingTest(fc.excerpt)
}

// failingTest names the first failing test a CI log shows: a Go "--- FAIL:"
// line, else a bats "not ok" line, else "".
func failingTest(excerpt string) string {
	if m := goFailRE.FindStringSubmatch(excerpt); m != nil {
		return clipBytes(m[1], flakeTestMax)
	}
	if m := batsFailRE.FindStringSubmatch(excerpt); m != nil {
		return clipBytes(strings.TrimSpace(m[1]), flakeTestMax)
	}
	return ""
}

// flakeDedupTerm is the marker term two flakes of one check and test share.
// Commas and "--" in a name become spaces: normalizeDedupTerm would drop the
// whole term for either, and an unmarked finding never dedups.
func flakeDedupTerm(fc flakeCheck) string {
	term := "flake=" + fc.check
	if fc.test != "" {
		term += ":" + fc.test
	}
	return flakeDashRun.ReplaceAllString(term, " ")
}

func flakeTitle(fc flakeCheck) string {
	title := "CI flake: " + fc.check
	if fc.test != "" {
		title = "CI flake: " + fc.test + " in " + fc.check
	}
	if len(title) > flakeTitleMax {
		title = clipBytes(title, flakeTitleMax-len("…")) + "…"
	}
	return title
}

// flakeBody is the issue a flake opens. Its dedup marker goes last so one
// quoted in the excerpt cannot speak for the issue (parseDedupMarker is
// last-wins).
func flakeBody(fc flakeCheck, pr, head string) string {
	var b strings.Builder
	b.WriteString("A CI check failed, then passed on a re-run at the same head with no change in between: the launcher's no-op fix pass re-ran the failed CI once and the re-run went green. That is a flaky check, not a defect in the pull request.\n\n")
	b.WriteString(flakeFacts(fc, pr, head))
	b.WriteString("\nThe failing run's log excerpt:\n\n")
	b.WriteString(flakeFence(fc.excerpt))
	b.WriteString("\n\nA human promotes this to `ready-for-agent` once it is worth fixing. A repeat of the same flake comments here instead of opening a new issue.")
	return dedupmarker.Append(b.String(), buildDedupMarker([]string{flakeDedupTerm(fc)}))
}

// flakeComment records a repeat of the flake flakeBody opened an issue for.
func flakeComment(fc flakeCheck, pr, head string) string {
	return "This flake happened again: the check failed, then passed on a no-op re-run at the same head.\n\n" +
		flakeFacts(fc, pr, head) + "\nThe failing run's log excerpt:\n\n" + flakeFence(fc.excerpt)
}

func flakeFacts(fc flakeCheck, pr, head string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- Check: %s\n", markdownInlineText(fc.check))
	if fc.leg != "" {
		fmt.Fprintf(&b, "- Leg: %s\n", markdownInlineText(fc.leg))
	}
	if fc.test != "" {
		fmt.Fprintf(&b, "- Test: %s\n", markdownInlineText(fc.test))
	}
	fmt.Fprintf(&b, "- Pull request: %s\n- Head: %s\n", pr, head)
	return b.String()
}

// flakeFence wraps s in a code fence longer than any backtick run inside s,
// so a log quoting a fence cannot close it early.
func flakeFence(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "\n" + s + "\n" + fence
}

// clipBytes cuts s to at most n bytes on a rune boundary.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
