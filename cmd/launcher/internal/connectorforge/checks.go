package connectorforge

import (
	"fmt"
	"time"

	"spindrift.dev/launcher/internal/connectorcall"
	"spindrift.dev/launcher/internal/connectorprotocol"
	"spindrift.dev/launcher/internal/connectorwire"
	"spindrift.dev/launcher/internal/forge"
)

// The result shapes the check bodies read, named where a method's answer is
// not already one of connectorforge.go's wire types.
type (
	wirePRList struct {
		PRs []wirePR `json:"prs"`
	}
	wireReviewThreads struct {
		Threads []wireReviewThread `json:"threads"`
		Reviews []wireReview       `json:"reviews"`
	}
	wireReview struct {
		ID              string `json:"id"`
		Author          string `json:"author"`
		State           string `json:"state"`
		Body            string `json:"body"`
		Dismissed       bool   `json:"dismissed"`
		Minimized       bool   `json:"minimized"`
		MinimizedReason string `json:"minimizedReason"`
		CommitID        string `json:"commitId"`
		SubmittedAt     string `json:"submittedAt"`
		Bot             bool   `json:"bot"`
	}
	wireReviewThread struct {
		ID           string                        `json:"id"`
		Path         string                        `json:"path"`
		Line         int                           `json:"line"`
		OriginalLine int                           `json:"originalLine"`
		DiffHunk     string                        `json:"diffHunk"`
		Outdated     *bool                         `json:"outdated"`
		CommitID     string                        `json:"commitId"`
		Resolved     bool                          `json:"resolved"`
		Comments     []connectorwire.ReviewComment `json:"comments"`
	}
	wireBehind struct {
		BehindBy int `json:"behindBy"`
	}
	wireFiles struct {
		Files *[]string `json:"files"`
	}
	wireRunLink struct {
		URL string `json:"url"`
	}
	wireProbe struct {
		Repo string `json:"repo"`
	}
	wireServerVersion struct {
		Version string `json:"version"`
		Major   int    `json:"major"`
	}
	wireSecurityAlerts struct {
		Alerts []wireSecurityAlert `json:"alerts"`
	}
	wireSecurityAlert struct {
		ID         string               `json:"id"`
		Kind       string               `json:"kind"`
		Severity   string               `json:"severity"`
		CreatedAt  string               `json:"createdAt"`
		URL        string               `json:"url"`
		Dependency *wireAlertDependency `json:"dependency"`
		Code       *wireAlertCode       `json:"code"`
	}
	wireAlertCode struct {
		RuleID  string `json:"ruleId"`
		Tool    string `json:"tool"`
		Path    string `json:"path"`
		Line    int    `json:"line"`
		Message string `json:"message"`
	}
	wireAlertDependency struct {
		Ecosystem       string          `json:"ecosystem"`
		Package         string          `json:"package"`
		ManifestPath    string          `json:"manifestPath"`
		VulnerableRange string          `json:"vulnerableRange"`
		PatchedVersion  string          `json:"patchedVersion"`
		AdvisoryID      string          `json:"advisoryId"`
		WeaknessIDs     []string        `json:"weaknessIds"`
		FixPR           *wireAlertFixPR `json:"fixPR"`
	}
	wireAlertFixPR struct {
		Number string `json:"number"`
		Checks string `json:"checks"`
	}
	tokenGrantParams struct {
		Target      Target `json:"target"`
		TokenPrefix string `json:"tokenPrefix"`
	}
)

// forgeChecks is the forge axis's whole registry: every call of p, and of the
// reads p.rd, runs through it. The bodies read p and p.rd when they run, so
// the web host and path composePR pins after construction reach them.
func forgeChecks(p *pushOnly) connectorcall.Checks {
	t := p.rd
	return connectorcall.Checks{
		connectorprotocol.CheckDecode:      connectorcall.Decode,
		connectorprotocol.CheckPrShape:     t.prShapeBody,
		connectorprotocol.CheckPrAnswer:    connectorcall.Typed(t.prAnswerBody),
		connectorprotocol.CheckReviewShape: connectorcall.Typed(func(_ any, r *wireReviewThreads) error { return checkReviewShape(*r) }),
		connectorprotocol.CheckRollupState: connectorcall.Typed(func(_ any, ro *wireRollup) error {
			if ro.CIRun != nil {
				link := t.ownRunLink(*ro.CIRun)
				ro.CIRun = &link
			}
			return checkRollupState(*ro)
		}),
		connectorprotocol.CheckRunLink: connectorcall.Typed(func(_ any, r *wireRunLink) error {
			r.URL = t.ownRunLink(r.URL)
			return nil
		}),
		connectorprotocol.CheckBehindCount: connectorcall.Typed(func(_ any, r *wireBehind) error {
			if r.BehindBy < 0 {
				return fmt.Errorf("%w: behindBy %d is negative", ErrAnswer, r.BehindBy)
			}
			return nil
		}),
		connectorprotocol.CheckPrFiles: connectorcall.Typed(checkPRFiles),
		connectorprotocol.CheckProbeRepo: connectorcall.Typed(func(_ any, r *wireProbe) error {
			if r.Repo == "" {
				return fmt.Errorf("%w: probe named no repository", ErrAnswer)
			}
			return nil
		}),
		connectorprotocol.CheckServerVersion: connectorcall.Typed(func(_ any, v *wireServerVersion) error { return checkServerVersion(*v) }),
		connectorprotocol.CheckSecurityAlerts: connectorcall.Typed(func(p securityAlertsParams, r *wireSecurityAlerts) error {
			return t.checkSecurityAlerts(p.Kind, *r)
		}),
		connectorprotocol.CheckTokenGrant: connectorcall.Typed(func(_ tokenGrantParams, g *wireGrant) error {
			if err := checkGrant(*g); err != nil {
				return err
			}
			g.Reason = cleanReason(g.Reason)
			return nil
		}),
	}
}

