// Package main is the spindrift launcher: it orchestrates open issues into
// disposable containers. Nix-computed config reaches the binary as one
// Launcher input document via --input (ADR 0020); a CLI flag overrides the
// document, and an ambient knob env var exits config-invalid (6).
// Box env forwarding answers from that resolved input; secrets stay env-only.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsetup"
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/driver"
	_ "spindrift.dev/launcher/internal/driver/bundle" // its init registers the backends and runner families
	"spindrift.dev/launcher/internal/driver/driverrows"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/freshness"
	"spindrift.dev/launcher/internal/gitexec"
	_ "spindrift.dev/launcher/internal/hostbundle" // registers the built-in Records digests the butler sweep renders
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/reconcile"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/shutdown"
	"spindrift.dev/launcher/internal/signalsocket"
	"spindrift.dev/launcher/internal/stopsignal"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/waves"
)

type config struct {
	// One field per lib/env-schema.nix host-config entry (issue #2364, #2365),
	// loaded by loadSchemaConfig. Embedded by value so a copy-and-mutate helper
	// like applyDispatchKind can never alias the caller's config through it.
	inputdoc.Knobs

	// artifacts is the Launcher input document's artifacts section, handed whole
	// to the selected runner family, which reads only its own part.
	artifacts inputdoc.Artifacts

	// connectors is the runtime a Connector-routed backend factory builds its
	// tracker over; nil in a test that builds no Connector-routed tracker.
	connectors *connectorruntime.Runtime

	// imageTag/flakeImageAttr are the only artifacts core reads itself
	// (freshness probe, preview, hot-swap), so loadConfig copies them out of
	// whichever family part the document carries (issue #2667): the OCI image's
	// content-hash tag, or under bwrap the agent closure's store path, each with
	// its flake attr. Adapters read the rest from artifacts. flakeLauncherAttr is
	// set for both runtimes (#1364).
	imageTag          string
	flakeImageAttr    string
	flakeLauncherAttr string

	// loadedLauncherHash is the bare 32-char nix store hash of the
	// launcher-currency flake package this binary was built from
	// (LAUNCHER_CURRENCY_HASH; issue #2677, issue #1364). freshness.Probe
	// compares it against a freshly-evaluated hash at the base-branch tip.
	loadedLauncherHash string

	// Runtime: podman | docker | rancher | bwrap (runner.ValidValues)
	runtime string

	// runnerKind ("bwrap" or "oci", issue #2538) is what runner selection reads,
	// never runtime, whose operator-facing names (podman, docker, rancher) aren't
	// "oci" literally.
	runnerKind string

	// boxArtifact is the Box artifact the runner family boots ("oci-image" or
	// "store-closure"), BOX_ARTIFACT from the run document (ADR 0069
	// decision 3). Empty takes the runner family's artifact (see
	// config.artifact).
	boxArtifact string

	// driver selects the Go Driver strategy (ADR 0009). Empty defaults to
	// "claude", matching the nix side's default.
	driver string

	// driverSessionCacheDir is the in-box mount target for the selected
	// Driver's session-state dir (ADR 0009), nix-baked at wrap time. Empty
	// when the Driver declares no session-state dir.
	driverSessionCacheDir string

	// credentialDir is the host dir mounted at /credentials. Only bootstrap
	// sets it, on its own copy of the config (see startPiModelsToken).
	credentialDir string

	// registryProxyRoutes is the resolved registry-proxy route table (ADR 0045,
	// issue #3139). inputdoc.Knobs's RegistryProxyRoutesFile carries only a TOML
	// path, never a credential value; bootstrap resolves it exactly once via
	// buildRegistryProxyRoutes. Nil when the registry proxy is off entirely.
	registryProxyRoutes []registryproxy.Route
	// registryProxyBinding is the routes file's Binding variant (ADR 0079).
	registryProxyBinding registryvocab.Binding

	// boxEnvVars is the space-separated list of env var names forwarded into
	// each Box container. The nix-rendered preamble sets it from the schema's
	// boxEnv=true entries, so the Go source never enumerates them by hand.
	boxEnvVars string

	// dispatchKind is nil (doctor, reconcile, preview, none of which dispatch)
	// or a dispatch kind descriptor (ADR 0022, issue #3872). Set
	// via applyDispatchKind, never read from the environment directly: it is
	// operator intent carried by which subcommand launched, not a config knob.
	dispatchKind *dispatchkind.Descriptor

	// workLabel is the operator's configured work LABEL, captured by
	// applyDispatchKind before its swap blanks c.Label for a label-less
	// family (butler, ADR 0056). Butler promotion reads it (issue #4054).
	// It is the configured LABEL only when applyDispatchKind runs on a fresh
	// loadConfig(); a second application captures the prior kind's label.
	workLabel string

	// selfContained is the research kind's no-repo sub-mode (issue #2202,
	// --self-contained): the Box clones no repo and explores none, and startup
	// validation permits the no-REPO_SLUG/no-GH_TOKEN configuration. validate
	// rejects it for any other kind.
	selfContained bool

	// otherFamilyInProgressLabels are every other Dispatch kind's in-progress
	// labels, set by applyDispatchKind (issue #3541). queryOpenIssues skips an
	// issue carrying any, so a researcher and a worker never share an issue.
	// Blank labels are dropped and a label two families share is listed once.
	otherFamilyInProgressLabels []string
}

// issueRouted reports whether an ISSUE_ROUTE is set; the Box's route gate and
// the required REPO_SLUG check both key off it.
func (c config) issueRouted() bool { return c.IssueRoute != "" }

// kind is c.dispatchKind, reading a nil one (doctor, reconcile, preview,
// none of which dispatch) as the default kind.
func (c config) kind() *dispatchkind.Descriptor {
	if c.dispatchKind == nil {
		return dispatchkind.Default
	}
	return c.dispatchKind
}

// ledgerKind is the Ledger-keyed kind whose knobs the engine reads: c's own
// when it is one, else the default (doctor and zero configs carry a nil or
// issue-keyed kind).
func (c config) ledgerKind() *dispatchkind.Descriptor {
	if k := c.dispatchKind; k != nil && k.Keying.LedgerKeyed() {
		return k
	}
	return dispatchkind.DefaultLedger
}

// artifact resolves c.boxArtifact to the freshness adapter that owns how the
// Box artifact is identified, named, and diagnosed. An unset BOX_ARTIFACT takes
// the runner family's artifact, so a RUNNER_KIND=bwrap run without the key is
// not compared as an OCI image; an unknown BOX_ARTIFACT is an error rather than
// a silent OCI default.
func (c config) artifact() (freshness.Artifact, error) {
	name := c.boxArtifact
	if name == "" {
		fam, err := runner.DescriptorFor(c.runnerKind)
		if err != nil {
			return freshness.Artifact{}, err
		}
		name = fam.Artifact
	}
	return freshness.LookupArtifact(name)
}

// runnerNetworkMode is c.NetworkMode as runner's typed NETWORK_MODE;
// inputdoc.Knobs keeps the generated field a plain string.
func (c config) runnerNetworkMode() runner.NetworkMode {
	return runner.NetworkMode(c.NetworkMode)
}

// applyDispatchKind sets c's dispatchKind and swaps the four lifecycle labels
// to kind's family via forge.FamilyLabels. Only work's family is configurable;
// research's is fixed, since its CI workflow and prompt key off the names, and
// leaves completeLabel blank, as its verdict goes through
// IssueTracker.CompleteVerdict. The configured work labels are captured before
// the swap: another family's in-progress label may be one (#3541), and
// c.workLabel keeps LABEL after butler's family blanks c.Label. An
// UnclaimedGate kind keeps completeLabel: its merged patch PR completes the
// finding (ADR 0057, issue #4076).
func applyDispatchKind(c config, kind *dispatchkind.Descriptor) config {
	c.dispatchKind = kind
	configuredWork := forge.DispatchLabels{
		Dispatchable: c.Label,
		InProgress:   c.InProgressLabel,
		Complete:     c.CompleteLabel,
		Failed:       c.FailedLabel,
	}

	c.workLabel = configuredWork.Dispatchable

	ownFamily := c.kind().Labels
	own := forge.FamilyLabels(ownFamily, configuredWork)
	c.Label = own.Dispatchable
	c.InProgressLabel = own.InProgress
	c.CompleteLabel = own.Complete
	c.FailedLabel = own.Failed

	if c.kind().UnclaimedGate {
		c.CompleteLabel = configuredWork.Complete
	}

	c.otherFamilyInProgressLabels = nil
	for _, d := range dispatchkind.All {
		// Compares two descriptors' families, never a tag constant, so the
		// kind-axis guard allows it (kindaxes_guard_test.go).
		if d.Labels == ownFamily {
			continue
		}
		label := forge.FamilyLabels(d.Labels, configuredWork).InProgress
		if label == "" || containsLabel(c.otherFamilyInProgressLabels, label) {
			continue
		}
		c.otherFamilyInProgressLabels = append(c.otherFamilyInProgressLabels, label)
	}
	return c
}

type issue struct {
	number   string
	title    string
	priority forge.Priority
	body     string
}

// newIssue is the sole conversion point from forge.Issue to the launcher's
// local issue type; build an issue through this rather than hand-copying
// fields (issue #2925).
func newIssue(fi forge.Issue) issue {
	return issue{number: fi.Number, title: fi.Title, priority: fi.Priority, body: fi.Body}
}

func loadConfig(connectors *connectorruntime.Runtime) config {
	sc := loadSchemaConfig()

	art := docArtifacts()
	shared := art.Shared
	runtime := shared.Runtime.String()
	// No runtime-name fallback: the nix pipeline always renders RUNNER_KIND
	// alongside RUNTIME (issue #2538). A direct binary invocation with no
	// --input document gets "", which runner.Lookup resolves to the OCI family.
	runnerKind := shared.RunnerKind.String()
	// loadConfig runs from several call sites, so mainRun prints the warning
	// once instead.
	driver, _ := resolveDriver()

	cfg := config{
		Knobs:      sc,
		connectors: connectors,
		artifacts:  art,

		flakeLauncherAttr:  shared.FlakeLauncherAttr.String(),
		loadedLauncherHash: shared.LauncherCurrencyHash.String(),
		runtime:            runtime,
		runnerKind:         runnerKind,
		boxArtifact:        shared.BoxArtifact.String(),
		driver:             driver,

		driverSessionCacheDir: shared.DriverSessionCacheDir.String(),

		boxEnvVars: shared.BoxEnvVars.String(),
	}

	// Only the document's runner family part is set; the other family's
	// fields stay empty.
	if b := art.Bwrap; b != nil {
		cfg.imageTag = b.ImageTag.String()
		cfg.flakeImageAttr = b.FlakeImageAttr.String()
	}
	if o := art.OCI; o != nil {
		cfg.imageTag = o.ImageTag.String()
		cfg.flakeImageAttr = o.FlakeImageAttr.String()
	}
	return cfg
}

// capabilitySignals bundles the four capability bits nix resolves per
// CODE_FORGE/ISSUE_TRACKER pairing (lib/backends/default.nix).
type capabilitySignals struct {
	hostMediatedRemote bool
	// outboxRelayCapable has no production reader: dispatch reads
	// cfg.ForgeDescriptor.OutboxRelayCapable instead. Kept only so this
	// struct mirrors the four rendered artifacts the doc-trust branch below
	// needs all of (issue #2527).
	outboxRelayCapable      bool
	inBoxUnreachableTracker bool
	fullyLocal              bool
}

// documentPairing reports whether the document baked the pairing in effect, so
// its artifacts describe it; a runtime override, or no document, does not match.
func documentPairing(codeForge, issueTracker string) bool {
	docForge, forgeOK := launcherInput.Setting("CODE_FORGE")
	docTracker, trackerOK := launcherInput.Setting("ISSUE_TRACKER")
	return forgeOK && trackerOK && codeForge == docForge && issueTracker == docTracker
}

// resolveCapabilitySignals returns the capability signals for the pairing in
// effect this run. The document's artifacts describe the pairing baked in at
// build time, so a runtime override, or no document, falls back to a registry
// lookup on the resolved names. The trust branch needs all four keys, so a
// partial render falls back too (issue #2527).
func resolveCapabilitySignals(codeForge, issueTracker string) capabilitySignals {
	if documentPairing(codeForge, issueTracker) {
		a := launcherInput.Artifacts.Shared
		hostMediatedRemote, hostMediatedRemotePresent := a.HostMediatedRemote.LookupBool()
		outboxRelayCapable, outboxRelayCapablePresent := a.OutboxRelayCapable.LookupBool()
		inBoxUnreachableTracker, inBoxUnreachableTrackerPresent := a.InBoxUnreachableTracker.LookupBool()
		fullyLocal, fullyLocalPresent := a.FullyLocal.LookupBool()
		if hostMediatedRemotePresent && outboxRelayCapablePresent && inBoxUnreachableTrackerPresent && fullyLocalPresent {
			return capabilitySignals{
				hostMediatedRemote:      hostMediatedRemote,
				outboxRelayCapable:      outboxRelayCapable,
				inBoxUnreachableTracker: inBoxUnreachableTracker,
				fullyLocal:              fullyLocal,
			}
		}
	}
	codeForgeRow, _ := forgeStrategy(codeForge)
	trackerRow, _ := trackerStrategy(issueTracker)
	hostMediatedRemote := codeForgeRow.HostMediatedRemote
	inBoxUnreachableTracker := trackerRow.InBoxUnreachableTracker
	return capabilitySignals{
		hostMediatedRemote:      hostMediatedRemote,
		outboxRelayCapable:      codeForgeRow.OutboxRelayCapable,
		inBoxUnreachableTracker: inBoxUnreachableTracker,
		fullyLocal:              hostMediatedRemote && inBoxUnreachableTracker,
	}
}

// resolveTrackerAndForgeSignals returns the tracker-axis and forge-backend
// signals for the pairing in effect this run, with resolveCapabilitySignals's
// trust-then-fallback shape and for the same reason: an operator can override
// ISSUE_TRACKER/CODE_FORGE at dispatch time, away from what the document baked
// in at image-build time (issue #2527, issue #2533).
func resolveTrackerAndForgeSignals(codeForge, issueTracker string) (read, write, filer, forge string) {
	if documentPairing(codeForge, issueTracker) {
		a := launcherInput.Artifacts.Shared
		readV, readOK := a.TrackerAxisRead.Lookup()
		writeV, writeOK := a.TrackerAxisWrite.Lookup()
		filerV, filerOK := a.TrackerAxisFiler.Lookup()
		forgeV, forgeOK := a.ForgeBackend.Lookup()
		if readOK && writeOK && filerOK && forgeOK {
			return readV, writeV, filerV, forgeV
		}
	}
	read, write, filer = backend.TrackerAxisSignals(issueTracker)
	return read, write, filer, backend.ForgeBackendSignal(codeForge)
}

