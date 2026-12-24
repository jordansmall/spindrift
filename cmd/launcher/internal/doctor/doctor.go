// Package doctor implements the forge/label validation shared by the
// `spindrift doctor` subcommand and Quickstart's finish line (ADR 0027).
// Quickstart runs before the CLI exists, so it cannot shell out to the
// subcommand and calls this package directly instead.
package doctor

import (
	"bufio"
	"errors"
	"fmt"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
)

// ErrConnectivity classifies a Run failure as an auth-or-connectivity problem
// reaching the issue tracker or code forge (exit 3, issue #2569). Every builtin
// probe and label call wraps it with %w whatever the underlying cause, so a
// caller classifies by errors.Is instead of matching message text.
var ErrConnectivity = errors.New("issue tracker or code forge connectivity failure")

// ErrRequiredLabelsMissing classifies a Run failure as required checks failed or
// declined (exit 4, issue #2569): required labels are missing and were not
// created.
var ErrRequiredLabelsMissing = errors.New("required label(s) missing or declined")

// errRequiredLabelsMissing is shared by the non-interactive and interactive-decline
// paths below so their identical message cannot drift apart.
func errRequiredLabelsMissing(requiredMissing []string) error {
	return fmt.Errorf("%w: %s missing — create them in the repository", ErrRequiredLabelsMissing, strings.Join(requiredMissing, ", "))
}

// labelMissingMsg is the message body shared by checkLabelSet's real "label
// %q missing" row and the quiet recap's hand-drawn copy of it, so the two
// cannot drift apart (issue #3777).
func labelMissingMsg(label string) string {
	return fmt.Sprintf("label %q missing", label)
}

// LabelMeta holds the default color and description for a triage label.
type LabelMeta struct {
	Description string
	Color       string // hex without leading #
}

// LabelMetaFor resolves a fixed-name label's metadata: TriageLabelMeta first,
// then ReviewFindingLabelMeta, the one generated row kept out of that map. It is
// the single lookup for the host's ensure-create and doctor's interactive create.
func LabelMetaFor(name string) (LabelMeta, bool) {
	if meta, ok := TriageLabelMeta[name]; ok {
		return meta, true
	}
	meta, ok := ReviewFindingLabelMeta[name]
	return meta, ok
}

// ResearchLabelNames returns the research-tier label names for the default
// verdict vocabulary: the dispatch trio, recommend/reject/unclear, and
// "agent-research-finding" (ADR 0022, ADR 0041).
func ResearchLabelNames() []string {
	return ResearchLabelNamesFor(forge.VerdictLabels{})
}

// ResearchLabelNamesFor is ResearchLabelNames for the operator's configured
// RESEARCH_VERDICTS set; an empty set means the compiled defaults. All but
// "agent-research-finding" (ADR 0041) come from forge rather than local
// literals; that one has no forge declaration to source it from.
func ResearchLabelNamesFor(vl forge.VerdictLabels) []string {
	if vl.Empty() {
		vl = forge.ResearchVerdictLabels()
	}
	dl := forge.ResearchDispatchLabels()
	names := []string{dl.Dispatchable, dl.InProgress, dl.Failed}
	for _, e := range vl.Entries() {
		names = append(names, e.Label)
	}
	names = append(names, "agent-research-finding")
	return names
}

// PriorityLabelNames returns the three fixed priority-tier label names (ADR 0040).
func PriorityLabelNames() []string {
	return forge.PriorityLabelNames()
}

// AmbiguousLabelNames returns the single fixed ambiguous-spec-tier label name
// (issue #2275). The literal mirrors forge.DispatchLabels.Ambiguous, which
// has no accessor.
func AmbiguousLabelNames() []string {
	return []string{"agent-ambiguous-spec"}
}

