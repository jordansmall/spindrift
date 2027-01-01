package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"time"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/butler"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/waves"
)

// demandRecordVersion is the record's "v"; bump it on any breaking change to
// the record's shape.
const demandRecordVersion = 1

// demandRecord is the one JSON record `spindrift demand` prints. Kinds is nil
// on failure and Error nil on success; Error has no omitempty so a success
// prints "error":null.
type demandRecord struct {
	V     int          `json:"v"`
	Kinds *demandKinds `json:"kinds,omitempty"`
	Error *demandError `json:"error"`
}

type demandKinds struct {
	Work     demandWork      `json:"work"`
	Research demandIssueKind `json:"research"`
	Recover  demandCount     `json:"recover"`
	// Security is never nil, so no enabled source prints [].
	Security []demandUnit `json:"security"`
}

// demandIssueKind is an issue-backed kind's entry: what it would take, and
// what it already has in progress.
type demandIssueKind struct {
	Ready      int              `json:"ready"`
	InProgress demandInProgress `json:"in_progress"`
}

// demandUnit is one enabled Ledger-keyed unit's entry (a Security source; a
// Butler Chore later): whether it is due now, else NextDue, the instant it may
// next be due, in the encoding a run's next_due record carries. NextDue is
// omitted when no instant lifts it. Unreadable marks a source whose alerts
// could not be read, never due; Reason is why, set only then.
type demandUnit struct {
	Name       string `json:"name"`
	Due        bool   `json:"due"`
	NextDue    string `json:"next_due,omitempty"`
	Unreadable bool   `json:"unreadable,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// demandInProgress splits the Issue route's in-progress issues by whether this
// working directory holds a claim marker for them and, if so, whether a live
// launcher holds the per-issue lock. Groups are never nil so they encode as [].
type demandInProgress struct {
	Unmarked     []string `json:"unmarked"`
	MarkedLocked []string `json:"marked_locked"`
	MarkedFree   []string `json:"marked_free"`
}

type demandCount struct {
	Ready int `json:"ready"`
}

// demandWork is the work kind's count: Ready plus the candidates blockers hold.
// Held and HeldOnRoute always print, Held as [] when empty, so a reader never
// tells a zero from an absent field.
type demandWork struct {
	Ready       int              `json:"ready"`
	HeldOnRoute int              `json:"held_on_route"`
	Held        []demandHeld     `json:"held"`
	InProgress  demandInProgress `json:"in_progress"`
}

// demandHeld's State wire values.
const (
	heldOpen       = "open"
	heldUnreadable = "unreadable"
)

// demandHeld is one candidate held by a blocker this launcher's runs never
// work. State is "open" or "unreadable"; Error carries the lookup error of an
// unreadable one.
type demandHeld struct {
	Issue   string `json:"issue"`
	Blocker string `json:"blocker"`
	State   string `json:"state"`
	Error   string `json:"error,omitempty"`
}

// demandError is the failure half of the record; Class comes from the
// exitcode.DemandTable row for the exit code.
type demandError struct {
	Class   string `json:"class"`
	Message string `json:"message"`
	Reset   string `json:"reset,omitempty"`
}

// demandConfigError marks a failure to build or validate the read context, so
// classifyDemand can tell it from a tracker or forge read failure.
type demandConfigError struct{ err error }

func (e demandConfigError) Error() string { return e.err.Error() }
func (e demandConfigError) Unwrap() error { return e.err }

// demandInternalError marks a failure of the process itself, neither its input
// nor a read, so classifyDemand reports the internal class.
type demandInternalError struct{ err error }

func (e demandInternalError) Error() string { return e.err.Error() }
func (e demandInternalError) Unwrap() error { return e.err }

// classifyDemand is the one place an error becomes a failure record and exit
// code. Any read failure that is neither an internal failure, a configuration
// problem nor a rate limit, authentication included, is the tracker class.
func classifyDemand(err error) (demandError, exitcode.Demand) {
	code := exitcode.DemandTracker
	var reset string
	var rl *forge.RateLimitError
	switch {
	case errors.As(err, new(demandInternalError)), errors.As(err, new(recovery.LocalError)):
		code = exitcode.DemandInternal
	case errors.As(err, new(demandConfigError)):
		code = exitcode.DemandConfigInvalid
	case errors.Is(err, forge.ErrRateLimit):
		code = exitcode.DemandRateLimited
		if errors.As(err, &rl) && !rl.Reset.IsZero() {
			reset = rl.Reset.UTC().Format(time.RFC3339)
		}
	}
	return demandError{Class: exitcode.DemandTable[code].Class, Message: err.Error(), Reset: reset}, code
}

// writeDemand prints rec as the one line of stdout; a failure to encode is the
// internal class, and the only failure with no record to carry it.
func writeDemand(rec demandRecord, code exitcode.Demand, stdout, stderr io.Writer) int {
	line, err := json.Marshal(rec)
	if err != nil {
		fmt.Fprintf(stderr, "demand: %s\n", err)
		return int(exitcode.DemandInternal)
	}
	fmt.Fprintf(stdout, "%s\n", line)
	return int(code)
}

// writeDemandFailure prints the failure record for err and returns its exit
// code, also naming the error on stderr.
func writeDemandFailure(err error, stdout, stderr io.Writer) int {
	fmt.Fprintf(stderr, "%s\n", err)
	de, code := classifyDemand(err)
	return writeDemand(demandRecord{V: demandRecordVersion, Error: &de}, code, stdout, stderr)
}

// readDemand is how many issues rc's kind would take now, with the work kind's
// held classification: continuous dispatch's own pending query, so demand and
// dispatch cannot disagree on what is ready. It prints nothing. Research
// ignores blockers (IgnoreBlockers), so it holds nothing and pays no route read.
func readDemand(rc readContext) (waves.DemandCount, error) {
	issues, _, err := queryOpenIssues(rc.config, rc.issueTracker)
	if err != nil {
		return waves.DemandCount{}, err
	}
	batch, err := readinessFor(rc.issueTracker, issues)
	if err != nil {
		return waves.DemandCount{}, err
	}
	cfg := wavesConfig(rc.config)
	// The quiet resolver: SeedScopeResolver prints a failed parent read to
	// stdout, ahead of the record.
	var parentRateLimit func() error
	cfg.SeedScopeOf, parentRateLimit = localloop.QuietSeedScopeResolver(rc.issueTracker, rc.capabilities)
	d, err := waves.CountDemand(cfg, rc.issueTracker, rc.codeForge, batch, nil)
	if err == nil {
		err = parentRateLimit()
	}
	return d, err
}

// workDemand is the work kind's record: readDemand's answer, the held list
// empty rather than nil. A rate limit anywhere in it is the error, never a
// shorter Held.
func workDemand(rc readContext) (demandWork, error) {
	d, err := readDemand(rc)
	if err != nil {
		return demandWork{}, err
	}
	w := demandWork{Ready: d.Ready, HeldOnRoute: d.HeldOnRoute, Held: make([]demandHeld, 0, len(d.Held))}
	for _, h := range d.Held {
		e := demandHeld{Issue: h.Issue, Blocker: h.Blocker}
		switch h.State {
		case waves.BlockerOffRoute:
			e.State = heldOpen
		case waves.BlockerUnreadable:
			e.State = heldUnreadable
			if h.Err != nil {
				e.Error = h.Err.Error()
			}
		default:
			return demandWork{}, fmt.Errorf("demand: #%s held by %s in unexpected blocker state %d", h.Issue, h.Blocker, h.State)
		}
		w.Held = append(w.Held, e)
	}
	return w, nil
}

// recoverReady is how many issues queue-mode recover would take now, read-only:
// the Take plans of the recovery module, with the stranded in-progress issues
// planned only under includeStranded. A forge without PRs is 0: queue-mode
// recover refuses it outright.
func recoverReady(work readContext, pwd string, includeStranded bool) (int, error) {
	c, caps := work.config, work.capabilities
	if caps.PRForge == nil {
		return 0, nil
	}
	// Settle's own config, as recover builds it, so the eligibility check is
	// the one recover applies; the outbox is read from pwd, not the cwd.
	sc := settleConfig(c, localloop.Wire(localloopConfig(c), work.issueTracker), work.codeForge, caps)
	sc.OutboxDir = func(num string) string { return dispatch.OutboxDirFor(pwd, num) }
	s := settle.New(sc, work.issueTracker, work.codeForge)
	n := 0
	// One PR lookup, no retry: demand is a read-only count and does not wait
	// out transient errors.
	for p, err := range recoverPlans(c, work.issueTracker, work.codeForge, caps, pwd, s, includeStranded, 1) {
		if err != nil {
			return 0, err
		}
		if p.Verdict == recovery.Take {
			n++
		}
	}
	return n, nil
}

// inProgressGroups classifies rc's in-progress issues, in tracker order. A claim
// that holds a lock but has written no marker lands in Unmarked.
func inProgressGroups(rc readContext, pwd string) (demandInProgress, error) {
	issues, err := rc.issueTracker.ListIssues(forge.InProgress)
	if err != nil {
		return demandInProgress{Unmarked: []string{}, MarkedLocked: []string{}, MarkedFree: []string{}},
			fmt.Errorf("list %s issues: %w", rc.config.InProgressLabel, err)
	}
	g, err := recovery.ClassifyInProgress(pwd, issues)
	return demandInProgress(g), err
}

// withRunMemo returns rc with its tracker and code forge reading through m. The
// capabilities are resolved a second time, from the memoized pair, so a read
// through one (the PR forge) shares the memo. That is sound because the
// original descriptors are carried over: it rebinds the same capabilities
// rather than re-deriving them from a new handshake.
func (rc readContext) withRunMemo(m *forge.RunMemo) readContext {
	rc.issueTracker, rc.codeForge, rc.capabilities = memoView(m, rc.config, rc.issueTracker, rc.codeForge, rc.capabilities)
	return rc
}

// memoView returns the tracker, code forge and capabilities reading through m.
func memoView(m *forge.RunMemo, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities) (forge.IssueTracker, forge.CodeForge, forge.Capabilities) {
	it = m.Tracker(it, dispatchLabels(c))
	cf = m.CodeForge(cf)
	return it, cf, forge.ResolveCapabilities(cf, it, caps.ForgeDescriptor, caps.TrackerDescriptor)
}

// selectionView is memoView over a fresh memo: one dispatch selection pass
// reads each distinct object once. It is never kept across passes or handed to
// a claim, a settle, or any read that follows a write, which must see the change.
func selectionView(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities) (forge.IssueTracker, forge.CodeForge, forge.Capabilities) {
	return memoView(forge.NewRunMemo(), c, it, cf, caps)
}

// demandReport answers from the already-built per-kind contexts (pwd holds the
// recover count's locks, bundles and logs) and the Security section's read,
// prints the record, and returns the exit code. The first failing read fails
// the record.
// A load site may swallow a Connector sandbox start failure and answer from
// its fallback, so sandboxFailure is consulted after the reads and, when set,
// fails the record as internal rather than letting a success record stand.
func demandReport(work, research readContext, pwd string, includeStranded bool, security func() ([]demandUnit, error), sandboxFailure func() error, stdout, stderr io.Writer) int {
	// One memo per run: every step shares the in-progress lists and the object
	// reads (issues, routes, blockers, PRs) the others already made.
	memo := forge.NewRunMemo()
	work, research = work.withRunMemo(memo), research.withRunMemo(memo)
	var kinds demandKinds
	err := func() (err error) {
		if kinds.Work, err = workDemand(work); err != nil {
			return err
		}
		if kinds.Work.InProgress, err = inProgressGroups(work, pwd); err != nil {
			return err
		}
		var rd waves.DemandCount
		if rd, err = readDemand(research); err != nil {
			return err
		}
		kinds.Research.Ready = rd.Ready
		if kinds.Research.InProgress, err = inProgressGroups(research, pwd); err != nil {
			return err
		}
		if kinds.Recover.Ready, err = recoverReady(work, pwd, includeStranded); err != nil {
			return err
		}
		kinds.Security, err = security()
		return err
	}()
	if sf := sandboxFailure(); sf != nil {
		err = demandInternalError{sf}
	}
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	return writeDemand(demandRecord{V: demandRecordVersion, Kinds: &kinds}, exitcode.DemandAnswered, stdout, stderr)
}

// newDemandContext builds one kind's read-only context. Unlike preview's
// newGatedContext it walks no runner-prerequisite gate: demand launches
// nothing, so a missing container runtime is not its business.
func newDemandContext(connectors *connectorruntime.Runtime, kind *dispatchkind.Descriptor) (readContext, error) {
	rc, err := newReadContext(connectors, kind, false)
	if err == nil {
		err = validate(rc.config)
	}
	if err != nil {
		return readContext{}, demandConfigError{err}
	}
	return rc, nil
}

// loadSecuritySection reads SECURITY_SOURCES and returns the Security section's
// read. With no source enabled it builds no context and no Ledger, so an
// operator without Security gains no failure path. Configuration problems are
// found here, before any read.
func loadSecuritySection(connectors *connectorruntime.Runtime, kind *dispatchkind.Descriptor, cache *connectorhost.AnswerCache) (func() ([]demandUnit, error), error) {
	sources, err := loadSecuritySources(applyDispatchKind(loadConfig(connectors), kind))
	if err != nil {
		return nil, demandConfigError{err}
	}
	if len(sources) == 0 {
		return func() ([]demandUnit, error) { return []demandUnit{}, nil }, nil
	}
	rc, err := newDemandContext(connectors, kind)
	if err != nil {
		return nil, err
	}
	policy, err := securityDemandPolicy(rc.config, sources)
	if err != nil {
		return nil, demandConfigError{err}
	}
	row, err := ledgerStrategy("demand", rc.config)
	if err != nil {
		return nil, demandConfigError{err}
	}
	return func() ([]demandUnit, error) { return securityDemand(rc, policy, row, cache, time.Now) }, nil
}

// securityDemandPolicy is the part of cmdButler's Policy the due decision
// reads; Verdicts claims nothing and starts no Box, so the rest is left zero.
func securityDemandPolicy(cfg config, sources []chore.Chore) (butler.Policy, error) {
	claimTimeout, err := parseButlerClaimTimeout(cfg.ButlerClaimTimeout)
	if err != nil {
		return butler.Policy{}, err
	}
	window, err := daemon.ParseWindow(cfg.DaemonAwakeWindow)
	if err != nil {
		return butler.Policy{}, err
	}
	return butler.Policy{
		Branch:       cfg.BaseBranch,
		Chores:       sources,
		ClaimTimeout: claimTimeout,
		Budgets:      butlerBudgets(cfg),
		Zone:         window.Location(),
		Kind:         cfg.dispatchKind,
	}, nil
}

// securityDemand is each enabled source's due verdict, in policy order, judged
// as a `security` run would and without claiming, running a Box or writing the
// Ledger. Only a Ledger read fails the section: a source whose alerts cannot
// be read is an unreadable entry, so it never fails the record. A source the
// cache holds as not due past now is answered from it, and when every source
// is, the Ledger is never fetched: newPass reads the day totals, so a partial
// hit still fetches.
func securityDemand(rc readContext, policy butler.Policy, row backendkit.Strategy, cache *connectorhost.AnswerCache, now func() time.Time) ([]demandUnit, error) {
	units := make([]demandUnit, len(policy.Chores))
	keys := make([]string, len(policy.Chores))
	var misses []int
	asked := now()
	for i, c := range policy.Chores {
		keys[i] = securityAnswerKey(rc.config, policy, row, c)
		if at, ok := cache.NotDueUntil(keys[i], asked); ok {
			units[i] = demandUnit{Name: c.Name, NextDue: report.NextDue{At: at}.Wire()}
			continue
		}
		misses = append(misses, i)
	}
	if len(misses) == 0 {
		return units, nil
	}
	// Not a config error: a hosted Ledger is cloned or fetched here, so a
	// failure classifies like any forge read.
	backend, tree, cleanup, err := ledgerFor(rc.config, row)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	noBox := func(dispatch.Chore) dispatch.Dispatcher { panic("demand: a verdict starts no Box") }
	runner := butler.New(backend, tree, rc.issueTracker, noBox, policy, now).WithAlertReader(rc.capabilities.SecurityAlertReader)
	names := make([]string, len(misses))
	for j, i := range misses {
		names[j] = policy.Chores[i].Name
	}
	verdicts, err := runner.Verdicts(names)
	if err != nil {
		return nil, err
	}
	for j, v := range verdicts {
		i := misses[j]
		units[i] = demandUnit{Name: v.Name, Due: v.Due, NextDue: v.Next.Wire()}
		if v.Unreadable != nil {
			units[i].Unreadable, units[i].Reason = true, v.Unreadable.Error()
			continue
		}
		// A due verdict, a tip-move lift and a zero Next have no instant to replay.
		if !v.Due && !v.Next.OnTipMove && !v.Next.At.IsZero() {
			cache.PutNotDueUntil(keys[i], v.Next.At)
		}
	}
	return units, nil
}

// securityAnswerKey names one source's not-due answer. It digests the source's
// configuration, the enabled source list (budget room is shared across it, so
// dropping a sibling changes the verdict) and the target it is read for
// (repository, backends, kind, forge web URL and every non-credential row
// knob), so an edited Every, grace or budget, another repository or another
// Ledger location misses instead of replaying a stale instant. Every backend's
// token knob is left out, used or not: a credential decides whether the read
// succeeds, not what it says. Nothing here opens a Connector session.
func securityAnswerKey(cfg config, policy butler.Policy, row backendkit.Strategy, c chore.Chore) string {
	key := struct {
		Chore        chore.Chore
		Sources      []string
		Branch       string
		ClaimTimeout time.Duration
		Budgets      chore.Budgets
		Zone         string
		LedgerRow    string
		Repo         string
		IssueTracker string
		CodeForge    string
		Kind         string
		WebURL       string
		Knobs        map[string]string
	}{
		Chore: c, Branch: policy.Branch, ClaimTimeout: policy.ClaimTimeout, Budgets: policy.Budgets,
		Zone: policy.Zone.String(), LedgerRow: row.Name, Repo: cfg.RepoSlug,
		IssueTracker: cfg.IssueTracker, CodeForge: cfg.CodeForge, Knobs: maps.Clone(cfg.RowKnobs),
	}
	for _, sc := range policy.Chores {
		key.Sources = append(key.Sources, sc.Name)
	}
	if policy.Kind != nil {
		key.Kind = policy.Kind.Name
	}
	if row.WebURL != nil {
		key.WebURL = row.WebURL(backendShared(cfg), cfg.knobLookup)
	}
	for _, b := range backendkit.Strategies() {
		delete(key.Knobs, b.TokenEnvVar)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%+v", key)
	return hex.EncodeToString(h.Sum(nil))
}

// cmdDemand is the `demand` verb: one JSON record on stdout of how many issues
// each kind would take now, with no Record store, runner, or claim held past
// the recover count's lock probes. The research family's labels are fixed
// names, not operator knobs, so an unconfigured research kind is simply a count
// of zero, never an error.
func cmdDemand(connectors *connectorruntime.Runtime, workKind, researchKind, securityKind *dispatchkind.Descriptor, args []string, stdout, stderr io.Writer) int {
	rest, includeStranded, err := extractBareFlag(args, "include-stranded")
	var answerCache bool
	if err == nil {
		rest, answerCache, err = extractBareFlag(rest, "answer-cache")
	}
	if err == nil && len(rest) > 0 {
		err = fmt.Errorf("demand takes only --include-stranded and --answer-cache, got %q", rest)
	}
	if err != nil {
		return writeDemandFailure(demandConfigError{err}, stdout, stderr)
	}
	pwd, err := os.Getwd()
	if err != nil {
		return writeDemandFailure(demandInternalError{fmt.Errorf("working directory: %w", err)}, stdout, stderr)
	}
	// The cache is loaded before the first read, so every Connector session the
	// runtime opens for the sweep sends its validators.
	var cache *connectorhost.AnswerCache
	if answerCache {
		cache = connectorhost.ReadAnswerCache(pwd)
		connectors.UseAnswerCache(cache)
	}
	work, err := newDemandContext(connectors, workKind)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	research, err := newDemandContext(connectors, researchKind)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	security, err := loadSecuritySection(connectors, securityKind, cache)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	code := demandReport(work, research, pwd, includeStranded, security, connectors.SandboxFailure, stdout, stderr)
	// A failed probe saw only part of the queue, and a save keeps only what the
	// run used, so saving would evict the rest. A failed save costs only the
	// next run's replays, never this answer.
	if cache != nil && code == int(exitcode.DemandAnswered) {
		if err := cache.Save(); err != nil {
			fmt.Fprintf(stderr, "demand: answer cache not saved: %v\n", err)
		}
	}
	return code
}