type agentPresence struct {
	filerEnabled, workerProvisioned, scoutProvisioned bool
}

// resolveAgentPresenceSignals returns the roster and orchestration gate
// signals for this run, with independent trust gates rather than one spanning
// all three (issue #2527, #2533): the gates differ in override semantics.
func resolveAgentPresenceSignals(drivers *driver.Set, driverName string) agentPresence {
	var filerEnabled, workerProvisioned, scoutProvisioned bool
	filerModel := resolvedKnob("FILER_MODEL")
	workerModel := resolvedKnob("WORKER_MODEL")
	scoutModel := resolvedKnob("SCOUT_MODEL")

	filerEnabled = filerModel != ""

	// A Driver with provider-namespaced model ids (driver.Set.ProviderNamespacedModels,
	// generated from the Nix Driver fact) drops a WORKER_MODEL without a "/" the
	// way lib/mkHarness.nix's rosterWithoutBareWorker drops a bare worker (issues
	// #5331, #5338). This no-document fallback sees WORKER_MODEL alone because no
	// roster reaches Go without the document. The Filer and scout skip this branch
	// because such a Driver provisions them like any other, so a non-empty
	// FILER_MODEL or SCOUT_MODEL decides their fallback (issue #5330) — see
	// lib/mkHarness.nix's scoutProvisioned comment.
	if drivers.ProviderNamespacedModels(driverName) {
		workerProvisioned = strings.Contains(workerModel, "/")
	} else {
		workerProvisioned = workerModel != ""
	}
	scoutProvisioned = scoutModel != ""
	a := launcherInput.Artifacts.Shared
	filerV, filerOK := a.FilerEnabled.LookupBool()
	workerV, workerOK := a.WorkerProvisioned.LookupBool()
	if filerOK && workerOK {
		// Both are fixed eval-time bakes of the roster, so a dispatch-time
		// FILER_MODEL/WORKER_MODEL override cannot change the roster the box
		// actually gets. Trust them whenever present, without checking the
		// live models against the document's baked Settings.
		filerEnabled = filerV
		workerProvisioned = workerV
	}
	// Its own gate, not folded into filerOK/workerOK: a document baked
	// before issue #3157 carries the roster pair but no SCOUT_PROVISIONED
	// key, and that skew must fall back for scout alone rather than defeat
	// trust in the still-present pair.
	if scoutV, scoutOK := a.ScoutProvisioned.LookupBool(); scoutOK {
		scoutProvisioned = scoutV
	}

	return agentPresence{
		filerEnabled:      filerEnabled,
		workerProvisioned: workerProvisioned,
		scoutProvisioned:  scoutProvisioned,
	}
}

func validate(c config) error {
	if c.selfContained && c.kind().Prompts.SelfContainedBase == "" {
		return fmt.Errorf("--self-contained is only valid for the research dispatch kind")
	}
	// internal/launcherchecks' RequiredKnobChecks decide when REPO_SLUG and
	// GH_TOKEN are required (noRepoResearch holds the exemption both share).
	if err := doctor.RunRequiredFailFast(launcherRequiredKnobChecks(c)); err != nil {
		return err
	}
	before, after := splitChoiceKnobRegistry(choiceKnobRegistry)
	if err := validateChoiceKnobsFailFast(c, before); err != nil {
		return err
	}
	if err := doctor.RunRequiredFailFast(launcherCrossKnobChecks(c)); err != nil {
		return err
	}
	if err := validateChoiceKnobsFailFast(c, after); err != nil {
		return err
	}
	if _, err := forge.ParseResearchVerdicts(c.ResearchVerdicts); err != nil {
		return err
	}
	return validateIssueRoute(c)
}

// validateConfig runs validate's configuration-correctness checks minus the
// runtime prerequisite (doctor prints it on its own advisory line, #2561;
// folding it in breaks cmdDoctor's exit-2 classification, #2569) and minus
// --self-contained (cmdDoctor always passes false). It joins every failure so
// cmdDoctor names them all at once.
func validateConfig(c config) error {
	return validateConfigChecks(c, doctorExtraChecks(c))
}