// LedgerLabelNames returns the ledger-keyed kinds' label names, advisory
// unless a kind's doctor flag promotes them. Those kinds' claims live in the
// Ledger, not on lifecycle labels, so these are their only doctor-visible
// labels: each ledger-keyed row's finding label (ADR 0056) and patch label
// (ADR 0057), then every Chore catalog finding label (ADR 0062), whose closing
// PR merges by hand. A new row adds its label here with no list to edit.
func LedgerLabelNames() []string { return ledgerLabelNamesFor(dispatchkind.All) }

// ledgerLabelNamesFor adds the Chore catalog's finding labels only for a row
// whose units are Chores, so another ledger kind's labels stay its own.
func ledgerLabelNamesFor(kinds []*dispatchkind.Descriptor) []string {
	var names []string
	add := func(l string) {
		if l != "" && !slices.Contains(names, l) {
			names = append(names, l)
		}
	}
	for _, d := range kinds {
		if !d.Keying.LedgerKeyed() {
			continue
		}
		add(d.FindingLabel)
		add(d.PatchLabel)
		if d.Enablement.UnitsFromChores() {
			for _, r := range chore.Rows() {
				add(r.FindingLabel)
			}
		}
	}
	return names
}

// ledgerTiers is one advisory tier per ledger-keyed row, so a missing label is
// reported under its own kind's name and ADR (ADR 0083). The names come from
// the row axes, so nix/checks/dispatch-labels.nix covers them through the
// kind-row surface, not a literal here.
func ledgerTiers(kinds []*dispatchkind.Descriptor) []labelTier {
	var tiers []labelTier
	for _, d := range kinds {
		if !d.Keying.LedgerKeyed() {
			continue
		}
		tiers = append(tiers, labelTier{
			noun:  d.Name,
			ref:   adrRef(d.DoctorAdr),
			names: func(Config) []string { return ledgerLabelNamesFor([]*dispatchkind.Descriptor{d}) },
		})
	}
	return tiers
}

// FlakeLabelNames returns the single fixed flake-finding label name, advisory:
// settle files a CI flake finding under it, and it never carries a dispatch
// label.
func FlakeLabelNames() []string {
	return []string{"agent-flake-finding"}
}

// RecoverLabelNames returns the two fixed recover labels, advisory:
// agent-recover is picked up by queue-mode recover (the daemon's recover kind,
// the Demand verb, and bare `spindrift recover`), and agent-recover-trigger
// fires agent-recover.yml. Each is cleared on claim.
func RecoverLabelNames() []string {
	return []string{"agent-recover", "agent-recover-trigger"}
}

// labelTier is one optional label family; each name is advisory unless
// Config.RequiredLabels names it. The work tier is always Required, and
// its names come from Config, so it stays outside this table.
type labelTier struct {
	noun  string
	ref   string // ADR citation after the noun in report lines; may be empty
	names func(Config) []string
}

// tierResult carries its tier alongside the missing names so consumers never
// index a parallel slice against advisoryTiers.
type tierResult struct {
	tier    labelTier
	missing []string
}

// advisoryTiers is the single place a tier's report metadata — noun, ref,
// names, and print order — lives. A new tier still needs a row in
// lib/labels.nix. nix/checks/dispatch-labels.nix only sees names written as a
// `return []string{"..."}` literal here, and a non-literal item inside such a
// span fails that check closed. Every such span in this file is scanned,
// comments included, so prose quoting the marker must keep the quote after
// its brace. Names sourced outside any such span (as priority's come from
// forge) escape that extraction silently.
var advisoryTiers = slices.Concat(
	[]labelTier{
		{noun: "research", ref: "(ADR 0022 / ADR 0041)", names: func(c Config) []string { return ResearchLabelNamesFor(c.ResearchVerdicts) }},
		{noun: "priority", ref: "(ADR 0040)", names: func(Config) []string { return PriorityLabelNames() }},
		{noun: "ambiguous-spec", ref: "", names: func(Config) []string { return AmbiguousLabelNames() }},
	},
	ledgerTiers(dispatchkind.All),
	[]labelTier{
		{noun: "flake", ref: "", names: func(Config) []string { return FlakeLabelNames() }},
		{noun: "recover", ref: "", names: func(Config) []string { return RecoverLabelNames() }},
	},
)

