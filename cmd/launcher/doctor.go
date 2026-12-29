package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
)

// cmdDoctor is the `doctor` subcommand. It probes each forge seam through its
// own adapter, so a CODE_FORGE=git deployment checks the remote it will push
// to rather than the IssueTracker's repo again. Needing no runner, dispatch or
// settle wiring, it builds its own via newReadContext (issue #2941), not
// bootstrap. opts.interactive is always overwritten from the stdin TTY probe.
func cmdDoctor(connectors *connectorruntime.Runtime, opts doctorOptions, stdout, stderr io.Writer) int {
	// doctor never dispatches, so it carries no dispatch kind (issue #2944).
	rc, err := newReadContext(connectors, nil, false)
	var unregistered *unregisteredBackendError
	if errors.As(err, &unregistered) {
		return doctorUnbuildableReport(rc, unregistered, stderr, opts)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return int(exitcode.DoctorUnclassified)
	}
	sweepOrphanedSandboxes(rc.config, stderr)
	opts.interactive = isStdinTTY()
	return doctorReport(rc, stdout, stderr, os.Stdin, opts)
}

// doctorOptions is doctorReport's last parameter. A struct rather than
// adjacent same-typed bools because Go cannot catch swapped bools at a call
// site (issue #3060).
type doctorOptions struct {
	interactive bool
	verbose     bool
	selected    []string // preflight flags of the kinds to make Required, as doctorFlagArgs parsed them

	requireRuntime          bool // --require-runtime
	requireCgroupDelegation bool // --require-cgroup-delegation
	runtimeOnly             bool // --runtime-only
}

// promotedPrerequisites names the runner rows the require flags make Required.
// The search-path row is not among them: doctor.Run renders it itself.
func (o doctorOptions) promotedPrerequisites() []string {
	var names []string
	if o.requireRuntime {
		names = append(names, runner.RuntimeStartPrerequisiteName)
	}
	if o.requireCgroupDelegation {
		names = append(names, runner.CgroupDelegationPrerequisiteName)
	}
	return names
}

// promotedChecks returns copies of the checks named in names, at Required
// tier. The runner rows stay Advisory in Prerequisites() (a daemon preflight
// must not fail on them), so only the doctor flags promote them.
func promotedChecks(checks []doctor.Check, names []string) []doctor.Check {
	var out []doctor.Check
	for _, ch := range checks {
		if slices.Contains(names, ch.Name) {
			ch.Tier = doctor.Required
			out = append(out, ch)
		}
	}
	return out
}

// selects reports whether flag, a kind row's Preflight flag, was passed;
// the empty flag of a row with no preflight is never selected.
func (o doctorOptions) selects(flag string) bool {
	return flag != "" && slices.Contains(o.selected, flag)
}

// doctorResearchVerdicts parses RESEARCH_VERDICTS for doctor's label checks.
// researchVerdictLabels is zero outside the research kind, which doctor's
// read context has no notion of.
func doctorResearchVerdicts(c config) forge.VerdictLabels {
	vl, err := forge.ParseResearchVerdicts(c.ResearchVerdicts)
	if err != nil {
		// validateConfigChecks already reports the parse error.
		return forge.ResearchVerdictLabels()
	}
	return vl
}

// doctorKinds is the row set doctor's flag parse and requiredLabels both read;
// a var so a test can add a synthetic ledger-keyed row.
var doctorKinds = dispatchkind.All

// The doctor flags that select a kind's preflight tier. Each is declared on a
// kind row's Preflight axis; doctorFlagArgs parses them and kindForDoctorFlag
// maps either back to its row (TestKindForDoctorFlag pins them to the rows).
const (
	butlerDoctorFlag   = "--butler"
	researchDoctorFlag = "--research"

	requireRuntimeDoctorFlag          = "--require-runtime"
	requireCgroupDelegationDoctorFlag = "--require-cgroup-delegation"
	runtimeOnlyDoctorFlag             = "--runtime-only"

	runnerKindCheckName = "runner-kind"
)

// kindForDoctorFlag returns the row whose Preflight axis declares flag, or nil
// when none does. The empty flag of a row with no preflight never matches.
func kindForDoctorFlag(flag string) *dispatchkind.Descriptor {
	if flag == "" {
		return nil
	}
	for _, d := range doctorKinds {
		if d.Preflight.Flag(true) == flag {
			return d
		}
	}
	return nil
}