// validateConfigChecks is validateConfig over a caller-supplied checks slice,
// so readContext.validation() can pass doctorCheckSets(c)'s memoized classify
// half (issue #3144) instead of fresh Probes that would Peek independently of
// runDoctor's. The error carries each failing row's Remedy (issue #2886), and
// doctor.Blocking, not a bare Required-and-failing test, decides failure, so a
// degraded row stays advisory.
func validateConfigChecks(c config, checks []doctor.Check) error {
	var errs []error
	for _, r := range doctor.RunChecks(checks) {
		if doctor.Blocking(r) {
			errs = append(errs, doctor.WithRemedy(r))
		}
	}
	// A removed-knobs row already reports a removed choice set in the
	// environment or document; the walk covers the rest (a flag), and all of
	// it when the caller's checks omit that row.
	rows := choiceKnobRegistry
	if slices.ContainsFunc(checks, func(ch doctor.Check) bool { return ch.Name == removedKnobsCheckName }) {
		rows = slices.DeleteFunc(slices.Clone(rows), func(r choiceKnobRow) bool {
			return setsRemovedChoice(r.Env, r.Value(c))
		})
	}
	errs = append(errs, validateChoiceKnobsErrors(c, rows)...)
	if _, err := forge.ParseResearchVerdicts(c.ResearchVerdicts); err != nil {
		errs = append(errs, err)
	}
	if err := validateIssueRoute(c); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// repoBanner formats the "repo: ... merge-mode: ..." line preview and run
// print at the top of a dispatch. The repo segment is omitted when repoSlug is
// empty, the fully-local case where no target repo exists.
func repoBanner(c config) string {
	if c.RepoSlug == "" {
		return fmt.Sprintf("merge-mode: %s", c.MergeMode)
	}
	return fmt.Sprintf("repo: %s  merge-mode: %s", c.RepoSlug, c.MergeMode)
}

// dispatchLabels builds the DispatchLabels mapping from loaded config.
// Recoverable is a fixed literal, not env-sourced: it applies only to
// push-only runs on the local Issue Tracker (its backend row sets
// RecoverableState, #8010) and is stored as a local frontmatter marker, never
// a real GitHub label (#2254). Ambiguous is a real GitHub label but is fixed
// too, since issue #2275 does not ask for it to be configurable.
func dispatchLabels(c config) forge.DispatchLabels {
	return forge.DispatchLabels{
		Dispatchable: c.Label,
		InProgress:   c.InProgressLabel,
		Complete:     c.CompleteLabel,
		Failed:       c.FailedLabel,
		Recoverable:  "agent-recoverable",
		Ambiguous:    "agent-ambiguous-spec",
	}
}

// settledLabels is the set of labels this run's own settle writes, for the
// shutdown gate. Ambiguous counts only for a kind whose Box can emit it:
// research reports unclear as a verdict label and its CI claim leaves
// work-family labels, so an agent-ambiguous-spec there is not this run's
// settle. The recover CLI and the daemon's recover child both bootstrap as
// Work, so both keep Ambiguous.
// Research settles through CompleteVerdict, so its verdict labels count too:
// forge.TransitionRemoveLabels strips them on a claim, so one on an in-flight
// issue is this run's own settle.
func settledLabels(c config) []string {
	dl := dispatchLabels(c)
	if !slices.Contains(c.kind().Statuses, outcome.StatusAmbiguous) {
		dl.Ambiguous = ""
	}
	return forge.SettledLabels(dl, researchVerdictLabels(c))
}

// researchVerdictLabels returns the configured verdict-label mapping
// (RESEARCH_VERDICTS) for the research kind, or the zero value for work. Only
// ResearchSettle calls CompleteVerdict, so a zero value is inert for work.
func researchVerdictLabels(c config) forge.VerdictLabels {
	switch c.kind().Tracker {
	case dispatchkind.TrackerResearch:
		vl, err := forge.ParseResearchVerdicts(c.ResearchVerdicts)
		if err != nil {
			// validate() already rejects a malformed set before this is
			// reached; fall back to the compiled default set.
			return forge.ResearchVerdictLabels()
		}
		return vl
	}
	return forge.VerdictLabels{}
}

// newIssueTracker returns the IssueTracker adapter selected by ISSUE_TRACKER
// (default "github"), carrying c.dispatchKind's label and verdict families
// (ADR 0022); a registered tracker Connector row resolves to the generic
// Connector backend. An unregistered name or constructor-less Strategy is
// unreachable post-validate and panics; a constructor error (a Connector that
// will not load) is the caller's.
func newIssueTracker(c config) (forge.IssueTracker, error) {
	s, ok := backendkit.Resolve(c.IssueTracker, launcherBackendRows)
	if !ok || s.NewIssueTracker == nil {
		panic(fmt.Sprintf("newIssueTracker: ISSUE_TRACKER=%q is not a registered tracker (validate should have rejected it)", c.IssueTracker))
	}
	return s.NewIssueTracker(backendShared(c), c.knobLookup)
}

// issueReader builds the Signal socket's host issue reader over the Dispatch's
// tracker. The scope comes from resolved config, never the request (ADR
// 0052); a tracker with none gets no reader. A tracker that has a read scope
// hook but resolved none is a misconfiguration: the warning reports it, and the
// unset BOX_SIGNAL_ISSUE_READ makes the prompt withhold the verb.
func issueReader(c config, it forge.IssueTracker, warn io.Writer) signalsocket.IssueReader {
	s, ok := trackerStrategy(c.IssueTracker)
	if !ok {
		return nil
	}
	scope := s.IssueReadScopeOf(backendShared(c), c.knobLookup)
	if scope == "" {
		if s.IssueReadScope != nil {
			fmt.Fprintf(warn, "    ?? signal issue read disabled: %s tracker has no read scope (check its project knobs)\n", c.IssueTracker)
		}
		return nil
	}
	return signalsocket.NewTrackerIssueReader(it, scope, warn)
}

// issueSearcher builds the issue-search verb's searcher over the tracker
// capability resolved in caps. It is served only where the issue verb is
// (reader non-nil, i.e. a read scope resolved); the search's own scope comes
// from the already-scoped capability, not from reader. A tracker that cannot
// search gets none. The nil is returned explicitly: a typed-nil wrapper would
// defeat the handler's nil check.
func issueSearcher(reader signalsocket.IssueReader, caps forge.Capabilities, warn io.Writer) signalsocket.IssueSearcher {
	if reader == nil || caps.IssueSearcher == nil {
		return nil
	}
	return signalsocket.NewTrackerIssueSearcher(caps.IssueSearcher, warn)
}

// issueScope names where the tracker's issues live for the discovery lines:
// the tracker's own scope when its Strategy has one, else the repo slug.
func issueScope(c config) string {
	if s, ok := trackerStrategy(c.IssueTracker); ok {
		return s.IssueScopeText(backendShared(c), c.knobLookup)
	}
	return c.RepoSlug
}

// newCodeForge returns the CodeForge adapter for the CODE_FORGE row
// forgeStrategy resolves (validCodeForgeNames lists every accepted name).
// parent is only the local seam's Integration-branch key (ADR 0033, issue
// #1734); other forges ignore it. A name resolving to no code forge panics
// (unreachable post-validate); a constructor error is returned, since a
// Connector row can fail at runtime.
func newCodeForge(c config, parent local.SanitizedParent, it forge.IssueTracker) (forge.CodeForge, error) {
	s, ok := backendkit.Resolve(c.CodeForge, launcherBackendRows)
	if !ok || s.NewCodeForge == nil {
		panic(fmt.Sprintf("newCodeForge: CODE_FORGE=%q is not a registered code forge (validate should have rejected it)", c.CodeForge))
	}
	return s.NewCodeForge(backendShared(c), c.knobLookup, parent, it)
}

// dispatchCompletionBanner returns the forge-aware end-of-dispatch line shared
// by the single/wave and continuous paths (issue #1733). Undelivered settled
// dispatches are named in a forge-neutral line, since a merge-blocked one may
// or may not have pushed or opened a PR (issue #5145); undecided settles
// (reclaimed, abandoned) are not counted. A descriptor's CompleteBanner
// replaces the Code Forge's landing claim (issue #5164).
func dispatchCompletionBanner(c config, outcomes []settle.DispatchOutcome) string {
	allLandedLine := forgeLandedLine(c)
	if phrase := c.kind().CompleteBanner; phrase != "" {
		allLandedLine = "==> all agents finished — " + phrase + ".\n"
	}
	var missed []string
	for _, o := range outcomes {
		if o.Delivered() {
			continue
		}
		label := o.Key.String()
		if !o.Key.IsChore() {
			label = "#" + label
		}
		missed = append(missed, fmt.Sprintf("%s (%s)", label, dispatchrecord.ReasonBanner(o.Reason())))
	}
	if len(missed) == 0 {
		return allLandedLine
	}
	return fmt.Sprintf("==> all agents finished — %d of %d dispatches did not deliver: %s.\n", len(missed), len(outcomes), strings.Join(missed, ", "))
}

// forgeLandedLine is the all-delivered banner for a kind that lands code.
func forgeLandedLine(c config) string {
	s, ok := forgeStrategy(c.CodeForge)
	if !ok || s.LandedBanner == nil {
		// validate restricts c.CodeForge to a registered Code Forge, so a
		// backend missing its banner fails loud here rather than printing a
		// blank clause.
		panic(fmt.Sprintf("no landed banner for CODE_FORGE=%q", c.CodeForge))
	}
	return fmt.Sprintf("==> all agents finished — %s.\n", s.LandedBanner(backendShared(c)))
}

// runnerConfig builds the runner.Config a runner adapter needs. Shared by every
// runner-building command, `build` included; build never calls Run, so leaving
// PromptDir/SkillsDir populated is harmless there.
func runnerConfig(c config) runner.Config {
	return runner.Config{
		Runtime:     c.runtime,
		NetworkMode: c.runnerNetworkMode(),
		PidsLimit:   c.PidsLimit,
		MemoryLimit: c.MemoryLimit,
		MaxParallel: c.MaxParallel,
		Revision:    revision,
		MountParams: runner.MountParams{
			PromptDir:             c.SpindriftPromptDir,
			SkillsDir:             c.SpindriftSkillsDir,
			DriverSessionCacheDir: c.driverSessionCacheDir,
			CredentialDir:         c.credentialDir,
		},
	}
}

// runnerForKind builds the run-time runner for c.runnerKind through the runner
// registry; an unregistered kind is an error. Keyed solely on c.runnerKind
// (issue #2538), never c.runtime, which also carries operator-facing runtime
// names that aren't a runner family literally.
func runnerForKind(c config, rc runner.Config, pwd string) (runner.Runner, error) {
	return runner.New(c.runnerKind, rc, c.artifacts, c.knobLookup, pwd)
}

// buildRunnerForKind is runnerForKind's `launcher build` counterpart, using
// the family's NewBuild constructor. It also returns the Strategy, whose
// EnsureConnectorSandbox hook build calls after EnsureReady.
func buildRunnerForKind(c config, rc runner.Config, pwd string) (runner.Strategy, runner.Runner, error) {
	s, err := runner.Lookup(c.runnerKind)
	if err != nil {
		return runner.Strategy{}, nil, err
	}
	r, err := s.NewBuild(rc, c.artifacts, c.knobLookup, pwd)
	return s, r, err
}

// localBaseBranchResolver returns resolveBoxEnvVar, except that under
// CODE_FORGE=local it forwards BASE_BRANCH as the seam's Integration branch
// (integration/<parent>, ADR 0033) once cf.BranchExists confirms it, so a Box
// builds on whatever has landed so far (issue #1700). That ref only appears
// once some seam lands, so it falls back to c.BaseBranch until then.
func localBaseBranchResolver(c config, it forge.IssueTracker, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) func(num, name string) string {
	if !caps.ForgeDescriptor.HostMediatedRemote {
		return func(_, name string) string { return resolveBoxEnvVar(name) }
	}
	return func(num, name string) string {
		if name == "BASE_BRANCH" {
			// Resolved per call, never cached: a later seam in the same continuous
			// run must see integration/<parent> as it stands then, and each num may
			// resolve to a different parent (issue #1734). lw seals the parent value
			// CodeForgeForIssue and Surface also read (#1810).
			integrationBranch := local.IntegrationBranch(lw.ResolveParent(num))
			exists, err := cf.BranchExists(integrationBranch)
			switch {
			case err == nil && exists:
				return integrationBranch
			case err != nil:
				fmt.Printf("!! BASE_BRANCH: checking %s: %v; falling back to %s\n", integrationBranch, err, c.BaseBranch)
			default:
				// A blocker-free seam legitimately seeds from base on first dispatch.
				// A seam with blockers should have been held by the #2130 readiness
				// gate until they landed here, so reaching here means one slipped
				// through onto bare base: say so loudly.
				deps, derr := forge.DepsOf(it, num)
				// A cross-repo blocker never lands on the integration branch.
				landable := 0
				for _, d := range deps {
					if _, _, _, foreign := forge.ForeignRef(d.ID); !foreign {
						landable++
					}
				}
				switch {
				case derr != nil:
					fmt.Printf("!! BASE_BRANCH: seam #%s: checking blockers: %v; integration branch %s does not exist, falling back to %s -- cannot confirm the #2130 readiness gate held a blocked seam\n", num, derr, integrationBranch, c.BaseBranch)
				case landable > 0:
					fmt.Printf("!! BASE_BRANCH: seam #%s has %d blocker(s) but its integration branch %s does not exist; falling back to %s -- the #2130 readiness gate should have held this seam rather than seeding it onto bare base\n", num, landable, integrationBranch, c.BaseBranch)
				}
			}
		}
		return resolveBoxEnvVar(name)
	}
}

// hostGitConfigResolver wraps next, answering every hostGitConfigKey schema
// member from loadConfig's startup snapshot (issue #5333), so Box and host
// commits carry one identity for the process's lifetime. An empty snapshot
// stays empty, so the Box's GIT_USER_NAME guard still fires.
func hostGitConfigResolver(c config, next func(num, name string) string) func(num, name string) string {
	return func(num, name string) string {
		if v, ok := c.HostGitConfigValue(name); ok {
			return v
		}
		return next(num, name)
	}
}

// retryPolicy builds the transient-retry tuning once, so dispatchConfig,
// settleConfig, and wavesConfig share one value instead of each converting the
// same three ints (issue #2928).
func retryPolicy(c config) retry.Policy {
	return retry.Policy{
		Max:    c.TransientRetryMax,
		Unit:   time.Duration(c.TransientBackoffSecs) * time.Second,
		Jitter: time.Duration(c.HoldJitterSecs) * time.Second,
	}
}

// dispatchConfig builds the subset of config a dispatch.Factory needs. caps
// arrives pre-resolved, so this skips resolveCapabilitySignals's loaded-doc
// path; an --input document that contradicts the registry is an accepted gap
// (#3062, #2947).
func dispatchConfig(c config, pwd string, it forge.IssueTracker, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) dispatch.Config {
	trackerAxisRead, trackerAxisWrite, trackerAxisFiler, forgeBackend := resolveTrackerAndForgeSignals(c.CodeForge, c.IssueTracker)
	presence := resolveAgentPresenceSignals(c.connectors.Drivers(), c.driver)
	reviewModel, _ := launcherInput.Flag("REVIEW_MODEL")
	reviewEffort, _ := launcherInput.Flag("REVIEW_EFFORT")
	reader := issueReader(c, it, os.Stderr)
	// Nil unless the knob is on and the forge can read threads, so a default
	// run makes no review read (ADR 0080).
	var prReviewText func(forge.OpenPR) (forge.PRReviewSnapshot, error)
	if trr := caps.PRReviewReader; c.PrReviewFeedback && trr != nil {
		// The PR arrives already resolved by the Box's single open-PR lookup;
		// resolving it again here would be a second forge read per Box.
		prReviewText = func(pr forge.OpenPR) (forge.PRReviewSnapshot, error) {
			if !pr.Found {
				return forge.PRReviewSnapshot{}, nil
			}
			// No PRForge means no head to compare, so every summary is tagged stale.
			var head string
			if pf := caps.PRForge; pf != nil {
				var err error
				if head, err = pf.HeadCommitSHA(pr.URL); err != nil {
					return forge.PRReviewSnapshot{}, err
				}
			}
			snap, err := forge.PRReviewText(trr, pr.URL, head, c.PrReviewBotFeedback, os.Stderr)
			// A routed Connector row without forge.reviewThreads still satisfies the reader statically.
			if errors.Is(err, backendkit.ErrUnsupported) {
				fmt.Fprintln(os.Stderr, "warning: PR_REVIEW_FEEDBACK is on but the forge Connector does not declare forge.reviewThreads; no PR review text is read")
				return forge.PRReviewSnapshot{}, nil
			}
			return snap, err
		}
	}
	return dispatch.Config{
		BoxEnvVars: c.boxEnvVars,
		Drivers:    c.connectors.Drivers(),
		ResolveEnv: hostGitConfigResolver(c, localBaseBranchResolver(c, it, lw, cf, caps)),
		// The explicit flag only, not resolvedKnob (issue #3171): document and
		// schema-default values already reached the baked roster at eval time,
		// and re-forwarding them would override it.
		ReviewModelOverride:      reviewModel,
		ReviewEffortOverride:     reviewEffort,
		Kind:                     c.kind().Name,
		SelfContained:            c.selfContained,
		ForgeDescriptor:          caps.ForgeDescriptor,
		TrackerDescriptor:        caps.TrackerDescriptor,
		TrackerAxisRead:          trackerAxisRead,
		TrackerAxisWrite:         trackerAxisWrite,
		TrackerAxisFiler:         trackerAxisFiler,
		ForgeBackend:             forgeBackend,
		FilerEnabled:             presence.filerEnabled,
		IssueRouted:              c.issueRouted(),
		WorkerProvisioned:        presence.workerProvisioned,
		ScoutProvisioned:         presence.scoutProvisioned,
		Policy:                   retryPolicy(c),
		Stamp:                    dispatchStamp(reviewModel),
		DriverSessionCacheDir:    c.driverSessionCacheDir,
		RegistryProxyRoutes:      c.registryProxyRoutes,
		RegistryProxyBinding:     c.registryProxyBinding,
		RegistryProxyRewriteRows: ecosystem.ResponseRewriteRows(ecosystem.Registered()),
		SignalCarrier:            c.SignalCarrier,
		SeedMirror:               seedMirrorHook(c, pwd, caps.MirrorSeeder),
		NetworkMode:              c.runnerNetworkMode(),
		// forge.ResolveOpenPR (issue #565) keeps a zero-exit rate-limited retry
		// from re-running a box whose work already landed a PR. It is also the
		// one lookup behind BOX_HOST_OPEN_PR and the PR review hook.
		OpenPRForIssue: func(number string) (forge.OpenPR, error) {
			return forge.ResolveOpenPR(cf, forge.AgentBranchName(c.BranchPrefix, number))
		},
		IssueTextFor: func(number string) (string, error) {
			return forge.IssueText(it, number, os.Stderr)
		},
		PRReviewTextFor: prReviewText,
		IssueReader:     reader,
		IssueSearcher:   issueSearcher(reader, caps, os.Stderr),
	}
}

// newDispatchFactory constructs the dispatch.Factory for one top-level
// dispatch entry point. A driver-cache failure degrades to no cache, since the
// cache is a resume optimization (issue #427). A Driver load failure is fatal:
// validate already rejected an unknown DRIVER, so it is a Connector that failed
// to load, with no native fallback.
func newDispatchFactory(c config, pwd string, r runner.Runner, it forge.IssueTracker, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) (*dispatch.Factory, error) {
	drv, err := c.connectors.Drivers().New(c.driver)
	if err != nil {
		return nil, err
	}
	cfg := dispatchConfig(c, pwd, it, lw, cf, caps)
	f, err := dispatch.NewFactory(cfg, pwd, r, drv, dispatch.RealClock())
	if err != nil {
		fmt.Fprintf(os.Stderr, "==> driver cache unavailable (%v) -- fix boxes will cold-start\n", err)
	}
	return f, nil
}

// settleConfig builds the subset of config a settle.Settle needs. Only a Code
// Forge implementing forge.BundleRelay consults OutboxDir (issue #1918).
// CodeForgeForIssue resolves a per-issue instance for CODE_FORGE=local (ADR
// 0033, issue #1734) and returns cf unchanged otherwise, so a substituted cf is
// honored. caps is not re-resolved with it: substitute both or neither.
func settleConfig(c config, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) settle.Config {
	return settle.Config{
		Capabilities:      caps,
		BranchPrefix:      c.BranchPrefix,
		MergeMode:         c.MergeMode,
		MergeGuardPaths:   c.MergeGuardPaths,
		CompleteLabel:     c.CompleteLabel,
		DispatchLabel:     c.workLabel,
		MergePollInterval: c.MergePollInterval,
		MergePollTimeout:  c.MergePollTimeout,
		MaxFixAttempts:    c.MaxFixAttempts,
		Unclaimed:         c.kind().UnclaimedGate,
		FindingLabel:      c.kind().FindingLabel,
		MaxRebaseAttempts: c.MaxRebaseAttempts,
		// Policy reuses dispatch's transient-retry tuning rather than a second
		// knob pair (issue #2095, #2325, #2928); it covers the rebase-push
		// backoff and the merge-transient retry cap, which is not
		// MaxRebaseAttempts, a merge-conflict budget. settle.New fills Clock.
		Policy:             retryPolicy(c),
		MaxBudgetTokens:    c.MaxBudgetTokens,
		MaxBudgetUSD:       c.MaxBudgetUSD,
		PreflightStaleBase: c.PreflightStaleBase,
		OutboxDir:          lw.OutboxDir,
		LogPath:            primaryLogPath,
		ClearReleaseRecord: clearReleaseRecord,
		CodeForgeForIssue: func(num string) forge.CodeForge {
			if !caps.ForgeDescriptor.HostMediatedRemote {
				return cf
			}
			return lw.CodeForgeForIssue(num)
		},
		BaseBranch: c.BaseBranch,
	}
}

// localloopConfig builds the subset of config a localloop.Wire needs. Every
// settleConfig and surfaceAfterDispatch site shares it, so they cannot drift on
// which Accumulation repo, base branch, or git identity a seam lands through.
func localloopConfig(c config) localloop.Config {
	return localloop.Config{
		AccumulationRepoDir: c.hostRepoDir(),
		BaseBranch:          c.BaseBranch,
		GitUserName:         c.GitUserName,
		GitUserEmail:        c.GitUserEmail,
	}
}

// newSettlers constructs the one settler for a dispatch entry point, reused
// across every issue in it, and returns it in the slot its strategy names: the
// merge gate for work, recover and the Butler's SettleLedger (its patch PRs,
// via settleConfig's Unclaimed, issue #4076), or research's ResearchSettle.
// This is the only switch on the Settle axis;
// TestNewSettlers_EveryStrategyYieldsExactlyOneSettler checks it is
// exhaustive. merge is the concrete *settle.Settle so a test can read its
// Registry: nil-check it before storing it in a settle.MergeSettler, or a nil
// pointer becomes a non-nil interface. The termination registry comes out of
// the settler; see launchContext.terminated.
func newSettlers(strategy dispatchkind.Settle, c config, it forge.IssueTracker, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) (merge *settle.Settle, verdict *settle.ResearchSettle, terminated *terminate.Registry, err error) {
	switch strategy {
	case dispatchkind.SettleMerge, dispatchkind.SettleLedger:
		s := settle.New(settleConfig(c, lw, cf, caps), it, cf)
		return s, nil, s.Registry(), nil
	case dispatchkind.SettleVerdict:
		vl := researchVerdictLabels(c)
		return nil, settle.NewResearchSettle(it, vl, c.kind().FindingLabel), terminate.NewRegistry(), nil
	default:
		return nil, nil, nil, fmt.Errorf("no settler wired for settle strategy %d (kind %q)", strategy, c.kind().Name)
	}
}

// wavesConfig builds the subset of config the wave engine (internal/waves)
// needs.
func wavesConfig(c config) waves.Config {
	return waves.Config{
		MaxParallel:        c.MaxParallel,
		MaxJobs:            c.MaxJobs,
		OverlapGate:        c.OverlapGate,
		SettledLabels:      settledLabels(c),
		FailedLabel:        c.FailedLabel,
		BranchPrefix:       c.BranchPrefix,
		IgnoreBlockers:     c.kind().AdviseOnly,
		Verb:               c.kind().Verb,
		ClearReleaseRecord: clearReleaseRecord,
		// The same tuning dispatch's exit-retry path and settleConfig thread
		// (issue #2866, #2928), here reaching RunContinuous's rate-limited
		// re-discover loop. RunContinuous fills Clock.
		Policy: retryPolicy(c),
	}
}

// selectiveWavesConfig builds the wave-engine config for `dispatch <nums>`.
// MAX_JOBS never applies to an explicit selection, since the operator already
// named the exact issues to run, so it is zeroed whatever the config says.
func selectiveWavesConfig(c config) waves.Config {
	cfg := wavesConfig(c)
	cfg.MaxJobs = 0
	return cfg
}

func toWaveIssues(issues []issue) []waves.Issue {
	out := make([]waves.Issue, len(issues))
	for i, iss := range issues {
		out[i] = waves.Issue{Number: iss.number, Title: iss.title, Priority: iss.priority, Body: iss.body}
	}
	return out
}

// build realizes the sandbox image or store closures, and makes the Connector
// sandbox ready, without running any agent.
func build(connectors *connectorruntime.Runtime) error {
	c := loadConfig(connectors)
	if c.runtime == "" {
		return fmt.Errorf("RUNTIME is not set")
	}
	pwd, err := os.Getwd()
	if err != nil {
		return err
	}
	rc := runnerConfig(c)
	s, r, err := buildRunnerForKind(c, rc, pwd)
	if err != nil {
		return err
	}
	if err := r.EnsureReady(); err != nil {
		return err
	}
	if s.EnsureConnectorSandbox == nil {
		return nil
	}
	return s.EnsureConnectorSandbox(rc, c.artifacts, c.knobLookup, pwd)
}

// checkAutoMergePreflight verifies that the repo allows the forge's native
// auto-merge when MERGE_MODE=auto. It is a no-op for other modes.
func checkAutoMergePreflight(c config, caps forge.Capabilities) error {
	if c.MergeMode != "auto" {
		return nil
	}
	if caps.PRForge == nil {
		return fmt.Errorf("MERGE_MODE=auto requires CODE_FORGE=%s (got %q) — auto-merge is a native PR-forge feature with no meaning off a PR forge; switch to MERGE_MODE=manual or immediate", backendkit.AutoMergeForges(backendkit.Strategies()), c.CodeForge)
	}
	canAuto, err := caps.PRForge.CanAutoMerge()
	if err != nil {
		return fmt.Errorf("MERGE_MODE=auto: auto-merge capability check failed: %w", err)
	}
	if !canAuto {
		s, _ := backendkit.ByName(c.CodeForge)
		return fmt.Errorf("MERGE_MODE=auto: the repo does not allow auto-merge%s; or switch to MERGE_MODE=manual", s.AutoMergeRemedyClause(backendShared(c)))
	}
	return nil
}

// errLaunchGateConfigInvalid wraps the misconfiguration errors of the
// config-only launch gates (gateRegistry entries without Network). It is
// distinct from bootstrap.go's errConfigInvalid because bootstrap, preview and
// recover also call these gates, and sharing it would silently move their exit
// code to 6; doctor.go maps it to exit 2 (issue #2942).
var errLaunchGateConfigInvalid = errors.New("launch gate config invalid")

// launchGateConfigError is what the config-only launch gates return. Error()
// returns only the operator-facing text, never the sentinel's, so dispatch,
// recover and preview print it verbatim; Unwrap() still exposes the sentinel
// for doctorExitCodeFor's errors.Is check.
type launchGateConfigError struct {
	msg string
}

func (e *launchGateConfigError) Error() string { return e.msg }
func (e *launchGateConfigError) Unwrap() error { return errLaunchGateConfigInvalid }

func newLaunchGateConfigError(format string, args ...any) error {
	return &launchGateConfigError{msg: fmt.Sprintf(format, args...)}
}

// checkReadOnlyCapabilityGate enforces the host-mediated Box's requirement
// (issue #1916): every Box is denied the write token, so the selected forge
// and tracker must each support host mediation. mkHarness's
// readOnlyCapabilityOk assert (issue #2526) proves this at build time; this
// gate backstops a runtime override of those knobs.
func checkReadOnlyCapabilityGate(c config) error {
	forgeRow, ok := forgeStrategy(c.CodeForge)
	if !ok {
		return newLaunchGateConfigError("BOX_FORGE_AND_ISSUE_ACCESS=read-only: CODE_FORGE=%q is not a registered backend", c.CodeForge)
	}
	if !forgeRow.RelayCapable {
		return newLaunchGateConfigError("BOX_FORGE_AND_ISSUE_ACCESS=read-only: the selected CODE_FORGE=%q does not implement bundle-relay for the Box's finished branch hand-off", c.CodeForge)
	}
	trackerRow, ok := trackerStrategy(c.IssueTracker)
	if !ok {
		return newLaunchGateConfigError("BOX_FORGE_AND_ISSUE_ACCESS=read-only: ISSUE_TRACKER=%q is not a registered backend", c.IssueTracker)
	}
	if !trackerRow.HostPostingCapable {
		return newLaunchGateConfigError("BOX_FORGE_AND_ISSUE_ACCESS=read-only: the selected ISSUE_TRACKER=%q does not implement host-posted comments and issue-filing", c.IssueTracker)
	}
	return nil
}

// checkPRReviewFeedbackGate rejects PR_REVIEW_FEEDBACK on a CODE_FORGE whose
// row is not PRReviewCapable (ADR 0080, proposed in #8149). mkHarness's
// prReviewFeedbackOk assert proves this at build time; this gate backstops a
// runtime override of the knob or the forge. Knob off is a no-op on every
// forge.
func checkPRReviewFeedbackGate(c config) error {
	if !c.PrReviewFeedback {
		return nil
	}
	forgeRow, ok := forgeStrategy(c.CodeForge)
	if !ok {
		return newLaunchGateConfigError("PR_REVIEW_FEEDBACK=true: CODE_FORGE=%q is not a registered backend", c.CodeForge)
	}
	if !forgeRow.PRReviewCapable {
		return newLaunchGateConfigError("PR_REVIEW_FEEDBACK=true: the selected CODE_FORGE=%q cannot read PR review threads (prReviewCapable)", c.CodeForge)
	}
	return nil
}

// checkPRReviewBotFeedbackGate rejects PR_REVIEW_BOT_FEEDBACK without
// PR_REVIEW_FEEDBACK, or on a CODE_FORGE whose row is not PRReviewBotCapable
// (ADR 0082). mkHarness's prReviewBotFeedbackOk assert proves this at build
// time; this gate backstops a runtime override of either knob or the forge.
// Knob off is a no-op on every forge.
func checkPRReviewBotFeedbackGate(c config) error {
	if !c.PrReviewBotFeedback {
		return nil
	}
	if !c.PrReviewFeedback {
		return newLaunchGateConfigError("PR_REVIEW_BOT_FEEDBACK=true requires PR_REVIEW_FEEDBACK=true: bot-only threads are read through PR review feedback")
	}
	// An unregistered forge is reported by checkPRReviewFeedbackGate.
	if forgeRow, ok := forgeStrategy(c.CodeForge); ok && !forgeRow.PRReviewBotCapable {
		return newLaunchGateConfigError("PR_REVIEW_BOT_FEEDBACK=true: the selected CODE_FORGE=%q cannot tell automated reviewers apart (prReviewBotCapable)", c.CodeForge)
	}
	return nil
}

// checkNetworkModeRuntimeGate backstops two runtime-overridable NETWORK_MODE
// combinations mkHarness's asserts cannot see: a mode the runner family's row
// does not list (issue #2562), and a non-open mode beside a raw network knob
// (Strategy.RawNetworkKnobs), which hits runner.Config.OCINetwork's raw-wins
// full egress.
func checkNetworkModeRuntimeGate(c config) error {
	// Keys on runnerKind, never runtime: RUNNER_KIND=bwrap/RUNTIME=podman is
	// supported, and keying on runtime would let an unsupported mode reach the
	// bwrap adapter (issue #2538). runner.Lookup rejects an unknown RUNNER_KIND.
	if family, err := runner.DescriptorFor(c.runnerKind); err == nil {
		if err := family.CheckNetworkMode(c.runnerNetworkMode()); err != nil {
			return newLaunchGateConfigError("%s", err)
		}
	}
	// Only the detectable subset: Go sees the resolved value alone, so an
	// explicit NETWORK_MODE=open beside a raw knob is left to raw-wins.
	if c.runnerNetworkMode() == runner.NetworkModeOpen || c.runnerNetworkMode() == "" {
		return nil
	}
	// Every registered family is read whatever RUNNER_KIND, through its own
	// reader, matching mkHarness's assert.
	var rawKnobs []string
	for _, name := range runner.Names() {
		s, _ := runner.Lookup(name) // cannot fail: name came from Names()
		if s.RawNetworkKnobs == nil {
			continue
		}
		names, err := s.RawNetworkKnobs(c.knobLookup)
		if err != nil {
			return newLaunchGateConfigError("%s", err)
		}
		rawKnobs = append(rawKnobs, names...)
	}
	if len(rawKnobs) > 0 {
		return newLaunchGateConfigError("NETWORK_MODE=%s is set alongside raw network knob(s) %s -- there is no precedence rule between a runtime-overridden NETWORK_MODE and a raw knob; set only one", c.NetworkMode, strings.Join(rawKnobs, ", "))
	}
	return nil
}

// errQueueEmpty means there is nothing to do right now: discoverIssues found
// nothing to dispatch (see exitcode.QueueEmpty), queue-mode recover found no
// eligible agent-failed issue, or the butler found no chore due or lost the
// claim race. It and its sibling
// sentinels each map to a distinct exit code so a driving loop like the daemon can
// tell terminations apart; see exitCodeFor and bootstrapExitCode.
var errQueueEmpty = errors.New("queue empty")

// installStopSignal is a test seam so tests drive waves.Config.Stop and Abort
// through fake channels instead of a real SIGTERM/SIGINT (#3520, #3521, #3651).
var installStopSignal = stopsignal.Notify

func containsLabel(labels []string, target string) bool {
	for _, l := range labels {
		if l == target {
			return true
		}
	}
	return false
}

// resolveOrigin is the one place c.IssueNumber is read as the claimed-single
// versus discovered-batch sentinel; every other call site reads the derived
// Origin instead of re-checking the sentinel.
func resolveOrigin(c config) waves.Origin {
	if c.IssueNumber != "" {
		return waves.OriginClaimed
	}
	return waves.OriginDiscovered
}

// heldIssue is a dispatchable issue skipped because the other dispatch
// family's in-progress label is on it; label is the one that matched.
type heldIssue struct{ number, label string }

// String is the "#N held by <label>" fragment heldLine and emptyQueueLine share.
func (h heldIssue) String() string {
	return fmt.Sprintf("#%s held by %s", h.number, h.label)
}

// heldLine is the one-line announcement of a skipped held issue.
func heldLine(h heldIssue) string {
	return "==> " + h.String() + " — skipped"
}

// logHeldIssues announces each held issue once per run: a refill poll that
// re-finds the same hold stays quiet, as logDiscoveryPoll does for new issues.
// seen is its own map, apart from logDiscoveryPoll's, since a held issue is
// never in the dispatchable set that one tracks.
func logHeldIssues(held []heldIssue, seen map[string]bool, stdout io.Writer) {
	for _, h := range held {
		if !seen[h.number] {
			seen[h.number] = true
			fmt.Fprintln(stdout, heldLine(h))
		}
	}
}

// emptyQueueLine is the terminal line for a queue with nothing to dispatch.
// With held issues it says "dispatchable" rather than "open", because the
// queue was not empty — another family owned what was in it. nothing is
// ignored when held is non-empty.
func emptyQueueLine(label string, held []heldIssue, nothing string) string {
	if len(held) == 0 {
		return fmt.Sprintf("no open '%s' issues — %s.", label, nothing)
	}
	parts := make([]string, len(held))
	for i, h := range held {
		parts[i] = h.String()
	}
	return fmt.Sprintf("no dispatchable '%s' issues — %s.", label, strings.Join(parts, ", "))
}

// discoverIssues resolves the batch of issues to dispatch and the Origin it
// came from, plus the issues the other family holds. When ISSUE_NUMBER is set
// the workflow already claimed that issue, so it is targeted directly: a label
// query could otherwise pick up a different issue stranded on the same
// in-progress label by an earlier crash.
func discoverIssues(c config, it forge.IssueTracker, stdout io.Writer) ([]issue, []heldIssue, waves.Origin, error) {
	origin := resolveOrigin(c)
	if origin == waves.OriginClaimed {
		fmt.Fprintf(stdout, "==> targeting claimed issue #%s in %s\n", c.IssueNumber, issueScope(c))
		fi, err := it.Issue(c.IssueNumber)
		if err != nil {
			return nil, nil, origin, err
		}
		return []issue{newIssue(fi)}, nil, origin, nil
	}
	fmt.Fprintf(stdout, "==> querying open '%s' issues in %s\n", c.Label, issueScope(c))
	issues, held, err := queryOpenIssues(c, it)
	return issues, held, origin, err
}

// queryOpenIssues fetches the dispatchable-labelled batch, plus the issues the
// other family holds, and prints nothing, so a caller that polls repeatedly
// can decide whether a poll is worth announcing; see logDiscoveryPoll. Held
// issues are not cut; the returned issues are priority-sorted and cut to
// forge.ResultPageLimit candidates.
func queryOpenIssues(c config, it forge.IssueTracker) ([]issue, []heldIssue, error) {
	rawIssues, err := it.ListIssues(forge.Dispatchable)
	if err != nil {
		return nil, nil, err
	}
	var issues []issue
	var held []heldIssue
	for _, fi := range rawIssues {
		// Filtering the tracker-returned Labels, not a -label: query qualifier,
		// sees in-progress work started by another launcher, CI, or a human. It
		// is a no-op with no research labels defined, since applyDispatchKind
		// already dropped blank labels.
		if i := slices.IndexFunc(c.otherFamilyInProgressLabels, func(l string) bool {
			return containsLabel(fi.Labels, l)
		}); i >= 0 {
			held = append(held, heldIssue{number: fi.Number, label: c.otherFamilyInProgressLabels[i]})
			continue
		}
		issues = append(issues, newIssue(fi))
	}
	// Priority orders the whole Dispatchable pool before the ResultPageLimit
	// window bounds the DepsOf fan-out, so old Low issues cannot starve newer
	// High ones (ADR 0040, #7819). Stable: oldest-first stays the tiebreak, and
	// the later SortByPriority calls in waves are no-ops over this order (waves
	// orders its own Input).
	forge.SortByPriority(issues, func(i issue) forge.Priority { return i.priority })
	issues = issues[:min(len(issues), forge.ResultPageLimit)]
	return issues, held, nil
}

// readinessFor resolves a waves.Batch from a raw issues batch. discover must
// call logDiscoveryPoll before this, ahead of the DepsOf fan-out below.
func readinessFor(it forge.IssueTracker, issues []issue) (waves.Batch, error) {
	waveIssues := toWaveIssues(issues)
	result, err := waves.NewReadiness(it, waveIssues)
	if err != nil {
		return waves.Batch{}, err
	}
	return waves.Batch{Issues: waveIssues, Edges: result.Edges, Sources: result.Sources, Failed: result.Failed, RateLimit: result.RateLimit}, nil
}

// logDiscoveryPoll decides whether a refill poll prints the "==> querying
// open" line, then records this poll's numbers into seen. The first poll of a
// run always announces, whatever seen holds (the #1645 invariant). Later polls
// stay silent unless they surface a number not in seen, and then name only
// those.
func logDiscoveryPoll(c config, issues []issue, first bool, seen map[string]bool, stdout io.Writer) {
	if first {
		fmt.Fprintf(stdout, "==> querying open '%s' issues in %s\n", c.Label, issueScope(c))
	} else {
		var newNums []string
		for _, iss := range issues {
			if !seen[iss.number] {
				newNums = append(newNums, iss.number)
			}
		}
		if len(newNums) > 0 {
			fmt.Fprintf(stdout, "==> querying open '%s' issues in %s — new: #%s\n", c.Label, issueScope(c), strings.Join(newNums, ", #"))
		}
	}
	for _, iss := range issues {
		seen[iss.number] = true
	}
}

// recoverByNumber resolves the open PR for issueNum, draft or not, and drives
// it through the adopt-and-gate path: the only way an agent-in-progress issue
// is adopted, reached by a hand-run `recover <n>` or by the operator's explicit
// agent-recover label (recoverLabeled), never an automatic sweep
// (#600). With no open PR it falls back to adopting a relayed finished branch
// out of the outbox (issue #2225).
func recoverByNumber(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, issueNum string, stdout, stderr io.Writer) error {
	// Installed once, ahead of it.Issue, exactly as run() places its own
	// install ahead of discoverIssues (#3522): a signal that fired before this
	// call must win over recoverFailed below, not just over an adopt already
	// in flight.
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()
	return recoverIssue(stopCh, abortCh, recoverHandRun, c, it, cf, caps, pwd, f, s, terminated, issueNum, stdout, stderr)
}

// recoverMode is which of recover's callers drives recoverIssue.
type recoverMode int

const (
	// recoverHandRun is `recover <n>`: recoverIssue claims the per-issue lock
	// itself and releases it before gate.Settle.
	recoverHandRun recoverMode = iota
	// recoverQueueFailed is queue mode's agent-failed sweep: strict, and it
	// claims and releases the lock like recoverHandRun.
	recoverQueueFailed
	// recoverLockHeld is recoverLabeled's path: the caller already holds
	// the per-issue lock, so it outlives gate.Settle and recoverLabeled's park.
	recoverLockHeld
	// recoverStrandedHeld is recoverStranded's path: the caller holds the lock
	// like recoverLockHeld, but the strict queue eligibility applies and an
	// issue with nothing to salvage is released rather than parked.
	recoverStrandedHeld
)

// recoverIssue is recover's one path for a single issue, shared by
// `recover <n>` and queue mode. The caller owns the one signal install, so a
// signal that fired earlier, even during queue mode's eligibility reads, still
// wins. Queue mode also refuses a non-landable issue with errRecoverIneligible
// and takes it off agent-failed itself, since no workflow claimed it first.
func recoverIssue(stopCh, abortCh <-chan struct{}, mode recoverMode, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, issueNum string, stdout, stderr io.Writer) error {
	queue, lockHeld := mode == recoverQueueFailed, mode == recoverLockHeld || mode == recoverStrandedHeld
	strict := queue || mode == recoverStrandedHeld
	reaper := f.AsReaper()
	// Read before the gate is built, but a fetch failure is only acted on after
	// the first checkpoint below, so a pending stop still wins over it.
	fi, fetchErr := it.Issue(issueNum)
	// Queue mode's Failed->InProgress claim strips every settled label, so any
	// it wears afterwards is this run's own. A hand-run claims nothing: a
	// settled label the issue already wore is not this run's settle, while one
	// the workflow's claim stripped first and this run rewrote is.
	gateSettled := settledLabels(c)
	if !queue {
		gateSettled = slices.DeleteFunc(gateSettled, func(l string) bool { return slices.Contains(fi.Labels, l) })
	}
	gate := shutdown.NewGate(stopCh, abortCh, it, cf, c.BranchPrefix, reaper, terminated, gateSettled)
	gate.Watch()
	// Settle is idempotent (gate.go), so the defer covers every early return.
	// Registered right after Watch so it runs after d.Close()'s defer (LIFO):
	// the watcher must outlive the Dispatch it might still reclaim through.
	defer gate.Settle()

	// First checkpoint: nothing is adopted yet, so a signal here must not
	// reach recoverFailed below — a requested stop is not a recover failure
	// and must never park the issue on agent-failed.
	if !gate.Allowed(issueNum) {
		return waves.ErrSignalledStop
	}

	// Queue mode has not yet moved the label off agent-failed (the
	// Failed->InProgress transition below), so recoverFailed's prior-claim
	// read would restore a stale terminal label over agent-failed.
	failBeforeLabelClaim := func(err error) error {
		if queue {
			return err
		}
		return recoverFailed(c, it, caps, issueNum, err, stdout, stderr)
	}

	if fetchErr != nil {
		return failBeforeLabelClaim(fmt.Errorf("issue %s: %w", issueNum, fetchErr))
	}
	iss := newIssue(fi)
	// A live Dispatch for this issue, in any process sharing pwd, holds this
	// claim from Run through Close, i.e. through its owner's settle, so
	// recover must not settle it too (issues #3885, #4364).
	if !lockHeld {
		release, claimErr := dispatch.ClaimIssue(pwd, iss.number)
		if claimErr != nil {
			if errors.Is(claimErr, dispatch.ErrIssueClaimed) {
				skipOwned(stdout, issueNum)
				if queue {
					return errRecoverIneligible
				}
				return nil
			}
			return failBeforeLabelClaim(fmt.Errorf("issue %s: claim: %w", issueNum, claimErr))
		}
		defer release()
	}
	branch := forge.AgentBranchName(c.BranchPrefix, iss.number)
	backoff := retry.LinearBackoff{Unit: time.Duration(c.TransientBackoffSecs) * time.Second, Clock: retry.RealClock()}
	// transientRetryMax counts retries everywhere else, so the first attempt
	// sits on top of it: maxAttempts = retries + 1.
	res, prErr := forge.ResolveOpenPRWithRetry(cf, branch, backoff, c.TransientRetryMax+1)
	if prErr != nil {
		return failBeforeLabelClaim(fmt.Errorf("issue %s: resolve PR: %w", issueNum, prErr))
	}
	if queue && res.Found {
		return errRecoverIneligible
	}
	// A resolveErr is logged, not returned: the self-report walk runs
	// alongside the genuine/synthetic tier (issue #2268), so an unparseable
	// report must stay adoptable.
	resolved, resolveErr := dispatch.ResolveFromLogs(pwd, iss.number, "")
	if resolveErr != nil {
		fmt.Fprintf(stderr, "    ?? #%s: resolve pass logs: %v\n", issueNum, resolveErr)
	}
	if err := os.MkdirAll(dispatch.HostLogDirFor(pwd), 0o755); err != nil {
		return fmt.Errorf("mkdir logs: %w", err)
	}
	passes, passesErr := dispatch.ReadPasses(pwd, iss.number)
	if passesErr != nil {
		fmt.Fprintf(stderr, "    ?? #%s: pass-manifest scan: %v\n", issueNum, passesErr)
	}
	declineUnreviewed := func() error {
		note := dispatchrecord.UnreviewedNote + "; needs human triage"
		fmt.Fprintf(stdout, "    #%s  status=skipped  note=%s\n", issueNum, note)
		return recoverFailed(c, it, caps, issueNum, fmt.Errorf("issue %s: %s", issueNum, note), stdout, stderr)
	}
	var (
		d   *dispatch.Dispatch
		rec record.Record
	)
	defer func() {
		if d != nil {
			d.Close()
		}
	}()
	// begin runs only once Recover commits to landing, so its claim and Launch
	// precede the landing and its Leave-before-Settle ordering below (#3522).
	begin := func() (dispatch.Dispatcher, error) {
		if queue {
			bundleID, err := record.BundleID(pwd, iss.number)
			if err != nil {
				return nil, fmt.Errorf("recover: identify bundle for #%s: %w", issueNum, err)
			}
			rec = record.LoadAttempt(pwd, iss.number, bundleID)
			// Re-ruled under the claim lock: planning read the record without it,
			// and a concurrent recover may have spent an attempt or posted the
			// give-up since.
			switch recovery.AttemptVerdict(rec, time.Now(), c.MaxRecoverAttempts, backoff.Unit) {
			case recovery.BackingOff:
				skipBackingOff(stdout, issueNum, rec.Count)
				return nil, errRecoverIneligible
			case recovery.GaveUp:
				return nil, errRecoverIneligible
			case recovery.GiveUpPending:
				// Count reaches here unposted when the bound was lowered
				// below it, or when parkQueueFailure's comment failed.
				giveUpRecover(&rec, it, issueNum, stderr)
				if rec.GaveUp {
					if err := rec.Save(); err != nil {
						return nil, err
					}
				}
				return nil, errRecoverIneligible
			}
			// Re-checked here, not only at the first checkpoint: a stop sent
			// during the eligibility reads above must win before the issue's
			// label is touched.
			if !gate.Allowed(iss.number) {
				return nil, waves.ErrSignalledStop
			}
			// The list is a snapshot and the claim cannot refuse an issue a human
			// moved elsewhere, so re-list; Issue.Labels would miss a Failed held as
			// a native status (Jira). This narrows the race window rather than
			// closing it.
			fresh, err := it.ListIssues(forge.Failed)
			if err != nil {
				return nil, fmt.Errorf("recover: re-list %s issues for #%s: %w", c.FailedLabel, issueNum, err)
			}
			if !slices.ContainsFunc(fresh, func(f forge.Issue) bool { return f.Number == iss.number }) {
				fmt.Fprintf(stdout, "    #%s  status=skipped  note=no longer wears %s\n", issueNum, c.FailedLabel)
				return nil, errRecoverIneligible
			}
			if err := it.TransitionState(iss.number, forge.Failed, forge.InProgress); err != nil {
				if errors.Is(err, forge.ErrAlreadyClaimed) {
					fmt.Fprintf(stdout, "    #%s  status=skipped  note=another actor already moved this issue off %s\n", issueNum, c.FailedLabel)
					return nil, errRecoverIneligible
				}
				return nil, fmt.Errorf("recover: claim #%s: %w", issueNum, err)
			}
			report.Box(dispatchkey.Issue(iss.number), report.PhaseRecover, "", "")
		}
		// New arms this issue's kill latch, so it must run under Gate's own
		// lock and before the in-flight registration, or a concurrent abort
		// could snapshot the in-flight set without it (#3522).
		if !gate.Launch(iss.number, func() { d = f.New(iss.number, iss.title) }) {
			if queue {
				// A stop arrived after the claim above: put the label back so
				// the issue is not stranded agent-in-progress with no run.
				v, note, restoreErr := settle.Transition(it, iss.number, forge.InProgress, settle.ForReason(dispatchrecord.ReasonStopped), "stopped before the bundle relay")
				// Reported even if the restore failed, as transitionState does.
				recoverSettled(c, iss.number, v, note)
				if restoreErr != nil {
					return nil, fmt.Errorf("recover: restore #%s to %s: %w", issueNum, c.FailedLabel, restoreErr)
				}
				return nil, waves.ErrSignalledStop
			}
			// Recover never calls gate.Hold (agent-recover.yml or, for a
			// daemon/bare pickup, recoverLabeled holds the claim and its PR may
			// still be open), so Launch's decline releases nothing; recoverLabeled
			// parks the issue itself if recoverIssue stops before landing.
			return nil, waves.ErrSignalledStop
		}
		// This Dispatch never calls Run, so EnsureRunLineage gives it Run's
		// quarantine-prior-run-logs guarantee (issue #2575). The pass logs were
		// read before it existed, which can only make the Unreviewed check
		// decline wrongly, never land a PR.
		if err := d.EnsureRunLineage(); err != nil {
			fmt.Fprintf(stderr, "    ?? #%s: ensure run lineage: %v\n", issueNum, err)
		}
		return d, nil
	}
	// Attempted even with no self-report at all, since for the local push-only
	// shape a bundle sitting in the outbox is evidence enough (issue #2378).
	in := settle.RecoverInput{Num: iss.number, Resolved: resolved, Passes: passes, Strict: strict, Begin: begin}
	if res.Found {
		in.OpenPR = res.URL
	}
	st, err := s.Recover(in)
	if d == nil {
		// Begin never produced a Dispatch: Recover declined, or Begin refused.
		switch {
		case st.Reason() == dispatchrecord.ReasonUnreviewed:
			if queue && in.OpenPR == "" {
				// Skipped silently: settle already commented, so a decline
				// would repeat on every daemon sweep. Other modes park it
				// for triage rather than release or discard the work.
				return errRecoverIneligible
			}
			// Allowed, not Signalled: only it latches a stop that closed since
			// the first checkpoint.
			if !gate.Allowed(iss.number) {
				return waves.ErrSignalledStop
			}
			return declineUnreviewed()
		case errors.Is(err, settle.ErrNothingToRecover):
			if mode == recoverStrandedHeld {
				// Same stop re-check as the Unreviewed case.
				if !gate.Allowed(iss.number) {
					return waves.ErrSignalledStop
				}
				// Strict declined, so there is nothing to salvage; recoverClaimed
				// releases the issue unless it was complete before the claim.
				return recoverFailed(c, it, caps, issueNum, fmt.Errorf("issue %s: %w", issueNum, errNothingToSalvage), stdout, stderr)
			}
			// Queue mode skips silently: an ineligible issue would otherwise
			// repeat a skip line on every daemon sweep.
			return errRecoverIneligible
		}
		return err
	}
	// Leave must run before Settle's final abort re-check, or a signal
	// landing the instant after settling finishes would still find this
	// issue in-flight and reclaim it right back to Dispatchable (#3522).
	gate.Leave(iss.number)
	gate.Settle()
	// Second checkpoint. An abort that reclaimed this issue (marked in the
	// registry) abandoned the settle and wins over its verdict, recoverFailed
	// included, as run()'s signalledOr does for a wave (#3522). An abort that
	// reclaimed nothing is handled like a drain stop, the verdict recorded first.
	if gate.Aborted() && terminated.Marked(iss.number, settle.RecoverGen) {
		return waves.ErrSignalledStop
	}
	relayed := err == nil
	// Nothing relayed is not a failure cause: parkQueueFailure records none.
	relayErr := err
	if errors.Is(err, settle.ErrNothingToRecover) {
		relayErr = nil
	}
	if queue {
		if err := finishQueueSettle(c, it, pwd, issueNum, rec, relayed, relayErr, stdout, stderr); err != nil {
			return err
		}
	}
	if gate.Signalled() {
		return waves.ErrSignalledStop
	}
	if queue || relayed {
		return nil
	}
	if relayErr != nil {
		note := relayErr.Error()
		if errors.Is(relayErr, forge.ErrWorkflowPermissionDenied) {
			note += "; " + forge.WorkflowPermissionRemedy(issueNum)
		}
		fmt.Fprintf(stdout, "    #%s  status=failed  note=%s\n", issueNum, note)
		return recoverFailed(c, it, caps, issueNum, fmt.Errorf("issue %s: %w", issueNum, relayErr), stdout, stderr)
	}
	fmt.Fprintf(stdout, "    #%s  status=skipped  note=no open PR on %s\n", issueNum, branch)
	return recoverFailed(c, it, caps, issueNum, fmt.Errorf("issue %s: no open PR", issueNum), stdout, stderr)
}

// recoverFailed is recoverIssue's single terminal-failure exit, so a recover
// attempt on an issue already agent-complete can never downgrade it to
// agent-failed (issue #2477). The workflow's claim strips the prior terminal
// label before this process starts, so the pre-claim state has to be read back
// out of the issue timeline via the optional PriorClaimStateReader.
func recoverFailed(c config, it forge.IssueTracker, caps forge.Capabilities, num string, origErr error, stdout, stderr io.Writer) error {
	if caps.PriorClaimStateReader == nil {
		return origErr
	}
	prior, found, err := caps.PriorClaimStateReader.PriorClaimState(num)
	if err != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not determine pre-claim state: %v\n", num, err)
		return origErr
	}
	if !found || prior != forge.Complete {
		return origErr
	}
	v := settle.ForReason(dispatchrecord.ReasonRecoverDeclined)
	// The returned Verdict and note are dropped: the caller settles the failure.
	if _, _, err := settle.Transition(it, num, forge.InProgress, v, ""); err != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not restore agent-complete: %v\n", num, err)
		return origErr
	}
	note := fmt.Sprintf("recover attempted and declined to change anything: %v. This issue was already `agent-complete` before recover claimed it — that state is restored rather than parking `agent-failed`.", origErr)
	// Emitted only once the transition succeeded; a failed one returns
	// origErr for the caller to settle. Inline rather than via settle/gate.go's
	// latch, which guards paths that can reach a second terminal transition.
	recoverSettled(c, num, v, note)
	if commentErr := it.Comment(num, note); commentErr != nil {
		fmt.Fprintf(stderr, "    ?? #%s: could not post recover-declined comment: %v\n", num, commentErr)
	}
	fmt.Fprintf(stdout, "    #%s  status=recover-declined  note=%v\n", num, origErr)
	return nil
}