// AdvisoryLabelNames returns every advisory-tier label name in advisoryTiers
// order. The zero Config it passes means the default research verdict set.
func AdvisoryLabelNames() []string {
	var names []string
	for _, t := range advisoryTiers {
		names = append(names, t.names(Config{})...)
	}
	return names
}

// refSuffix keeps an empty ref from leaving a double space in a report line.
func refSuffix(ref string) string {
	if ref == "" {
		return ""
	}
	return " " + ref
}

func allLabelsPresentMessage() string {
	nouns := []string{"triage"}
	for _, t := range advisoryTiers {
		nouns = append(nouns, t.noun)
	}
	last := len(nouns) - 1
	return "all " + strings.Join(nouns[:last], ", ") + ", and " + nouns[last] + " labels present"
}

// Config is the minimal slice of launcher config Run needs.
type Config struct {
	IssueTracker string

	// NoLabelRegistry marks a tracker that can neither list nor create a label
	// ahead of time (local, jira): a label is only seen once applied. Run skips
	// the whole label section rather than require labels it could never see.
	// Inverted so the zero value keeps the label check for every other caller.
	NoLabelRegistry bool

	// NoRepoSlugScope marks a tracker scoped by its own knob rather than
	// REPO_SLUG (jira): a redirecting probe gets SlugHint's remedy, not a
	// rename remedy. Inverted so the zero value keeps the rename remedy.
	NoRepoSlugScope bool

	// RequiredLabels are label names, beyond the four work-tier labels, whose
	// absence fails the run even if an advisory tier lists them. The daemon
	// preflight names every label of each kind it runs; a plain doctor names only
	// the work kind's, so CI stays green on deployments not using the rest.
	RequiredLabels []string

	// ResearchVerdicts is the configured RESEARCH_VERDICTS vocabulary whose
	// labels the research tier checks; the zero value means the compiled
	// defaults (RESEARCH_VERDICTS unset).
	ResearchVerdicts forge.VerdictLabels

	// TokenHint and SlugHint name the knobs Run's auth-failure and
	// repo-not-found remedies point at. The caller resolves them from the
	// issue tracker's backend row: TokenHint is its TokenEnvVar (empty for a
	// backend with no credential, which drops the auth remedy's "check ..."
	// clause), SlugHint its DoctorSlugHint (empty means the github-shaped
	// default, --repo-slug / forge.repoSlug).
	TokenHint string
	SlugHint  string

	Label           string
	InProgressLabel string
	FailedLabel     string
	CompleteLabel   string

	// Runtime is the configured container runtime (podman|docker|rancher|bwrap),
	// reported as advisory and never fatal: Quickstart's own prompt lets an
	// operator deliberately scaffold with an uninstalled runtime, so doctor must
	// not turn that accepted state into a hard failure.
	Runtime string

	// RuntimeProbe is the active runner family's runtime prerequisite Probe,
	// reported on the Runtime advisory line. Nil defaults to
	// runner.RuntimePrerequisite(Runtime).Probe, for callers (Quickstart) that
	// have no runner family.
	RuntimeProbe func() (any, error)

	// RuntimeRequired makes the Runtime row Required: a failing probe renders
	// as a failing check row with the runtime prerequisite's remedy, not the
	// advisory "does not fail this check" line. Run's own return is unchanged;
	// the caller joins RuntimeCheck(c)'s failure into its config error.
	RuntimeRequired bool

	// MergePolicy is the configured post-green merge policy (immediate|auto|manual,
	// MERGE_MODE). The branch-protection row is Required under immediate/auto,
	// which have no human merge gate, and Advisory under manual.
	MergePolicy string

	// BaseBranch is the branch the branch-protection row queries (BASE_BRANCH,
	// default "main").
	BaseBranch string

	// RepoSlug is the configured Target repo (REPO_SLUG). Empty skips the
	// repo-name row.
	RepoSlug string
}

