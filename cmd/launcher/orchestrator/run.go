package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/deltareview"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/landdelta"
	"spindrift.dev/launcher/internal/markergate"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmachine"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/promptfence"
	"spindrift.dev/launcher/internal/runstate"
	"spindrift.dev/launcher/internal/seedblock"
	"spindrift.dev/launcher/internal/usage"
)

// config is what one pass hands off to driver-exec (issue #1996). run's
// multi-pass loop (issue #1998) reuses one config across every pass it
// invokes, only ever overriding sessionFile.
type config struct {
	// driver is the Driver registry name (ADR 0009) the orchestrator itself
	// uses to pick a RenderTranscript strategy; driver-exec reads its own
	// from the handoff. Empty means "claude", matching driver.New.
	driver string
	// drivers is the Set the orchestrator's runtime offers, which resolves driver.
	drivers *driver.Set
	// handoffFile is the shared static-config handoff document (issue
	// #2975); see buildDriverExecCmd.
	handoffFile string
	promptFile  string
	sessionFile string
	logPath     string
	// stateFile is the run-state handoff artifact (issue #1997). Empty
	// disables reading and writing it.
	stateFile string
	// usageBaselineFile persists each session's last cumulative result figures
	// across passes and Boxes (issue #6706). Empty disables it.
	usageBaselineFile string
	// resultTextFile receives the decoded result text of the last Pass log
	// decoded at logPath, so the Box need not decode that log again. Empty
	// disables it.
	resultTextFile string
	// scoutBriefPath and passSummaryPath reach the run-state artifact as
	// paths, never inlined content.
	scoutBriefPath  string
	passSummaryPath string
	// dispositionsPath is the fix pass's per-finding dispositions file (issue
	// #2550), recorded into state.DispositionsPath.
	dispositionsPath string
	// threadDispositionsPath is the box-local Thread disposition record (issue
	// #8154), recorded into state.ThreadDispositionsPath.
	threadDispositionsPath string
	// decisionsPath is the implement/fix pass's per-decision file (issue
	// #2695), recorded into state.DecisionsPath.
	decisionsPath string
	// maxReviewRounds caps how many extra fresh-session passes a BLOCK
	// verdict may trigger (issue #1998). The first pass never counts against
	// it. Zero means no cap.
	maxReviewRounds int
	// maxSlices caps the loop's passes (issue #1998), the coarser backstop on
	// top of maxReviewRounds; the terminal land pass and the delta review run
	// past it. Zero means no cap.
	maxSlices int
	// maxBudgetTokens caps cumulative token usage (issue #2694); reaching it
	// commits the run to one terminal land pass instead of another review
	// round. Zero means no cap.
	maxBudgetTokens int
	// maxBudgetUSD is maxBudgetTokens's USD counterpart (issue #2694), fired
	// independently of it. Zero means no cap.
	maxBudgetUSD float64
	// markerFormatRetries caps how many formatting-only restates a rejected
	// reviewer VERDICT line earns; zero disables them.
	markerFormatRetries int
	// reviewPromptFile is the code-owned review pass's prompt file (issue
	// #2037), scanned by scanReviewLog rather than scanPassLog. Empty selects
	// the single-loop path, which advise-only (research, butler) dispatches and
	// warm fix passes take, so the handoff carries it only on fresh work
	// dispatches.
	reviewPromptFile string
	// topLevelRole is forwarded as driver-exec's --top-level-role (issue
	// #2092). Empty, as on the single-loop path, omits the flag.
	topLevelRole string
	// manifestPath is the per-pass advisory manifest (issue #2983), rewritten
	// whole after each pass so every exit path leaves it consistent with the
	// passes that actually ran. Empty disables it.
	manifestPath string
	// advisoryReviewer mirrors Handoff.AdvisoryReviewer: the inline reviewer
	// subagent's verdict only advises the pass, so the legacy loop never
	// reads it as the pass's own (issue #3925).
	advisoryReviewer bool
}

// passOutcome is what the caller derived from this pass's own log, before
// persisting, and passes to applyDecision.
type passOutcome struct {
	verdict passmachine.Verdict
	// emitVerdictOp is true when this pass kind's verdict is authoritative
	// and non-empty.
	emitVerdictOp bool
	hasOutcome    bool
	// rejectedLine and rejectedReason are the pass's rejected outcome line (see
	// scanPassRejection), empty on a pass with an accepted outcome.
	rejectedLine, rejectedReason string
	// checkHasOutcome is false for a review pass, which never emits
	// pass_no_outcome.
	checkHasOutcome bool
	exitCode        int
	pass            int
	// usage is this pass's passReport totals (issue #2983), zero when that
	// best-effort extraction finds nothing or a resumed session booked no
	// increment over its baseline (issue #6706).
	usage usage.Usage
	// landDelta is the terminal land pass's post-approval tree delta (issue
	// #3244), nil on every non-land pass. On a land pass it is always
	// non-nil: an unknown delta (Known: false) is still a value applyDecision
	// must emit, never a silently dropped one.
	landDelta *landdelta.Delta
	// approvedCommitLanded marks a delta-review pass whose BLOCK dropped the
	// land delta and landed the approved commit (issue #8549); applyDecision
	// copies it onto the manifest entry.
	approvedCommitLanded bool
	// foldedFindings and deltaFindings are the findings texts the manifest
	// entry carries when approvedCommitLanded; empty otherwise.
	foldedFindings, deltaFindings string
}

// landPhase converts state.TerminalLand's persisted bool into the machine's
// LandPhase (issue #2548 AC2).
func landPhase(terminalLand bool) passmachine.LandPhase {
	if terminalLand {
		return passmachine.LandPhaseTerminalCommitted
	}
	return passmachine.LandPhaseActive
}

// applyDecision is the shared persist/emit helper (issue #2548): it emits
// the verdict and pass_no_outcome ops, writes state, computes the Decision,
// then applies any LandPhase/CapFired mutation for the NEXT pass's write.
// The state write deliberately precedes that mutation (write-before-decide).
func applyDecision(stateFile string, state *runstate.RunState, stdout io.Writer, out passOutcome, in passmachine.Input, manifestPath string, manifest *[]passmanifest.Entry) passmachine.Decision {
	if out.emitVerdictOp {
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpVerdict, Verdict: string(out.verdict)}))
	}
	if out.checkHasOutcome && !out.hasOutcome {
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassNoOutcome, Pass: out.pass, Verdict: string(out.verdict), Reason: fmt.Sprintf("exit %d", out.exitCode)}))
	}
	if out.landDelta != nil {
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpLandDelta, Pass: out.pass, Delta: out.landDelta}))
	}
	if writeErr := runstate.WriteRunState(stateFile, *state); writeErr != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: write run state:", writeErr)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpRunStateError, Phase: "write", Error: writeErr.Error()}))
	}
	d := passmachine.Transition(in)
	if d.LandPhase == passmachine.LandPhaseTerminalCommitted {
		state.TerminalLand = true
		state.CapFired = d.CapFired
	}
	decisionStr := "continue"
	if !d.Continue {
		decisionStr = "stop"
	}
	// Box-authored advisory evidence only (issue #2983), appended after d is
	// computed so nothing here can feed back into the decision above.
	*manifest = append(*manifest, passmanifest.Entry{
		Pass:                  len(*manifest) + 1,
		Kind:                  in.PassJustExecuted.ManifestKind(),
		Verdict:               string(out.verdict),
		OutcomeFound:          out.hasOutcome,
		RejectedOutcomeLine:   out.rejectedLine,
		RejectedOutcomeReason: out.rejectedReason,
		Usage:                 out.usage,
		LandDelta:             out.landDelta,
		ApprovedCommitLanded:  out.approvedCommitLanded,
		FoldedFindings:        out.foldedFindings,
		DeltaFindings:         out.deltaFindings,
	})
	passmanifest.Write(manifestPath, *manifest)
	fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDecision, Decision: decisionStr, Reason: d.Reason}))
	return d
}