// run is the orchestration logic for the `dispatch` subcommand: preflight,
// stranded-issue reconciliation, discovery, dependency-graph construction, and
// drain/wave dispatch. bootstrap wires lc in production; tests use fakes.
func run(lc *launchContext, stdout, stderr io.Writer) error {
	c, it, cf, f, s, pwd := lc.config, lc.issueTracker, lc.codeForge, lc.factory, lc.settler(), lc.pwd
	caps, terminated := lc.capabilities, lc.terminated
	lp := reconcile.NewFSProbe(pwd, lc.runner)

	fmt.Fprintln(stdout, repoBanner(c))

	if err := checkAutoMergePreflight(c, caps); err != nil {
		return err
	}

	// A bare agent-in-progress issue is never adopted automatically: with no
	// liveness signal it is indistinguishable from one a live runner is
	// committing to (#600). Only an explicit `spindrift recover <n>` or the
	// agent-recover label adopts one.
	if resolveOrigin(c) == waves.OriginDiscovered && c.ContinuousDispatch {
		return runContinuousDispatch(c, it, cf, pwd, f, s, terminated, runner.NixEvaluator{}, runner.NixRealizer{}, lp, stdout, stderr)
	}

	// Installed once, ahead of discoverIssues, as in runContinuousDispatch
	// (#3522): a signal before discovery must still win over errQueueEmpty
	// and ErrOpenNoneDispatchable.
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()

	sel, selCF, _ := selectionView(c, it, cf, caps)
	issues, held, origin, err := discoverIssues(c, sel, stdout)
	if err != nil {
		return signalledOr(stopCh, abortCh, err)
	}
	for _, h := range held {
		fmt.Fprintln(stdout, heldLine(h))
	}

	if origin == waves.OriginDiscovered && len(issues) == 0 {
		// A signal that already fired wins here too: the operator asked to
		// stop, so a reconcile sweep is more work, not teardown (mirrors the
		// completion path below).
		if waves.SignalledStopAlready(stopCh, abortCh) {
			return waves.ErrSignalledStop
		}
		fmt.Fprintln(stdout, emptyQueueLine(c.Label, held, "nothing to do"))
		if err := reconcileAfterDispatch(c, it, cf, lp, caps, pwd, stdout); err != nil {
			return err
		}
		return errQueueEmpty
	}

	cfg := wavesConfig(c)
	cfg.SeedScopeOf = localloop.SeedScopeResolver(it, caps)
	cfg.Stop = stopCh
	cfg.Abort = abortCh
	in, err := waves.NewDrainInput(cfg, sel, origin, toWaveIssues(issues))
	if err != nil {
		return signalledOr(stopCh, abortCh, err)
	}
	in.Tracker, in.CodeForge = sel, selCF
	claimer := waves.NewLabelClaimer(it, c.Label, c.InProgressLabel)
	tally := &settle.Tally{}
	if err := waves.Dispatch(cfg, &waves.Session{Terminated: terminated, Tally: tally}, it, cf, pwd, f, s, in, claimer); err != nil {
		return err
	}

	fmt.Fprint(stdout, dispatchCompletionBanner(c, tally.Outcomes()))
	return reconcileAfterDispatch(c, it, cf, lp, caps, pwd, stdout)
}

