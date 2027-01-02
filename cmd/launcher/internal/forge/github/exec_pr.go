package github

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/gitplumbing"
	"spindrift.dev/launcher/internal/gitexec"
)

func (e *execClient) OpenPRForBranch(branch string) (pr forge.PR, found bool, err error) {
	err = e.prRead("find a branch's open PR", func(pf forge.PRForge) error {
		var rerr error
		pr, found, rerr = pf.OpenPRForBranch(branch)
		return rerr
	})
	return pr, found, err
}

// BranchExists reports whether branch exists on the remote, independent of any
// PR. matching-refs prefix-matches, so the result is filtered to an exact
// "refs/heads/<branch>" match. An empty branch would query every ref under
// heads/, so it is rejected.
func (e *execClient) BranchExists(branch string) (bool, error) {
	if branch == "" {
		return false, fmt.Errorf("branch must not be empty")
	}
	return viaForge(e, "check a branch", func(cf forge.CodeForge, _ forge.Capabilities) (bool, error) { return cf.BranchExists(branch) })
}

// BranchProtected reports whether branch has protection, classic rule or
// repository ruleset. A 404 "Branch not protected" rules out a classic rule,
// so the ruleset count decides. A 403 (the documented fine-grained PAT lacks
// Administration: read) means the classic rule went unread, so only a ruleset
// count > 0 is definitive; zero is an error, never "unprotected".
func (e *execClient) BranchProtected(branch string) (bool, error) {
	if branch == "" {
		return false, fmt.Errorf("branch must not be empty")
	}
	return viaRead(e, connectorforge.ErrNoBranchProtection, "read branch protection", func(conn *connectorhost.Connector, target connectorforge.Target) (bool, error) {
		return connectorforge.BranchProtected(conn, target, branch)
	})
}

func (e *execClient) PRForBranch(branch string) (url string, found bool, err error) {
	err = e.prRead("find a branch's PR", func(pf forge.PRForge) error {
		var rerr error
		url, found, rerr = pf.PRForBranch(branch)
		return rerr
	})
	return url, found, err
}

func (e *execClient) PRState(url string) (forge.PRState, error) {
	return viaPR(e, "read a PR's state", func(pf forge.PRForge) (forge.PRState, error) { return pf.PRState(url) })
}

// MergeCommit returns the oid of the commit the merged PR at url landed as, ""
// when GitHub reports none (an unmerged PR).
func (e *execClient) MergeCommit(url string) (string, error) {
	return viaForge(e, "read a PR's merge commit", func(_ forge.CodeForge, caps forge.Capabilities) (string, error) { return mergeCommitFrom(caps, url) })
}

// CheckState returns the aggregate statusCheckRollup state of the PR's head
// commit, or StateNone when no checks are registered.
func (e *execClient) CheckState(url string) (forge.RollupState, error) {
	return viaPR(e, "read a PR's check state", func(pf forge.PRForge) (forge.RollupState, error) { return pf.CheckState(url) })
}

// CheckRun implements forge.CIRunReporter. The run URL is the first Actions run
// of the head commit still in flight, else the first one, so the link follows
// live work rather than a finished sibling workflow. Only runs under the PR's
// own host, owner and repo count. The forge view lacks the optional reporter
// when the Connector does not declare forge.ciRun.
func (e *execClient) CheckRun(url string) (state forge.RollupState, run string, err error) {
	err = e.forgeRead("read a PR's CI run", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.CIRunReporter == nil {
			return fmt.Errorf("%w: forge.ciRun", errNoCapability)
		}
		var rerr error
		state, run, rerr = caps.CIRunReporter.CheckRun(url)
		return rerr
	})
	return state, run, err
}

// RerunFailedCI implements forge.CIRerunner: it re-runs the failed CI jobs of
// the PR's head commit. The forge view lacks the optional re-runner when the
// Connector does not declare forge.ciRerun.
func (e *execClient) RerunFailedCI(url string) error {
	return e.forgeWrite("re-run a PR's failed CI", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.CIRerunner == nil {
			return fmt.Errorf("%w: forge.ciRerun", errNoCapability)
		}
		return caps.CIRerunner.RerunFailedCI(url)
	})
}