// requiredLabels names the labels, beyond the four work-tier ones, that the
// selected kinds need the repo to carry, so a daemon preflight fails before a
// kind that cannot file its labels starts. Research and butler labels stay
// advisory without their flag; a Chore's own finding label joins the butler
// tier only while that Chore is in BUTLER_CHORES.
func requiredLabels(opts doctorOptions, rc readContext) []string {
	c := rc.config
	// local, jira, and a third-party tracker have no label registry to list or
	// create from, so doctor.Run skips the label section there (NoLabelRegistry,
	// issue #5460); adding none keeps this answer honest for any caller that
	// reads it directly.
	if row, _ := trackerStrategy(c.IssueTracker); !row.LabelRegistry {
		return nil
	}
	var labels []string
	if opts.selects(researchDoctorFlag) {
		labels = append(labels, doctor.ResearchLabelNamesFor(doctorResearchVerdicts(c))...)
	}
	for _, d := range doctorKinds {
		if !d.Keying.LedgerKeyed() || !opts.selects(d.Preflight.Flag(true)) {
			continue
		}
		labels = append(labels, d.FindingLabel)
		// The patch rung never applies its label while the daily cap is 0 or
		// while this tracker/forge pair cannot land patches at all.
		if d.PatchLabel != "" && c.ledgerInt(d.Knobs.MaxPatchesPerDay) > 0 && butlerPatchForge(rc.capabilities) != nil {
			labels = append(labels, d.PatchLabel)
		}
		if d.Enablement.UnitsFromChores() {
			// Read from the catalog, not chore.Load: Load errors on unrelated
			// knob faults and would silently drop the requirement.
			units := c.ledgerString(d.Knobs.Units)
			labels = append(labels, chore.FindingLabels(units)...)
		}
	}
	// A work Box relays review findings for the host to file, so the
	// label is part of what the work kind needs whichever flags are set.
	if resolveAgentPresenceSignals(c.connectors.Drivers(), c.driver).filerEnabled {
		labels = append(labels, dispatchkind.Default.FindingLabel)
	}
	return labels
}

// securitySourceChecks probes each enabled Security source once through the
// forge's alert reader. The rows are Advisory and never depend on --security:
// the Daemon's preflight halts on a blocking row, and one Security source's
// refusal must stop neither the other Security source nor the Daemon (the sweep
// itself refuses it). A permission refusal wraps doctor.ErrPending so a quiet
// run, the Daemon's preflight, still prints it. An unloadable SECURITY_SOURCES yields no rows:
// the daemon's own startup refuses it. The probe runs here, not in the Check,
// so each outcome can carry its own remedy.
func securitySourceChecks(rc readContext) []doctor.Check {
	var checks []doctor.Check
	for _, d := range doctorKinds {
		if !d.Enablement.UnitsFromSources() {
			continue
		}
		sources, err := chore.LoadSources(chore.Knobs{
			Chores:             rc.config.ledgerString(d.Knobs.Units),
			Classes:            rc.config.ledgerString(d.Knobs.Classes),
			SeverityFloor:      rc.config.ledgerString(d.Knobs.SeverityFloor),
			SeverityPriorities: rc.config.ledgerString(d.Knobs.SeverityPriorities),
		})
		if err != nil {
			continue
		}
		for _, src := range sources {
			checks = append(checks, securitySourceCheck(rc, src))
		}
	}
	return checks
}

func securitySourceCheck(rc readContext, src chore.Chore) doctor.Check {
	var remedy string
	var probeErr error
	if reader := rc.capabilities.SecurityAlertReader; reader == nil {
		probeErr = errors.New("the forge serves no security-alert read, so the sweep cannot read this Security source")
	} else if _, err := reader.SecurityAlerts(src.AlertKind); err != nil {
		probeErr = err
		switch connectorhost.ErrorClass(err) {
		case connectorhost.NotEnabled:
			remedy = "the Security source reports nothing due until the scanner is on"
		case connectorhost.PermissionDenied:
			probeErr = fmt.Errorf("the sweep refuses this Security source: %w: %w", err, doctor.ErrPending)
		}
	}
	return doctor.Check{
		Name:   "security-source " + src.Name,
		Tier:   doctor.Advisory,
		Probe:  func() (any, error) { return nil, probeErr },
		Remedy: remedy,
	}
}