// signalledOr returns waves.ErrSignalledStop when a stop or abort has already
// fired, and err otherwise. run and selectiveListDispatch apply it at every
// early return before waves.Dispatch, or a signal that fired first would
// flatten into errQueueEmpty or another pre-Dispatch error (#3522). The engine
// applies the same override to waves.Dispatch's own return.
func signalledOr(stop, abort <-chan struct{}, err error) error {
	if waves.SignalledStopAlready(stop, abort) {
		return waves.ErrSignalledStop
	}
	return err
}

// continuousDispatchErr picks runContinuousDispatch's terminal error: a
// signalled stop wins (see waves.ErrSignalledStop, #3520), then ErrImageStale,
// then firstQueryErr. The stale-vs-query pair is unreachable since #2777 and
// #2780 but kept as tested intent; the stop precedence is live, as a stop
// after an errored first discover arrives with both set.
func continuousDispatchErr(err, firstQueryErr error) error {
	if errors.Is(err, waves.ErrSignalledStop) {
		return waves.ErrSignalledStop
	}
	if errors.Is(err, waves.ErrImageStale) {
		return waves.ErrImageStale
	}
	if firstQueryErr != nil {
		return firstQueryErr
	}
	return err
}

// requireCheckout fails when pwd is not the top of a git checkout. The
// freshness Probe reports a non-repo as Applicable:false rather than an error,
// which would let a verb that depends on its verdict (preview, continuous
// dispatch's every-refill probe) carry on as if it had been checked.
func requireCheckout(pwd, what string) error {
	top, err := gitexec.IsCheckoutTop(pwd)
	if err != nil {
		return err
	}
	if !top {
		return fmt.Errorf("%s needs a git checkout as its working directory, but %s is not the top of one", what, pwd)
	}
	return nil
}

