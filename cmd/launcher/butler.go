package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/butler"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/promptassembly"
	"spindrift.dev/launcher/internal/recordsdigest"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/waves"
)

// parseButlerClaimTimeout parses BUTLER_CLAIM_TIMEOUT (schema key
// butlerClaimTimeout, ADR 0056): a Go duration, required to be strictly
// positive since a zero or negative timeout would make every claim
// immediately stale.
func parseButlerClaimTimeout(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("butler: BUTLER_CLAIM_TIMEOUT: invalid duration %q: %w", value, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("butler: BUTLER_CLAIM_TIMEOUT: must be > 0, got %q", value)
	}
	return d, nil
}

// parseUnitArgs parses a Ledger-keyed verb's own args: an optional
// "--<flag> <name>" (butler's --chore, security's --source), given at most once
// and non-empty, plus the shared --no-build flag. Such a verb takes no
// positionals, so any other token is a usage error. An empty name return means
// "pick a due unit", which is why an explicit empty value must fail here.
func parseUnitArgs(args []string, flag string) (unitName string, noBuild bool, err error) {
	dash := "--" + flag
	seen := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--no-build" {
			noBuild = true
			continue
		}
		if args[i] != dash {
			return "", false, fmt.Errorf("unrecognized argument: %s", args[i])
		}
		// --no-build is handled above, not pre-stripped, so a flag
		// followed by it reports the bad token instead of a missing value.
		if i+1 >= len(args) || args[i+1] == "" {
			return "", false, fmt.Errorf("flag %s requires a non-empty value", dash)
		}
		if strings.HasPrefix(args[i+1], "-") {
			return "", false, fmt.Errorf("flag %s requires a %s name, got %q", dash, flag, args[i+1])
		}
		if seen {
			return "", false, fmt.Errorf("flag %s given more than once", dash)
		}
		seen = true
		unitName = args[i+1]
		i++
	}
	return unitName, noBuild, nil
}

// butlerOutcomeErr translates a Sweep Outcome into the error cmdButler prints
// and feeds to exitCodeFor. Swept yields nil: the Runner's settle step
// already printed the per-unit status line. unit is the kind's UnitNoun.
func butlerOutcomeErr(verb, unit string, o butler.Outcome) error {
	switch o.Kind {
	case butler.NotDue:
		// The same "nothing to do right now" signal dispatch's queue-empty
		// path returns, so exitCodeFor(2) applies unchanged.
		return fmt.Errorf("%s: %s: %w", verb, strings.Join(o.Reasons, "; "), errQueueEmpty)
	case butler.LostRace:
		// Another worker claimed it between the due check's Read and the
		// Claim: exactly the "nothing to do right now" case, not a real error.
		return fmt.Errorf("%s: %s %q claimed by another run first: %w", verb, unit, o.Chore, errQueueEmpty)
	case butler.ClaimLeft:
		return fmt.Errorf("%s: %s %q run did not complete (claim left standing)", verb, unit, o.Chore)
	case butler.Stopped:
		return fmt.Errorf("%s: %s %q stopped: %w", verb, unit, o.Chore, waves.ErrSignalledStop)
	default:
		return nil
	}
}

// choreCatalog is the baked CHORE_CATALOG artifact (lib/preambles.nix's
// runArtifacts), parsed for butlerPreflight's prompt-exists check. known is
// false when the key is absent (no --input, or an older document), and the
// check is skipped. Present-but-empty means every enabled prompt is missing.
type choreCatalog struct {
	names []string
	known bool
}

// ledgerStrategy is cfg.CodeForge's backend row, refused when that forge has no
// Ledger site; verb prefixes the refusal.
func ledgerStrategy(verb string, cfg config) (backendkit.Strategy, error) {
	row, ok := backendkit.ByName(cfg.CodeForge)
	if !ok || row.NewLedger == nil {
		return backendkit.Strategy{}, fmt.Errorf("%s: CODE_FORGE=%q cannot host a %s Ledger (supported: %s)", verb, cfg.CodeForge, cfg.ledgerKind().Name, strings.Join(ledgerCapableNames(), ", "))
	}
	return row, nil
}

