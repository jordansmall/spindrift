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
	"spindrift.dev/launcher/internal/signalsocket"
	"spindrift.dev/launcher/internal/stopsignal"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/waves"
)

type config struct {
	// One field per lib/env-schema.nix host-config entry,
	// loaded by loadSchemaConfig. Embedded by value so a copy-and-mutate helper
	// like applyDispatchKind can never alias the caller's config through it.
	inputdoc.Knobs

	// artifacts is the Launcher input document's artifacts section, handed whole
	// to the selected runner family, which reads only its own part.
	artifacts inputdoc.Artifacts

	// connectors is the runtime a Connector-routed backend factory builds its
	// tracker over; nil in a test that builds no Connector-routed tracker.
	connectors *connectorruntime.Runtime

	// imageTag/flakeImageAttr are the only artifacts core reads itself: the OCI
	// image's content-hash tag, or under bwrap the agent closure's store path.
	imageTag          string
	flakeImageAttr    string
	flakeLauncherAttr string

	// loadedLauncherHash is the nix store hash of the launcher-currency package
	// this binary was built from; freshness.Probe compares it against the
	// base-branch tip's.
	loadedLauncherHash string

	// Runtime: podman | docker | rancher | bwrap (runner.ValidValues)
	runtime string

	// runnerKind ("bwrap" or "oci", issue #2538) is what runner selection reads,
	// never runtime, whose operator-facing names (podman, docker, rancher) aren't
	// "oci" literally.
	runnerKind string

	// boxArtifact is BOX_ARTIFACT (ADR 0069); empty takes the runner family's
	// artifact (see config.artifact).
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

	// registryProxyRoutes is the resolved registry-proxy route table (ADR 0045),
	// which bootstrap resolves exactly once. Nil when the proxy is off.
	registryProxyRoutes []registryproxy.Route
	// registryProxyBinding is the routes file's Binding variant (ADR 0079).
	registryProxyBinding registryvocab.Binding

	// boxEnvVars is the space-separated list of env var names forwarded into
	// each Box container. The nix-rendered preamble sets it from the schema's
	// boxEnv=true entries, so the Go source never enumerates them by hand.
	boxEnvVars string

	// dispatchKind is nil for the verbs that do not dispatch. Set via
	// applyDispatchKind, never from config: it is operator intent carried by
	// which subcommand launched.
	dispatchKind *dispatchkind.Descriptor

	// workLabel is the configured work LABEL, captured by applyDispatchKind
	// before its swap blanks c.Label for a label-less family (ADR 0056). A
	// second application captures the prior kind's label instead.
	workLabel string

	// selfContained is the research kind's no-repo sub-mode: the Box clones no
	// repo, and validation permits no REPO_SLUG or GH_TOKEN.
	selfContained bool

	// otherFamilyInProgressLabels are every other Dispatch kind's in-progress
	// labels. queryOpenIssues skips an issue carrying any, so a researcher and a
	// worker never share an issue.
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

// artifact resolves c.boxArtifact to its freshness adapter. An unset
// BOX_ARTIFACT takes the runner family's artifact, so a bwrap run without the
// key is not compared as an OCI image.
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

// applyDispatchKind sets c's dispatchKind and swaps the lifecycle labels to
// kind's family. The configured work labels are captured before the swap,
// since another family's in-progress label may be one.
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
// fields.
func newIssue(fi forge.Issue) issue {
	return issue{number: fi.Number, title: fi.Title, priority: fi.Priority, body: fi.Body}
}

func loadConfig(connectors *connectorruntime.Runtime) config {
	sc := loadSchemaConfig()

	art := docArtifacts()
	shared := art.Shared
	runtime := shared.Runtime.String()
	// No runtime-name fallback: the nix pipeline always renders RUNNER_KIND
	// alongside RUNTIME. A direct binary invocation with no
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
	// outboxRelayCapable has no production reader; it is kept so this struct
	// mirrors the four rendered artifacts the doc-trust branch needs all of.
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
// effect. The document's artifacts describe the pairing baked at build time,
// so a runtime override, a partial render, or no document falls back to the
// registry.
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
// signals for the pairing in effect, trusting the document or falling back as
// resolveCapabilitySignals does.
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
// all three: the gates differ in override semantics.
func resolveAgentPresenceSignals(drivers *driver.Set, driverName string) agentPresence {
	var filerEnabled, workerProvisioned, scoutProvisioned bool
	filerModel := resolvedKnob("FILER_MODEL")
	workerModel := resolvedKnob("WORKER_MODEL")
	scoutModel := resolvedKnob("SCOUT_MODEL")

	filerEnabled = filerModel != ""

	// A Driver with provider-namespaced model ids drops a WORKER_MODEL without a
	// "/", as lib/mkHarness.nix's rosterWithoutBareWorker drops a bare worker.
	// Such a Driver provisions the Filer and scout like any other, so they skip
	// this branch: see lib/mkHarness.nix's scoutProvisioned comment.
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
		// Both are eval-time bakes of the roster, which a dispatch-time model
		// override cannot change, so trust them whenever present.
		filerEnabled = filerV
		workerProvisioned = workerV
	}
	// Its own gate: a document without SCOUT_PROVISIONED must fall back for
	// scout alone rather than defeat trust in the roster pair.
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

// validateConfig runs validate's checks minus the runtime prerequisite, which
// doctor prints on its own advisory line, and joins every failure so cmdDoctor
// names them all at once.
func validateConfig(c config) error {
	return validateConfigChecks(c, doctorExtraChecks(c))
}

// validateConfigChecks is validateConfig over a caller-supplied checks slice,
// so a caller can pass memoized checks instead of fresh Probes. doctor.Blocking
// decides failure, so a degraded row stays advisory.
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
// Recoverable and Ambiguous are fixed literals, not knobs.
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
// shutdown gate. Ambiguous counts only for a kind whose Box can emit it;
// research verdict labels count because a claim strips them.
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

// newIssueTracker returns the IssueTracker adapter selected by ISSUE_TRACKER.
// An unregistered name is unreachable post-validate and panics; a constructor
// error (a Connector that will not load) is returned.
func newIssueTracker(c config) (forge.IssueTracker, error) {
	s, ok := backendkit.Resolve(c.IssueTracker, launcherBackendRows)
	if !ok || s.NewIssueTracker == nil {
		panic(fmt.Sprintf("newIssueTracker: ISSUE_TRACKER=%q is not a registered tracker (validate should have rejected it)", c.IssueTracker))
	}
	return s.NewIssueTracker(backendShared(c), c.knobLookup)
}

// issueReader builds the Signal socket's host issue reader. The scope comes
// from resolved config, never the request (ADR 0052). A tracker with a read
// scope hook that resolved none is a misconfiguration, so it warns.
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

// issueSearcher builds the issue-search verb's searcher, served only where the
// issue verb is. The nil is returned explicitly: a typed-nil wrapper would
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

// newCodeForge returns the CodeForge adapter for the CODE_FORGE row. parent is
// only the local seam's Integration-branch key (ADR 0033). An unregistered
// name panics (unreachable post-validate); a constructor error is returned.
func newCodeForge(c config, parent local.SanitizedParent, it forge.IssueTracker) (forge.CodeForge, error) {
	s, ok := backendkit.Resolve(c.CodeForge, launcherBackendRows)
	if !ok || s.NewCodeForge == nil {
		panic(fmt.Sprintf("newCodeForge: CODE_FORGE=%q is not a registered code forge (validate should have rejected it)", c.CodeForge))
	}
	return s.NewCodeForge(backendShared(c), c.knobLookup, parent, it)
}

// dispatchCompletionBanner returns the end-of-dispatch line. Undelivered
// dispatches are named in a forge-neutral line, since a merge-blocked one may
// or may not have pushed or opened a PR.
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

// runnerForKind builds the run-time runner for c.runnerKind, never c.runtime,
// whose operator-facing names are not runner families.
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
// (ADR 0033) once that exists, so a Box builds on whatever has landed so far.
func localBaseBranchResolver(c config, it forge.IssueTracker, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) func(num, name string) string {
	if !caps.ForgeDescriptor.HostMediatedRemote {
		return func(_, name string) string { return resolveBoxEnvVar(name) }
	}
	return func(num, name string) string {
		if name == "BASE_BRANCH" {
			// Resolved per call, never cached: a later seam in the same continuous
			// run must see the Integration branch as it stands then, and each num
			// may resolve to a different parent.
			integrationBranch := local.IntegrationBranch(lw.ResolveParent(num))
			exists, err := cf.BranchExists(integrationBranch)
			switch {
			case err == nil && exists:
				return integrationBranch
			case err != nil:
				fmt.Printf("!! BASE_BRANCH: checking %s: %v; falling back to %s\n", integrationBranch, err, c.BaseBranch)
			default:
				// A blocker-free seam legitimately seeds from base. A seam with
				// blockers should have been held by the readiness gate, so reaching
				// here means one slipped through: say so loudly.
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

// hostGitConfigResolver wraps next, answering host git config knobs from the
// startup snapshot, so Box and host commits carry one identity. An empty
// snapshot stays empty, so the Box's GIT_USER_NAME guard still fires.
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
// same three ints.
func retryPolicy(c config) retry.Policy {
	return retry.Policy{
		Max:    c.TransientRetryMax,
		Unit:   time.Duration(c.TransientBackoffSecs) * time.Second,
		Jitter: time.Duration(c.HoldJitterSecs) * time.Second,
	}
}

// dispatchConfig builds the subset of config a dispatch.Factory needs. caps
// arrives pre-resolved; an --input document that contradicts the registry is
// an accepted gap.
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
		// The explicit flag only, not resolvedKnob: document and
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
		// forge.ResolveOpenPR keeps a zero-exit rate-limited retry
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

// newDispatchFactory constructs the dispatch.Factory for one dispatch entry
// point. A driver-cache failure degrades to no cache, since the cache is only
// a resume optimization; a Driver load failure is fatal.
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

// settleConfig builds the subset of config a settle.Settle needs.
// CodeForgeForIssue resolves a per-issue instance for CODE_FORGE=local (ADR
// 0033) and returns cf otherwise. caps is not re-resolved with a substituted
// cf: substitute both or neither.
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
		// Policy reuses dispatch's transient-retry tuning: it covers the
		// rebase-push backoff and the merge-transient retry cap, which is not
		// MaxRebaseAttempts, a merge-conflict budget.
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

// newSettlers constructs the one settler for a dispatch entry point; it is the
// only switch on the Settle axis. merge is the concrete *settle.Settle:
// nil-check it before storing it in a settle.MergeSettler, or a nil pointer
// becomes a non-nil interface.
func newSettlers(strategy dispatchkind.Settle, c config, it forge.IssueTracker, lw *localloop.Wired, cf forge.CodeForge, caps forge.Capabilities) (merge *settle.Settle, verdict *settle.ResearchSettle, terminated *terminate.Registry, err error) {
	switch strategy {
	case dispatchkind.SettleMerge, dispatchkind.SettleLedger:
		s := settle.New(settleConfig(c, lw, cf, caps), it, cf)
		return s, nil, s.Registry(), nil
	case dispatchkind.SettleVerdict:
		vl := researchVerdictLabels(c)
		return nil, settle.NewResearchSettle(it, vl, c.kind().FindingLabel).WithClearReleaseRecord(clearReleaseRecord), terminate.NewRegistry(), nil
	default:
		return nil, nil, nil, fmt.Errorf("no settler wired for settle strategy %d (kind %q)", strategy, c.kind().Name)
	}
}

// wavesConfig builds the subset of config the wave engine (internal/waves)
// needs.
func wavesConfig(c config) waves.Config {
	return waves.Config{
		MaxParallel:    c.MaxParallel,
		MaxJobs:        c.MaxJobs,
		OverlapGate:    c.OverlapGate,
		SettledLabels:  settledLabels(c),
		FailedLabel:    c.FailedLabel,
		BranchPrefix:   c.BranchPrefix,
		IgnoreBlockers: c.kind().AdviseOnly,
		Verb:           c.kind().Verb,
		// The same tuning dispatch's exit-retry path and settleConfig thread,
		// here reaching RunContinuous's rate-limited re-discover loop.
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

// errLaunchGateConfigInvalid wraps the config-only launch gates' errors. It is
// distinct from errConfigInvalid because bootstrap, preview and recover also
// call these gates, and sharing it would move their exit code to 6.
var errLaunchGateConfigInvalid = errors.New("launch gate config invalid")

// launchGateConfigError is what the config-only launch gates return. Error()
// is only the operator-facing text, which callers print verbatim; Unwrap()
// exposes the sentinel.
type launchGateConfigError struct {
	msg string
}

func (e *launchGateConfigError) Error() string { return e.msg }
func (e *launchGateConfigError) Unwrap() error { return errLaunchGateConfigInvalid }

func newLaunchGateConfigError(format string, args ...any) error {
	return &launchGateConfigError{msg: fmt.Sprintf(format, args...)}
}

// launchGateConnectivityError is what a network launch gate returns when the
// forge could not be reached. Error() is the bare operator-facing text;
// Unwrap() classifies it as doctor.ErrConnectivity and keeps the forge's error.
type launchGateConnectivityError struct {
	msg string
	err error
}

func (e *launchGateConnectivityError) Error() string   { return e.msg }
func (e *launchGateConnectivityError) Unwrap() []error { return []error{doctor.ErrConnectivity, e.err} }

func newLaunchGateConnectivityError(err error, format string, args ...any) error {
	return &launchGateConnectivityError{msg: fmt.Sprintf(format, args...), err: err}
}

// checkReadOnlyCapabilityGate requires the selected forge and tracker to
// support host mediation, since every Box is denied the write token.
// mkHarness's readOnlyCapabilityOk assert proves this at build time; this gate
// backstops a runtime override.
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
// row is not PRReviewCapable (ADR 0080). mkHarness's prReviewFeedbackOk assert
// proves this at build time; this gate backstops a runtime override.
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
// time; this gate backstops a runtime override.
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
// combinations mkHarness's asserts cannot see: a mode the runner family does
// not list, and a non-open mode beside a raw network knob, where the raw knob
// would win with full egress.
func checkNetworkModeRuntimeGate(c config) error {
	// Keys on runnerKind, never runtime: RUNNER_KIND=bwrap/RUNTIME=podman is
	// supported, and keying on runtime would let an unsupported mode reach the
	// bwrap adapter. runner.Lookup rejects an unknown RUNNER_KIND.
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

// errQueueEmpty means there is nothing to do right now. It and its sibling
// sentinels each map to a distinct exit code so a driving loop like the daemon
// can tell terminations apart; see exitCodeFor.
var errQueueEmpty = errors.New("queue empty")

// installStopSignal is a test seam so tests drive waves.Config.Stop and Abort
// through fake channels instead of a real SIGTERM/SIGINT.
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

// logHeldIssues announces each held issue once per run. seen is its own map,
// since a held issue is never in the dispatchable set logDiscoveryPoll tracks.
func logHeldIssues(held []heldIssue, seen map[string]bool, stdout io.Writer) {
	for _, h := range held {
		if !seen[h.number] {
			seen[h.number] = true
			fmt.Fprintln(stdout, heldLine(h))
		}
	}
}

// emptyQueueLine is the terminal line for a queue with nothing to dispatch.
// With held issues it says "dispatchable" rather than "open", since another
// family owned what was in the queue; nothing is then ignored.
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

// discoverIssues resolves the batch of issues to dispatch. When ISSUE_NUMBER
// is set the workflow already claimed that issue, so it is targeted directly:
// a label query could pick up a different issue stranded on the in-progress
// label by an earlier crash.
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

// queryOpenIssues fetches the dispatchable batch, priority-sorted and cut to
// forge.ResultPageLimit, plus the issues the other family holds. It prints
// nothing, so a polling caller decides what to announce.
func queryOpenIssues(c config, it forge.IssueTracker) ([]issue, []heldIssue, error) {
	rawIssues, err := it.ListIssues(forge.Dispatchable)
	if err != nil {
		return nil, nil, err
	}
	var issues []issue
	var held []heldIssue
	for _, fi := range rawIssues {
		// Filtering the tracker-returned Labels, not a -label: query qualifier,
		// sees in-progress work started by another launcher, CI, or a human.
		if i := slices.IndexFunc(c.otherFamilyInProgressLabels, func(l string) bool {
			return containsLabel(fi.Labels, l)
		}); i >= 0 {
			held = append(held, heldIssue{number: fi.Number, label: c.otherFamilyInProgressLabels[i]})
			continue
		}
		issues = append(issues, newIssue(fi))
	}
	// Priority orders the whole pool before the ResultPageLimit window bounds
	// the DepsOf fan-out, so old Low issues cannot starve newer High ones (ADR
	// 0040). Stable: oldest-first stays the tiebreak.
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

// logDiscoveryPoll prints the "==> querying open" line and records this poll's
// numbers into seen. The first poll always announces; later polls only when
// they surface a new number.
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

// recoverIssue is the hand-run `recover <n>`, never an automatic sweep. A miss
// comes back as the error, whose text cmdRecover writes as the workflow's
// recover-reason. The caller owns the one signal install.
func recoverIssue(stopCh, abortCh <-chan struct{}, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities, pwd string, f *dispatch.Factory, s settle.MergeSettler, terminated *terminate.Registry, issueNum string, stdout, stderr io.Writer) error {
	taker := newRecoveryTaker(c, it, cf, caps, pwd, f, s, terminated, stopCh, abortCh)
	out, err := taker.Take(recovery.PlanNamed(issueNum))
	renderOutcome(c, issueNum, out, stdout, stderr)
	switch {
	case err != nil:
		return err
	case out.Result == recovery.Stopped || out.Signalled:
		return waves.ErrSignalledStop
	case out.Result == recovery.NotTaken && out.Reason == recovery.ReasonLockHeld:
		skipOwned(stdout, issueNum)
	}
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

	// A bare agent-in-progress issue is never adopted automatically: with no
	// liveness signal it is indistinguishable from one a live runner is
	// committing to. Only an explicit recover adopts one.
	if resolveOrigin(c) == waves.OriginDiscovered && c.ContinuousDispatch {
		return runContinuousDispatch(c, it, cf, pwd, f, s, terminated, runner.NixEvaluator{}, runner.NixRealizer{}, lp, stdout, stderr)
	}

	// Installed once, ahead of discoverIssues, as in runContinuousDispatch: a
	// signal before discovery must still win over errQueueEmpty and
	// ErrOpenNoneDispatchable.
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
		if errors.Is(err, waves.ErrAllLockHeld) {
			if rerr := reconcileAfterDispatch(c, it, cf, lp, caps, pwd, stdout); rerr != nil {
				return rerr
			}
		}
		return err
	}

	fmt.Fprint(stdout, dispatchCompletionBanner(c, tally.Outcomes()))
	return reconcileAfterDispatch(c, it, cf, lp, caps, pwd, stdout)
}

// signalledOr returns waves.ErrSignalledStop when a stop or abort has already
// fired, and err otherwise. Every early return before waves.Dispatch applies
// it, or a signal that fired first would flatten into a pre-Dispatch error.
func signalledOr(stop, abort <-chan struct{}, err error) error {
	if waves.SignalledStopAlready(stop, abort) {
		return waves.ErrSignalledStop
	}
	return err
}

// continuousDispatchErr picks runContinuousDispatch's terminal error: a
// signalled stop wins, then ErrImageStale, then firstQueryErr. The
// stale-vs-query pair is unreachable but kept as tested intent; the stop
// precedence is live.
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
// which would let a verb that depends on its verdict carry on unchecked.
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
// slot-refill mode. There is no empty-queue precheck: the discover closure's
// first call is the only query before the first dispatch.
func runContinuousDispatch(c config, it forge.IssueTracker, cf forge.CodeForge, pwd string, f *dispatch.Factory, s settle.Settler, terminated *terminate.Registry, eval freshness.Evaluator, realize freshness.Realizer, lp reconcile.LivenessProbe, stdout, stderr io.Writer) error {
	if err := requireCheckout(pwd, "continuous dispatch's freshness probe"); err != nil {
		return err
	}
	// Resolved fresh rather than threaded in: unlike run's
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
	// ErrOpenNoneDispatchable to exit 2.
	firstQuery := true
	firstQueryEmpty := false
	var firstHeld []heldIssue
	var firstQueryErr error
	// seenIssues is logDiscoveryPoll's per-run dedupe state.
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
	// currentImageTag is the baseline Probe compares against. It advances after
	// every successful hot-swap, so a later probe against an unchanged base tip
	// converges to fresh (ADR 0043).
	currentImageTag := c.imageTag
	// swapClassified records that the hot-swap branch already ran
	// guard.Classify on this staleResult. Classify records and clears persisted
	// state, so it must never run twice on one Result.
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
		// draining (ADR 0043). LauncherFresh excludes a both-moved verdict, where
		// the launcher wins; flakeLauncherAttr excludes an unconfigured launcher.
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
			// res.TipTag becomes both a bind-mount source and a path component, so
			// reject anything that is not a genuine store path.
			if !strings.HasPrefix(res.TipTag, "/nix/store/") {
				fmt.Fprintf(stderr, "==> %s hot-swap: realized tip tag %q is not a nix store path, draining instead\n", art.Name, res.TipTag)
				return drain()
			}
			// The runner family prepares the realized closure before a Box binds
			// it (ADR 0043, ADR 0069); draining beats binding an unprepared
			// generation, which would fail every later Box launch.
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
		// branch, so reset both flags.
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
	// pending is the quiet query behind the stale-drain report's heldBack. It
	// shares no state with discover, since a reporting-only query is not a
	// dispatch attempt, and counts only ready issues.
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
		// No reachable path leaves both err and firstQueryErr set; see
		// continuousDispatchErr for why the precedence is kept anyway.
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
			// refill retries a discover error on its next trigger, but the first
			// call has none once nothing dispatches. Surface it here rather than
			// let it flatten into ErrOpenNoneDispatchable.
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

// writeGithubOutput appends a "key=value" line to the GITHUB_OUTPUT file, and
// is a no-op when that is unset. Newlines in value become spaces, so one
// cannot corrupt the single-line format.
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

// cmdRecover is the `recover` subcommand: adopt an open PR with no outcome
// line and drive it through the merge gate. A signalled stop is not a recover
// failure, so it writes no recover-reason.
func cmdRecover(lc *launchContext, issueNum string, stdout, stderr io.Writer) int {
	defer lc.cleanup()
	// Installed once, ahead of it.Issue, exactly as run() places its own
	// install ahead of discoverIssues: a signal that fired before the
	// take must win over its failure exits, not just an adopt already in flight.
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()
	return recoverExit(recoverIssue(stopCh, abortCh, lc.config, lc.issueTracker, lc.codeForge, lc.capabilities, lc.pwd, lc.factory, lc.merge, lc.terminated, issueNum, stdout, stderr), stderr)
}

// recoverExit maps a hand-run recover's result to its exit code. A signalled
// stop is not a failure, so it writes neither the recover-reason output nor a
// stderr line.
func recoverExit(err error, stderr io.Writer) int {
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

// cmdRecoverQueueScan is `recover` with no issue number: one queue-mode pass
// that attempts at most one issue. An empty queue and a stop are verdicts, not
// failures, so neither prints to stderr.
func cmdRecoverQueueScan(lc *launchContext, includeStranded bool, stdout, stderr io.Writer) int {
	defer lc.cleanup()
	stopCh, abortCh, stopCleanup := installStopSignal()
	defer stopCleanup()
	err := recoverQueueScan(stopCh, abortCh, lc.config, lc.issueTracker, lc.codeForge, lc.capabilities, lc.pwd, lc.factory, lc.merge, lc.terminated, includeStranded, stdout, stderr)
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
// exitcode.Dispatch code. An operator stop wins and is not printed.
// NoneDispatchable applies because a selective wave can defer every listed
// issue.
func selectiveDispatchExitCode(lc *launchContext, nums []string, forceYes bool, stdout, stderr io.Writer) int {
	err := selectiveListDispatch(lc.config, lc.issueTracker, lc.codeForge, lc.capabilities, lc.pwd, lc.factory, lc.settler(), lc.terminated, nums, forceYes, isStdinTTY(), os.Stdin, stdout)
	if err == nil {
		return int(exitcode.Dispatched)
	}
	if errors.Is(err, waves.ErrSignalledStop) {
		return int(exitcode.SignalledStop)
	}
	if errors.Is(err, waves.ErrAllLockHeld) {
		return int(exitcode.QueueEmpty)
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
// verdict in the same drain. HostTainted is a stale image no rebuild can fix,
// so the driving loop must stop rather than loop forever.
func exitCodeFor(err error) int {
	switch {
	case err == nil:
		return int(exitcode.Dispatched)
	case errors.Is(err, waves.ErrSignalledStop):
		return int(exitcode.SignalledStop)
	case errors.Is(err, errQueueEmpty), errors.Is(err, waves.ErrAllLockHeld):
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
// code, so a caller can tell a config-validation failure or an absent Box from
// any other bootstrap failure.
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

// verbHandler is the shape every verbHandlers entry implements. args has the
// verb stripped: post-verb args first, then any leading pass-through flags.
// stdout/stderr carry only launcher-layer lines; most internal/* packages
// still write to os.Stdout/os.Stderr.
type verbHandler func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int

// verbHandlers is the single source of truth for which subcommands exist. The
// hidden __complete-issues and daemon.LateMergeSweepVerb verbs are dispatched
// ahead of the table lookup, since neither is a documented verb.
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
		return cmdDemand(connectors, dispatchkind.Work, dispatchkind.Research, dispatchkind.Security, args, stdout, stderr)
	},
	"preview": func(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
		// remaining is the issue-ID list, unfiltered.
		// Unlike dispatch and recover, preview ignores --self-contained rather
		// than rejecting it.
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
// reports config problems as DoctorConfigInvalid.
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
// for demand, whose caller reads only its stdout record. The verb is read from
// the tokens ahead of the one that broke parsing, so a bad flag ahead of the
// verb prints no record.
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
// for the ambient-knob check that runs before mainRun parses anything. Help,
// unparseable argv, and no verb all yield "".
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
	// subprocess.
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
	// Unrecognized subcommand prints help rather than dispatching.
	fmt.Fprintf(stderr, "unknown subcommand: %s\n\n", verb)
	printHelp(stderr)
	return 1
}

// sandboxVerdict fails a run that ended well but whose Connector sandbox did
// not start, since a load site is free to swallow that error. It reads the
// code as an exitcode.Dispatch, so a verb with another table (see verbExit) is
// not passed through it.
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
func recoverSettled(c config, num string, v settle.Verdict, st hostop.DispatchSettled) {
	settle.RecoverSettled(dispatchkey.Issue(num), primaryLogPath(num), v, st, c.connectors.Drivers())
}