// runContinuousDispatch is the entry point for CONTINUOUS_DISPATCH, the opt-in
// slot-refill mode (#527). There is no empty-queue precheck: the discover
// closure's first call is the only query a continuous run makes before its
// first dispatch (#1645). eval and realize are injected so tests substitute
// fakes rather than shelling out to nix (#2679).
func runContinuousDispatch(c config, it forge.IssueTracker, cf forge.CodeForge, pwd string, f *dispatch.Factory, s settle.Settler, terminated *terminate.Registry, eval freshness.Evaluator, realize freshness.Realizer, lp reconcile.LivenessProbe, stdout, stderr io.Writer) error {
	if err := requireCheckout(pwd, "continuous dispatch's freshness probe"); err != nil {
		return err
	}
	// Resolved fresh rather than threaded in (issue #2946): unlike run's
	// lc.capabilities, this argument list carries no aggregate context.
	fs, _ := forgeStrategy(c.CodeForge)
	forgeDesc := fs.Descriptor
	tracker, _ := trackerStrategy(c.IssueTracker)
	trackerDesc := tracker.Descriptor
	caps := forge.ResolveCapabilities(cf, it, forgeDesc, trackerDesc)
	art, err := c.artifact()
	if err != nil {
		return err
	}

	// firstQueryEmpty separates "no open issues at all" from "open issues that
	// turned out blocked or deferred"; only the former maps
	// ErrOpenNoneDispatchable to exit 2. Tracked here, not in RunContinuous,
	// whose sentinel the Discoverer shares (#1645).
	firstQuery := true
	firstQueryEmpty := false
	var firstHeld []heldIssue
	var firstQueryErr error
	// seenIssues is logDiscoveryPoll's per-run dedupe state (#1666).
	seenIssues := make(map[string]bool)
	seenHeld := make(map[string]bool)
	// No locking: every discover call runs under RunContinuous's mutex.
	discover := func() (waves.Batch, error) {
		wasFirst := firstQuery
		// Fresh per poll: a refill must see what the last wave changed.
		sel, selCF, _ := selectionView(c, it, cf, caps)
		issues, held, err := queryOpenIssues(c, sel)
		if firstQuery {
			firstQuery = false
			firstQueryErr = err
			firstHeld = held
			firstQueryEmpty = err == nil && len(issues) == 0
		}
		// Before readinessFor's DepsOf fan-out so a slow DepsOf round-trip never
		// delays the announcement. An errored non-first poll passes an empty
		// slice, so it goes unannounced.
		logDiscoveryPoll(c, issues, wasFirst, seenIssues, stdout)
		logHeldIssues(held, seenHeld, stdout)
		if err != nil {
			return waves.Batch{}, err
		}
		batch, err := readinessFor(sel, issues)
		batch.Tracker, batch.CodeForge = sel, selCF
		return batch, err
	}
	guard := freshness.NewGuard(pwd)
	var staleResult freshness.Result
	// currentImageTag is the effective loaded baseline Probe compares against.
	// It advances to res.TipTag after every successful hot-swap, so a later
	// probe against an unchanged base tip converges to fresh instead of
	// re-detecting the same divergence forever (ADR 0043, issue #2682).
	currentImageTag := c.imageTag
	// swapClassified records that the hot-swap branch already ran
	// guard.Classify on this staleResult. Classify must never run twice on one
	// Result: it records and clears persisted state, so a second call reads
	// its own write back as the prior run's.
	var swapClassified bool
	// swapHostTainted is the disposition that Classify call returned, and so
	// whether the swap branch already printed HostTaintDiagnostic.
	var swapHostTainted bool

	fresh := func() (bool, bool, string) {
		res := freshness.Probe(freshness.ProbeSpec{
			Artifact:           art,
			Pwd:                pwd,
			BaseBranch:         c.BaseBranch,
			FlakeImageAttr:     c.flakeImageAttr,
			ImageTag:           currentImageTag,
			FlakeLauncherAttr:  c.flakeLauncherAttr,
			LoadedLauncherHash: c.loadedLauncherHash,
		}, eval)

		// Box-only staleness under a hot-swappable artifact swaps instead of
		// draining (ADR 0043, issue #2682). LauncherFresh excludes a both-moved
		// verdict (the launcher wins), HotSwappable excludes the OCI image, and
		// flakeLauncherAttr excludes an unconfigured launcher, whose freshness
		// Probe hard-codes.
		if art.HotSwappable && res.Applicable && !res.ImageFresh && res.LauncherFresh && c.flakeLauncherAttr != "" {
			// drain is the shared fallback exit for every failure branch below.
			drain := func() (bool, bool, string) {
				staleResult = res
				return res.Applicable, false, res.Message
			}

			// Classify decides Rebuild (realize and bind) against HostTainted
			// (this divergence already failed to converge), as it does for the
			// drain path below. Both outcomes must record that it ran.
			disposition := guard.Classify(res)
			swapClassified = true
			swapHostTainted = disposition == freshness.HostTainted
			if swapHostTainted {
				fmt.Fprintln(stdout, art.HostTaintDiagnostic(c.BaseBranch, res.Rev, c.flakeImageAttr, res.TipTag, currentImageTag))
				return drain()
			}
			if err := freshness.RealizeSync(realize, pwd, res, c.flakeImageAttr); err != nil {
				fmt.Fprintf(stderr, "==> %s hot-swap: realize failed, draining instead: %v\n", art.Name, err)
				return drain()
			}
			// res.TipTag becomes both a bind-mount source and a path component
			// (the snapshot generation's dir name), so reject anything that is
			// not a genuine store path rather than trust a Probe-side
			// regression never to hand back a foreign host directory (#2682).
			if !strings.HasPrefix(res.TipTag, "/nix/store/") {
				fmt.Fprintf(stderr, "==> %s hot-swap: realized tip tag %q is not a nix store path, draining instead\n", art.Name, res.TipTag)
				return drain()
			}
			// The runner family prepares the realized closure before a Box binds
			// it, nixInBox or not (ADR 0043, ADR 0069); draining beats binding an
			// unprepared generation, which would fail every later Box launch or
			// see its closure collected.
			s, err := lookupRunnerStrategy(c.runnerKind)
			if err != nil {
				fmt.Fprintf(stderr, "==> %s hot-swap: runner family lookup failed, draining instead: %v\n", art.Name, err)
				return drain()
			}
			if s.PrepareHotSwap != nil {
				if err := s.PrepareHotSwap(c.artifacts, pwd, res.TipTag); err != nil {
					fmt.Fprintf(stderr, "==> %s hot-swap: preparing generation failed, draining instead: %v\n", art.Name, err)
					return drain()
				}
			}
			gen := runner.NewAgentGeneration(res.TipTag)
			f.SetAgentGeneration(&gen)
			currentImageTag = res.TipTag
			fmt.Fprintf(stdout, "==> %s hot-swap: swapped in agent %s to %s tip %s (%s)\n", art.Name, art.Noun, c.BaseBranch, res.Rev, res.TipTag)
			return res.Applicable, true, res.Message
		}

		// fresh runs under RunContinuous's mutex, so these plain writes are
		// serialized. A staleResult set here was not classified by the swap
		// branch above, so reset both flags and let the terminal switch
		// classify this genuinely new Result normally.
		if res.Applicable && !res.Fresh {
			staleResult = res
			swapClassified = false
			swapHostTainted = false
		}
		freshness.RealizeTip(realize, pwd, res, c.flakeImageAttr)
		return res.Applicable, res.Fresh, res.Message
	}

	cfg := wavesConfig(c)
	cfg.SeedScopeOf = localloop.SeedScopeResolver(it, caps)
	// stopCleanup retires the relay goroutine only; the SIGTERM/SIGINT
	// disposition deliberately stays installed for the rest of the process
	// (#3520, see stopsignal.Notify).
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()
	cfg.Stop = stopCh
	cfg.Abort = abortCh
	// pending is the quiet query waves.Queue.Pending uses for the stale-drain
	// report's heldBack (#2939). It shares no state with discover, since a
	// reporting-only query is not a dispatch attempt (#2777), and counts via
	// waves.CountReady so blocked, deferred, or claimed issues are not counted
	// as held back.
	pending := func(claimed map[string]bool) (int, error) {
		// held is dropped on purpose: a hold belongs to the other family, so it
		// is not stale-drain heldBack.
		issues, _, err := queryOpenIssues(c, it)
		if err != nil {
			return 0, err
		}
		batch, err := readinessFor(it, issues)
		if err != nil {
			return 0, err
		}
		return waves.CountReady(cfg, it, cf, batch, claimed)
	}
	queue := waves.NewHeadlessQueue(discover, waves.NewLabelClaimer(it, c.Label, c.InProgressLabel), pending, pwd)
	tally := &settle.Tally{}
	if err := waves.RunContinuous(cfg, &waves.Session{Terminated: terminated, Tally: tally}, it, cf, f, s, queue, fresh); err != nil {
		// No reachable path leaves both err and firstQueryErr set: a genuine
		// first-discover error cannot reach a later staleness detection
		// (#2780), and the heldBack query runs on queue.Pending, which never
		// touches firstQueryErr (#2777). See continuousDispatchErr for why
		// the precedence is kept anyway.
		switch terminal := continuousDispatchErr(err, firstQueryErr); {
		case errors.Is(terminal, waves.ErrSignalledStop):
			// Checked first, or it would flatten into exit 3
			// (ErrOpenNoneDispatchable), exit 2 (firstQueryEmpty), or exit 4/5
			// (stale image).
			return waves.ErrSignalledStop
		case errors.Is(terminal, waves.ErrImageStale):
			// When swapClassified, the hot-swap branch already ran Classify, on
			// either disposition, and printed the diagnostic; Classify must never
			// run twice on one Result.
			hostTainted := swapHostTainted
			if !swapClassified {
				hostTainted = guard.Classify(staleResult) == freshness.HostTainted
				if hostTainted {
					fmt.Fprintln(stdout, art.HostTaintDiagnostic(c.BaseBranch, staleResult.Rev, c.flakeImageAttr, staleResult.TipTag, currentImageTag))
				}
			}
			if hostTainted {
				return errImageHostTainted
			}
			return waves.ErrImageStale
		case firstQueryErr != nil:
			// refill swallows every discover error and retries on the next
			// trigger, but the first call has no next trigger once nothing
			// dispatches. Surface it here rather than let it flatten into
			// ErrOpenNoneDispatchable and exit 3.
			return firstQueryErr
		}
		// firstHeld is the first poll's snapshot, which is right only because
		// RunContinuous returns ErrOpenNoneDispatchable solely when nothing was
		// ever dispatched.
		if errors.Is(err, waves.ErrOpenNoneDispatchable) && firstQueryEmpty {
			fmt.Fprintln(stdout, emptyQueueLine(c.Label, firstHeld, "nothing to do"))
			if err := reconcileAfterDispatch(c, it, cf, lp, caps, pwd, stdout); err != nil {
				return err
			}
			_ = guard.Reset()
			return errQueueEmpty
		}
		return err
	}
	fmt.Fprint(stdout, dispatchCompletionBanner(c, tally.Outcomes()))
	return reconcileAfterDispatch(c, it, cf, lp, caps, pwd, stdout)
}