// ReplyToThread implements forge.ThreadReplier: it posts body into one of the
// PR's review threads through the Connector. The forge view lacks the optional
// replier when the Connector does not declare forge.threadReply.
func (e *execClient) ReplyToThread(url, thread, body string) error {
	return e.forgeWrite("reply in a PR review thread", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.ThreadReplier == nil {
			return fmt.Errorf("%w: forge.threadReply", errNoCapability)
		}
		return caps.ThreadReplier.ReplyToThread(url, thread, body)
	})
}

// NeverStartedChecks implements forge.CIRerunner: it names the failing checks
// the Connector flagged as cancelled before any step ran. The read is only
// actionable where a re-run is served, so it needs the same forge.ciRerun
// capability.
func (e *execClient) NeverStartedChecks(url string) (names []string, err error) {
	err = e.forgeRead("read a PR's never-started checks", func(_ forge.CodeForge, caps forge.Capabilities) (rerr error) {
		if caps.CIRerunner == nil {
			return fmt.Errorf("%w: forge.ciRerun", errNoCapability)
		}
		names, rerr = caps.CIRerunner.NeverStartedChecks(url)
		return rerr
	})
	return names, err
}

// HeadCommitSHA returns the PR's current head commit SHA.
func (e *execClient) HeadCommitSHA(url string) (string, error) {
	return viaPR(e, "read a PR's head commit", func(pf forge.PRForge) (string, error) { return pf.HeadCommitSHA(url) })
}

// Mergeable returns the PR's content-mergeability state: the Connector's
// mergeable/rebaseable fold (CONFLICTING if GitHub won't rebase-merge it), not
// the statusCheckRollup that CheckState queries, so Merge can tell a genuine
// conflict (CONFLICTING) apart from a PR merely blocked by pending or failing
// checks (MERGEABLE).
func (e *execClient) Mergeable(url string) (forge.MergeableState, error) {
	return viaPR(e, "read a PR's mergeability", func(pf forge.PRForge) (forge.MergeableState, error) { return pf.Mergeable(url) })
}

// NeedsUpdate reports whether the PR's base branch has commits its head branch
// lacks, via the REST compare API's behind_by. GraphQL mergeStateStatus BEHIND
// will not do: it only reports BEHIND when branch protection requires branches
// to be up to date, which this project's PAT cannot even read (issue #936).
// A fork-sourced head 404s here; the caller logs and swallows that error.
func (e *execClient) NeedsUpdate(prURL string) (bool, error) {
	return viaPR(e, "read how far a PR is behind", func(pf forge.PRForge) (bool, error) { return pf.NeedsUpdate(prURL) })
}

// ListPRFiles returns every path changed by the PR, added, modified, and
// deleted alike, a deleted file under its old path. The REST pulls/files
// endpoint works under a fine-grained PAT scoped to Pull requests RW; the
// check-runs endpoint does not.
func (e *execClient) ListPRFiles(url string) ([]string, error) {
	return viaPR(e, "list a PR's files", func(pf forge.PRForge) ([]string, error) { return pf.ListPRFiles(url) })
}