// loadManifest reads the pass manifest from manifestPath, returning nil on
// any read error (no manifest yet on the first pass). Shared by run and
// runWithReviewPass so their reinvoke-time load behavior cannot drift apart.
func loadManifest(manifestPath string) []passmanifest.Entry {
	manifest, err := passmanifest.Read(manifestPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: read pass manifest:", err)
		return nil
	}
	return manifest
}

// passCounter reconciles the two pass numbers a nudge resume otherwise lets
// diverge (issue #3091). base survives a resume via loadManifest's on-disk
// read; local resets each process by design (#2983), because seeding it from
// the manifest would fire MaxSlices early or drop a resumed nudge's session
// file. display() is for telemetry, next() for caps and seedAndInvokePass.
type passCounter struct {
	base  int
	local int
}

func (c *passCounter) next() int {
	c.local++
	return c.local
}

func (c *passCounter) display() int {
	return c.base + c.local
}

// run loops driver-exec for as many passes as the review verdicts and cfg's
// caps call for (issue #1998). A missing or corrupt run-state file degrades
// to a cold start (issue #1997): neither a read nor a write failure masks
// the Driver's exit code. Only pass 1 carries cfg.sessionFile, since
// continuity travels in the run-state artifact, not a resumed transcript.
func run(cfg config, stdout io.Writer) (int, error) {
	if cfg.reviewPromptFile != "" {
		return runWithReviewPass(cfg, stdout)
	}

	state, err := runstate.ReadRunState(cfg.stateFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: read run state:", err)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpRunStateError, Phase: "read", Error: err.Error()}))
		state = runstate.RunState{}
	}

	manifest := loadManifest(cfg.manifestPath)
	pc := passCounter{base: len(manifest)}

	rc := 0
	reviewRounds := 0
	prevSeededPromptFile := ""
	for {
		pass := pc.next()
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassStart, Pass: pc.display()}))

		// seedAndInvokePass deliberately leaves the last pass's seeded file on
		// disk: it is a per-box tmp file, and the box's filesystem dies with
		// the container anyway.
		var seededPromptFile string
		var preStat *passSummarySnapshot
		var dispositionsPreSnapshot, decisionsPreSnapshot *artifactSnapshot
		rc, seededPromptFile, preStat, dispositionsPreSnapshot, decisionsPreSnapshot, err = seedAndInvokePass(cfg, state, prevSeededPromptFile, pass, stdout)
		if err != nil {
			return 0, err
		}
		prevSeededPromptFile = seededPromptFile

		// An empty cfg.scoutBriefPath means the caller supplied none this
		// pass, not that the prior path is unknown, so leave the
		// carried-forward value alone rather than clobbering it with "".
		if cfg.scoutBriefPath != "" {
			state.ScoutBriefPath = cfg.scoutBriefPath
		}
		recordPassSummary(cfg.passSummaryPath, &state, preStat)
		// This loop has no review pass, so nothing consumes DispositionsPath or
		// DecisionsPath; both are recorded anyway for a caller inspecting the
		// run-state artifact.
		recordDispositions(cfg.dispositionsPath, &state, dispositionsPreSnapshot)
		recordThreadDispositions(cfg.threadDispositionsPath, &state)
		recordDecisions(cfg.decisionsPath, &state, decisionsPreSnapshot)
		// driver-exec truncates cfg.logPath for each pass (issue #626), so on
		// return the file holds exactly this pass's raw stream.
		passLog := cfg.decodeAndPublishPass()
		verdict, hasOutcome := scanPassLog(passLog, passmachine.KindLegacy)
		if cfg.advisoryReviewer {
			// Discarded here, not filtered by role in passmachine.Scan: the
			// advisory reviewer shares the roster reviewer's name, and Scan
			// has no kind context.
			verdict = ""
		}
		if verdict != "" {
			state.LastVerdict = verdict
		}
		// The next pass truncates cfg.logPath, so this pass's usage must be
		// read back now or never (issue #2694). One scan feeds both
		// passUsageTotals and the pass_usage op below.
		report := cfg.passReport(passLog)
		passUsageTotals := report.Totals
		// No Role: this loop's pass_start op carries none either, since it
		// never distinguishes pass kinds.
		passAgentPayload := agentUsagePayload(report)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassUsage, Pass: pc.display(), Usage: &passAgentPayload}))
		// A pass that never printed a terminal SPINDRIFT_OUTCOME line gets
		// its own marker whatever the decision below is (issue #2036), so a
		// mid-turn cutoff is visible for the exact pass it happened on.
		rejectedLine, rejectedReason := scanPassRejection(passLog, hasOutcome)
		d := applyDecision(cfg.stateFile, &state, stdout, passOutcome{
			rejectedLine:    rejectedLine,
			rejectedReason:  rejectedReason,
			verdict:         passmachine.Verdict(verdict),
			emitVerdictOp:   verdict != "",
			hasOutcome:      hasOutcome,
			checkHasOutcome: true,
			exitCode:        rc,
			pass:            pc.display(),
			usage:           passUsageTotals,
		}, passmachine.Input{
			PassJustExecuted: passmachine.KindLegacy,
			Verdict:          passmachine.Verdict(verdict),
			HasOutcome:       hasOutcome,
			Pass:             pass,
			ReviewRounds:     reviewRounds,
			Caps:             passmachine.Caps{MaxSlices: cfg.maxSlices, MaxReviewRounds: cfg.maxReviewRounds, MaxBudgetTokens: cfg.maxBudgetTokens, MaxBudgetUSD: cfg.maxBudgetUSD},
		}, cfg.manifestPath, &manifest)
		if !d.Continue {
			break
		}
		if d.IncrementReviewRounds {
			reviewRounds++
		}
	}

	return rc, nil
}

// runGitIn runs `git <args...>` in dir, returning its combined
// stdout+stderr output.
func runGitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// recordReviewedCommitAnchor records the repo workdir HEAD into
// state.ReviewedCommitAnchor (issue #2551) after a review pass. Best-effort:
// a git failure, or output that isn't a commit SHA (a warning sharing
// runGitIn's combined output, say), logs to stderr and leaves the prior
// anchor, since a later pass degrades to a full review on a missing anchor.
func recordReviewedCommitAnchor(state *runstate.RunState) {
	repoRoot, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: get repo root for reviewed-commit anchor:", err)
		return
	}
	head, err := gitRevParse(repoRoot, "HEAD")
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: reviewed-commit anchor:", err)
		return
	}
	state.ReviewedCommitAnchor = head
}

// computeLandDelta computes what the terminal land pass changed relative to
// the tree the reviewer APPROVEd (issue #3244). Anything it cannot resolve
// degrades to an unknown Delta carrying a Reason, never a nil, so the caller
// always sees the unknown case. BASE_BRANCH is read here rather than inside
// landdelta.Compute, keeping that package a pure function.
func computeLandDelta(state *runstate.RunState) landdelta.Delta {
	repoRoot, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: get repo root for land delta:", err)
		return landdelta.Delta{Reason: "could not determine the repo working directory"}
	}
	delta := landdelta.Compute(repoRoot, state.ReviewedCommitAnchor, os.Getenv("BASE_BRANCH"))
	if !delta.Known {
		fmt.Fprintln(os.Stderr, "orchestrator: land delta unknown:", delta.Reason)
	}
	return delta
}