// cmdBuild is the `build` subcommand: realize the sandbox image or store
// closures without running any agent.
func cmdBuild(connectors *connectorruntime.Runtime, stderr io.Writer) int {
	if err := build(connectors); err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return 1
	}
	return 0
}

// writeGithubOutput appends a "key=value\n" line to the file named by
// GITHUB_OUTPUT, GitHub Actions' step-output mechanism. It is a no-op when
// that is unset. Newlines in value become spaces, so one cannot corrupt the
// single-line format.
func writeGithubOutput(key, value string) error {
	path := os.Getenv("GITHUB_OUTPUT")
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	value = strings.ReplaceAll(value, "\n", " ")
	_, err = fmt.Fprintf(f, "%s=%s\n", key, value)
	return err
}

// cmdRecover is the `recover` subcommand: adopt an already-discovered open PR
// with no outcome line and drive it through the merge gate. A signalled stop
// (#3522) maps to exitcode.SignalledStop ahead of the failure return, writing
// neither the recover-reason output nor a stderr line, since a requested stop
// is not a recover failure. Tests pass a spy cleanup to exercise cleanup on
// every exit.
func cmdRecover(lc *launchContext, issueNum string, stdout, stderr io.Writer) int {
	defer lc.cleanup()
	err := recoverByNumber(lc.config, lc.issueTracker, lc.codeForge, lc.capabilities, lc.pwd, lc.factory, lc.merge, lc.terminated, issueNum, stdout, stderr)
	if err == nil {
		return int(exitcode.Dispatched)
	}
	if errors.Is(err, waves.ErrSignalledStop) {
		return int(exitcode.SignalledStop)
	}
	if writeErr := writeGithubOutput("recover-reason", err.Error()); writeErr != nil {
		fmt.Fprintf(stderr, "warning: writing recover-reason output: %v\n", writeErr)
	}
	fmt.Fprintf(stderr, "%s\n", err)
	return int(exitcode.Failed)
}

// cmdRecoverQueue is cmdRecoverQueueScan with includeStranded=false, kept so
// the existing recover tests can call it; production calls cmdRecoverQueueScan.
func cmdRecoverQueue(lc *launchContext, stdout, stderr io.Writer) int {
	return cmdRecoverQueueScan(lc, false, stdout, stderr)
}

// cmdRecoverQueueScan is `recover` with no issue number: one queue-mode pass
// that attempts at most one issue, and also adopts stranded in-progress issues
// when includeStranded. Exit codes follow exitCodeFor (0 attempted, 2 none
// eligible, 7 operator stop); an empty queue and a stop are verdicts, not
// failures, so neither prints to stderr.
func cmdRecoverQueueScan(lc *launchContext, includeStranded bool, stdout, stderr io.Writer) int {
	defer lc.cleanup()
	err := recoverQueueScan(lc.config, lc.issueTracker, lc.codeForge, lc.capabilities, lc.pwd, lc.factory, lc.merge, lc.terminated, includeStranded, stdout, stderr)
	code := exitCodeFor(err)
	if code == int(exitcode.Failed) && err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
	}
	return code
}

// cmdPreview is the `preview` subcommand: report what dispatch would do
// without launching any Box.
func cmdPreview(connectors *connectorruntime.Runtime, stdout, stderr io.Writer, issueNums []string) int {
	if err := preview(connectors, stdout, issueNums); err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return 1
	}
	return 0
}

// selectiveDispatchExitCode translates selectiveListDispatch's result into an
// exitcode.Dispatch code. An operator stop wins ahead of every other verdict
// and is not printed, since a requested stop is not a failure (issue #3522).
// NoneDispatchable applies because a selective wave can defer every listed
// issue, as a queue drain can. Split out to test without bootstrap.
func selectiveDispatchExitCode(lc *launchContext, nums []string, forceYes bool, stdout, stderr io.Writer) int {
	err := selectiveListDispatch(lc.config, lc.issueTracker, lc.codeForge, lc.capabilities, lc.pwd, lc.factory, lc.settler(), lc.terminated, nums, forceYes, isStdinTTY(), os.Stdin, stdout)
	if err == nil {
		return int(exitcode.Dispatched)
	}
	if errors.Is(err, waves.ErrSignalledStop) {
		return int(exitcode.SignalledStop)
	}
	if errors.Is(err, waves.ErrOpenNoneDispatchable) {
		return int(exitcode.NoneDispatchable)
	}
	fmt.Fprintf(stderr, "%s\n", err)
	return int(exitcode.Failed)
}

// cmdDispatchSelective is the `dispatch <nums>` subcommand: an
// operator-supplied issue list that bypasses the label and barrier gates.
func cmdDispatchSelective(lc *launchContext, nums []string, forceYes bool, stdout, stderr io.Writer) int {
	defer lc.cleanup()
	return selectiveDispatchExitCode(lc, nums, forceYes, stdout, stderr)
}

// exitCodeFor translates a run or runContinuousDispatch error into an
// exitcode.Dispatch code. A stop wins over a stale-image or empty-queue
// verdict in the same drain (issue #3520), so the daemon stops rather than
// continuing as on ImageStale; run's one-shot dispatch can return a stop too,
// not only CONTINUOUS_DISPATCH (#3522). HostTainted is a stale image no rebuild can
// fix, so the driving loop must stop rather than loop forever (issue #2113).
func exitCodeFor(err error) int {
	switch {
	case err == nil:
		return int(exitcode.Dispatched)
	case errors.Is(err, waves.ErrSignalledStop):
		return int(exitcode.SignalledStop)
	case errors.Is(err, errQueueEmpty):
		return int(exitcode.QueueEmpty)
	case errors.Is(err, waves.ErrOpenNoneDispatchable):
		return int(exitcode.NoneDispatchable)
	case errors.Is(err, waves.ErrImageStale):
		return int(exitcode.ImageStale)
	case errors.Is(err, errImageHostTainted):
		return int(exitcode.HostTainted)
	default:
		return int(exitcode.Failed)
	}
}

// bootstrapExitCode translates a bootstrap error into an exitcode.Dispatch
// code: ConfigInvalid when it wraps errConfigInvalid, so a caller can tell a
// config-validation failure from any other bootstrap failure (issue #2568),
// BoxAbsent when it wraps errBoxAbsent, Failed otherwise.
func bootstrapExitCode(err error) int {
	switch {
	case err == nil:
		return int(exitcode.Dispatched)
	case errors.Is(err, errConfigInvalid):
		return int(exitcode.ConfigInvalid)
	case errors.Is(err, errBoxAbsent):
		return int(exitcode.BoxAbsent)
	default:
		return int(exitcode.Failed)
	}
}

// runExitCode translates run's result via exitCodeFor, split from cmdDispatch
// to test without bootstrap.
func runExitCode(lc *launchContext, stdout, stderr io.Writer) int {
	err := run(lc, stdout, stderr)
	code := exitCodeFor(err)
	if code == int(exitcode.Failed) && err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
	}
	return code
}

// cmdDispatch is the `dispatch` subcommand: drain the labeled queue.
func cmdDispatch(lc *launchContext, stdout, stderr io.Writer) int {
	defer lc.cleanup()
	return runExitCode(lc, stdout, stderr)
}

// verbHandler is the uniform shape every verbHandlers entry implements. args
// is the subcommand's args with the verb stripped: post-verb args first, then
// any leading pass-through flags (see splitVerb). Output injection is partial.
//
// Injected through stdout/stderr:
//   - doctor, reconcile, preview, registry, dispatch, research and recover's
//     launcher-layer lines (not the globals below)
//   - the other verbs' own handler lines and bootstrap's gate walk
//
// Still process globals: every internal/* package that prints writes to
// os.Stdout/os.Stderr directly, not the injected writers -- among them, not
// exhaustively, waves, dispatch, settle, shutdown, terminate, reconcile,
// freshness, localloop, forge (tracker/forge warnings), runner (the image
// build, EnsureReady, run by build and by bootstrap), and butler (its sweep).
// Launcher-owned globals in package main:
//   - newDispatchFactory's driver-cache warning and dispatchConfig's
//     IssueTextFor (forge.IssueText's warnings): os.Stderr
//   - dispatchConfig.ResolveEnv's BASE_BRANCH diagnostics: os.Stdout
//   - doctor's interactive input and selective dispatch's confirm prompt:
//     os.Stdin
type verbHandler func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int

