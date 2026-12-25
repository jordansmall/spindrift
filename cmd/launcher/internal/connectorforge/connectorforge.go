// Package connectorforge builds core's forge from a forge Connector over the
// sdk/forge primitives. NewReader builds the Connector's PR and branch reads
// alone. Compose builds a whole Code Forge from a Connector advertising
// "forge.branches" and "forge.pushOnly" or "forge.prs": the Connector answers
// the forge questions and names the remote, and git runs in core's plumbing
// with core's credential, attached only after the remote's host is checked
// against the Connector's declared routes.
//
// The Connector returns raw fields; every policy decision is made here (PR URL
// validation, which conclusions fail, capping the failure detail so a hostile
// guest cannot outgrow forge.MaxFailureDetailBytes). Every idempotent call
// retries a transient failure, and every error maps to core's sentinels.
package connectorforge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/connectorcall"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

// ErrNotForge marks a Connector that does not advertise the "forge"
// capability.
var ErrNotForge = errors.New("connector is not a forge")

// ErrNoWebHost marks a New call with no web host to pin PR URLs to.
var ErrNoWebHost = errors.New("no forge web host to pin PR URLs to")

// ErrNoGit marks a Rebase on a NewReader view, which has no core git under it.
var ErrNoGit = errors.New("connector forge reader has no git to rebase with")

// ErrAnswer marks a Connector answer the core refuses (a malformed PR, a PR
// other than the one asked for, or an unknown rollup state), as opposed to a
// protocol failure, which wraps connectorhost.ErrCall.
var ErrAnswer = errors.New("connector answer refused")

// Target is the repository a forge Connector reads.
type Target struct {
	API  string `json:"api"`
	Repo string `json:"repo"`
}

// The shapes the forge adapter decodes from the guest.
type (
	wirePR struct {
		Number      string `json:"number"`
		URL         string `json:"url"`
		State       string `json:"state"`
		Merged      bool   `json:"merged"`
		Draft       bool   `json:"draft,omitempty"`
		Head        string `json:"head,omitempty"`
		HeadSHA     string `json:"headSha,omitempty"`
		Base        string `json:"base,omitempty"`
		Mergeable   string `json:"mergeable,omitempty"`
		MergeCommit string `json:"mergeCommit,omitempty"`
		CrossRepo   bool   `json:"crossRepo,omitempty"`
	}
	wireCheck struct {
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
		Summary    string `json:"summary"`
		JobID      string `json:"jobId,omitempty"`
		// NeverStarted is the Connector's "cancelled before any step ran" flag.
		NeverStarted bool `json:"neverStarted,omitempty"`
	}
	wireGrant struct {
		Introspectable bool     `json:"introspectable"`
		WriteCapable   bool     `json:"writeCapable"`
		Reason         string   `json:"reason,omitempty"`
		Scopes         []string `json:"scopes,omitempty"`
	}
	wireRollup struct {
		State  string      `json:"state"`
		Checks []wireCheck `json:"checks"`
		CIRun  *string     `json:"ciRun,omitempty"`
	}
	branchParams struct {
		Target Target `json:"target"`
		Branch string `json:"branch"`
	}
	numberedParams struct {
		Target Target `json:"target"`
		Number string `json:"number"`
	}
	threadReplyParams struct {
		Target Target `json:"target"`
		Number string `json:"number"`
		Thread string `json:"thread"`
		Body   string `json:"body"`
	}
	jobLogParams struct {
		Target Target `json:"target"`
		JobID  string `json:"jobId"`
		Tail   int    `json:"tail"`
		Errors int    `json:"errorLines"`
	}
)

// guestCall is the Connector.Call signature, a seam so the adapter's policy
// runs against a stub guest.
type guestCall = connectorcall.Call

// reads serves the five PR reads from a Connector. prForge embeds it and
// supplies the rest of forge.PRForge.
type reads struct {
	call    guestCall
	target  Target
	webHost string
	// webPath is the web base's subpath without a trailing slash, "" at the
	// host root; every PR URL and run link sits under it.
	webPath string
}

// NewReader composes c's forge for a host that reads through the Connector
// alone: Compose's PR and branch reads with no git under it.
// Call only those reads: Rebase fails with ErrNoGit, and the writes would
// reach the Connector. Every PR URL must name webHost (host[:port]),
// case-insensitively; the default https port is implied ("github.com:443"
// matches "github.com"), any other port must match exactly. PR URLs sit at
// the host root.
func NewReader(c *connectorhost.Connector, target Target, webHost string) (forge.CodeForge, error) {
	return NewReaderCalling(c, c.Call, c, target, webHost)
}

