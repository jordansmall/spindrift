// Package dispatch owns every Box launched for one issue, from claim to
// verdict. No caller outside this package constructs a
// runner.Box, opens an issue log file for writing, or classifies a Driver
// exit.
package dispatch

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/branchrecovery"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/signalsocket"
)

// Chore is a one-shot butler run's key (ADR 0056, issue #3875),
// Factory.NewChore's argument: no tracker number or issue text, only the
// Ledger Chore's name, its target branch, and the scan Scope.
type Chore struct {
	// Name is forwarded as CHORE_NAME and folded into the Dispatch's
	// log/lock/cache key as the kind row's KeyPrefix + Name.
	Name string
	// Branch is forwarded as BASE_BRANCH directly rather than through
	// Config.ResolveEnv: a chore has no issue number for the local-forge
	// BASE_BRANCH resolver to key off.
	Branch string
	// Scope forwards as CHORE_HEAD, CHORE_DIFF_RANGE, and CHORE_SLICE.
	Scope chore.Scope
	// PromotionClasses is forwarded as CHORE_CLASSES,
	// informational only: the host re-checks a finding's class at settle
	// regardless. Empty whenever today's promotion room is spent or off, so
	// the Box never spends reviewer turns on candidates nothing can promote.
	PromotionClasses []string
	// ClassList is the Chore's closed finding-class list,
	// forwarded as CHORE_CLASS_LIST whatever the promotion budget.
	ClassList []string
	// Input is the host-rendered tuning digest (ADR 0062) a records-scoped
	// Chore reasons from, forwarded as CHORE_INPUT; empty for a code Chore.
	Input string
	// MetricRequired forwards as CHORE_REQUIRE_METRIC: the Chore's findings each
	// name a metric (a tuning finding does, an alert finding has none), which
	// driver-exec then insists on.
	MetricRequired bool
	// PatchClasses is forwarded as CHORE_PATCH_CLASSES (issue #4072, ADR
	// 0057), informational for the Box's prompt only: internal/butler's
	// patchBlocker re-checks a finding's class at settle whatever the Box was
	// told. Empty whenever
	// the rung is off or today's patch room is spent.
	PatchClasses []string
	// MaxFindings is this sweep's findings room (chore.Room.Findings): the
	// most findings the Box may relay this run. Zero means no host limit.
	MaxFindings int
	// ClaimTime, when non-zero, is this run's claim time: the Dispatch's
	// Record ID is minted from it at construction so the caller can read
	// RecordID() before Run.
	ClaimTime time.Time
}

// maxIssueIntents is the effective cap on the findings a Chore run's Box may
// relay: MaxFindings, else the signal socket's default. The socket and
// CHORE_MAX_FINDINGS both read it, so the Box is told the socket's own cap.
func (c Chore) maxIssueIntents() int {
	if c.MaxFindings > 0 {
		return c.MaxFindings
	}
	return signalsocket.DefaultMaxIssueIntents
}

// subject is what a Dispatch's Box works: a tracker issue or a one-shot
// butler Chore (ADR 0056), told apart by its Dispatch key. key and title
// supply the Dispatch's log/lock/cache key and its human-facing title;
// chore is set only when key.IsChore().
type subject struct {
	key   dispatchkey.Key
	title string
	chore Chore
}

// issueSubject builds the tracker-issue arm of subject.
func issueSubject(number, title string) subject {
	return subject{key: dispatchkey.Issue(number), title: title}
}

// choreSubject builds the Ledger-Chore arm of subject (ADR 0056); kind's
// KeyPrefix leads its key.
func choreSubject(kind *dispatchkind.Descriptor, c Chore) subject {
	return subject{key: dispatchkey.LedgerChore(kind, c.Name), title: kind.Name + ": " + c.Name, chore: c}
}