// runWithReviewPass alternates two fresh-session invocations (issue #2037),
// an implement/fix pass against cfg.promptFile and a review pass against
// cfg.reviewPromptFile, with the review pass's verdict driving the loop. The
// implementor prompt stops after COMMIT unless the seeded run state already
// shows APPROVE, so the sequence ends in a distinct terminal land pass.
func runWithReviewPass(cfg config, stdout io.Writer) (int, error) {
	// seedAndInvokePass copies cfg by value, so this flows into every
	// implement/fix/land pass; the review pass overrides its own copy to
	// driverkit.ReviewerRole below (issue #2092).
	cfg.topLevelRole = driverkit.ImplementorRole

	state, err := runstate.ReadRunState(cfg.stateFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: read run state:", err)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpRunStateError, Phase: "read", Error: err.Error()}))
		state = runstate.RunState{}
	}

	manifest := loadManifest(cfg.manifestPath)

	rc := 0
	reviewRounds := 0
	findingsLogRounds := 0
	// Both blocks below call passReport right after their own log is scanned
	// (issue #2694): driver-exec truncates the reused cfg.logPath on every
	// pass, so there is no later point to read a pass's usage back from.
	var cumulativeTokens int
	var cumulativeUSD float64
	dispositionsLogRounds := 0
	decisionsLogRounds := 0
	pc := passCounter{base: len(manifest)}
	passKind := passmachine.KindImplement
	prevSeededPromptFile := ""
	prevSeededReviewPromptFile := ""
	for {
		// Implement/fix pass: cfg.promptFile, seeded from state.
		pass := pc.next()
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassStart, Pass: pc.display(), Role: passKind.String()}))

		var seededPromptFile string
		var preStat *passSummarySnapshot
		var dispositionsPreSnapshot, decisionsPreSnapshot *artifactSnapshot
		rc, seededPromptFile, preStat, dispositionsPreSnapshot, decisionsPreSnapshot, err = seedAndInvokePass(cfg, state, prevSeededPromptFile, pass, stdout)
		if err != nil {
			return 0, err
		}
		prevSeededPromptFile = seededPromptFile

		if cfg.scoutBriefPath != "" {
			state.ScoutBriefPath = cfg.scoutBriefPath
		}
		recordPassSummary(cfg.passSummaryPath, &state, preStat)
		recordDispositions(cfg.dispositionsPath, &state, dispositionsPreSnapshot)
		recordThreadDispositions(cfg.threadDispositionsPath, &state)
		dispositionsRoundLog.readAndAppendFresh(cfg.dispositionsPath, &state.DispositionsPath, &state.DispositionsLogPath, &dispositionsLogRounds, stdout)
		recordDecisions(cfg.decisionsPath, &state, decisionsPreSnapshot)
		decisionsRoundLog.readAndAppendFresh(cfg.decisionsPath, &state.DecisionsPath, &state.DecisionsLogPath, &decisionsLogRounds, stdout)
		// Only the review pass holds verdict authority, so this log is scanned
		// for the outcome alone. Its status lets the machine tell a premature
		// ready from a settled one (issue #5972).
		passLog := cfg.decodeAndPublishPass()
		passOut, hasOutcome := scanPassOutcome(passLog)
		// Folded in before the next driver-exec invocation truncates
		// cfg.logPath (issue #2694). One scan feeds both values below.
		report := cfg.passReport(passLog)
		passUsageTotals := report.Totals
		cumulativeTokens += passUsageTotals.TotalTokens()
		cumulativeUSD += passUsageTotals.TotalCostUSD
		passAgentPayload := agentUsagePayload(report)
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassUsage, Pass: pc.display(), Role: passKind.String(), Usage: &passAgentPayload}))
		// Computed for every land pass, outcome or not (issue #3244), and nil
		// on every other kind.
		var passLandDelta *landdelta.Delta
		if passKind == passmachine.KindLand {
			d := computeLandDelta(&state)
			passLandDelta = &d
		}
		// Per-pass pass_no_outcome marker (issue #2036), as in run.
		rejectedLine, rejectedReason := scanPassRejection(passLog, hasOutcome)
		d := applyDecision(cfg.stateFile, &state, stdout, passOutcome{
			rejectedLine:    rejectedLine,
			rejectedReason:  rejectedReason,
			checkHasOutcome: true,
			hasOutcome:      hasOutcome,
			exitCode:        rc,
			pass:            pc.display(),
			usage:           passUsageTotals,
			landDelta:       passLandDelta,
		}, passmachine.Input{
			PassJustExecuted: passKind,
			HasOutcome:       hasOutcome,
			OutcomeStatus:    passOut.Status,
			Pass:             pass,
			Caps:             passmachine.Caps{MaxSlices: cfg.maxSlices, MaxReviewRounds: cfg.maxReviewRounds, MaxBudgetTokens: cfg.maxBudgetTokens, MaxBudgetUSD: cfg.maxBudgetUSD},
			LandPhase:        landPhase(state.TerminalLand),
			LastVerdict:      passmachine.Verdict(state.LastVerdict),
		}, cfg.manifestPath, &manifest)
		if !d.Continue {
			// Issue #3246: only a land pass that reached a ready outcome can
			// owe the run a delta review. An implement/fix stop has landed
			// nothing for a delta to exist against, and a land pass that
			// already blocked is not settling as ready.
			if passKind == passmachine.KindLand && hasOutcome && passLandDelta != nil {
				if err := runDeltaReviewGate(cfg, &state, passLandDelta, passLog, &pc, &cumulativeTokens, &cumulativeUSD, &manifest, &findingsLogRounds, stdout); err != nil {
					return 0, err
				}
			}
			break
		}
		switch d.NextPass {
		case passmachine.KindLand:
			// A cap used up the budget, so skip the review pass rather than
			// spend another driver-exec invocation on it. state.TerminalLand
			// guarantees this land pass is the run's last regardless.
			passKind = passmachine.KindLand
			continue
		case passmachine.KindReview:
			// No cap fired, so a fresh review pass runs below.
		default:
			// NextPass is a kind implementFixTransition never returns on a
			// continue decision (issue #2548); report it loudly rather
			// than silently review an unmapped kind.
			fmt.Fprintf(os.Stderr, "orchestrator: internal error: unexpected NextPass %q on continue decision; treating as review pass\n", d.NextPass)
		}

		// Review pass: cfg.reviewPromptFile, always a fresh session.
		pass = pc.next()
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassStart, Pass: pc.display(), Role: passmachine.KindReview.String()}))

		reviewCfg := cfg
		reviewCfg.promptFile = cfg.reviewPromptFile
		// Round 1 has no prior claims to verify, so it carries only the Thread
		// dispositions; later rounds carry the prior verdict and the fix
		// pass's dispositions too (issue #2550). The previous round's seeded
		// file is removed only after this round's seeding succeeds, and only
		// when this round actually created one (the no-op case returns
		// cfg.reviewPromptFile unchanged).
		reviewBlock := seedblock.Review(state)
		if reviewRounds == 0 {
			reviewBlock = seedblock.FirstReview(state)
		}
		seededReviewPromptFile, seedErr := seedReviewPrompt(reviewCfg.promptFile, reviewBlock)
		if seedErr != nil {
			return 0, seedErr
		}
		if prevSeededReviewPromptFile != "" && prevSeededReviewPromptFile != cfg.reviewPromptFile {
			os.Remove(prevSeededReviewPromptFile)
		}
		prevSeededReviewPromptFile = seededReviewPromptFile
		reviewCfg.promptFile = seededReviewPromptFile
		reviewCfg.sessionFile = ""
		reviewCfg.topLevelRole = driverkit.ReviewerRole
		// The reviewer model/effort override (issues #2277, #2387) happens
		// inside driver-exec, keyed off --top-level-role (issue #2975), with
		// ReviewModel/ReviewEffort travelling in the shared handoff.

		rc, err = invokeDriverExec(reviewCfg, stdout)
		if err != nil {
			return 0, err
		}
		recordReviewedCommitAnchor(&state)

		reviewLog := cfg.decodeAndPublishPass()
		reviewVerdict, findings := scanReviewLog(reviewLog)
		// Folded in before the next invocation truncates cfg.logPath (issue
		// #2694), same as the block above. One scan feeds both values below.
		reviewReport := cfg.passReport(reviewLog)
		if rc == 0 && reviewVerdict == "" {
			var restateErr error
			reviewVerdict, findings, reviewReport, restateErr = restateReviewVerdict(reviewCfg, reviewLog, reviewReport, stdout)
			if restateErr != nil {
				return 0, restateErr
			}
		}
		reviewUsageTotals := reviewReport.Totals
		cumulativeTokens += reviewUsageTotals.TotalTokens()
		cumulativeUSD += reviewUsageTotals.TotalCostUSD
		reviewAgentPayload := agentUsagePayload(reviewReport)
		// Role mirrors this pass's own pass_start op rather than passKind,
		// which still names the implement/fix/land pass that ran before it.
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassUsage, Pass: pc.display(), Role: passmachine.KindReview.String(), Usage: &reviewAgentPayload}))
		if reviewVerdict != "" {
			state.LastVerdict = reviewVerdict
		}
		state.ReviewFindings = findings
		findingsLogRounds++
		findingsRoundLog.appendFresh(&state.FindingsLogPath, findingsLogRounds, fmt.Sprintf("## Round %d (verdict: %s)", findingsLogRounds, reviewVerdict), findings, stdout)

		// An APPROVE verdict falls through to continue, entering the land
		// pass exactly once (issue #2069). A verdict-less review, maxSlices,
		// and maxReviewRounds each commit the run to that one terminal land
		// pass instead of stopping outright (issue #2457), so an exhausted
		// run still reports an honest outcome. state.TerminalLand bounds it.
		d = applyDecision(cfg.stateFile, &state, stdout, passOutcome{
			verdict:       passmachine.Verdict(reviewVerdict),
			emitVerdictOp: reviewVerdict != "",
			usage:         reviewUsageTotals,
		}, passmachine.Input{
			PassJustExecuted: passmachine.KindReview,
			Verdict:          passmachine.Verdict(reviewVerdict),
			Pass:             pass,
			ReviewRounds:     reviewRounds,
			Caps:             passmachine.Caps{MaxSlices: cfg.maxSlices, MaxReviewRounds: cfg.maxReviewRounds, MaxBudgetTokens: cfg.maxBudgetTokens, MaxBudgetUSD: cfg.maxBudgetUSD},
			LandPhase:        landPhase(state.TerminalLand),
			CumulativeTokens: cumulativeTokens,
			CumulativeUSD:    cumulativeUSD,
		}, cfg.manifestPath, &manifest)
		if !d.Continue {
			break
		}
		if d.IncrementReviewRounds {
			reviewRounds++
		}
		passKind = d.NextPass
	}

	return rc, nil
}