// butlerPreflight holds the guards cmdButler checks before it claims
// anything. It rejects a malformed BUTLER_CHORE_CLASSES, or
// BUTLER_PATCH_CLASSES when BUTLER_MAX_PATCHES_PER_DAY > 0 (a Chore with no
// entry just has an empty allow-list). It needs a Filer and host-side filing
// (hostFiler, issue #6343): a butler Box relays findings only through the
// Filer, so without either, settling would advance lastSwept and the cursor
// past findings nobody filed. An empty chore needs a BUTLER_CHORES candidate.
// It rejects a per-sweep cap above the day cap, which would trip chore.Check's
// SweepFindingsExceedHeadroom at Filed=0 on every run. A malformed BUTLER_CHORES name or missing
// chores/<name>.md would otherwise surface only in the Runner's Box, leaving
// the claim standing for the full claim timeout (issue #3905).
func butlerPreflight(cfg config, choreName string, filerEnabled bool, hostFiler forge.HostPostedIssueFiler, catalog choreCatalog) ([]chore.Chore, error) {
	kind := cfg.ledgerKind()
	names, verb := kind.Knobs, kind.Verb
	// Sources are a Security kind's units; the Butler's are Chores.
	bySources := kind.Enablement.UnitsFromSources()
	unit, noUnits := kind.Enablement.UnitNoun(), chore.ErrNoChores
	if bySources {
		noUnits = chore.ErrNoSources
	}
	if _, err := ledgerStrategy(verb, cfg); err != nil {
		return nil, err
	}
	if choreName != "" && !promptassembly.ValidChoreName(choreName) {
		return nil, fmt.Errorf("%s: %s %q: invalid name format: %s", verb, unit, choreName, promptassembly.ChoreNameRule)
	}
	units := cfg.ledgerString(names.Units)
	var chores []chore.Chore
	var err error
	if bySources {
		chores, err = loadSecuritySources(cfg)
	} else {
		chores, err = chore.Load(chore.Knobs{
			Chores:           units,
			Every:            cfg.ledgerString(names.Every),
			Classes:          cfg.ledgerString(names.Classes),
			PatchClasses:     cfg.ledgerString(names.PatchClasses),
			MaxPatchesPerDay: cfg.ledgerInt(names.MaxPatchesPerDay),
		})
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", verb, err)
	}
	if err := checkRecordsDigests(chore.Rows()); err != nil {
		return nil, err
	}
	if choreName != "" {
		if !slices.ContainsFunc(chores, func(c chore.Chore) bool { return c.Name == choreName }) {
			return nil, fmt.Errorf("%s: %s %q is not enabled (%s=%q)", verb, unit, choreName, names.Units, units)
		}
	} else if len(chores) == 0 {
		return nil, fmt.Errorf("%s: %w", verb, noUnits)
	}
	// An override only takes effect when it names an existing directory
	// (runner.IsDir), so an unset or bogus SPINDRIFT_PROMPT_DIR falls through
	// to the baked catalog instead of silently skipping both.
	var missingPrompt func(c string) error
	switch {
	case runner.IsDir(cfg.SpindriftPromptDir):
		missingPrompt = func(c string) error {
			path := filepath.Join(cfg.SpindriftPromptDir, kind.UnitPromptDir, c+".md")
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return nil
			}
			return fmt.Errorf("%s not found (SPINDRIFT_PROMPT_DIR)", path)
		}
	case catalog.known && kind.Enablement.UnitsFromChores():
		missingPrompt = func(c string) error {
			if slices.Contains(catalog.names, c) {
				return nil
			}
			return fmt.Errorf("chores/%s.md not in the image's baked choresDir (CHORE_CATALOG=%q)", c, strings.Join(catalog.names, " "))
		}
	}
	// nil when there is neither an override dir nor a known catalog to check.
	if missingPrompt != nil {
		for _, c := range chores {
			if err := missingPrompt(c.Name); err != nil {
				return nil, fmt.Errorf("%s: %s %q: prompt file missing: %w", verb, unit, c.Name, err)
			}
		}
	}
	if hostFiler == nil {
		return nil, fmt.Errorf("%s: ISSUE_TRACKER=%q has no host-side issue filing, so the Filer's relayed findings would be lost", verb, cfg.IssueTracker)
	}
	// No flag is named: the Filer model is image-time (rebuild), and the
	// FILER_MODEL row / --filer-model / models.filer path is DEPRECATED.
	if !filerEnabled {
		return nil, fmt.Errorf("%s: needs a provisioned Filer to relay findings (give it a model with agents.drivers.<name>.models.byName.filer.model, then rebuild)", verb)
	}
	if err := butlerBudgets(cfg).Validate(); err != nil {
		return nil, err
	}
	return chores, nil
}