// Merge merges the PR, then deletes its head branch as gh's --delete-branch
// does. The delete is best effort: the PR has landed by then, and failing the
// merge would turn it into a failed settle. A head already gone (a repository
// that deletes merged heads itself) is done, not a fault, so it stays out of
// the Connector log; any other failure is recorded there and warned.
func (e *execClient) Merge(url string) error {
	if err := e.requireRouteAndMergeMethod(); err != nil {
		return err
	}
	err := e.forgeWrite("merge a PR", func(cf forge.CodeForge, caps forge.Capabilities) error {
		// A push-only Connector composes without a PR forge; its Merge must
		// not be reachable.
		if caps.PRForge == nil {
			return fmt.Errorf("%w: forge.prs", errNoCapability)
		}
		return cf.Merge(url)
	})
	if err != nil {
		return err
	}
	err = e.forgeWrite("delete a merged PR's head branch", func(cf forge.CodeForge, caps forge.Capabilities) error {
		head, crossRepo, herr := connectorforge.HeadOf(cf, url)
		if herr != nil {
			return herr
		}
		// `gh pr merge --delete-branch` leaves a cross-repository PR's head
		// alone; deleting by name here would hit a same-named base-repo
		// branch instead.
		if crossRepo {
			return nil
		}
		if caps.BranchDeleter == nil {
			return fmt.Errorf("%w: forge.branches", errNoCapability)
		}
		if derr := caps.BranchDeleter.DeleteBranch(head, e.baseBranch); connectorhost.ErrorClass(derr) != connectorhost.NotFound {
			return derr
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "merged %s but did not delete its head branch: %v\n", url, err)
	}
	return nil
}

// CanAutoMerge reports whether the repo allows GitHub's native auto-merge.
func (e *execClient) CanAutoMerge() (bool, error) {
	return viaRead(e, connectorforge.ErrNoAutoMerge, "read the auto-merge setting", func(conn *connectorhost.Connector, target connectorforge.Target) (bool, error) {
		return connectorforge.AutoMergeAllowed(conn, target)
	})
}

// EnqueueAutoMerge enqueues GitHub's native auto-merge for the PR, which merges
// once every branch-protection requirement is met.
func (e *execClient) EnqueueAutoMerge(prURL string) error {
	if err := e.requireRouteAndMergeMethod(); err != nil {
		return err
	}
	return e.prWrite("enqueue auto-merge", func(pf forge.PRForge) error { return pf.EnqueueAutoMerge(prURL) })
}

// MarkReady flips the PR out of draft. The caller may call this
// unconditionally on every green PR.
func (e *execClient) MarkReady(prURL string) error {
	return e.prWrite("mark a PR ready", func(pf forge.PRForge) error { return pf.MarkReady(prURL) })
}

// CommentPR posts a comment on the PR itself.
func (e *execClient) CommentPR(prURL, body string) error {
	return e.prWrite("comment on a PR", func(pf forge.PRForge) error { return pf.CommentPR(prURL, body) })
}

// MarkDraft flips the PR back to draft. Idempotent the same way MarkReady is.
func (e *execClient) MarkDraft(prURL string) error {
	return e.prWrite("mark a PR draft", func(pf forge.PRForge) error { return pf.MarkDraft(prURL) })
}

// Probe checks that the credential is accepted and the configured repository is
// reachable, returning the resolved repo slug. It returns ErrAuthFailure,
// ErrRepoNotFound, or ErrRateLimit. ErrRateLimit is mutually exclusive with
// the other two, so a caller checking those first does not misreport a
// throttled operator's real cause.
func (e *execClient) Probe() (string, error) {
	slug, err := viaRead(e, connectorforge.ErrNoProbe, "resolve the repository", func(conn *connectorhost.Connector, target connectorforge.Target) (string, error) {
		return connectorforge.Probe(conn, target)
	})
	if err != nil {
		return "", classifyProbeErr(err, e.repo)
	}
	return slug, nil
}

// ListLabels returns the names of all labels defined in the repository, read
// through the routed Connector row.
func (e *execClient) ListLabels() ([]string, error) {
	return viaTracker(e, connectortracker.CapLabels, "list labels", func(tr forge.IssueTracker) ([]string, error) { return tr.ListLabels() })
}

// CreateLabel creates a label in the repository. color is hex without the
// leading #.
func (e *execClient) CreateLabel(name, description, color string) error {
	return e.trackerOp(connectortracker.CapLabels, "create a label", func(tr forge.IssueTracker) error {
		return tr.CreateLabel(name, description, color)
	})
}

// Rebase syncs the PR's head branch onto its base and force-pushes. With sync
// method "merge" (WithSyncMethod) it merges the base in instead. Returns
// ErrMergeConflict only when the sync stops on unmerged paths; any other sync
// failure is returned wrapping git's own output. A force-push that fails with a
// transport or server fault, or that overruns the push's bound, wraps
// ErrTransientPushFailure. The head comes from a guest Connector, so an
// unpinned Rebase is refused; RebasePRHead is the way in.
func (e *execClient) Rebase(prURL string) error {
	return e.forgeWrite("rebase a PR", func(cf forge.CodeForge, _ forge.Capabilities) error {
		return cf.Rebase(prURL)
	})
}

// RebasePRHead is forge.PRHeadRebaser. The PR's head is read from a guest
// Connector core does not trust, so the composed forge refuses a head other
// than the one the caller expects.
func (e *execClient) RebasePRHead(prURL, head string) error {
	return e.forgeWrite("rebase a PR", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.PRHeadRebaser == nil {
			return fmt.Errorf("%w: forge.prs", errNoCapability)
		}
		return caps.PRHeadRebaser.RebasePRHead(prURL, head)
	})
}