// Run probes the issue tracker and code forge, then checks every work-tier and
// advisory-tier label, offering to create missing ones when interactive. Of
// the labels, only missing work-tier ones and c.RequiredLabels fail the run;
// extraChecks never do. stdin is the caller's scanner, so Quickstart can hand
// one over mid-flow without losing already-buffered input.
func Run(it forge.IssueTracker, cf forge.CodeForge, c Config, rep *Reporter, stdin *bufio.Scanner, interactive bool, extraChecks []Check) (err error) {
	slugHint := c.SlugHint
	if slugHint == "" {
		slugHint = "--repo-slug / forge.repoSlug"
	}

	// it and cf are stable for this whole call, so BranchProtectionCheck and the
	// recoverable-issues probe share one resolution instead of each asserting the
	// optional interfaces themselves (issue #2946).
	caps := forge.ResolveCapabilities(cf, it, backend.Descriptor{}, backend.Descriptor{})

	// These rows fail fast. Each Probe returns the repo slug so SuccessMsg can
	// name it.
	var forgeRepo string // the code-forge probe's answer, read by the repo-name row
	connectivityChecks := []Check{
		{
			Name: "issue-tracker",
			Tier: Required,
			Probe: func() (any, error) {
				repo, err := it.Probe()
				if err != nil {
					// A capability the backend lacks is not a connectivity failure; the
					// ErrConnectivity prefix would bury the reason Results prints.
					if errors.Is(err, backendkit.ErrUnsupported) {
						return nil, err
					}
					if errors.Is(err, forge.ErrAuthFailure) {
						if c.TokenHint == "" {
							return nil, fmt.Errorf("%w: %w", ErrConnectivity, err)
						}
						return nil, fmt.Errorf("%w: check %s is set and valid: %w", ErrConnectivity, c.TokenHint, err)
					}
					// Before not-found: a Connector tracker's Probe wraps every call
					// error, rate-limited included, in ErrRepoNotFound.
					if errors.Is(err, forge.ErrRateLimit) {
						return nil, fmt.Errorf("%w: wait for the quota window to reset, then retry: %w", ErrConnectivity, err)
					}
					// Before not-found, which it also wraps: a redirect on a
					// slug-scoped tracker most likely means a rename. A wrong host
					// redirects too, so a backend's own hint stays as a fallback.
					if errors.Is(err, forge.ErrRepoMoved) && !c.NoRepoSlugScope {
						msg := "the repository answered a redirect, so it was likely renamed or transferred: update " + repoSlugKnobs + " to its new name"
						if c.SlugHint != "" {
							msg += ", or check " + c.SlugHint + " is correct if only the host moved"
						}
						return nil, fmt.Errorf("%w: %s: %w", ErrConnectivity, msg, err)
					}
					if errors.Is(err, forge.ErrRepoNotFound) {
						return nil, fmt.Errorf("%w: check %s is correct: %w", ErrConnectivity, slugHint, err)
					}
					return nil, fmt.Errorf("%w: forge connectivity check failed: %w", ErrConnectivity, err)
				}
				return repo, nil
			},
			SuccessMsg: func(output any) string {
				return fmt.Sprintf("issue tracker confirmed — %s is reachable", output.(string))
			},
		},
		{
			Name: "code-forge",
			Tier: Required,
			Probe: func() (any, error) {
				repo, err := cf.Probe()
				if err != nil {
					if errors.Is(err, backendkit.ErrUnsupported) {
						return nil, err
					}
					return nil, fmt.Errorf("%w: code forge connectivity check failed: %w", ErrConnectivity, err)
				}
				forgeRepo = repo
				return repo, nil
			},
			SuccessMsg: func(output any) string {
				return fmt.Sprintf("code forge confirmed — %s is reachable", output.(string))
			},
		},
	}

	// Unlike connectivityChecks above, a Required failure here must not block the
	// rest of Run (issue #2798): an unprotected base branch is a one-time repo
	// setup gap the operator fixes from the same run that surfaces it, not a sign
	// every later live call is moot the way an unreachable forge is.
	repoStateChecks := []Check{
		BranchProtectionCheck(caps, c.MergePolicy, c.BaseBranch),
		{
			Name: "recoverable-issues",
			Tier: Required,
			Probe: func() (any, error) {
				// Query only when Recoverable resolves to a real label: a
				// tracker that leaves it unmapped lists no issue, so the
				// round-trip is wasted.
				recoverableCount := 0
				if caps.LabeledTracker == nil || caps.LabeledTracker.StateLabels().Label(forge.Recoverable) != "" {
					recoverable, err := it.ListIssues(forge.Recoverable)
					if err != nil {
						return nil, fmt.Errorf("%w: recoverable issue check failed: %w", ErrConnectivity, err)
					}
					recoverableCount = len(recoverable)
				}
				return recoverableCount, nil
			},
			SuccessMsg: func(output any) string {
				return fmt.Sprintf("%d recoverable issue(s) — run `spindrift recover <issue>` to land each", output.(int))
			},
		},
	}

	repoStateChecks = append(repoStateChecks, IssueTypeChecks(caps)...)
	repoStateChecks = append(repoStateChecks, StatusMappingChecks(caps)...)

	results := RunChecksFailFast(connectivityChecks)
	if cerr := FirstRequiredError(results); cerr != nil {
		// The failing result is always last. Its MISSING row is not written: the
		// caller prints the returned error, so it would double-report. WithRemedy
		// carries any Remedy on that error.
		rep.Results(results[:len(results)-1])
		return WithRemedy(results[len(results)-1])
	}
	rep.Results(results)

	// Only a PR forge's Probe answers a canonical slug. Push-only forges don't:
	// the git and local forges return a remote URL or path, and the Connector
	// push-only forge echoes the configured slug back, so the row would
	// false-warn or never fire.
	if forgeRepo != "" && c.RepoSlug != "" && caps.PRForge != nil {
		repoStateChecks = append(repoStateChecks, RepoNameCheck(forgeRepo, c.RepoSlug))
	}

	// A blocking repository-state failure is reported inline, unlike the failing
	// connectivity row above: the report continues past it, so suppressing the
	// MISSING line would leave an orphan remedy line under no row at all.
	repoStateResults := RunChecks(repoStateChecks)
	rep.Results(repoStateResults)
	deferredRepoStateErr := FirstRequiredError(repoStateResults)
	defer func() {
		// This error wins the return value, so a later error from the label
		// section below would otherwise be overwritten and reach no stream at
		// all. Report it first.
		if deferredRepoStateErr != nil {
			if err != nil {
				rep.Finding(Required, "%v", err)
			}
			err = deferredRepoStateErr
		}
	}()

	// extraChecks are informational: a failing row at either tier never makes Run
	// return an error.
	rep.Results(RunChecks(extraChecks))

	// Runtime row: advisory and never fatal unless RuntimeRequired. Rationale on
	// Config.Runtime.
	if c.Runtime == "" {
		rep.Finding(Advisory, "RUNTIME not set — skipping runtime check")
	} else if c.RuntimeRequired {
		rep.Results(RunChecks([]Check{RuntimeCheck(c)}))
	} else if _, rerr := runtimeProbe(c)(); rerr != nil {
		rep.Finding(Advisory, "runtime %q not ready: %v — does not fail this check", c.Runtime, rerr)
	} else {
		rep.Success("runtime %q found on PATH", c.Runtime)
	}

	if c.NoLabelRegistry {
		rep.Success("label check skipped: ISSUE_TRACKER=%s has no label registry, labels appear on first use", c.IssueTracker)
		return nil
	}

	// A missing row's prefix mirrors its tier's exit-code weight: MISSING for a
	// Required label, advisory for the rest.
	checkLabelSet := func(names []string, present map[string]bool, tier Tier) []string {
		var missing []string
		for _, label := range names {
			if present[label] {
				rep.Success("label %q present", label)
				continue
			}
			rep.Finding(tier, "%s", labelMissingMsg(label))
			missing = append(missing, label)
		}
		return missing
	}

	// checkLabels reports on the work tier plus every advisoryTiers entry. The
	// work tier and any label named in c.RequiredLabels are fatal; the rest stay
	// non-fatal so a CI doctor run stays green on a deployment that does not
	// use them yet.
	checkLabels := func() (requiredMissing []string, tierResults []tierResult, err error) {
		existing, lerr := it.ListLabels()
		if lerr != nil {
			// A capability the backend lacks is not a connectivity failure.
			if errors.Is(lerr, backendkit.ErrUnsupported) {
				return nil, nil, lerr
			}
			return nil, nil, fmt.Errorf("%w: label check failed: %w", ErrConnectivity, lerr)
		}
		present := make(map[string]bool, len(existing))
		for _, l := range existing {
			present[l] = true
		}
		// Each name is checked once across all tiers: verdict labels are
		// operator-chosen and may repeat or reuse a fixed name (issue #5461).
		// The required list is claimed first so a shared name stays Required.
		var checked []string
		claimUnchecked := func(names []string) []string {
			var out []string
			for _, name := range names {
				if !slices.Contains(checked, name) {
					out = append(out, name)
					checked = append(checked, name)
				}
			}
			return out
		}
		requiredNames := claimUnchecked(append([]string{c.Label, c.InProgressLabel, c.FailedLabel, c.CompleteLabel}, c.RequiredLabels...))
		requiredMissing = checkLabelSet(requiredNames, present, Required)
		tierResults = make([]tierResult, len(advisoryTiers))
		for i, t := range advisoryTiers {
			tierResults[i] = tierResult{tier: t, missing: checkLabelSet(claimUnchecked(t.names(c)), present, Advisory)}
		}
		return requiredMissing, tierResults, nil
	}

	requiredMissing, tierResults, err := checkLabels()
	if errors.Is(err, backendkit.ErrUnsupported) {
		rep.Unsupported("labels (%s)", UnsupportedReason(err))
		return nil
	}
	if err != nil {
		return err
	}
	var advisoryMissing []string
	for _, tr := range tierResults {
		if len(tr.missing) > 0 {
			rep.Finding(Advisory, "%d %s label(s) missing%s — does not fail this check", len(tr.missing), tr.tier.noun, refSuffix(tr.tier.ref))
		}
		advisoryMissing = append(advisoryMissing, tr.missing...)
	}
	missing := append(append([]string{}, requiredMissing...), advisoryMissing...)
	if len(missing) == 0 {
		rep.Success("%s", allLabelsPresentMessage())
		return nil
	}

	if !interactive {
		if len(requiredMissing) > 0 {
			return errRequiredLabelsMissing(requiredMissing)
		}
		return nil
	}

	advisoryCount := len(advisoryMissing)
	requiredClause := fmt.Sprintf("%d required", len(requiredMissing))
	if len(requiredMissing) > 0 {
		requiredClause += " (declining leaves this check failing)"
	}
	advisoryClause := fmt.Sprintf("%d advisory", advisoryCount)
	if advisoryCount > 0 {
		advisoryClause += " (declining is safe, does not fail this check)"
	}
	// Quiet suppresses the advisory Finding rows above, but the prompt still
	// offers to create those labels: recap them so an operator never approves
	// creating a label they were never shown (issue #3777 AC5). Verbose already
	// printed them.
	if !rep.verbose {
		for _, label := range advisoryMissing {
			rep.Passthrough("%s: %s\n", rowPrefix(Advisory), labelMissingMsg(label))
		}
	}
	// Only the prompt text narrows: with one tier missing there is nothing to
	// choose between, so it shows [y/N], but a and r are accepted either way;
	// r with no required label missing has nothing to create, so it declines.
	bothTiers := len(requiredMissing) > 0 && advisoryCount > 0
	choices := "[y/N]"
	if bothTiers {
		choices = "[a]ll / [r]equired only / [N]one"
	}
	rep.Passthrough("Create %d missing label(s) — %s and %s? %s ",
		len(missing), requiredClause, advisoryClause, choices)
	var toCreate []string
	if stdin.Scan() {
		switch strings.ToLower(strings.TrimSpace(stdin.Text())) {
		case "y", "a":
			toCreate = missing
		case "r":
			toCreate = requiredMissing
		}
	}
	if len(toCreate) == 0 {
		rep.Passthrough("\n")
		if len(requiredMissing) > 0 {
			return errRequiredLabelsMissing(requiredMissing)
		}
		return nil
	}

	// metaFor resolves the four work-tier labels by role because an operator can
	// rename them: a TriageLabelMeta[name] lookup keyed on the default name would
	// miss a renamed label and fall back to gray (#2528 AC2). Every other label
	// has a fixed name except a configured research verdict label, which misses
	// LabelMetaFor and is created gray with no description.
	metaFor := func(name string) LabelMeta {
		switch name {
		case c.Label:
			return MetaDispatchable
		case c.InProgressLabel:
			return MetaInProgress
		case c.FailedLabel:
			return MetaFailed
		case c.CompleteLabel:
			return MetaComplete
		}
		if meta, ok := LabelMetaFor(name); ok {
			return meta
		}
		return LabelMeta{Color: "ededed"}
	}

	// A CreateLabel failure on a required label is fatal. One on an
	// advisory label is only reported, here and again in the still-missing lines
	// below: accepting the prompt must never leave an operator worse off than
	// declining it, which is safe for an advisory-only run (issue #2569).
	requiredSet := make(map[string]bool, len(requiredMissing))
	for _, name := range requiredMissing {
		requiredSet[name] = true
	}
	for _, name := range toCreate {
		meta := metaFor(name)
		if cerr := it.CreateLabel(name, meta.Description, meta.Color); cerr != nil {
			if requiredSet[name] {
				return fmt.Errorf("%w: create label %q: %w", ErrConnectivity, name, cerr)
			}
			rep.Finding(Advisory, "create label %q failed: %v — does not fail this check", name, cerr)
			continue
		}
		rep.Passthrough("created: label %q\n", name)
	}

	requiredMissing, tierResults, err = checkLabels()
	if err != nil {
		return err
	}
	if len(requiredMissing) > 0 {
		return fmt.Errorf("%w: %s still missing after creation", ErrRequiredLabelsMissing, strings.Join(requiredMissing, ", "))
	}
	stillMissing := false
	// Passthrough, not Finding: these report a CreateLabel outcome that already
	// happened, not a probe result, so Finding's tier gate must not hide them.
	for _, tr := range tierResults {
		if len(tr.missing) > 0 {
			rep.Passthrough("advisory: %d %s label(s) still missing after creation%s — does not fail this check: %s\n", len(tr.missing), tr.tier.noun, refSuffix(tr.tier.ref), strings.Join(tr.missing, ", "))
			stillMissing = true
		}
	}
	if stillMissing {
		return nil
	}
	rep.Success("%s", allLabelsPresentMessage())
	return nil
}

// runtimeProbe is c.RuntimeProbe, defaulting to the runtime prerequisite's.
func runtimeProbe(c Config) func() (any, error) {
	if c.RuntimeProbe != nil {
		return c.RuntimeProbe
	}
	return runner.RuntimePrerequisite(c.Runtime).Probe
}

// RuntimeCheck is the Runtime row as a Required Check: the runtime
// prerequisite's remedy and success message over c's probe.
func RuntimeCheck(c Config) Check {
	p := runner.RuntimePrerequisite(c.Runtime)
	p.Probe = runtimeProbe(c)
	return PrerequisiteCheck(p)
}

// adrRef formats a kind row's ADR number as the citation a report line carries.
func adrRef(adr string) string {
	if adr == "" {
		return ""
	}
	return "(ADR " + adr + ")"
}