// restateReviewVerdict re-asks a review pass whose final message carried a
// rejected verdict line, up to cfg.markerFormatRetries times, for the same
// message with the verdict on its own first line (issue #8111). It restates
// only when the reviewer's own final text holds a verdict-shaped line that was
// rejected, checked again on each attempt's output: a message with no such
// line (empty, cut off, findings without a verdict) means the reviewer made no
// decision, and a fresh restate session has no review context to make one, so
// the pass falls through to the no-verdict path instead. A restate is not a
// pass: it advances neither the pass counter nor the slice or review-round
// caps, but its usage folds into the returned report so budgets stay honest.
// The driver's own final text is the only source of a split-flow verdict,
// which is why the legacy loop, whose verdict comes from a subagent
// tool_result, has no counterpart. A reviewer has no pinned session to resume,
// so each restate is a fresh invocation whose prompt carries the original
// review's final message, while the diagnosis quotes the latest attempt's
// rejected line.
func restateReviewVerdict(reviewCfg config, log decodedPass, report usage.Report, stdout io.Writer) (verdict, findings string, merged usage.Report, err error) {
	merged = report
	// pin is the original review's own verdict, kept across attempts so a
	// later restate cannot shed it: a fresh session has no review context and
	// must not flip a decision the reviewer already made.
	var pin passmachine.Verdict
	original := ""
	if log.ok {
		original = log.log.ResultText()
	}
	for attempt := 1; attempt <= reviewCfg.markerFormatRetries; attempt++ {
		latest := ""
		if log.ok {
			latest = log.log.ResultText()
		}
		prompt, reason, restatePin, ok := markergate.RenderVerdictRestate(latest, original)
		if !ok {
			break
		}
		if attempt == 1 {
			pin = restatePin
		}
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpMarkerRetry, Marker: string(markergate.MarkerVerdict), Attempt: attempt, Reason: reason}))

		var promptFile *os.File
		promptFile, err = os.CreateTemp(filepath.Dir(reviewCfg.logPath), "verdict-restate-*.txt")
		if err != nil {
			return "", "", merged, err
		}
		_, err = promptFile.WriteString(prompt)
		if cerr := promptFile.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(promptFile.Name())
			return "", "", merged, err
		}
		restateCfg := reviewCfg
		restateCfg.promptFile = promptFile.Name()
		var rc int
		rc, err = invokeDriverExec(restateCfg, stdout)
		os.Remove(promptFile.Name())
		if err != nil {
			return "", "", merged, err
		}

		log = reviewCfg.decodeAndPublishPass()
		merged = mergeReports(merged, reviewCfg.passReport(log))
		if rc != 0 {
			fmt.Fprintf(os.Stderr, "orchestrator: verdict restate attempt %d exited %d; keeping no verdict\n", attempt, rc)
			return "", "", merged, nil
		}
		if verdict, findings = scanReviewLog(log); verdict != "" {
			if pin != passmachine.VerdictNone && passmachine.Verdict(verdict) != pin {
				fmt.Fprintf(os.Stderr, "orchestrator: verdict restate attempt %d changed the verdict from %s to %s; keeping no verdict\n", attempt, pin, verdict)
				return "", "", merged, nil
			}
			return verdict, findings, merged, nil
		}
	}
	return "", "", merged, nil
}

// mergeReports sums two passes' usage into one report for a single pass_usage
// op, folding their per-agent rows by agent name.
func mergeReports(a, b usage.Report) usage.Report {
	out := a
	out.Totals = a.Totals.Add(b.Totals)
	out.Found = a.Found || b.Found
	out.SummedByAgent = append([]usage.AgentUsage(nil), a.SummedByAgent...)
	for _, row := range b.SummedByAgent {
		matched := false
		for i := range out.SummedByAgent {
			if out.SummedByAgent[i].Agent != row.Agent {
				continue
			}
			out.SummedByAgent[i] = out.SummedByAgent[i].Add(row)
			matched = true
			break
		}
		if !matched {
			out.SummedByAgent = append(out.SummedByAgent, row)
		}
	}
	return out
}

// deltaReviewBudgetCapped is the skip Reason when the spent budget gates the
// delta review; docs/reference.md quotes it.
const deltaReviewBudgetCapped = "delta review capped: budget exceeded"