// loadSecuritySources is the Security sources SECURITY_SOURCES enables, in
// order; none when it is empty. butlerPreflight and demand read them here, so
// they cannot disagree on which sources are enabled.
func loadSecuritySources(cfg config) ([]chore.Chore, error) {
	names := cfg.ledgerKind().Knobs
	return chore.LoadSources(chore.Knobs{
		Chores:             cfg.ledgerString(names.Units),
		Classes:            cfg.ledgerString(names.Classes),
		SeverityFloor:      cfg.ledgerString(names.SeverityFloor),
		SeverityPriorities: cfg.ledgerString(names.SeverityPriorities),
	})
}

// checkRecordsDigests fails when a records-scoped catalog row, enabled or not,
// has no registered Records digest: records Chores are built in, so a missing
// Digest is a build wiring gap (ADR 0070 decision 5), caught at startup rather
// than as a failed sweep.
func checkRecordsDigests(rows []chore.Row) error {
	for _, r := range rows {
		if !r.Records {
			continue
		}
		if _, ok := recordsdigest.ByName(r.Name); !ok {
			return recordsdigest.NotRegistered(r.Name)
		}
	}
	return nil
}

// ledgerString and ledgerInt read a knob a Ledger-keyed kind row names. A row
// that has no such rung leaves the name empty, read as ""/0. A non-empty name
// that resolves to no knob is a bug in the generated row, and reading it as
// ""/0 would quietly disable patching, so they panic instead.
func (c config) ledgerString(env string) string {
	if env == "" {
		return ""
	}
	v, ok := c.StringValue(env)
	if !ok {
		panic("dispatch kind row names unknown string knob " + env)
	}
	return v
}

func (c config) ledgerInt(env string) int {
	if env == "" {
		return 0
	}
	v, ok := c.IntValue(env)
	if !ok {
		panic("dispatch kind row names unknown int knob " + env)
	}
	return v
}

// butlerBudgets builds a chore.Budgets from the budget knobs cfg's Ledger-keyed
// kind names (the Butler's BUTLER_MAX_* family), the single spot both
// butlerPreflight's Validate check and cmdButler's Policy build from, so the
// two never drift.
func butlerBudgets(cfg config) chore.Budgets {
	names := cfg.ledgerKind().Knobs
	n := cfg.ledgerInt
	return chore.Budgets{
		MaxSweepsPerDay:     n(names.MaxSweepsPerDay),
		MaxFindingsPerDay:   n(names.MaxFindingsPerDay),
		MaxFindingsPerSweep: n(names.MaxFindingsPerSweep),
		DailyTokenCeiling:   n(names.DailyTokenCeiling),
		MaxPromotionsPerDay: n(names.MaxPromotionsPerDay),
		MaxPatchesPerDay:    n(names.MaxPatchesPerDay),
	}
}

// butlerSettings is resolveButlerSettings's parsed result.
type butlerSettings struct {
	chores       []chore.Chore
	claimTimeout time.Duration
	window       *daemon.Window
}

// resolveButlerSettings runs every butler config check -- butlerPreflight's
// guards (which also resolve BUTLER_CHORES, BUTLER_EVERY, BUTLER_CHORE_CLASSES
// and, when the patch rung is on, BUTLER_PATCH_CLASSES, via chore.Load), then
// BUTLER_CLAIM_TIMEOUT and DAEMON_AWAKE_WINDOW -- before any Ledger claim.
func resolveButlerSettings(cfg config, caps forge.Capabilities, choreName string) (butlerSettings, error) {
	filerEnabled := resolveAgentPresenceSignals(cfg.connectors.Drivers(), cfg.driver).filerEnabled
	chores, err := butlerPreflight(cfg, choreName, filerEnabled, caps.HostPostedIssueFiler, resolveChoreCatalog())
	if err != nil {
		return butlerSettings{}, err
	}
	claimTimeout, err := parseButlerClaimTimeout(cfg.ButlerClaimTimeout)
	if err != nil {
		return butlerSettings{}, err
	}
	// A sweep reads only the enabled records Chores' row-owned knobs, but every
	// registered Digest's are validated here, before any Ledger claim.
	// Records digests belong to the Butler's Chores; a Security source has none.
	if cfg.ledgerKind().Enablement.UnitsFromChores() {
		for _, s := range recordsdigest.All() {
			if _, err := s.Knobs(cfg.knobLookup); err != nil {
				return butlerSettings{}, fmt.Errorf("butler: %w", err)
			}
		}
	}
	window, err := daemon.ParseWindow(cfg.DaemonAwakeWindow)
	if err != nil {
		return butlerSettings{}, err
	}
	return butlerSettings{chores: chores, claimTimeout: claimTimeout, window: window}, nil
}