// prShapeBody checks the PR forge.openPR answered or each PR forge.prsForBranch
// listed.
func (t *reads) prShapeBody(_, result any) error {
	switch r := result.(type) {
	case *wirePR:
		return t.checkPR(*r)
	case *wirePRList:
		for _, w := range r.PRs {
			if err := t.checkPR(w); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("connectorforge: prShape takes a PR or a PR list, got %T: %w", result, connectorcall.ErrCoreBug)
}

func (t *reads) prAnswerBody(p numberedParams, w *wirePR) error {
	if err := t.checkPR(*w); err != nil {
		return err
	}
	if w.Number != p.Number {
		return fmt.Errorf("%w: asked for PR %s, got %s", ErrAnswer, p.Number, w.Number)
	}
	return nil
}

func checkRollupState(ro wireRollup) error {
	switch forge.RollupState(ro.State) {
	case "", forge.StateSuccess, forge.StatePending, forge.StateExpected, forge.StateFailure, forge.StateError:
		return nil
	}
	return fmt.Errorf("%w: unknown rollup state %q", ErrAnswer, ro.State)
}

func checkPRFiles(p numberedParams, res *wireFiles) error {
	// The merge guard reads this list, so an absent, empty or malformed one must
	// not decode to "no guarded path touched": every PR changes at least a file.
	if res.Files == nil {
		return fmt.Errorf("%w: PR %s file list is missing", ErrAnswer, p.Number)
	}
	if len(*res.Files) == 0 {
		return fmt.Errorf("%w: PR %s file list has no entries", ErrAnswer, p.Number)
	}
	for _, f := range *res.Files {
		if !cleanRepoPath(f) {
			return fmt.Errorf("%w: PR %s file list entry %q is not a clean repository-relative path", ErrAnswer, p.Number, f)
		}
	}
	return nil
}

// checkReviewShape refuses the whole answer on a field the review text puts in
// a code span, a heading or a Thread id line, where a control character could
// forge structure, or on a timestamp the renderer cannot order.
func checkReviewShape(r wireReviewThreads) error {
	for i, th := range r.Threads {
		if !connectorwire.CleanText(th.ID) {
			return fmt.Errorf("%w: thread %d has an empty or control-character id", ErrAnswer, i)
		}
		if !connectorwire.CleanText(th.Path) {
			return fmt.Errorf("%w: thread %d has an empty or control-character path", ErrAnswer, i)
		}
		for j, c := range th.Comments {
			if err := c.Check(); err != nil {
				return fmt.Errorf("%w: thread %d comment %d %w", ErrAnswer, i, j, err)
			}
		}
	}
	for i, rv := range r.Reviews {
		if !connectorwire.CleanText(rv.ID) {
			return fmt.Errorf("%w: review %d has an empty or control-character id", ErrAnswer, i)
		}
		if !connectorwire.CleanText(rv.Author) {
			return fmt.Errorf("%w: review %d has an empty or control-character author", ErrAnswer, i)
		}
		if !connectorwire.CleanText(rv.State) {
			return fmt.Errorf("%w: review %d has an empty or control-character state", ErrAnswer, i)
		}
		// The protocol marks submittedAt optional, and the renderer tolerates empty.
		if rv.SubmittedAt != "" {
			if _, err := time.Parse(time.RFC3339, rv.SubmittedAt); err != nil {
				return fmt.Errorf("%w: review %d has an unparseable submittedAt %q", ErrAnswer, i, rv.SubmittedAt)
			}
		}
	}
	return nil
}
