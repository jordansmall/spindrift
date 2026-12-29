package settle

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/dedupmarker"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/promptfence"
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
	// flakeTermBreakRE matches what normalizeDedupTerm drops a term for.
	flakeTermBreakRE = regexp.MustCompile(`-{2,}|,`)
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
			if (i == len(parts)-1 && flakeOmitRE.MatchString(part)) || len(out) == 0 {
				continue
			}
			out[len(out)-1].excerpt += "\n---\n" + part
			continue
		}
		out = append(out, flakeCheck{excerpt: part})
	}
	for i := range out {
		out[i].redactAndDerive()
	}
	return out
}

// redactAndDerive redacts the assembled excerpt (continuations included), then derives
// check, leg and test from it.
func (fc *flakeCheck) redactAndDerive() {
	fc.excerpt = gitexec.RedactURLCredentials(fc.excerpt)
	header, _, _ := strings.Cut(fc.excerpt, "\n")
	// Safe: flakeHeaderRE matched the header upstream, and redaction cannot eat its ": STATE".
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
	return flakeTermBreakRE.ReplaceAllString(term, " ")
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

// flakeBody is the issue a flake opens, one section per leg of the group
// (checks sharing a dedup key). Its dedup marker goes last so one quoted in an
// excerpt cannot speak for the issue (parseDedupMarker is last-wins).
func flakeBody(group []flakeCheck, pr, head string) string {
	var b strings.Builder
	b.WriteString("A CI check failed, then passed on a re-run at the same head with no change in between: the launcher's no-op fix pass re-ran the failed CI once and the re-run went green. That is a flaky check, not a defect in the pull request.\n\n")
	b.WriteString(flakeFacts(group, pr, head))
	b.WriteString("\n\nA human promotes this to `ready-for-agent` once it is worth fixing. A repeat of the same flake comments here instead of opening a new issue.")
	return dedupmarker.Append(b.String(), buildDedupMarker([]string{flakeDedupTerm(group[0])}))
}

// flakeComment records a repeat of the flake flakeBody opened an issue for.
func flakeComment(group []flakeCheck, pr, head string) string {
	return "This flake happened again: the check failed, then passed on a no-op re-run at the same head.\n\n" +
		flakeFacts(group, pr, head)
}

// flakeFacts names the check and test the group shares, then each leg with its
// fenced log excerpt, then the pull request and head.
func flakeFacts(group []flakeCheck, pr, head string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- Check: %s\n", markdownInlineText(group[0].check))
	if group[0].test != "" {
		fmt.Fprintf(&b, "- Test: %s\n", markdownInlineText(group[0].test))
	}
	for _, fc := range group {
		if fc.leg != "" {
			fmt.Fprintf(&b, "- Leg: %s\n", markdownInlineText(fc.leg))
		}
		fmt.Fprintf(&b, "\nThe failing run's log excerpt:\n\n%s\n\n", promptfence.Block(fc.excerpt))
	}
	fmt.Fprintf(&b, "- Pull request: %s\n- Head: %s\n", pr, head)
	return b.String()
}

// flakeGroup is the checks sharing one normalized dedup key.
type flakeGroup struct {
	key    string
	checks []flakeCheck
}

// groupFlakeChecks collects checks under their normalized dedup key in
// first-seen order, so a test failing on two matrix legs is one finding. A
// check with no usable key is dropped: flakeDedupTerm cannot file it.
func groupFlakeChecks(checks []flakeCheck) []flakeGroup {
	var groups []flakeGroup
	at := map[string]int{}
	for _, fc := range checks {
		key, ok := normalizeDedupTerm(flakeDedupTerm(fc))
		if !ok {
			continue
		}
		if i, seen := at[key]; seen {
			groups[i].checks = append(groups[i].checks, fc)
			continue
		}
		at[key] = len(groups)
		groups = append(groups, flakeGroup{key: key, checks: []flakeCheck{fc}})
	}
	return groups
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

// fileFlakeFindings records that the failing checks in detail went green on a
// CI re-run at head with no commit between: one finding per check and test, a
// comment on the tracked one when it is already known. A tracker write only —
// the work issue and the PR keep their lifecycle — and best-effort, so a
// failure to file never fails the landing.
func (s prLander) fileFlakeFindings(num, pr, head, detail string) {
	checks := parseFlakeChecks(detail)
	if len(checks) == 0 {
		return
	}
	// A moved head makes the green a different commit's, no proof of a flake.
	if now, err := s.pr.HeadCommitSHA(pr); err != nil || now != head {
		return
	}
	filer, ok := forge.As[forge.HostPostedIssueFiler](s.it)
	if !ok {
		fmt.Fprintf(os.Stderr, "    ?? #%s: no flake finding filed: tracker %T cannot file issues host-side\n", num, s.it)
		return
	}
	label := doctor.FlakeLabelNames()[0]
	existingLabels, listErr := s.it.ListLabels()
	if listErr != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: list labels failed: %v\n", num, listErr)
	}
	index := backlogDedupIndex(s.it, num, "", time.Time{})
	for _, group := range groupFlakeChecks(checks) {
		fc := group.checks[0]
		if ref, tracked := index[group.key]; tracked {
			if n, isIssue := strings.CutPrefix(ref, "#"); isIssue {
				if err := s.it.Comment(n, flakeComment(group.checks, pr, head)); err != nil {
					fmt.Fprintf(os.Stderr, "    ?? #%s: comment on flake finding %s failed: %v\n", num, ref, err)
				}
			}
			continue
		}
		ensureFilingLabel(s.it, label, &existingLabels)
		ref, err := filer.PostIssue(flakeTitle(fc), flakeBody(group.checks, pr, head), []string{label})
		unusable := errors.Is(err, forge.ErrFiledUnusableURL)
		switch {
		case err != nil && !unusable:
			fmt.Fprintf(os.Stderr, "    ?? #%s: file flake finding for %q failed: %v\n", num, fc.check, err)
		case unusable:
			fmt.Fprintf(os.Stderr, "    ?? #%s: flake finding for %q was filed, but the tracker's reply is unusable: %v\n", num, fc.check, err)
		default:
			s.cfg.Progress.Step(Step{Key: num, Landing: pr, Detail: fmt.Sprintf("~~ filed flake finding for %q: %s", fc.check, ref.URL)})
		}
	}
}