// hostPatchForge adapts already-resolved Capabilities into butler.PatchForge:
// every method comes from the fields forge.ResolveCapabilities populated only
// when a write-capable adapter backs the forge (issue #4074, #4112).
type hostPatchForge struct {
	pr forge.PRForge
	forge.BranchPusher
	forge.DraftPRCreator
	forge.IssueLabeler
	forge.BranchDeleter
}

func (h hostPatchForge) OpenPRForBranch(branch string) (forge.PR, bool, error) {
	return h.pr.OpenPRForBranch(branch)
}

// butlerPatchForge builds cmdButler's butler.PatchForge, opting the patch
// rung on only when caps proves the forge can push a branch, open a draft PR
// host-side, look that PR up and delete the branch (landPatch's
// ambiguous-create recovery, issue #4112); the tracker can label an
// already-filed issue; and tracker and forge are one backend.
// Without a labeler (ISSUE_TRACKER=local posts "local:"+slug) a failed push or
// PR-create could not fall the finding back to promote. A split backend
// (forgejo tracker, github forge) would let "Closes #N" and agent/issue-N
// close an unrelated issue, the hazard closeOnlyOwnIssue guards (#2341). Any
// missing leg yields nil, which keeps the rung off (issue #4074).
func butlerPatchForge(caps forge.Capabilities) butler.PatchForge {
	if !caps.HostCanOpenPR() || caps.IssueLabeler == nil ||
		caps.PRForge == nil || caps.BranchDeleter == nil {
		return nil
	}
	if caps.TrackerDescriptor.Name == "" || caps.TrackerDescriptor.Name != caps.ForgeDescriptor.Name {
		return nil
	}
	return hostPatchForge{pr: caps.PRForge, BranchPusher: caps.BranchPusher, DraftPRCreator: caps.DraftPRCreator, IssueLabeler: caps.IssueLabeler, BranchDeleter: caps.BranchDeleter}
}