// syncBranch is Rebase's git half: clone with clone, sync head onto
// origin/<base> the way e.syncMethod says, and force-push through push (whose
// zero Credential leaves the push to the clone's own persisted helper).
func (e *execClient) syncBranch(head, base string, clone func(dir string) error, push gitexec.Remote) error {
	dir, err := os.MkdirTemp("", "spindrift-rebase-*")
	if err != nil {
		return fmt.Errorf("mkdtemp: %w", err)
	}
	defer os.RemoveAll(dir)

	if err := clone(dir); err != nil {
		return err
	}

	gitIn := func(args ...string) *exec.Cmd {
		return exec.Command("git", gitexec.GuardedArgs(dir, args...)...)
	}

	if err := e.setCommitIdentity(gitIn); err != nil {
		return err
	}
	if out, err := runRedacted(gitIn("checkout", head)); err != nil {
		return fmt.Errorf("git checkout %s: %w: %s", head, err, out)
	}
	syncVerb := "rebase"
	if e.syncMethod == "merge" {
		syncVerb = "merge"
	}
	if syncOut, err := runRedacted(gitIn(syncVerb, "origin/"+base)); err != nil {
		// Unmerged index entries cover content, modify/delete and rename
		// conflicts alike, which matching git's output text misses.
		conflict := hasUnmergedPaths(gitIn)
		_ = gitIn(syncVerb, "--abort").Run()
		if conflict {
			return forge.ErrMergeConflict
		}
		return fmt.Errorf("git %s origin/%s: %w: %s", syncVerb, base, err, syncOut)
	}
	return gitplumbing.ForcePush(push, dir)
}

// runRedacted runs cmd and returns its trimmed, credential-redacted stdout+stderr.
func runRedacted(cmd *exec.Cmd) (string, error) {
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return gitexec.RedactURLCredentials(strings.TrimSpace(buf.String())), err
}

// setCommitIdentity pins the configured committer name and email on the clone
// gitIn runs in, skipping whichever is empty.
func (e *execClient) setCommitIdentity(gitIn func(args ...string) *exec.Cmd) error {
	for _, kv := range [][2]string{{"user.name", e.userName}, {"user.email", e.userEmail}} {
		if kv[1] == "" {
			continue
		}
		if err := gitIn("config", kv[0], kv[1]).Run(); err != nil {
			return fmt.Errorf("git config %s: %w", kv[0], err)
		}
	}
	return nil
}

// hasUnmergedPaths reports whether the clone gitIn runs in has unmerged index
// entries, i.e. a sync stopped on a genuine conflict. A failing ls-files reads
// as no conflict, which fails safe: Rebase returns a plain error, so no
// ResolveConflict Box is dispatched.
func hasUnmergedPaths(gitIn func(args ...string) *exec.Cmd) bool {
	out, err := gitIn("ls-files", "-u").Output()
	return err == nil && len(bytes.TrimSpace(out)) > 0
}