// doctorReport runs cmdDoctor's exit-vocabulary classification (issue #2569).
// An invalid configuration still runs runDoctor and prints the full report
// (issue #2559), and both failures explain themselves on stderr so redirecting
// stdout never loses the reason. Call rc.validation() once: it holds the
// memoized Probes (issues #3144, #2992). opts.verbose gates the ok:/advisory:
// rows (issue #3777) but never the exit code; the butler flag folds the butler's
// config checks into configErr (issue #3920).
func doctorReport(rc readContext, stdout, stderr io.Writer, stdin io.Reader, opts doctorOptions) int {
	v := rc.validation()
	configErr := doctorConfigErr(rc, v, opts)
	if configErr != nil {
		fmt.Fprintf(stderr, "%s\n", configErr)
	}
	reportChecks := v.reportChecks
	for _, p := range promotedChecks(reportChecks, opts.promotedPrerequisites()) {
		reportChecks = replaceCheckByName(reportChecks, p.Name, p)
	}
	rep := doctor.NewReporter(stdout, opts.verbose)
	runErr := runDoctor(rc.issueTracker, rc.codeForge, rc.capabilities, rc.config, rep, rep.AdvisoryWriter(), stdin, opts.interactive, opts.requireRuntime, slices.Concat(reportChecks, securitySourceChecks(rc)), requiredLabels(opts, rc)...)
	if runErr != nil {
		fmt.Fprintf(stderr, "%s\n", runErr)
	}
	return doctorExitCodeFor(configErr, runErr)
}

// doctorConfigErr is v.configErr plus each selected Ledger-keyed kind's own
// config checks and each require flag's promoted rows (issue #8467), so a
// failing one exits 2 like any Required doctor-only row (issue #3544). The
// probes are memoized, so judging them here costs doctor.Run no second probe.
func doctorConfigErr(rc readContext, v readValidation, opts doctorOptions) error {
	configErr := v.configErr
	promoted := promotedChecks(v.reportChecks, opts.promotedPrerequisites())
	if opts.requireRuntime && rc.config.runtime != "" {
		promoted = append(promoted, doctor.RuntimeCheck(doctor.Config{Runtime: rc.config.runtime, RuntimeProbe: runtimePrerequisiteProbe(rc.config)}))
	}
	for _, r := range doctor.RunChecks(promoted) {
		if doctor.Blocking(r) {
			configErr = errors.Join(configErr, doctor.WithRemedy(r))
		}
	}
	for _, d := range doctorKinds {
		if !d.Keying.LedgerKeyed() || !opts.selects(d.Preflight.Flag(true)) {
			continue
		}
		// "" means no --chore/--source: validate every unit the kind lists, and
		// an empty list fails (ErrNoChores) -- same as gateKinds refusing an
		// explicit selector with no units.
		cfg := rc.config
		cfg.dispatchKind = d
		if _, err := resolveButlerSettings(cfg, rc.capabilities, ""); err != nil {
			configErr = errors.Join(configErr, err)
		}
	}
	return configErr
}

// doctorUnbuildableReport is doctorReport for a config naming an unregistered
// backend: no adapter can be built, so it reports the config findings and skips
// runDoctor's probes. The bad name is itself a config finding, so the exit is
// 2, not 1 (issue #2569); unregistered stands in when validation finds
// nothing, so it never prints a nil error or exits 0.
func doctorUnbuildableReport(rc readContext, unregistered error, stderr io.Writer, opts doctorOptions) int {
	configErr := doctorConfigErr(rc, rc.validation(), opts)
	if configErr == nil {
		configErr = unregistered
	}
	fmt.Fprintf(stderr, "%s\n", configErr)
	return doctorExitCodeFor(configErr, nil)
}

// doctorExitCodeFor maps cmdDoctor's two failure sources to an
// exitcode.Doctor code (issues #2569, #2942). Both errors can be non-nil at
// once, and configErr wins because an invalid configuration makes runDoctor's
// findings unreliable.
func doctorExitCodeFor(configErr, runErr error) int {
	switch {
	case configErr != nil:
		return int(exitcode.DoctorConfigInvalid)
	case runErr == nil:
		return int(exitcode.DoctorHealthy)
	case errors.Is(runErr, errLaunchGateConfigInvalid):
		return int(exitcode.DoctorConfigInvalid)
	case errors.Is(runErr, doctor.ErrConnectivity):
		return int(exitcode.DoctorConnectivity)
	case errors.Is(runErr, doctor.ErrRequiredLabelsMissing):
		return int(exitcode.DoctorRequiredLabelsMissing)
	default:
		return int(exitcode.DoctorUnclassified)
	}
}