// verbHandlers is the single source of truth for which subcommands exist
// (issue #1574); a test enumerates its keys. The hidden __complete-issues
// and daemon.LateMergeSweepVerb verbs stay out of it and are dispatched ahead
// of the table lookup, since neither is a documented verb.
var verbHandlers = map[string]verbHandler{
	"build": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		return cmdBuild(connectors, stderr)
	},
	"doctor": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		opts, ok := parseDoctorFlags(args, stderr)
		if !ok {
			return 1
		}
		return cmdDoctor(connectors, opts, stdout, stderr)
	},
	"reconcile": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		return cmdReconcile(connectors, stdout, stderr)
	},
	"late-merges": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		return cmdLateMergeSweep(connectors, stdout, stderr)
	},
	"recover": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		// noBuild and yes are dispatch/research knobs recover has no use for.
		// remaining is used unfiltered, since recover's non-numeric IDs must
		// survive; see parseIssuePositionals in flags.go.
		parsed, includeStranded, err := parseRecoverArgs(args)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if parsed.selfContained {
			fmt.Fprintln(stderr, "flag --self-contained is only valid for the research subcommand")
			return 1
		}
		lc, err := bootstrap(connectors, stdout, true, dispatchkind.Work, false)
		if err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			if len(parsed.remaining) < 1 {
				return bootstrapExitCode(err)
			}
			return 1
		}
		if len(parsed.remaining) < 1 {
			return cmdRecoverQueueScan(lc, includeStranded, stdout, stderr)
		}
		return cmdRecover(lc, parsed.remaining[0], stdout, stderr)
	},
	"demand": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		return cmdDemand(connectors, dispatchkind.Work, dispatchkind.Research, args, stdout, stderr)
	},
	"preview": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		// remaining is the issue-ID list, unfiltered (issue #3054, #3055).
		// Unlike dispatch and recover, preview ignores --self-contained rather
		// than rejecting it, matching its earlier behavior.
		parsed := parseIssuePositionals(args)
		return cmdPreview(connectors, stdout, stderr, parsed.remaining)
	},
	"dispatch": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		parsed := parseIssuePositionals(args)
		if parsed.selfContained {
			fmt.Fprintln(stderr, "flag --self-contained is only valid for the research subcommand")
			return 1
		}
		lc, err := bootstrap(connectors, stdout, !parsed.noBuild, dispatchkind.Work, false)
		if err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return bootstrapExitCode(err)
		}
		if len(parsed.remaining) > 0 {
			return cmdDispatchSelective(lc, parsed.remaining, parsed.yes, stdout, stderr)
		}
		return cmdDispatch(lc, stdout, stderr)
	},
	"research": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		parsed := parseIssuePositionals(args)
		lc, err := bootstrap(connectors, stdout, !parsed.noBuild, dispatchkind.Research, parsed.selfContained)
		if err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return bootstrapExitCode(err)
		}
		if len(parsed.remaining) > 0 {
			return cmdDispatchSelective(lc, parsed.remaining, parsed.yes, stdout, stderr)
		}
		return cmdDispatch(lc, stdout, stderr)
	},
	"butler":   ledgerVerbHandler(dispatchkind.Butler, "chore"),
	"security": ledgerVerbHandler(dispatchkind.Security, "source"),
	"stats":    cmdStats,
	"registry": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		if len(args) == 0 || args[0] != "discover" {
			fmt.Fprintln(stderr, subcommandUsage("registry"))
			return 1
		}
		return cmdRegistryDiscover(ecosystem.Registered(), args[1:], stdout, stderr)
	},
	"connectors": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		if len(args) == 0 || args[0] != "accept" {
			fmt.Fprintln(stderr, subcommandUsage("connectors"))
			return 1
		}
		return cmdConnectorsAccept(launcherInput.Backends, args[1:], stdout, stderr)
	},
}

// mainRunIntercepts maps each spelling mainRun acts on before parseFlags to
// its lib/cli-flags.nix row name. Every key must be an intercepted row's long
// or short spelling; TestMainRunIntercepts_MatchCliFlags pins both directions.
var mainRunIntercepts = map[string]string{
	"--help":    "help",
	"-h":        "help",
	"--all":     "all",
	"--version": "version",
}

// configErrorCode is the exit code for a configuration error found before the
// verb dispatches: dispatchCode, except for doctor, whose own exit-code table
// reports config problems as DoctorConfigInvalid (issue #6716). demand never
// reaches here: failConfig routes it to its record first.
func configErrorCode(verb string, dispatchCode int) int {
	switch verb {
	case "doctor":
		return int(exitcode.DoctorConfigInvalid)
	}
	return dispatchCode
}

// failConfig reports a configuration error found before the verb dispatches:
// err on stderr and configErrorCode's exit code, plus demand's config record
// on stdout, since its caller reads stdout and never stderr.
func failConfig(verb string, dispatchCode int, err error, stdout, stderr io.Writer) int {
	if verb == "demand" {
		return writeDemandFailure(demandConfigError{err}, stdout, stderr)
	}
	fmt.Fprintf(stderr, "%s\n", err)
	return configErrorCode(verb, dispatchCode)
}

// failInternal reports a failure of the process itself, found after the verb is
// known but before its handler runs: err on stderr and exit 1, plus demand's
// internal record on stdout, since demand's caller never reads stderr.
func failInternal(verb string, err error, stdout, stderr io.Writer) int {
	if verb == "demand" {
		return writeDemandFailure(demandInternalError{err}, stdout, stderr)
	}
	fmt.Fprintf(stderr, "%s\n", err)
	return int(exitcode.Failed)
}

// failArgs reports argv that fails to parse: err on stderr and exit 1, except
// for demand, whose caller reads only its stdout record. Doctor keeps exit 1
// here, unlike its other config errors. The verb is read from the tokens ahead
// of the one that broke parsing, since parsing never got to name it: a flag
// ahead of the verb that fails to parse prints no record.
func failArgs(argv []string, err error, stdout, stderr io.Writer) int {
	_, rest, _ := extractInputFlag(argv)
	sc, _ := scanFlags(rest)
	if verbSoFar(sc.remaining) == "demand" {
		return writeDemandFailure(demandConfigError{err}, stdout, stderr)
	}
	fmt.Fprintf(stderr, "%s\n", err)
	return int(exitcode.Failed)
}

// verbExit is the exit code for a handler's result. demand is exempt from
// sandboxVerdict: its codes are exitcode.Demand's, and it vets the sandbox
// itself before it writes its record.
func verbExit(verb string, code int, connectors *connectorruntime.Runtime, stderr io.Writer) int {
	if verb == "demand" {
		return code
	}
	return sandboxVerdict(code, connectors, stderr)
}

// preDispatchVerb is the verb argv names, found without acting on any of it,
// for the ambient-knob check that runs before mainRun parses anything. argv
// that mainRun treats as help (decided by mainRunIntercepts, at any position),
// fails to parse, or names no verb yields "".
func preDispatchVerb(argv []string) string {
	for _, a := range argv {
		if mainRunIntercepts[a] == "help" {
			return ""
		}
	}
	_, argv, err := extractInputFlag(argv)
	if err != nil {
		return ""
	}
	sc, err := scanFlags(argv)
	if err != nil || inputdoc.CheckSchemaFlags(sc.schemaArgs) != nil {
		return ""
	}
	verb, _ := splitVerb(sc.remaining)
	return verb
}

// newConnectorRuntime is how the program builds its Connector runtime. A var
// so a test binary, which has no runner to start a sandbox on, installs the
// in-process engine instead.
var newConnectorRuntime = connectorsetup.New

// mainRun parses argv and dispatches to the selected subcommand, returning the
// process exit code. stdout and stderr are injected so tests can assert on
// help and error output without touching the real process streams.
func mainRun(argv []string, stdout, stderr io.Writer) (code int) {
	// The Runtime-only form's exit is pass/fail and nothing else (issue
	// #8539), so a failure before any runner row ran folds into it too.
	runtimeOnly := runtimeOnlyDoctor(argv)
	defer func() {
		if runtimeOnly && code != 0 {
			code = int(exitcode.RuntimeCheckFailed)
		}
	}()
	// Installed before any subcommand handler runs, so SPINDRIFT_REPORT_FD is
	// close-on-exec before this process spawns its first Box, runtime, or
	// subprocess (issue #3627).
	report.Install(report.FromEnv(os.Getenv, stderr))
	help, helpAll := false, false
	for _, a := range argv {
		switch mainRunIntercepts[a] {
		case "help":
			help = true
		case "all":
			helpAll = true
		case "version":
			printVersion(stdout)
			return 0
		}
	}
	// Ahead of help so a stray knob stops --help too (ADR 0020); Resolve
	// repeats the check for the verbs.
	if err := ambientKnobEnvError(); err != nil {
		return failConfig(preDispatchVerb(argv), int(exitcode.ConfigInvalid), err, stdout, stderr)
	}
	if help {
		if helpAll {
			printHelpFull(stdout)
		} else {
			printHelp(stdout)
		}
		return 0
	}
	origArgv := argv
	inputPath, argv, err := extractInputFlag(argv)
	if err != nil {
		return failArgs(origArgv, err, stdout, stderr)
	}
	args, schemaArgs, err := parseFlags(argv)
	if err != nil {
		return failArgs(origArgv, err, stdout, stderr)
	}
	if len(args) == 0 {
		// Bare `spindrift` prints help rather than silently dispatching (issue
		// #555); `dispatch` is the sole way to drain the queue.
		printHelp(stdout)
		return 0
	}
	// Pass-through booleans such as --no-build may precede the verb (issue
	// #3784), so args[0] is not necessarily it.
	verb, rest := splitVerb(args)
	var doc *inputdoc.Document
	if inputPath != "" {
		if doc, err = inputdoc.Load(inputPath); err != nil {
			return failConfig(verb, 1, err, stdout, stderr)
		}
	}
	env := processEnv()
	resolved, err := inputdoc.Resolve(schemaArgs, doc, env)
	if err != nil {
		if errors.Is(err, inputdoc.ErrConfigInvalid) {
			return failConfig(verb, int(exitcode.ConfigInvalid), err, stdout, stderr)
		}
		return failInternal(verb, err, stdout, stderr)
	}
	rows, err := driverrows.Parse(resolved.Drivers)
	if err != nil {
		return failConfig(verb, int(exitcode.ConfigInvalid), err, stdout, stderr)
	}
	backends, err := backendrows.Decode(resolved.Backends, backendRowSetting(resolved, env), backendkit.RowGates())
	if err != nil {
		return failConfig(verb, int(exitcode.ConfigInvalid), err, stdout, stderr)
	}
	launcherInput, launcherDriverRows, launcherBackendRows = resolved, rows, backends
	if runtimeOnly {
		// Ahead of the secret fallback and the Connector runtime: both resolve
		// credentials, which this form must not.
		opts, ok := parseDoctorFlags(rest, stderr)
		if !ok {
			return 1
		}
		return doctorRuntimeOnlyReport(loadConfig(nil), opts, stdout)
	}
	// Both run after launcherInput is in place: CODE_FORGE and ISSUE_TRACKER may
	// be set through the document alone. The fallback runs first: it exports a
	// core secret the row sources then read, so the template runs once.
	if err := applySecretCmdFallback(); err != nil {
		return failInternal(verb, err, stdout, stderr)
	}
	in, err := connectorInput()
	if err != nil {
		return failInternal(verb, err, stdout, stderr)
	}
	// The runtime is built before the verb parses its own args, so read the
	// bare --no-build token here, for the verbs that act on it.
	in.NoBuild = verbHonoursNoBuild(verb) && slices.Contains(rest, "--no-build")
	connectors, err := newConnectorRuntime(in, connectorsetup.Options{Interactive: isInteractiveTTY()})
	if err != nil {
		return failInternal(verb, err, stdout, stderr)
	}
	defer func() { _ = connectors.Close() }()
	_, driverWarning := resolveDriver()
	fmt.Fprint(stderr, driverWarning)
	if verb == "" {
		fmt.Fprint(stderr, "missing subcommand\n\n")
		printHelp(stderr)
		return 1
	}
	if verb == "__complete-issues" {
		return cmdCompleteIssues(connectors)
	}
	if verb == daemon.LateMergeSweepVerb {
		return sandboxVerdict(cmdLateMergeSweep(connectors, stdout, stderr), connectors, stderr)
	}
	if handler, ok := verbHandlers[verb]; ok {
		return verbExit(verb, handler(connectors, rest, stdout, stderr), connectors, stderr)
	}
	// Unrecognized subcommand prints help rather than dispatching (issue #555).
	fmt.Fprintf(stderr, "unknown subcommand: %s\n\n", verb)
	printHelp(stderr)
	return 1
}

// sandboxVerdict fails a run that ended well (it dispatched, or found nothing
// to dispatch) but whose Connector sandbox did not start. A load site is free
// to swallow that error (a probe falls to its next answer), so the run's
// result is not left to them. It reads the code as an exitcode.Dispatch, so a
// verb with another table (see verbExit) is not passed through it.
func sandboxVerdict(code int, connectors *connectorruntime.Runtime, stderr io.Writer) int {
	switch exitcode.Dispatch(code) {
	case exitcode.Dispatched, exitcode.QueueEmpty, exitcode.NoneDispatchable:
		if err := connectors.SandboxFailure(); err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return int(exitcode.Failed)
		}
	}
	return code
}

func main() {
	os.Exit(mainRun(os.Args[1:], os.Stdout, os.Stderr))
}

// primaryLogPath resolves num to its Dispatch's primary Pass log, reading
// os.Getwd at call time like localloop.Wired.OutboxDir. A Getwd failure
// degrades to "", which settle treats as no log to append to.
func primaryLogPath(num string) string {
	pwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "==> primary log path: os.Getwd failed: %v\n", err)
		return ""
	}
	return dispatch.LogPathFor(pwd, num)
}

// clearReleaseRecord drops num's release record, reading os.Getwd at
// call time like primaryLogPath.
func clearReleaseRecord(num string) error {
	pwd, err := os.Getwd()
	if err != nil {
		return err
	}
	return record.ClearRelease(pwd, num)
}

// recoverSettled is a recover terminal settle that holds no Dispatcher: it
// settles the prior work Dispatch's Record, so the empty RecordID makes
// settle.RecoverSettled read the ID from the primary log's dispatch_start stamp.
func recoverSettled(c config, num string, v settle.Verdict, note string) {
	settle.RecoverSettled(dispatchkey.Issue(num), primaryLogPath(num), v, hostop.DispatchSettled{Note: note}, c.connectors.Drivers())
}