// cmdButler is the `butler [--chore <name>]` subcommand (ADR 0056, issues
// #3875, #3877, #3880): it sweeps the first due Chore among the --chore one or
// every BUTLER_CHORES entry in order, else reports "no work" with each
// candidate's reason. A swept finding is auto-promoted to lc.config.workLabel
// when it clears every host-side gate (allow-listed class, file limit, reviewer
// concurrence, daily promotion room; BUTLER_MAX_PROMOTIONS_PER_DAY defaults
// to 0, off). A resolveButlerSettings failure exits ConfigInvalid, not Failed,
// so the daemon's breaker never counts a config problem as unclassified (#3920).
func cmdButler(lc *launchContext, choreName string, stderr io.Writer) int {
	defer lc.cleanup()

	// Installed before any setup so a signal during it still counts: the
	// Sweep's Box is the only long step, and it is killed on a signal.
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()

	// A signal coinciding with a setup error still exits 7, as at every early
	// return of dispatch (#3522).
	earlyExit := func(a exitcode.Dispatch) int {
		if waves.SignalledStopAlready(stopCh, abortCh) {
			return int(exitcode.SignalledStop)
		}
		return int(a)
	}

	verb := lc.config.ledgerKind().Verb
	settings, err := resolveButlerSettings(lc.config, lc.capabilities, choreName)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return earlyExit(exitcode.ConfigInvalid)
	}
	// config.kind() would silently resolve a nil kind to work's, filing findings
	// under the wrong label.
	if lc.config.dispatchKind == nil {
		fmt.Fprintln(stderr, "butler: no dispatch kind set; refusing to file findings under another kind's label")
		return earlyExit(exitcode.ConfigInvalid)
	}
	budgets := butlerBudgets(lc.config)

	// Unlike internal/daemon/lock.go and status.go, which fall back to
	// "unknown" on a Hostname failure, Host here is the claim's owner
	// identity recorded in the Ledger: an "unknown" shared across hosts would
	// make that identity ambiguous.
	host, err := os.Hostname()
	if err != nil {
		fmt.Fprintf(stderr, "%s: hostname: %v\n", verb, err)
		return earlyExit(exitcode.Failed)
	}
	// butlerPreflight already checked row.NewLedger != nil for this CODE_FORGE.
	row, _ := backendkit.ByName(lc.config.CodeForge)
	backend, tree, ledgerCleanup, err := ledgerFor(lc.config, row)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", verb, err)
		return earlyExit(exitcode.Failed)
	}
	defer ledgerCleanup()

	newDispatcher := func(c dispatch.Chore) dispatch.Dispatcher { return lc.factory.NewChore(c) }

	// candidates is the single --chore name, else every settings.chores
	// entry in BUTLER_CHORES order; butlerPreflight already checked a named
	// --chore is present among them.
	candidates := []string{choreName}
	if choreName == "" {
		candidates = make([]string, len(settings.chores))
		for i, c := range settings.chores {
			candidates[i] = c.Name
		}
	}

	policy := butler.Policy{
		Branch:            lc.config.BaseBranch,
		Host:              host,
		Chores:            settings.chores,
		ClaimTimeout:      settings.claimTimeout,
		Budgets:           budgets,
		Zone:              settings.window.Location(),
		PromotionMaxFiles: lc.config.ButlerPromotionMaxFiles,
		PromotionLabel:    lc.config.workLabel,
		Kind:              lc.config.dispatchKind,
		FindingLabel:      lc.config.dispatchKind.FindingLabel,
		PatchLabel:        lc.config.dispatchKind.PatchLabel,
		PatchPaths:        lc.config.ButlerPatchPaths,
		PatchMaxFiles:     lc.config.ButlerPatchMaxFiles,
		PatchMaxLines:     lc.config.ButlerPatchMaxLines,
		BranchPrefix:      lc.config.BranchPrefix,
		RecordsRoot:       lc.pwd,
		Drivers:           lc.config.connectors.Drivers(),
		Knobs:             lc.config.knobLookup,
	}

	sweeper := butler.New(backend, tree, lc.issueTracker, newDispatcher, policy, time.Now).
		WithPatchForge(butlerPatchForge(lc.capabilities), lc.merge).
		WithMergeReader(butlerMergeReader(lc.capabilities)).
		WithAlertReader(lc.capabilities.SecurityAlertReader).
		WithStop(stopCh, abortCh, lc.factory.Kill)
	o, err := sweeper.Sweep(candidates)
	if err == nil {
		err = butlerOutcomeErr(verb, lc.config.ledgerKind().Enablement.UnitNoun(), o)
	}
	// A stop that lands after the Box settled still wins over the ordinary
	// verdict, as in waves.Dispatch, so the Daemon sees one stop exit.
	if waves.SignalledStopAlready(stopCh, abortCh) {
		if err != nil && !errors.Is(err, waves.ErrSignalledStop) {
			fmt.Fprintf(stderr, "    ?? %s: %v\n", verb, err)
		}
		err = waves.ErrSignalledStop
	}
	// A requested stop is not a failure, so it prints nothing.
	if err != nil && !errors.Is(err, waves.ErrSignalledStop) {
		fmt.Fprintf(stderr, "%s\n", err)
	}
	return exitCodeFor(err)
}

// ledgerVerbHandler is the verb handler of a Ledger-keyed kind, split out so
// its own flag-parsing errors are testable without going through bootstrap.
// unitFlag names the flag that selects one unit: butler's --chore, security's
// --source.
func ledgerVerbHandler(kind *dispatchkind.Descriptor, unitFlag string) verbHandler {
	return func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		unitName, noBuild, err := parseUnitArgs(args, unitFlag)
		if err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return int(exitcode.Failed)
		}
		lc, err := bootstrap(connectors, stdout, !noBuild, kind, false)
		if err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return bootstrapExitCode(err)
		}
		return cmdButler(lc, unitName, stderr)
	}
}

// butlerMergeReader is cmdButler's butler.WithMergeReader pair: the PR reader
// and the optional merge-commit reader, each nil when caps lacks it. A nil
// PRForge leaves the tuning digest to the Records alone.
func butlerMergeReader(caps forge.Capabilities) (butler.MergeReader, forge.MergeCommitReader) {
	if caps.PRForge == nil {
		return nil, nil
	}
	return caps.PRForge, caps.MergeCommitReader
}
