package main

import (
	"fmt"
	"os"
	"strings"

	"spindrift.dev/launcher/internal/landdelta"
	"spindrift.dev/launcher/internal/seedblock"
)

// landApprovedCommit drops the post-approval land delta by resetting dir's
// branch to the reviewed-commit anchor, rebased onto the base the land pass
// already rebased onto. It returns the new HEAD SHA, or "" and a lowercase
// reason clause when it falls back; HEAD is then back at the land head
// (a failed restore is logged to stderr).
//
// The rebase target is merge-base(HEAD, base ref), not a fresh fetch: the land
// pass already chose that base, and the approved work must land on the same one.
func landApprovedCommit(dir, anchor, baseBranch string) (head, reason string) {
	if !seedblock.ValidReviewedCommitAnchor(anchor) {
		return "", "there is no valid reviewed-commit anchor to fall back to"
	}
	if _, err := runGitIn(dir, "rev-parse", "--verify", "--quiet", anchor+"^{commit}"); err != nil {
		return "", "the reviewed-commit anchor does not resolve to a commit"
	}
	landHead, err := gitRevParse(dir, "HEAD")
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: land head for approved-commit fallback:", err)
		return "", "could not read the land head"
	}
	if anchor == landHead {
		return "", "the reviewed-commit anchor equals the land head, so there is no land delta to drop"
	}
	baseRef, ok := landdelta.ResolveBaseRef(dir, baseBranch)
	if !ok {
		return "", "could not resolve the base branch"
	}
	out, err := runGitIn(dir, "merge-base", "HEAD", baseRef)
	landBase := strings.TrimSpace(out)
	if err != nil || landBase == "" {
		fmt.Fprintln(os.Stderr, "orchestrator: merge-base for approved-commit fallback:", err, landBase)
		return "", "could not find the base the land pass rebased onto"
	}

	restore := func() {
		if out, err := runGitIn(dir, "reset", "--hard", landHead); err != nil {
			fmt.Fprintln(os.Stderr, "orchestrator: restore land head after approved-commit fallback:", err, strings.TrimSpace(out))
		}
	}
	if out, err := runGitIn(dir, "reset", "--hard", anchor); err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: reset to the reviewed-commit anchor:", err, strings.TrimSpace(out))
		restore()
		return "", "resetting to the reviewed-commit anchor failed"
	}
	if out, err := runGitIn(dir, "-c", "core.editor=true", "rebase", landBase); err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: rebase the approved commit onto the base:", err, strings.TrimSpace(out))
		if out, err := runGitIn(dir, "rebase", "--abort"); err != nil {
			fmt.Fprintln(os.Stderr, "orchestrator: abort rebase of the approved commit:", err, strings.TrimSpace(out))
		}
		restore()
		return "", "rebasing the approved commit onto the base failed"
	}
	head, err = gitRevParse(dir, "HEAD")
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: HEAD after rebasing the approved commit:", err)
		restore()
		return "", "could not read HEAD after rebasing the approved commit"
	}
	return head, ""
}

// gitRevParse returns `git rev-parse rev` trimmed, or an error on a git
// failure or output that isn't a commit SHA (a warning sharing runGitIn's
// combined output, say).
func gitRevParse(dir, rev string) (string, error) {
	out, err := runGitIn(dir, "rev-parse", rev)
	sha := strings.TrimSpace(out)
	if err != nil {
		return "", fmt.Errorf("rev-parse %s: %w: %s", rev, err, sha)
	}
	if !seedblock.ValidReviewedCommitAnchor(sha) {
		return "", fmt.Errorf("rev-parse %s: unexpected output: %s", rev, sha)
	}
	return sha, nil
}