// runDeltaReviewGate implements the bounded delta-review gate (issue #3246):
// a land pass that reached a ready outcome may still owe the run one
// terminal delta-review pass before it settles. Called once per run from
// runWithReviewPass; the pointer arguments are that loop's own locals.
func runDeltaReviewGate(cfg config, state *runstate.RunState, passLandDelta *landdelta.Delta, landLog decodedPass, pc *passCounter, cumulativeTokens *int, cumulativeUSD *float64, manifest *[]passmanifest.Entry, findingsLogRounds *int, stdout io.Writer) error {
	// landOutcome seeds the corrective blocked line below.
	landOutcome, outcomeFound := scanPassOutcome(landLog)
	if !outcomeFound || landOutcome.Status != outcome.StatusReady {
		return nil
	}

	// state.DecisionsPath, not state.DecisionsLogPath: only this pass's fresh
	// decisions. The accumulated across-all-passes log would let an earlier
	// pass's mention of the gate-work phrase false-fire this gate.
	var freshDecisions string
	if state.DecisionsPath != "" {
		if b, readErr := os.ReadFile(state.DecisionsPath); readErr == nil {
			freshDecisions = string(b)
		}
	}
	t := deltareview.Decide(*passLandDelta, state.ReviewFindings, freshDecisions)
	triggerDecision := "skip"
	if t.Fire {
		triggerDecision = "fire"
	}
	fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDeltaReviewTrigger, Pass: pc.display(), Decision: triggerDecision, Reason: t.Reason}))
	if !t.Fire {
		return nil
	}

	// Only the budget gates this pass: --max-slices bounds the loop, and a
	// land at that cap must still get its delta review (#8334).
	if exceeded, _ := usage.BudgetExceeded(*cumulativeTokens, *cumulativeUSD, cfg.maxBudgetTokens, cfg.maxBudgetUSD); exceeded {
		fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDeltaReviewTrigger, Pass: pc.display(), Decision: "skip", Reason: deltaReviewBudgetCapped}))
		return nil
	}

	// Delta-review pass: cfg.reviewPromptFile, scoped and terminal (#3246).
	pass := pc.next()
	fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassStart, Pass: pc.display(), Role: passmachine.KindDeltaReview.String()}))

	deltaCfg := cfg
	seededDeltaPromptFile, seedErr := seedDeltaReviewPrompt(cfg.reviewPromptFile, *state, *passLandDelta, t)
	if seedErr != nil {
		return seedErr
	}
	// Nothing references this seeded prompt once invoked: deltaReviewTransition
	// never continues, so there is no next round to keep it alive for.
	defer os.Remove(seededDeltaPromptFile)
	deltaCfg.promptFile = seededDeltaPromptFile
	deltaCfg.sessionFile = ""
	deltaCfg.topLevelRole = driverkit.ReviewerRole
	// driver-exec truncates its log per pass (issue #626), so sharing
	// cfg.logPath would replace the land pass's outcome with review prose.
	deltaLog, logErr := os.CreateTemp(filepath.Dir(cfg.logPath), "delta-review-")
	if logErr != nil {
		return logErr
	}
	deltaLog.Close()
	defer os.Remove(deltaLog.Name())
	deltaCfg.logPath = deltaLog.Name()
	// The file keeps describing the land pass's log, not the review's.
	deltaCfg.resultTextFile = ""

	// The delta pass's exit code is dropped on purpose: the run's rc stays the
	// land pass's, because box skips relay on a non-zero rc and a failing
	// reviewer must not strand work the land pass already landed.
	deltaRC, err := invokeDriverExec(deltaCfg, stdout)
	if err != nil {
		return err
	}
	if deltaRC != 0 {
		fmt.Fprintln(os.Stderr, "orchestrator: delta-review pass exited", deltaRC, "(dropped; the run keeps the land pass's rc)")
	}

	deltaPassLog := decodePassLog(cfg.drivers, deltaCfg.logPath, cfg.driver)
	deltaVerdict, deltaFindings := scanReviewLog(deltaPassLog)
	deltaReport := deltaCfg.passReport(deltaPassLog)
	deltaUsageTotals := deltaReport.Totals
	*cumulativeTokens += deltaUsageTotals.TotalTokens()
	*cumulativeUSD += deltaUsageTotals.TotalCostUSD
	deltaAgentPayload := agentUsagePayload(deltaReport)
	fmt.Fprint(stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpPassUsage, Pass: pc.display(), Role: passmachine.KindDeltaReview.String(), Usage: &deltaAgentPayload}))

	// Read before the delta round is appended below, so its own findings stay out.
	foldCandidates := foldCandidateFindings(state.FindingsLogPath, state.ReviewFindings)
	nonBlockingUnion := nonBlockingFindingsUnion(foldCandidates)
	state.ReviewFindings = deltaFindings
	*findingsLogRounds++
	findingsRoundLog.appendFresh(&state.FindingsLogPath, *findingsLogRounds, fmt.Sprintf("## Round %d (verdict: %s)", *findingsLogRounds, deltaVerdict), deltaFindings, stdout)

	// The git reset runs before applyDecision because Transition, inside it,
	// needs the result to pick between the two BLOCK stops.
	// Only an APPROVE makes the anchor an approved commit: after a cap-forced
	// land pass the anchor is the commit the last review round BLOCKED, and
	// state.LastVerdict (which the delta pass never writes) is that round's.
	var landedHead, fallbackReason string
	verdict := passmachine.Verdict(deltaVerdict)
	if verdict == passmachine.VerdictBlock {
		if passmachine.Verdict(state.LastVerdict) != passmachine.VerdictApprove {
			fallbackReason = "the review loop never approved a commit"
		} else if repoRoot, err := os.Getwd(); err != nil {
			fmt.Fprintln(os.Stderr, "orchestrator: get repo root for approved-commit fallback:", err)
			fallbackReason = "could not locate the repository root"
		} else {
			landedHead, fallbackReason = landApprovedCommit(repoRoot, state.ReviewedCommitAnchor, os.Getenv("BASE_BRANCH"))
		}
	}
	landed := landedHead != ""
	var foldedFindings, droppedDeltaFindings string
	if landed {
		foldedFindings, droppedDeltaFindings = nonBlockingUnion, deltaFindings
	}

	d := applyDecision(cfg.stateFile, state, stdout, passOutcome{
		verdict:              verdict,
		emitVerdictOp:        deltaVerdict != "",
		usage:                deltaUsageTotals,
		approvedCommitLanded: landed,
		foldedFindings:       foldedFindings,
		deltaFindings:        droppedDeltaFindings,
	}, passmachine.Input{
		PassJustExecuted:     passmachine.KindDeltaReview,
		Verdict:              verdict,
		ApprovedCommitLanded: landed,
		Pass:                 pass,
		Caps:                 passmachine.Caps{MaxSlices: cfg.maxSlices, MaxReviewRounds: cfg.maxReviewRounds, MaxBudgetTokens: cfg.maxBudgetTokens, MaxBudgetUSD: cfg.maxBudgetUSD},
	}, cfg.manifestPath, manifest)

	// A BLOCK contradicts the land pass's status=ready, so append a corrective
	// result event to its log for box's last-match-wins scan
	// (outcome.ExtractOutcomeLine): status=ready again when the approved commit
	// landed in place of the land delta, status=blocked otherwise. Not echoed
	// to stdout: box prints the extracted line itself. Issue and Landing carry
	// over verbatim.
	corrective := landOutcome
	switch d.Stop {
	case passmachine.StopDeltaReviewLandedApproved:
		corrective.Note = deltaReviewNote("bounded delta review blocked the post-approval land delta, so it was dropped and the approved commit "+shortSHA(state.ReviewedCommitAnchor)+" landed (rebased as "+shortSHA(landedHead)+") onto the base", deltaFindings)
	case passmachine.StopDeltaReviewBlocked:
		corrective.Status = outcome.StatusBlocked
		corrective.Note = deltaReviewNote("bounded delta review blocked the landing (the approved commit could not land: "+fallbackReason+")", deltaFindings)
	default:
		return nil
	}
	// The appended event changes the log's result text after the decode
	// the file came from, so the Box must decode the log itself.
	if err := cfg.clearResultText(); err != nil {
		return err
	}
	return appendResultEvent(cfg.drivers, cfg.logPath, cfg.driver, corrective.Line())
}

// seedPromptFromState composes a fresh prompt carrying promptFile's content
// plus a summary of state (issues #1998 AC1, #1999). A zero state with no
// fresh decisions content returns promptFile unchanged. The original goes
// FIRST and the seeded block LAST (issue #3445), because prompt caching
// matches on a prefix; do not restore the prepend order.
func seedPromptFromState(promptFile string, state runstate.RunState) (string, error) {
	return appendSeedBlock(promptFile, seedblock.Handoff(state), "seed prompt from run state", "orchestrator-seeded-prompt-*.txt")
}