// Config carries the subset of launcher config a Dispatch needs to build a
// Box's env and drive its retry policy.
type Config struct {
	// Drivers is the Driver set the host reads Pass logs through; the Record
	// the Dispatch settles into is ingested with it.
	Drivers *driver.Set

	// BoxEnvVars is a space-separated list of env var names forwarded into
	// every Box (schema boxEnv=true entries).
	BoxEnvVars string

	// ResolveEnv resolves one BoxEnvVars name for the issue being dispatched
	// (num), defaulting to os.Getenv when nil. main.go wires it to the
	// document/flag/env chain, so a document-baked value reaches the Box even
	// when the operator sets it nowhere (ADR 0020). num lets each issue
	// resolve its own BASE_BRANCH under local.
	ResolveEnv func(num, name string) string

	// SeedMirror, when non-nil, runs before every Pass and returns the host path
	// of the freshly seeded mirror to mount at /repo, plus a release to run once
	// the Pass's Box has exited; an error fails the Pass. Nil gives the Box no
	// /repo. A hook that re-seeds one shared mirror must serialize itself.
	SeedMirror func() (dir string, release func(), err error)

	// Policy is the transient-retry tuning.
	Policy retry.Policy

	// DriverSessionCacheDir is the selected Driver's declared in-box
	// session-cache mount target (ADR 0009). Empty means no per-issue cache
	// directory at all: there is nowhere in-box to mount it.
	DriverSessionCacheDir string

	// RegistryProxyRoutes is the resolved registry-proxy route table (ADR
	// 0044/0045, issue #3139). Each Route's Credential is the resolved value
	// itself, never a file path or env var name. Empty turns the proxy off.
	RegistryProxyRoutes []registryproxy.Route

	// RegistryProxyBinding is the routes file's Binding variant (ADR 0079),
	// minted into the manifest. The zero value means Config Binding.
	RegistryProxyBinding registryvocab.Binding

	// RegistryProxyRewriteRows are the response-rewrite rows the proxy
	// applies, in the registered Strategies' order; the launcher fills it so
	// dispatch never reads the registry.
	RegistryProxyRewriteRows []registryvocab.RewriteRow

	// Kind is the dispatch kind, a name from dispatchkind.All. Its
	// descriptor's axes reach the Box as DISPATCH_KEYING and
	// DISPATCH_ANNOUNCE_VERB, the name itself as DISPATCH_KIND.
	// Empty defaults to "work".
	Kind string

	// Stamp carries the deployment facts the launcher records in every Pass
	// log's dispatch_start stamp: only Revision, RoleModels,
	// DriverVersion and Knobs are read; the Dispatch fills in the rest.
	Stamp hostop.DispatchStart

	// SelfContained forwards the research kind's no-repo sub-mode as
	// SELF_CONTAINED=1, so box skips the clone. Meaningful only
	// when Kind == "research".
	SelfContained bool

	// ForgeDescriptor/TrackerDescriptor are the backend-registry rows for this
	// run's CODE_FORGE/ISSUE_TRACKER pairing. Config carries
	// only these plain-data rows, never the whole forge.Capabilities value,
	// because dispatch must not hold its write-capable handles (issues #2947,
	// #3063).
	ForgeDescriptor   backend.Descriptor
	TrackerDescriptor backend.Descriptor

	// SignalCarrier is the BOX_SIGNAL_CARRIER knob value. Only
	// the exact string "socket" selects the socket carrier (fail-closed).
	SignalCarrier string

	// NetworkMode gates startSignalSocket's transport verdict.
	NetworkMode runner.NetworkMode

	// Nix-resolved static prompt-gate values, forwarded
	// into the Box unmodified.
	TrackerAxisRead   string
	TrackerAxisWrite  string
	TrackerAxisFiler  string
	ForgeBackend      string
	FilerEnabled      bool
	IssueRouted       bool
	WorkerProvisioned bool
	ScoutProvisioned  bool

	// ReviewModelOverride/ReviewEffortOverride carry an operator's explicit
	// dispatch-time REVIEW_MODEL/REVIEW_EFFORT, bound over the
	// baked roster entry. Empty forwards no var, skipping the document/schema
	// default chain BoxEnvVars uses: a baked default would override the roster
	// on every dispatch.
	ReviewModelOverride  string
	ReviewEffortOverride string

	// OpenPRForIssue resolves the open PR, if any, for the agent branch of a
	// dispatch key, so a Box whose work already landed a PR is never held and
	// retried on a transient classification, and answers BOX_HOST_OPEN_PR. It is
	// never nil: a push-only Code Forge resolves to a not-found PR.
	OpenPRForIssue func(number string) (forge.OpenPR, error)

	// IssueTextFor resolves the subject issue's body, plus its recent
	// comments when the tracker supports them, into the Box's ISSUE_TEXT.
	// The Factory memoizes it per Dispatch. Nil leaves
	// ISSUE_TEXT absent; an error fails the dispatch.
	IssueTextFor func(number string) (string, error)

	// PRReviewTextFor reads the open agent PR's unresolved review threads into
	// PR_REVIEW_TEXT (ADR 0080). It is called even with a zero OpenPR and memoized
	// per Dispatch, so a Fix pass never reads a PR opened after Run.
	PRReviewTextFor func(pr forge.OpenPR) (forge.PRReviewSnapshot, error)

	// IssueReader answers the Signal socket's issue read verb from this
	// Dispatch's tracker. Nil, as for a tracker with no
	// resolvable scope, makes the route answer unsupported.
	IssueReader signalsocket.IssueReader

	// IssueSearcher answers the issue-search verb from the same tracker. Nil
	// whenever IssueReader is nil, or the tracker cannot search.
	IssueSearcher signalsocket.IssueSearcher
}

