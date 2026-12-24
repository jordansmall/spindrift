package settle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/promptfence"
	"spindrift.dev/launcher/internal/signalwire"
)

// droppedLandDeltaBodyBudget caps the header and findings text of the
// follow-up's body below signalwire.MaxBodyBytes. The 5 KiB headroom covers
// what is added around them (section headings, the "none recorded" and
// truncation notices) and the dedup marker filing appends after. Fences are
// sized per text, so they come off the budget separately (fenceOverhead).
const droppedLandDeltaBodyBudget = signalwire.MaxBodyBytes - 5*1024

// droppedLandDeltaIntent returns the issue-intent payload for the delta-review
// fallback (issue #8550): the non-blocking findings the land pass triaged and
// the delta review's findings would otherwise be lost (folded findings) or
// survive only as the Outcome note's truncated cut (delta findings), so settle
// files them as one finding issue. ok is false when no pass recorded the
// fallback. Its dedup term is scoped to the dropped findings, so a re-settle,
// or any later run, that drops the same findings finds the first filing in the
// backlog, while one that drops different findings files its own.
func droppedLandDeltaIntent(num, branch string, gen uint64, landing string, passes []passmanifest.Entry) (raw string, ok bool) {
	var entry passmanifest.Entry
	for _, p := range passes {
		if p.ApprovedCommitLanded {
			entry, ok = p, true
			break
		}
	}
	if !ok {
		return "", false
	}
	run := fmt.Sprintf("branch `%s`, generation %d", branch, gen)
	if landing != "" {
		run += fmt.Sprintf(", landing `%s`", landing)
	}
	header := fmt.Sprintf("Follow-up to #%s (%s).\n\n"+
		"The bounded delta review blocked the post-approval land delta, so the delta was dropped and the approved commit landed without it. "+
		"The findings below were not applied.\n\n", num, run)
	budget := droppedLandDeltaBodyBudget - len(header) - fenceOverhead(entry.FoldedFindings) - fenceOverhead(entry.DeltaFindings)
	folded, delta := fitFindings(entry.FoldedFindings, entry.DeltaFindings, max(budget, 0))
	body := header +
		"### Non-blocking findings the land pass triaged\n\n" + fenced(folded) + "\n\n" +
		"### Delta-review findings\n\n" + fenced(delta) + "\n"
	b, err := json.Marshal(signalwire.IssueIntent{
		Title:      fmt.Sprintf("Re-apply the land delta dropped from #%s", num),
		Body:       body,
		Type:       "chore",
		DedupTerms: []string{fmt.Sprintf("land delta dropped from issue %s findings %s", num, findingsDigest(entry))},
	})
	if err != nil {
		return "", false
	}
	return string(b), true
}

// findingsDigest is 12 lowercase hex chars (6 bytes) of a hash over the whole
// manifest texts, not the clipped body, so the term stays stable however the
// body is cut. Hex keeps the term clear of the "," and "--" dedup rejects.
func findingsDigest(e passmanifest.Entry) string {
	sum := sha256.Sum256([]byte(e.FoldedFindings + "\x00" + e.DeltaFindings))
	return hex.EncodeToString(sum[:6])
}

// fitFindings cuts folded and delta to fit budget bytes together, naming the
// cut in the text: a finding the tracker's body cap would reject must not
// vanish. A short side keeps all of its text and lends the rest to the other.
func fitFindings(folded, delta string, budget int) (string, string) {
	foldedLen, deltaLen := len(folded), len(delta)
	if foldedLen+deltaLen > budget {
		half := budget / 2
		switch {
		case foldedLen <= half:
			deltaLen = budget - foldedLen
		case deltaLen <= half:
			foldedLen = budget - deltaLen
		default:
			foldedLen, deltaLen = half, half
		}
	}
	return cutFindings(folded, foldedLen), cutFindings(delta, deltaLen)
}

func cutFindings(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return clipBytes(s, max(n, 0)) + "\n[truncated to fit the tracker's body size limit]"
}

// fenced wraps findings, Box-authored text, in a code fence longer than any
// backtick run inside it so the text cannot close the fence. Empty text reads
// as an explicit "none recorded".
func fenced(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none recorded"
	}
	return promptfence.Block(strings.TrimRight(s, "\n"))
}

// fenceOverhead is the bytes fenced adds around s (for empty text, the
// "none recorded" placeholder). A fence grows with the text's longest backtick run,
// which the 5 KiB headroom cannot bound. Measured on the unclipped text, it is
// an upper bound: clipping only shortens runs.
func fenceOverhead(s string) int {
	return max(len(fenced(s))-len(strings.TrimRight(s, "\n")), 0)
}