// SeedMirror makes dir a bare mirror of every branch of the target repo, HEAD
// at the base, so the credential-less Box clones dir instead of the forge.
func (e *execClient) SeedMirror(dir string) error {
	return e.forgeGit("seed the mirror", func(_ forge.CodeForge, _ forge.Capabilities, g *coreGit) error {
		return g.seedMirror(dir)
	})
}

// PushBranch creates branch on the target repo from localRef in the git repo
// at srcDir (issue #4071, ADR 0057); refuses if branch already exists, or is
// base (issue #4104).
func (e *execClient) PushBranch(srcDir, localRef, branch, base string) error {
	return e.forgeWrite("push a branch", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.BranchPusher == nil {
			return fmt.Errorf("%w: forge.draftPRs", errNoCapability)
		}
		return caps.BranchPusher.PushBranch(srcDir, localRef, branch, base)
	})
}

// DeleteBranch deletes branch from the target repo (issue #4112).
func (e *execClient) DeleteBranch(branch, base string) error {
	if err := forge.ValidateBranchDelete("github", branch, base); err != nil {
		return err
	}
	return e.forgeWrite("delete a branch", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.BranchDeleter == nil {
			return fmt.Errorf("%w: forge.branches", errNoCapability)
		}
		return caps.BranchDeleter.DeleteBranch(branch, base)
	})
}

// CreateDraftPR opens a draft PR from head onto base. head and base are
// branch names in e.repo, never a fork's owner:branch form.
func (e *execClient) CreateDraftPR(title, body, base, head string) (url string, created bool, err error) {
	err = e.forgeWrite("open a draft PR", func(_ forge.CodeForge, caps forge.Capabilities) error {
		if caps.DraftPRCreator == nil {
			return fmt.Errorf("%w: forge.draftPRs", errNoCapability)
		}
		var cerr error
		url, created, cerr = caps.DraftPRCreator.CreateDraftPR(title, body, base, head)
		return cerr
	})
	return url, created, err
}

var _ forge.BranchProtectionForge = (*execClient)(nil)
var _ forge.BranchPusher = (*execClient)(nil)
var _ forge.MirrorSeeder = (*execClient)(nil)
var _ forge.BranchDeleter = (*execClient)(nil)
var _ forge.DraftPRCreator = (*execClient)(nil)
var _ forge.CIRunReporter = (*execClient)(nil)
var _ forge.CIRerunner = (*execClient)(nil)
var _ forge.ThreadReplier = (*execClient)(nil)
var _ forge.PRReviewReader = (*execClient)(nil)
var _ forge.MergeCommitReader = (*execClient)(nil)
var _ forge.SecurityAlertReader = (*execClient)(nil)

// PRReview implements forge.PRReviewReader; the forge view lacks the optional
// reader when the Connector does not declare forge.reviewThreads.
func (e *execClient) PRReview(url string) (forge.PRReview, error) {
	return viaForge(e, "read PR review", func(_ forge.CodeForge, caps forge.Capabilities) (forge.PRReview, error) {
		if caps.PRReviewReader == nil {
			return forge.PRReview{}, fmt.Errorf("%w: forge.reviewThreads", errNoCapability)
		}
		return caps.PRReviewReader.PRReview(url)
	})
}

// SecurityAlerts implements forge.SecurityAlertReader; the forge view lacks the
// optional reader when the Connector does not declare forge.securityAlerts.
func (e *execClient) SecurityAlerts(kind string) ([]forge.SecurityAlert, error) {
	return viaForge(e, "read security alerts", func(_ forge.CodeForge, caps forge.Capabilities) ([]forge.SecurityAlert, error) {
		if caps.SecurityAlertReader == nil {
			return nil, fmt.Errorf("%w: forge.securityAlerts", errNoCapability)
		}
		return caps.SecurityAlertReader.SecurityAlerts(kind)
	})
}