// NewReaderCalling is NewReader with guest calls routed through call and core's
// refusals audited through policy, for a caller that owns the Connector's
// lifetime and reloads it behind both; c supplies the handshake.
func NewReaderCalling(c *connectorhost.Connector, call connectorcall.Call, policy HostPolicy, target Target, webHost string) (forge.CodeForge, error) {
	if !slices.Contains(c.Capabilities, capForge) {
		return nil, fmt.Errorf("%w: capabilities %v lack \"forge\"", ErrNotForge, c.Capabilities)
	}
	if webHost == "" {
		return nil, ErrNoWebHost
	}
	p := newPushOnly(call, c.Capabilities, policy, target, retry.Clock{})
	return composePR(p, c.Capabilities, webHost, ""), nil
}

// isPRNumber reports whether s is a positive decimal integer in canonical form
// (no sign, no leading zeros).
func isPRNumber(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && strconv.Itoa(n) == s
}

// onWebHost reports whether u is a plain https URL on the target's web host:
// no userinfo, opaque part, query or fragment.
func (t *reads) onWebHost(u *url.URL) bool {
	return u.Scheme == "https" && forge.SameHTTPSHost(u.Host, t.webHost) && u.User == nil && u.Opaque == "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// underWebPath returns p with the web base's subpath removed, keeping the
// leading slash. The prefix matches whole segments.
func (t *reads) underWebPath(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, t.webPath+"/")
	return "/" + rest, ok
}

// prNumber extracts the PR number from raw, which must be an https URL on the
// target's web host of the form <web base path>/<owner>/<repo>/pull/<n>
// (Forgejo's is /pulls/<n>) naming the target repository (host and repo
// case-insensitive, as forges are) with nothing else attached.
func (t *reads) prNumber(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("PR URL %q: %w", raw, err)
	}
	if !t.onWebHost(u) {
		return "", fmt.Errorf("PR URL %q is not a plain https URL on %s", raw, t.webHost)
	}
	rel, underBase := t.underWebPath(u.Path)
	parts := strings.Split(rel, "/")
	if !underBase || len(parts) != 5 || parts[0] != "" || (parts[3] != "pull" && parts[3] != "pulls") || !isPRNumber(parts[4]) ||
		!strings.EqualFold(parts[1]+"/"+parts[2], t.target.Repo) {
		return "", fmt.Errorf("PR URL %q is not %s/%s/pull/<n> or %[2]s/%[3]s/pulls/<n>", raw, t.webPath, t.target.Repo)
	}
	return parts[4], nil
}