// runDoctor adapts the launcher's config to doctor.Config and delegates to
// internal/doctor (ADR 0027). extraChecks come from the caller, since building
// them here would re-run each credential Probe un-memoized (issue #3144).
// checkW is a gate Check's own operator-facing writer (issue #2942 AC5),
// distinct from the rep report stream; `spindrift doctor` passes rep's
// AdvisoryWriter() so a passing gate's prose (e.g. the Connector write
// gate's WARNING: line) obeys the same quiet gate as an advisory row (#3777).
func runDoctor(it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, c config, rep *doctor.Reporter, checkW io.Writer, stdin io.Reader, interactive, runtimeRequired bool, extraChecks []doctor.Check, requiredLabels ...string) error {
	row, _ := trackerStrategy(c.IssueTracker)
	if err := doctor.Run(it, cf, doctor.Config{
		IssueTracker:     c.IssueTracker,
		NoLabelRegistry:  !row.LabelRegistry,
		NoRepoSlugScope:  row.TrackerScopeKnob != "",
		RequiredLabels:   requiredLabels,
		ResearchVerdicts: doctorResearchVerdicts(c),
		TokenHint:        trackerTokenHint(c, row),
		SlugHint:         row.DoctorSlugHint,
		Label:            c.Label,
		InProgressLabel:  c.InProgressLabel,
		FailedLabel:      c.FailedLabel,
		CompleteLabel:    c.CompleteLabel,
		Runtime:          c.runtime,
		RuntimeProbe:     runtimePrerequisiteProbe(c),
		RuntimeRequired:  runtimeRequired,
		MergePolicy:      c.MergeMode,
		BaseBranch:       c.BaseBranch,
		RepoSlug:         c.RepoSlug,
	}, rep, bufio.NewScanner(stdin), interactive, extraChecks); err != nil {
		return err
	}
	// Kinds are picked by the same Enablement row and backendkit.RelaysOutbox
	// predicate the daemon's gateKinds uses, so doctor cannot disagree with
	// it. Off is a normal configuration, hence Success rather than a finding.
	for _, d := range dispatchkind.All {
		switch d.Enablement {
		case dispatchkind.EnabledByOutboxRelay:
			if backendkit.RelaysOutbox(c.CodeForge, launcherBackendRows) {
				rep.Success("%s kind: on — CODE_FORGE=%s relays the Box's outbox bundle", d.Name, c.CodeForge)
			} else {
				rep.Success("%s kind: off — CODE_FORGE=%s is not a pull-request forge; run `spindrift %s <n>` by hand", d.Name, c.CodeForge, d.Verb)
			}
		}
	}
	// Walk the launch gates (issue #2942) through the same
	// splitGateRegistryByNetwork construction gatedContext enforces with, not
	// gateRegistry's raw declaration order, so doctor cannot report a different
	// set or order from what gatedContext enforces.
	return walkSplitGateRegistry(gateRegistry, c, caps, checkW, rep, walkReport)
}

// trackerTokenHint is the variable doctor names when the tracker rejects its
// credential: a registered backend's token variable, else (a third-party
// tracker, whose Descriptor has none) the credential variable of its row in
// the config's own runtime.
func trackerTokenHint(c config, s backendkit.Strategy) string {
	if _, registered := backendkit.ByName(s.Name); registered {
		return s.TokenEnvVar
	}
	r, _ := c.connectors.Row(s.Name)
	return r.CredentialEnv
}

// doctorRuntimeOnlyReport is `doctor --runtime-only`: the runner rows alone,
// from a plain config, so it needs no credential and builds no Issue Tracker
// or Code Forge client. It writes one doctor.RuntimeResult JSON line to
// stdout, every row listed whatever --verbose says. Its exit is
// exitcode.RuntimeCheck: pass iff no row blocks. runtime and runtime-start
// are always Required here, and a missing RUNTIME or an unregistered
// RUNNER_KIND fails rather than leaving nothing to check. A LaunchGate row
// keeps the Tier the launch gate gives it for c, so it blocks here exactly
// when the launch would refuse (issue #8540).
func doctorRuntimeOnlyReport(c config, opts doctorOptions, stdout io.Writer) int {
	rt := doctor.RuntimeCheck(doctor.Config{Runtime: c.runtime, RuntimeProbe: runtimePrerequisiteProbe(c)})
	if c.runtime == "" {
		rt.Probe = func() (any, error) { return nil, errors.New("RUNTIME is not set") }
	}
	checks := []doctor.Check{rt}
	if _, err := lookupRunnerStrategy(c.runnerKind); err != nil {
		checks = append(checks, doctor.Check{Name: runnerKindCheckName, Tier: doctor.Required, Probe: func() (any, error) { return nil, err }})
	}
	_, report := prerequisiteChecks(c)
	opts.requireRuntime = true
	promote := opts.promotedPrerequisites()
	checks = append(checks, report...)
	for _, p := range promotedChecks(checks, promote) {
		checks = replaceCheckByName(checks, p.Name, p)
	}

	doc := doctor.RuntimeResultOf(doctor.RunChecks(checks))
	if err := doctor.WriteRuntimeResult(stdout, doc); err != nil {
		fmt.Fprintf(os.Stderr, "doctor --runtime-only: write result: %v\n", err)
		return int(exitcode.RuntimeCheckFailed)
	}
	if !doc.Pass {
		return int(exitcode.RuntimeCheckFailed)
	}
	return int(exitcode.RuntimeCheckPassed)
}