// seedReviewPrompt appends a review round's block, which differs between
// round 1 (seedblock.FirstReview) and later rounds (seedblock.Review).
func seedReviewPrompt(promptFile, block string) (string, error) {
	return appendSeedBlock(promptFile, block, "seed review prompt from run state", "orchestrator-seeded-review-prompt-*.txt")
}

// appendSeedBlock writes promptFile's content plus block to a fresh temp file
// matching pattern, or returns promptFile unchanged when block is empty.
func appendSeedBlock(promptFile, block, errPrefix, pattern string) (string, error) {
	if block == "" {
		return promptFile, nil
	}

	original, err := os.ReadFile(promptFile)
	if err != nil {
		return "", fmt.Errorf("%s: %w", errPrefix, err)
	}

	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", fmt.Errorf("%s: %w", errPrefix, err)
	}
	defer f.Close()
	if _, err := f.WriteString(string(original) + block); err != nil {
		return "", fmt.Errorf("%s: %w", errPrefix, err)
	}
	return f.Name(), nil
}

// seedDeltaReviewPrompt composes the bounded delta-review pass's prompt
// (issue #3246) on top of cfg.reviewPromptFile. It always seeds, since
// deltareview.Decide never fires without a Reason worth telling the
// reviewer. Original first, seeded block last, for the cache-prefix reason
// in seedPromptFromState's doc comment.
func seedDeltaReviewPrompt(promptFile string, state runstate.RunState, delta landdelta.Delta, t deltareview.Trigger) (string, error) {
	original, err := os.ReadFile(promptFile)
	if err != nil {
		return "", fmt.Errorf("seed delta review prompt: %w", err)
	}

	var b strings.Builder
	b.Write(original)
	b.WriteString(seedblock.Separator)
	b.WriteString("## Scoped delta review\n\n")
	b.WriteString("This is NOT a fresh review of the whole branch -- the prior review pass\n")
	b.WriteString("already APPROVEd it. Your only job is to check what the land pass changed\n")
	b.WriteString("AFTER that approval: gate-discovered fixes, rebases, anything outside what\n")
	b.WriteString("the approving reviewer already looked at.\n\n")
	fmt.Fprintf(&b, "Why this pass exists: %s\n", t.Reason)
	fmt.Fprintf(&b, "Land pass delta: %s\n\n", delta.Summary())
	if len(t.Beyond) > 0 {
		b.WriteString("Locations the land delta touched beyond the approving reviewer's findings:\n\n")
		for _, p := range t.Beyond {
			fmt.Fprintf(&b, "- %s\n", p)
		}
		b.WriteString("\n")
	}
	if seedblock.ValidReviewedCommitAnchor(state.ReviewedCommitAnchor) {
		b.WriteString("### Delta focus\n\n")
		fmt.Fprintf(&b, "The approving review pass ran at commit %s. Focus your hunt on what\n", state.ReviewedCommitAnchor)
		b.WriteString("changed since then:\n\n")
		fmt.Fprintf(&b, "  git diff %s..HEAD --stat                     # shape of what changed since approval\n", state.ReviewedCommitAnchor)
		fmt.Fprintf(&b, "  git diff %s..HEAD > /tmp/review-delta.patch  # delta diff, written once\n", state.ReviewedCommitAnchor)
		fmt.Fprintf(&b, "  git log %s..HEAD --format='%%h %%s%%n%%n%%b'      # new commits since approval\n\n", state.ReviewedCommitAnchor)
	}
	if state.ReviewFindings != "" {
		b.WriteString("### The approving round's own findings\n\n")
		b.WriteString("The delta this section describes was supposed to stay inside this\n")
		b.WriteString("set -- check that it did:\n\n")
		// Fenced: findings text is agent-authored, downstream of untrusted
		// issue and comment text (CLAUDE.md's comment-injection boundary).
		fmt.Fprintf(&b, "%s\n\n", promptfence.Block(state.ReviewFindings))
	}
	b.WriteString(seedblock.ThreadDispositions(state))
	b.WriteString("### This verdict is terminal\n\n")
	b.WriteString("BLOCK drops everything the land pass changed after the approval and lands the\n")
	b.WriteString("approved commit instead (the run stops for human triage when that cannot\n")
	b.WriteString("land, or when the review loop never approved one); APPROVE settles it. Either\n")
	b.WriteString("way there is no further fix lap -- do not\n")
	b.WriteString("write findings addressed to a future implementor pass, since none will run.\n\n")

	f, err := os.CreateTemp("", "orchestrator-seeded-delta-review-prompt-*.txt")
	if err != nil {
		return "", fmt.Errorf("seed delta review prompt: %w", err)
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		return "", fmt.Errorf("seed delta review prompt: %w", err)
	}
	return f.Name(), nil
}

// deltaReviewNoteMaxRunes bounds deltaReviewNote (issue #3246):
// outcome.Outcome.Note runs to end of line, so an unbounded reviewer message
// would otherwise produce one pathological line.
const deltaReviewNoteMaxRunes = 1500

// shortSHA is the first 12 characters of a commit SHA, for outcome notes.
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// deltaReviewNote appends the delta-review pass's multi-line findings to
// prefix as the single line outcome.Outcome.Note can carry. strings.Fields
// collapses every whitespace run so an embedded newline can never split the
// line that box's last-match-wins scan depends on, and truncation counts
// runes, never bytes, so it cannot split a multi-byte rune.
func deltaReviewNote(prefix, findings string) string {
	collapsed := strings.Join(strings.Fields(findings), " ")
	if collapsed == "" {
		return prefix
	}
	note := prefix + ": " + collapsed
	if utf8.RuneCountInString(note) <= deltaReviewNoteMaxRunes {
		return note
	}
	runes := []rune(note)
	return string(runes[:deltaReviewNoteMaxRunes-1]) + "…"
}

// decodedPass is one pass's log decoded once. Every read of a pass consumes it,
// so a Connector-backed Driver decodes the log a single time. It must not
// outlive its pass: driver-exec truncates the reused log path for the next.
// The zero value, from an unresolvable Driver or an undecodable log, makes
// every read below give its zero result.
type decodedPass struct {
	log driverkit.PassLog
	ok  bool
}

// decodeLog is the tests' seam for counting whole-log decodes.
var decodeLog = driver.Driver.Decode

// decodeAndPublishPass decodes the Pass log at cfg.logPath and publishes its
// result text to cfg.resultTextFile from that same decode. The file is a
// failure-soft extra: when it cannot be written the Box decodes the log itself.
func (cfg config) decodeAndPublishPass() decodedPass {
	p := decodePassLog(cfg.drivers, cfg.logPath, cfg.driver)
	if cfg.resultTextFile != "" && p.ok {
		if err := writeFileAtomic(cfg.resultTextFile, []byte(p.log.ResultText())); err != nil {
			fmt.Fprintln(os.Stderr, "orchestrator: write result text:", err)
		}
	}
	return p
}

// writeFileAtomic renames a temp file into place so a kill mid-write cannot
// leave truncated text the Box would accept as the result.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// clearResultText removes the published result text, which a Pass log about to
// change no longer describes. Only absence is tolerated: a stale file would be
// taken by the Box over the log's real result.
func (cfg config) clearResultText() error {
	if cfg.resultTextFile == "" {
		return nil
	}
	if err := os.Remove(cfg.resultTextFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("clear result text: %w", err)
	}
	return nil
}

// decodePassLog decodes the pass log at logPath through the named Driver, once
// per pass and before the next pass's driver-exec truncates it (issue #2694),
// reporting why on stderr when it cannot.
func decodePassLog(drivers *driver.Set, logPath, driverName string) decodedPass {
	d, err := drivers.New(driverName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: decode pass log: resolve driver:", err)
		return decodedPass{}
	}
	log, err := decodeLog(d, logPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: decode pass log:", err)
		return decodedPass{}
	}
	return decodedPass{log: log, ok: true}
}