// ownRunLink keeps a CI run link only when it is a plain https URL on the
// target repository's web host, under its web base path. The guest is
// untrusted and the link is rendered for operators to click, so a link off
// the target repo is dropped, not failed on. A backslash is refused: browsers
// read it as "/", which would escape the repository prefix.
func (t *reads) ownRunLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !t.onWebHost(u) || strings.Contains(u.Path, `\`) {
		return ""
	}
	rel, underBase := t.underWebPath(u.Path)
	prefix := "/" + t.target.Repo + "/"
	if !underBase || len(rel) <= len(prefix) || !strings.EqualFold(rel[:len(prefix)], prefix) || path.Clean(u.Path) != u.Path {
		return ""
	}
	return raw
}

// checkPR validates a PR the guest returned: a canonical number, a URL naming
// that same number in the target repository, and a state/merged pair that is
// possible.
func (t *reads) checkPR(w wirePR) error {
	if !isPRNumber(w.Number) {
		return fmt.Errorf("%w: PR number %q is not a positive integer", ErrAnswer, w.Number)
	}
	n, err := t.prNumber(w.URL)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAnswer, err)
	}
	if n != w.Number {
		return fmt.Errorf("%w: PR %s has URL %q for PR %s", ErrAnswer, w.Number, w.URL, n)
	}
	if prState(w) == "" {
		return fmt.Errorf("%w: PR %s has state %q (merged %t)", ErrAnswer, w.Number, w.State, w.Merged)
	}
	return nil
}

// prState is the state of a PR checkPR accepted.
func prState(w wirePR) forge.PRState {
	switch {
	case w.State == "open" && !w.Merged:
		return forge.PROpen
	case w.State == "closed" && w.Merged:
		return forge.PRMerged
	case w.State == "closed":
		return forge.PRClosed
	}
	return ""
}

// branchPRs asks the guest for every PR on branch and validates all of them.
func (t *reads) branchPRs(branch string) ([]wirePR, []forge.PRState, error) {
	var res wirePRList
	if err := t.call(context.Background(), "forge.prsForBranch", branchParams{t.target, branch}, &res); err != nil {
		return nil, nil, err
	}
	states := make([]forge.PRState, len(res.PRs))
	for i, w := range res.PRs {
		states[i] = prState(w)
	}
	return res.PRs, states, nil
}

func (t *reads) OpenPRForBranch(branch string) (forge.PR, bool, error) {
	prs, states, err := t.branchPRs(branch)
	if err != nil {
		return forge.PR{}, false, err
	}
	for i, s := range states {
		if s == forge.PROpen {
			return forge.PR{URL: prs[i].URL}, true, nil
		}
	}
	return forge.PR{}, false, nil
}

func (t *reads) PRForBranch(branch string) (string, bool, error) {
	prs, _, err := t.branchPRs(branch)
	if err != nil || len(prs) == 0 {
		return "", false, err
	}
	return prs[0].URL, true, nil
}

// pr reads and validates the PR at prURL, which must be the PR the guest answers
// for.
func (t *reads) pr(prURL string) (wirePR, forge.PRState, error) {
	n, err := t.prNumber(prURL)
	if err != nil {
		return wirePR{}, "", err
	}
	var w wirePR
	if err := t.call(context.Background(), "forge.pr", numberedParams{t.target, n}, &w); err != nil {
		return wirePR{}, "", err
	}
	return w, prState(w), nil
}

func (t *reads) PRState(prURL string) (forge.PRState, error) {
	_, state, err := t.pr(prURL)
	return state, err
}

func (t *reads) rollup(prURL string) (wireRollup, error) {
	n, err := t.prNumber(prURL)
	if err != nil {
		return wireRollup{}, err
	}
	var ro wireRollup
	err = t.call(context.Background(), "forge.checks", numberedParams{t.target, n}, &ro)
	return ro, err
}

func (t *reads) CheckState(prURL string) (forge.RollupState, error) {
	ro, err := t.rollup(prURL)
	if err != nil {
		return "", err
	}
	return ro.rollupState(), nil
}

func (ro wireRollup) rollupState() forge.RollupState {
	if ro.State == "" {
		return forge.StateNone
	}
	return forge.RollupState(ro.State)
}

// The failing sets match forge/github's (ci_rollup.go): a CheckRun
// conclusion excludes SUCCESS, NEUTRAL and SKIPPED; a StatusContext fails on
// FAILURE or ERROR.
var (
	failingCheckRunConclusions = map[string]bool{
		"FAILURE":         true,
		"TIMED_OUT":       true,
		"CANCELLED":       true,
		"ACTION_REQUIRED": true,
		"STARTUP_FAILURE": true,
	}
	failingStatusContextStates = map[string]bool{
		"FAILURE": true,
		"ERROR":   true,
	}
)

// jobLogsBudget caps the total time one FailureDetail spends reading job logs,
// so a slow forge cannot stall PR settle; jobs left once it is spent get no
// log. A var so a test can shrink it.
var jobLogsBudget = 60 * time.Second

func (t *reads) FailureDetail(prURL string) (string, error) {
	ro, err := t.rollup(prURL)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(jobLogsBudget)
	var entries []forge.FailureDetailEntry
	for _, c := range ro.Checks {
		var failing bool
		switch c.Kind {
		case "CheckRun":
			failing = failingCheckRunConclusions[c.Conclusion]
		case "StatusContext":
			failing = failingStatusContextStates[c.Conclusion]
		}
		if failing {
			entries = append(entries, forge.FailureDetailEntry{
				Name: c.Name, State: c.Conclusion, Summary: c.Summary, Log: t.jobLog(deadline, c.JobID),
			})
		}
	}
	return forge.RenderFailureDetail(entries), nil
}

// jobLog reads the tail of one job's log, or "" for no job, a Connector without
// forge.jobLog, or any failed read: the log only enriches a detail already in
// hand, and a caller treats an error as no detail at all. The requested tail
// and error-line excerpt keep a long log under the output cap.
//
// The budget is checked before the call rather than carried as its context
// deadline: a deadline expiring mid-call closes the Connector, costing every
// later read for the sake of a log.
func (t *reads) jobLog(deadline time.Time, jobID string) string {
	if jobID == "" || !time.Now().Before(deadline) {
		return ""
	}
	var res struct {
		Log string `json:"log"`
	}
	p := jobLogParams{t.target, jobID, forge.JobLogKeepBytes, forge.MaxLogExcerptBytes}
	if err := t.call(context.Background(), "forge.jobLog", p, &res); err != nil {
		return ""
	}
	return res.Log
}