// signalCarrierSocket reports whether c selects the socket signal carrier.
// cmd/launcher's signalcarrier_gate.go re-spells this comparison against its
// own config type.
func (c Config) signalCarrierSocket() bool {
	return c.SignalCarrier == "socket"
}

// kindName is Config.Kind, defaulting to the default kind.
func (c Config) kindName() string {
	if c.Kind == "" {
		return dispatchkind.Default.Name
	}
	return c.Kind
}

// ledgerKind is the Ledger-keyed kind a Chore Dispatch of c is keyed under: c's
// own kind when its row has a non-empty KeyPrefix (is Ledger-keyed), else
// dispatchkind.DefaultLedger (a Chore Dispatch under an issue-keyed kind has no
// Ledger row of its own).
func (c Config) ledgerKind() *dispatchkind.Descriptor {
	if d, ok := dispatchkind.ByName(c.kindName()); ok && d.KeyPrefix != "" {
		return d
	}
	return dispatchkind.DefaultLedger
}

// buildBoxEnv assembles the Box env. An IssueTextFor error fails the dispatch:
// the prompt templates promise an injected ISSUE_TEXT. A Chore subject (ADR
// 0056) skips the issue vars and the BASE_BRANCH lookup, which would query the
// tracker for a key that names no issue.
func buildBoxEnv(cfg Config, subj subject, fixPass int, ciFailureSummary string, nonce string) (map[string]string, error) {
	resolve := cfg.ResolveEnv
	if resolve == nil {
		resolve = func(_, name string) string { return os.Getenv(name) }
	}
	isChore := subj.key.IsChore()
	key := subj.key.String()
	env := make(map[string]string)
	for _, name := range strings.Fields(cfg.BoxEnvVars) {
		if isChore && name == "BASE_BRANCH" {
			continue
		}
		env[name] = resolve(key, name)
	}
	// Absent, not blank: an empty value still reaches the Box as a set name.
	for _, d := range backend.Registry {
		delete(env, d.TokenEnvVar)
	}
	if cfg.ForgeDescriptor.HostSeededMirror {
		// The Box clones the mirror and nothing in it reads the remote, so its
		// userinfo (commonly a token) stays on the host.
		if u, ok := env["CODE_FORGE_REMOTE_URL"]; ok {
			env["CODE_FORGE_REMOTE_URL"], _ = gitexec.SplitCredential(u)
		}
	}
	if isChore {
		env["CHORE_NAME"] = subj.chore.Name
		env["BASE_BRANCH"] = subj.chore.Branch
		if subj.chore.Scope.Head != "" {
			env["CHORE_HEAD"] = subj.chore.Scope.Head
		}
		if subj.chore.Scope.DiffRange != "" {
			env["CHORE_DIFF_RANGE"] = subj.chore.Scope.DiffRange
		}
		if len(subj.chore.Scope.Slice) > 0 {
			env["CHORE_SLICE"] = strings.Join(subj.chore.Scope.Slice, "\n")
		}
		if len(subj.chore.PromotionClasses) > 0 {
			env["CHORE_CLASSES"] = strings.Join(subj.chore.PromotionClasses, " ")
		}
		if len(subj.chore.ClassList) > 0 {
			env["CHORE_CLASS_LIST"] = strings.Join(subj.chore.ClassList, " ")
		}
		if subj.chore.Input != "" {
			env["CHORE_INPUT"] = subj.chore.Input
		}
		if subj.chore.MetricRequired {
			env["CHORE_REQUIRE_METRIC"] = "1"
		}
		if len(subj.chore.PatchClasses) > 0 {
			env["CHORE_PATCH_CLASSES"] = strings.Join(subj.chore.PatchClasses, " ")
		}
		env["CHORE_MAX_FINDINGS"] = strconv.Itoa(subj.chore.maxIssueIntents())
	} else {
		env["ISSUE_NUMBER"] = key
		env["ISSUE_TITLE"] = subj.title
		if cfg.IssueTextFor != nil {
			text, err := cfg.IssueTextFor(key)
			if err != nil {
				return nil, fmt.Errorf("issue text for #%s: %w", key, err)
			}
			if text != "" {
				env["ISSUE_TEXT"] = text
			}
		}
	}
	kind := cfg.kindName()
	env["DISPATCH_KIND"] = kind
	// The Box rejects an unrecognized DISPATCH_KIND (see Kind), but its env
	// guard first requires DISPATCH_KEY, DISPATCH_KEYING and
	// DISPATCH_ANNOUNCE_VERB. This host-side Default fallback keeps the latter
	// two set, so an unknown kind reaches that clearer error.
	d, ok := dispatchkind.ByName(kind)
	if !ok {
		d = dispatchkind.Default
	}
	env["DISPATCH_KEY"] = key
	env["DISPATCH_KEYING"] = d.Keying.String()
	env["DISPATCH_ANNOUNCE_VERB"] = d.AnnounceVerb
	if cfg.SelfContained {
		env["SELF_CONTAINED"] = "1"
	}
	// The Box has no forge token to ask for its open PR itself;
	// self-contained and advise-only Boxes never recover a branch. A failed
	// lookup must reach the Box as "unknown", never "none".
	if !cfg.SelfContained && !d.AdviseOnly {
		hostPR, pr := hostOpenPR(cfg, key)
		env[branchrecovery.HostOpenPREnv] = hostPR
		// Handed the result even when nothing was found or the lookup failed, so
		// the memoized hook caches "no PR, no text" and a Fix pass never reads
		// threads on a PR opened after Run (ADR 0080).
		if cfg.PRReviewTextFor != nil && !isChore {
			snap, err := cfg.PRReviewTextFor(pr)
			if err != nil {
				return nil, fmt.Errorf("PR review text for #%s: %w", key, err)
			}
			if snap.Text != "" {
				env["PR_REVIEW_TEXT"] = snap.Text
				if snap.Automated {
					env["PR_REVIEW_AUTOMATED"] = "1"
				}
			}
		}
	}
	if fixPass > 0 {
		env["FIX_PASS"] = strconv.Itoa(fixPass)
	}
	if ciFailureSummary != "" {
		env["CI_FAILURE_SUMMARY"] = ciFailureSummary
	}
	env["RUN_NONCE"] = nonce
	// Forwarded so box's outcome backstop keys off explicit signals rather
	// than a raw CODE_FORGE name comparison.
	forgeHostMediatedRemote := cfg.ForgeDescriptor.HostMediatedRemote
	trackerInBoxUnreachable := cfg.TrackerDescriptor.InBoxUnreachableTracker
	if forgeHostMediatedRemote {
		env["BOX_HOST_MEDIATED_REMOTE"] = "1"
	}
	if cfg.ForgeDescriptor.OutboxRelayCapable {
		env["BOX_OUTBOX_RELAY_CAPABLE"] = "1"
	}
	// Both seams are local (ADR 0033). main.go's resolveCapabilitySignals
	// computes the same boolean for the FULLY_LOCAL prompt gate; changing one
	// without the other desyncs BOX_FULLY_LOCAL from FULLY_LOCAL.
	if forgeHostMediatedRemote && trackerInBoxUnreachable {
		env["BOX_FULLY_LOCAL"] = "1"
	}
	if trackerInBoxUnreachable {
		env["BOX_IN_BOX_UNREACHABLE_TRACKER"] = "1"
	}
	// A first-party tracker's display name is baked into the prompt; only a
	// third-party one (no registry row) needs the Box told.
	if d := cfg.TrackerDescriptor; d.DisplayName != "" {
		if _, firstParty := backend.ByName(d.Name); !firstParty {
			env["BOX_TRACKER_DISPLAY_NAME"] = d.DisplayName
		}
	}
	// TrackerAxisWrite is legitimately empty for a local (read-only) tracker,
	// so its guard leaves BOX_TRACKER_AXIS_WRITE absent there.
	if cfg.TrackerAxisRead != "" {
		env["BOX_TRACKER_AXIS_READ"] = cfg.TrackerAxisRead
	}
	if cfg.TrackerAxisWrite != "" {
		env["BOX_TRACKER_AXIS_WRITE"] = cfg.TrackerAxisWrite
	}
	if cfg.TrackerAxisFiler != "" {
		env["BOX_TRACKER_AXIS_FILER"] = cfg.TrackerAxisFiler
	}
	if cfg.ForgeBackend != "" {
		env["BOX_FORGE_BACKEND"] = cfg.ForgeBackend
	}
	// Per-route registry-proxy upstream hosts travel in
	// REGISTRY_PROXY_MANIFEST (ADR 0045, box.go), not here.
	//
	// Prompt gates forward "1" when true, absent rather than "0" when false.
	if cfg.FilerEnabled {
		env["BOX_FILER_ENABLED"] = "1"
	}
	if cfg.IssueRouted {
		env["BOX_ISSUE_ROUTED"] = "1"
	}
	// The prompt offers each issue verb only where the socket serves it;
	// the log carrier has no socket.
	if cfg.signalCarrierSocket() {
		if cfg.IssueReader != nil {
			env["BOX_SIGNAL_ISSUE_READ"] = "1"
		}
		if cfg.IssueSearcher != nil {
			env["BOX_SIGNAL_ISSUE_SEARCH"] = "1"
		}
	}
	if cfg.WorkerProvisioned {
		env["BOX_WORKER_PROVISIONED"] = "1"
	}
	if cfg.ScoutProvisioned {
		env["BOX_SCOUT_PROVISIONED"] = "1"
	}
	// Absent entirely when empty, so the Box reads presence as "the operator
	// said so at dispatch time".
	if cfg.ReviewModelOverride != "" {
		env["BOX_REVIEW_MODEL_OVERRIDE"] = cfg.ReviewModelOverride
	}
	if cfg.ReviewEffortOverride != "" {
		env["BOX_REVIEW_EFFORT_OVERRIDE"] = cfg.ReviewEffortOverride
	}
	return env, nil
}

// hostOpenPR renders the open-PR lookup as the Box's BOX_HOST_OPEN_PR value and
// hands back the resolved PR, which is the zero (not found) OpenPR when there
// was no lookup or it failed.
func hostOpenPR(cfg Config, key string) (value string, pr forge.OpenPR) {
	if cfg.OpenPRForIssue == nil {
		return branchrecovery.HostOpenPRUnknown, forge.OpenPR{}
	}
	pr, err := cfg.OpenPRForIssue(key)
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "    ?? %s: open-PR lookup failed: %v; the Box will abort branch recovery\n", key, err)
		return branchrecovery.HostOpenPRUnknown, forge.OpenPR{}
	case pr.Found:
		return branchrecovery.HostOpenPROpen, pr
	}
	return branchrecovery.HostOpenPRNone, pr
}