// scanPassLog scans one pass's raw Driver log for the reviewer's
// "VERDICT: APPROVE|BLOCK" line and whether the pass reached a terminal
// outcome. The raw log is stream-json, so the verdict sits inside JSON string
// fields and a bare-line scan misses it; RenderTranscript turns it back into
// "[role] text" lines first (ADR 0009, issue #262 slice 4). The outcome comes
// from scanPassOutcome, not the transcript.
func scanPassLog(p decodedPass, kind passmachine.PassKind) (verdict string, hasOutcome bool) {
	if !p.ok {
		return "", false
	}
	rendered := p.log.RenderTranscript(driverkit.RenderOptions{TopLevelRole: driverkit.ImplementorRole})

	// Scan folds the verdict against kind's match rule, so callers must state
	// their true pass kind (issue #2980). verdictscan.go covers why the fold
	// is BLOCK-dominant rather than last-match-wins (#2546).
	res := passmachine.Scan(rendered, kind)

	_, hasOutcome = scanPassOutcome(p)
	return string(res.Verdict), hasOutcome
}

// scanPassOutcome returns the pass's terminal outcome using the Box's rule
// (box.go): only the Driver's final result text counts, and only a line that
// leads with the outcome token. Outcome-shaped text in tool inputs, tool
// results, subagent prompts, or mid-pass assistant turns never ends the run
// (issue #4405). The delta-review gate (issue #3246) also reads the land
// pass's Issue, Landing, and Status fields from it verbatim.
func scanPassOutcome(p decodedPass) (outcome.Outcome, bool) {
	if !p.ok {
		return outcome.Outcome{}, false
	}
	line := outcome.ExtractOutcomeLine(outcome.StripResultText(p.log.ResultText()))
	if line == "" {
		return outcome.Outcome{}, false
	}
	o, err := outcome.Parse(line)
	if err != nil {
		return outcome.Outcome{}, false
	}
	return o, true
}

// maxRejectedLineBytes caps a recorded rejected outcome line: it is model
// output that settle quotes in a tracker comment.
const maxRejectedLineBytes = 500

// scanPassRejection returns the pass's last rejected outcome line and why,
// from the same stripped result text scanPassOutcome reads. It is empty when
// the pass had an accepted outcome or printed no outcome-token line.
func scanPassRejection(p decodedPass, hasOutcome bool) (line, reason string) {
	if !p.ok || hasOutcome {
		return "", ""
	}
	line, reason, found := outcome.RejectedOutcomeLine(outcome.StripResultText(p.log.ResultText()), outcome.WorkStatuses)
	if !found {
		return "", ""
	}
	if len(line) > maxRejectedLineBytes {
		line = strings.ToValidUTF8(line[:maxRejectedLineBytes], "") + "..."
	}
	return line, reason
}

// scanReviewLog scans a code-owned review pass's rendered log (issue #2037)
// for its verdict and the findings text that message carries. passmachine.Scan
// supplies the verdict and the winning block's line index (see verdictscan.go
// for the KindReview match rule); this then slices the findings out of the
// same rendering. Returns ("", "") when Scan finds no verdict at all.
func scanReviewLog(p decodedPass) (verdict, findings string) {
	if !p.ok {
		return "", ""
	}
	rendered := p.log.RenderTranscript(driverkit.RenderOptions{TopLevelRole: driverkit.ReviewerRole})

	res := passmachine.Scan(rendered, passmachine.KindReview)
	if res.Verdict == passmachine.VerdictNone {
		return "", ""
	}

	lines := strings.Split(rendered, "\n")
	// RenderTranscript prefixes only the first physical line of a multi-line
	// message with "[role] ". Strip it so the seeded fix-pass brief carries
	// the findings text alone, not a rendering artifact.
	first := lines[res.BlockLine]
	if loc := renderedEventPrefix.FindStringIndex(first); loc != nil {
		first = first[loc[1]:]
	}
	findingsLines := []string{first}
	// The next "[role] "-prefixed line starts a fresh rendered event, not a
	// continuation of this message's embedded newlines. Stopping there keeps
	// the findings to what the final message contained, so a rendering quirk
	// or a misbehaving turn cannot corrupt the seeded fix-pass brief.
	for _, l := range lines[res.BlockLine+1:] {
		if renderedEventPrefix.MatchString(l) {
			break
		}
		findingsLines = append(findingsLines, l)
	}
	findings = strings.TrimSpace(strings.Join(findingsLines, "\n"))
	return string(res.Verdict), findings
}

// passReport extracts p's usage.Report (issue #2694), best-effort: an
// undecodable log or one with no result event gives the zero Report rather than
// aborting the run. Call it once per pass. cfg.usageBaselineFile carries each
// session's last cumulative result across passes and Boxes, so a resumed
// session's pass books only its increment (issue #6706); empty disables it.
func (cfg config) passReport(p decodedPass) usage.Report {
	if !p.ok {
		return usage.Report{}
	}
	base := loadUsageBaselines(cfg.usageBaselineFile)
	r, after := p.log.ExtractUsageAfter(base)
	saveUsageBaselines(cfg.usageBaselineFile, after)
	if !r.Found {
		// No result event is ordinary for a pass cut short, not an error, so
		// degrade silently rather than log.
		return usage.Report{}
	}
	return r
}

// loadUsageBaselines reads path's baselines; a missing file is the ordinary
// first pass and gives nil silently, an unreadable one warns and gives nil.
func loadUsageBaselines(path string) driverkit.SessionBaselines {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var base driverkit.SessionBaselines
	if err == nil {
		err = json.Unmarshal(raw, &base)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: budget usage: read baselines:", err)
		return nil
	}
	return base
}

// saveUsageBaselines writes base to path via a temp file and rename, warning
// rather than failing: a lost baseline only risks a double-booked pass.
func saveUsageBaselines(path string, base driverkit.SessionBaselines) {
	if path == "" {
		return
	}
	if err := writeUsageBaselines(path, base); err != nil {
		fmt.Fprintln(os.Stderr, "orchestrator: budget usage: write baselines:", err)
	}
}

func writeUsageBaselines(path string, base driverkit.SessionBaselines) error {
	raw, err := json.Marshal(base)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".usage-baselines-*.json.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// agentUsagePayload turns r into the pass_usage op's payload (issue #3156).
// The totals sum r.SummedByAgent's rows, not r.Totals: the result-event
// header sum does not reconcile with the per-message sums (a ~9x
// discrepancy, issue #2078), and #3156 wants a total matching billed usage
// after dedup. A zero-value r produces the zero hostop.PassUsage.
func agentUsagePayload(r usage.Report) hostop.PassUsage {
	p := hostop.PassUsage{Agents: r.SummedByAgent}
	for _, a := range r.SummedByAgent {
		p.APICalls += a.APICalls
		p.UncachedInputTokens += a.UncachedInputTokens
		p.OutputTokens += a.OutputTokens
		p.CacheReadInputTokens += a.CacheReadInputTokens
		p.CacheCreationInputTokens += a.CacheCreationInputTokens
	}
	return p
}

// dispositionsMeanTokenCeiling bounds the mean estimated tokens per
// dispositions entry (issue #2550 AC9). It is a tripwire for entries that
// restate diff hunks, file contents, or transcript excerpts, not a budget
// the agent trims into: a terse reference line fits well inside it.
const dispositionsMeanTokenCeiling = 40

// dispositionsTotalTokenCeiling catches what the mean ceiling alone cannot
// (issue #2550): a pasted diff hunk is many short lines, each under the mean
// on its own. Ten compact entries is already a large round; this leaves
// headroom above that.
const dispositionsTotalTokenCeiling = 400

// decisionsMeanTokenCeiling is dispositionsMeanTokenCeiling's counterpart
// for decisions (issue #2695), ten tokens higher because an entry carries
// three sub-parts (chosen, rejected, constraint) and a terse one lands close
// enough to 40 to risk false trips.
const decisionsMeanTokenCeiling = 50

// decisionsTotalTokenCeiling mirrors dispositionsTotalTokenCeiling and stays
// at the same value: eight compact three-part entries is already a large
// round, which leaves comparable headroom.
const decisionsTotalTokenCeiling = 400

// estimateTokens is a tokenizer-agnostic heuristic (~4 characters per
// token), precise enough for a tripwire and not for billing. Counted in
// runes, not bytes: a byte count inflates multi-byte UTF-8 content several
// times over and would trip the ceiling on a compact entry.
func estimateTokens(s string) int {
	n := utf8.RuneCountInString(s)
	return (n + 3) / 4
}

// One roundLog per round artifact (issue #2982). findingsRoundLog
// carries no ceiling: reviewer findings were never budget-tripwired, and
// roundLog.checkBudget treats two zero ceilings as "tripwire disabled".
var dispositionsRoundLog = roundLog{
	phase:        "dispositions",
	tempPattern:  "orchestrator-dispositions-log-*.md",
	meanCeiling:  dispositionsMeanTokenCeiling,
	totalCeiling: dispositionsTotalTokenCeiling,
}

var decisionsRoundLog = roundLog{
	phase:        "decisions",
	tempPattern:  "orchestrator-decisions-log-*.md",
	meanCeiling:  decisionsMeanTokenCeiling,
	totalCeiling: decisionsTotalTokenCeiling,
}

var findingsRoundLog = roundLog{
	phase:       "findings",
	tempPattern: "orchestrator-findings-log-*.md",
}

// renderedEventPrefix matches RenderTranscript's "[role] " event prefix at
// the start of a line. Tighter than a bare "[" prefix, which a finding's own
// text could otherwise trip.
var renderedEventPrefix = regexp.MustCompile(`^\[\S+\] `)

// invokeDriverExec runs one driver-exec pass against cfg, streaming its raw
// stdout unchanged, and returns its exit code. Shared by both loops so
// exit-code translation lives in one place.
func invokeDriverExec(cfg config, stdout io.Writer) (int, error) {
	cmd, err := buildDriverExecCmd(cfg)
	if err != nil {
		return 0, err
	}
	// driver-exec truncates the log, so a result text decoded from the last
	// Pass no longer describes it. Absent means "decode the log yourself".
	if err := cfg.clearResultText(); err != nil {
		return 0, err
	}
	cmd.Stdout = stdout
	cmd.Stderr = os.Stderr
	runErr := cmd.Run()

	if exitErr, ok := runErr.(*exec.ExitError); ok {
		return exitErr.ExitCode(), nil
	}
	if runErr != nil {
		return 0, runErr
	}
	return 0, nil
}

// passSummarySnapshot is the mtime+size snapshot seedAndInvokePass captures
// for cfg.passSummaryPath before invoking a pass it left the file on disk
// for. It keeps mtime+size rather than artifactSnapshot's content hash
// (issue #2982) because PassSummaryPath has no round-log or budget behavior.
type passSummarySnapshot struct {
	modTime time.Time
	size    int64
}

// snapshotPassSummaryIfPresent is snapshotArtifactIfPresent's mtime+size counterpart.
func snapshotPassSummaryIfPresent(path, target string) *passSummarySnapshot {
	if path == "" {
		return nil
	}
	if target == "" {
		os.Remove(path)
		return nil
	}
	if info, statErr := os.Stat(path); statErr == nil {
		return &passSummarySnapshot{modTime: info.ModTime(), size: info.Size()}
	}
	return nil
}

// recordPassSummaryArtifact is recordArtifactPath's mtime+size counterpart.
func recordPassSummaryArtifact(path string, target *string, preStat *passSummarySnapshot) {
	if path == "" {
		return
	}
	info, statErr := os.Stat(path)
	switch {
	case statErr == nil:
		if preStat != nil && info.ModTime().Equal(preStat.modTime) && info.Size() == preStat.size {
			*target = ""
			return
		}
		*target = path
	case errors.Is(statErr, fs.ErrNotExist):
		*target = ""
	}
}

func recordPassSummary(passSummaryPath string, state *runstate.RunState, preStat *passSummarySnapshot) {
	recordPassSummaryArtifact(passSummaryPath, &state.PassSummaryPath, preStat)
}

// recordDispositions records the fix pass's dispositions file (issue #2550).
func recordDispositions(dispositionsPath string, state *runstate.RunState, preStat *artifactSnapshot) {
	recordArtifactPath(dispositionsPath, &state.DispositionsPath, preStat)
}

// recordThreadDispositions records the box-local Thread disposition record
// (issue #8154). The file is appended to across passes, so a pass that leaves
// it unchanged still keeps it recorded, unlike recordDispositions' per-pass
// artifact; only a missing file clears the path.
func recordThreadDispositions(path string, state *runstate.RunState) {
	recordArtifactPath(path, &state.ThreadDispositionsPath, nil)
}

// recordDecisions records the pass's decisions file (issue #2695).
func recordDecisions(decisionsPath string, state *runstate.RunState, preStat *artifactSnapshot) {
	recordArtifactPath(decisionsPath, &state.DecisionsPath, preStat)
}

// seedAndInvokePass seeds cfg.promptFile from state, pins cfg.sessionFile
// for pass 1 only, and invokes driver-exec. It removes the pass-summary,
// dispositions, and decisions files only when the matching state field is ""
// going in, since a set field means this pass's prompt told the agent to
// read that file; it snapshots them instead (issues #2549, #2982).
func seedAndInvokePass(cfg config, state runstate.RunState, prevSeededPromptFile string, pass int, stdout io.Writer) (rc int, seededPromptFile string, preStat *passSummarySnapshot, dispositionsPreSnapshot *artifactSnapshot, decisionsPreSnapshot *artifactSnapshot, err error) {
	seededPromptFile, err = seedPromptFromState(cfg.promptFile, state)
	if err != nil {
		return 0, "", nil, nil, nil, err
	}
	if prevSeededPromptFile != "" && prevSeededPromptFile != cfg.promptFile {
		os.Remove(prevSeededPromptFile)
	}
	preStat = snapshotPassSummaryIfPresent(cfg.passSummaryPath, state.PassSummaryPath)
	dispositionsPreSnapshot = snapshotArtifactIfPresent(cfg.dispositionsPath, state.DispositionsPath)
	decisionsPreSnapshot = snapshotArtifactIfPresent(cfg.decisionsPath, state.DecisionsPath)

	passCfg := cfg
	passCfg.promptFile = seededPromptFile
	if pass > 1 {
		passCfg.sessionFile = ""
	}

	rc, err = invokeDriverExec(passCfg, stdout)
	return rc, seededPromptFile, preStat, dispositionsPreSnapshot, decisionsPreSnapshot, err
}

// buildDriverExecCmd resolves driver-exec on PATH and invokes it with the
// shared handoff file plus this pass's own paths and role (issue #2975).
// Every other fact lives in the handoff, so there is no per-field forward
// list to keep in lockstep with driver-exec's flags.
func buildDriverExecCmd(cfg config) (*exec.Cmd, error) {
	bin, err := exec.LookPath("driver-exec")
	if err != nil {
		return nil, err
	}
	args := []string{
		"--handoff-file", cfg.handoffFile,
		"--prompt-file", cfg.promptFile,
		"--session-file", cfg.sessionFile,
		"--log-path", cfg.logPath,
	}
	if cfg.topLevelRole != "" {
		args = append(args, "--top-level-role", cfg.topLevelRole)
	}
	return exec.Command(bin, args...), nil
}

// appendResultEvent appends text to logPath as one synthetic final-result
// event of the named Driver, so the Driver's own ResultText reads it back.
func appendResultEvent(drivers *driver.Set, logPath, driverName, text string) error {
	d, err := drivers.New(driverName)
	if err != nil {
		return err
	}
	ev, err := d.ResultEvent(text)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(ev); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
