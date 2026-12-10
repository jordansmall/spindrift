package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/boxclone"
	"spindrift.dev/launcher/internal/branchrecovery"
	"spindrift.dev/launcher/internal/bundleout"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/homelayout"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/markergate"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/outcomebackstop"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/promptassembly"
	"spindrift.dev/launcher/internal/signalwire"
	"spindrift.dev/launcher/internal/toolchain"
)

// Each corrective resume is a single pass: the launcher's retry path owns
// anything beyond the cap, and a nudge that re-entered the implement/review/fix
// cycle would loop (issues #2065, #2975). The outcome nudge allows up to
// MARKER_FORMAT_RETRIES such resumes; a missing PR intent is a missing action,
// not a rejected format, so it keeps a fixed single one.
const prIntentNudgeCap = 1

// inputs are the facts entrypoint.sh holds when it hands over.
type inputs struct {
	WorkDir   string
	OutboxDir string
	// RepoMountDir is the host-seeded read-only mirror mount every
	// non-self-contained Box clones from (ADR 0033, issues #1697, #6897).
	RepoMountDir string
	// BranchPrefix, DriverBashTimeoutMS, DriverBashTimeoutEnv, DevShellName and
	// DevShellProbeTimeout carry preamble values entrypoint.sh cannot export
	// without changing the Driver's environment; box exports what the Driver
	// is meant to inherit itself.
	BranchPrefix         string
	DriverBashTimeoutMS  string
	DriverBashTimeoutEnv string
	DevShellName         string
	DevShellProbeTimeout string
	// ForbiddenMarkersFile is the registry the read-only guards render from.
	ForbiddenMarkersFile string
	Assembly             assemblyInputs
	HarnessSkillsDir     string
	OperatorSkillsDir    string
	HarnessHomeAgentDir  string
	// TrustBundlePath is where the Runner mounts the per-Box CA bundle.
	TrustBundlePath       string
	DriverSessionCacheDir string
	// DriverEnvFiles are the Driver's envFiles: environment values written to
	// home-relative files before the Driver runs.
	DriverEnvFiles []homelayout.EnvFile
	// RunStateFile is the run-state handoff artifact the backstop reads the
	// reviewer's last verdict from; a missing file degrades inside the
	// backstop (issue #2459). Box also hands it to every orchestrator pass as
	// --state-file, so the writer and the backstop share one path (issue #4468);
	// empty disables both (the orchestrator skips the file, the backstop degrades).
	RunStateFile string
}

type deps struct {
	// Assemble writes the prompt, agents JSON, review prompt and handoff, and
	// returns the handoff file's path.
	Assemble func(in assemblyInputs, env promptassembly.Env, w io.Writer) (string, error)
	// Orchestrate runs one orchestrator pass with argv and returns its exit
	// code.
	Orchestrate  func(argv []string) int
	SignalStatus func() (signalwire.Status, error)
	Backstop     func(cfg outcomebackstop.Config, w io.Writer) error
	Demote       func(cfg outcomebackstop.Config, priorOutcomeLine string, w io.Writer) error
	BundleOut    func(cfg bundleout.Config, w io.Writer) error
	// WarnLockfiles is the best-effort settle-time lockfile scan.
	WarnLockfiles func(w io.Writer, workDir string)
	// Nix runs the devShell probe.
	Nix toolchain.Nix
	// Clone is boxclone.Clone, which runs real git.
	Clone func(cfg boxclone.Config, stdout, stderr io.Writer) error
	// Chdir is os.Chdir; Setenv is os.Setenv.
	Chdir  func(dir string) error
	Setenv func(key, value string) error
	// Recover is branchrecovery.Recover, which runs real git in the work dir.
	Recover func(cfg branchrecovery.Config, openPR func() (bool, error), w io.Writer) (branchrecovery.Outcome, error)
	// PublishBranch is branchrecovery.Publish, the one decision for how a
	// rebased branch lands.
	PublishBranch func(cfg branchrecovery.Config, w io.Writer) error
	// RunCmd runs the prefetch hook and the backend CLI setups.
	RunCmd func(*exec.Cmd) error
	// LookPath resolves a binary on PATH, for the backend CLI setups.
	LookPath func(string) (string, error)
	// Git runs git in dir, for the read-only guards' decoy repo.
	Git func(dir string, args ...string) error
	// GitOutput runs git in dir and returns its stdout, for the read-only
	// guards' pushurl check.
	GitOutput func(dir string, args ...string) (string, error)
	// AbortRebase reverts in-tree bindings and aborts the unfinished rebase,
	// best-effort.
	AbortRebase func(workDir string, w io.Writer)
	Registry    registryDeps
	Guards      guardsDeps
	Getenv      func(string) string
	Stdout      io.Writer
	Stderr      io.Writer
}

// phaseError names the phase whose failure aborted the entrypoint under
// `set -e`; mainRun prints it as `box: <phase>: <err>` and exits 1, except a
// validator rejection, which prints bare on stdout.
type phaseError struct {
	phase string
	err   error
}

func (e *phaseError) Error() string { return e.phase + ": " + e.err.Error() }
func (e *phaseError) Unwrap() error { return e.err }

func phaseErr(phase string, err error) error { return &phaseError{phase: phase, err: err} }

// state is what the last Driver pass left for the gates that follow it.
type state struct {
	rc          int
	outcomeLine string
	streamLog   string
	textLog     string
	// viaBackstop marks a ready status manufactured by the synthetic backstop
	// rather than reported by the driver (issue #2448).
	viaBackstop bool
}

type boxRun struct {
	handoffFile string // the handoff Assemble wrote
	in          inputs
	env         promptassembly.Env
	d           deps
	st          state
	adviseOnly  bool
	needsBox    bool // the outbox is mounted host-side
	relay       bool // read-only Box handing off through the outbox
	kind        string
	carrier     string
	recovery    branchrecovery.Outcome // what the pre-work branch recovery left for conflictResolve
}

// run sequences the phases the package doc lists and returns the exit code the
// entrypoint would have exited with.
func run(in inputs, env promptassembly.Env, d deps) (int, error) {
	if err := checkEnvGuards(d.Getenv); err != nil {
		return 0, phaseErr("env-guards", err)
	}
	warnWritableStore(d.Getenv, d.Stdout)
	// A butler Box never checks this branch out (advise-only, ADR 0022) or
	// pushes it, so the value only has to be legal and stable across a rerun.
	env.Branch = forge.AgentBranchName(in.BranchPrefix, env.DispatchKey)
	r := &boxRun{in: in, env: env, d: d}
	r.kind = env.DispatchKind
	if r.kind == "" {
		r.kind = dispatchkind.Default.Name
	}
	desc, ok := dispatchkind.ByName(r.kind)
	if !ok {
		return 0, phaseErr("advise-only", fmt.Errorf("unrecognized DISPATCH_KIND=%s", r.kind))
	}
	r.adviseOnly = desc.AdviseOnly
	r.carrier = env.SignalCarrier
	if r.carrier == "" {
		r.carrier = "log"
	}
	// relay is the PR hand-off: a forge with pull requests
	// (OutboxRelayCapable), so the PR-intent nudge never fires for git, which
	// relays a bundle but has no PR (issues #2094, #2267, #6898). needsBox is
	// the wider bundle hand-off, git included.
	r.relay = env.OutboxRelayCapable
	r.needsBox = env.HostMediatedRemote || backend.RelaysBundle(r.forgeDescriptor())

	if err := r.exportStartEnv(); err != nil {
		return 0, err
	}
	if err := r.cloneTarget(); err != nil {
		return 0, err
	}

	// The guards come right after the clone, ahead of recovery, so no recovery
	// step (its outbox bundle) runs unguarded (issue #4446).
	if err := r.installReadonlyGuards(); err != nil {
		return 0, phaseErr("readonly-guards", err)
	}

	// Branch recovery comes before everything else that touches the tree: the
	// registry's in-tree rewrite must not dirty it ahead of the rebase.
	if err := r.recoverBranch(); err != nil {
		return 0, phaseErr("branch-recovery", err)
	}

	// The bindings come next: the toolchain decision's prefetch hook may
	// already run cargo or npm. The deferred revert covers every exit below;
	// the settle scan reverts early; sync.OnceFunc makes this call a no-op then.
	revert, err := r.bindRegistry()
	if err != nil {
		return 0, phaseErr("registry-proxy", err)
	}
	revertRegistry := sync.OnceFunc(func() { revert() })
	defer revertRegistry()

	// The toolchain decision comes next: the home layout and everything after
	// it run on the devShell choice it records (issue #4297). On a conflict the
	// rebase is still unfinished here, so the choice reflects the conflicted
	// tree: only the conflict pass runs on it, and the main run on a second
	// decision taken once the pass resolves the tree.
	r.decideToolchain()

	// HOME must be laid out before the conflict-resolve pass (issue #2706) and
	// before assembly, which rewrites opencode agent files in place in HOME
	// (issue #2843).
	if err := r.layOutHome(); err != nil {
		return 0, err
	}

	// The conflict pass starts the Driver too, so the merged config must be in
	// the environment before it, not only before the main run.
	// Passthrough.Driver is every pass's Driver: write.go copies it to h.Driver.
	if err := r.applyDriverEnvMerges(r.in.Assembly.Passthrough.Driver); err != nil {
		return 0, err
	}

	cr, err := r.conflictResolve()
	if err != nil {
		return 0, err
	}
	if !cr.Continue {
		return cr.ExitCode, nil
	}
	if r.recovery.Conflict {
		// A conflicted flake file fails the first probe; the resolved tree may
		// not, and the main run must not lose nix develop to the stale answer.
		r.decideToolchain()
	}

	handoff, err := d.Assemble(r.in.Assembly, env, d.Stdout)
	if err != nil {
		return 0, phaseErr("prompt-assembly", err)
	}
	r.handoffFile = handoff

	if err := r.firstRun(); err != nil {
		return 0, err
	}

	recoveries, err := r.outcomeNudge()
	if err != nil {
		return 0, err
	}
	if err := r.backstop(recoveries); err != nil {
		return 0, err
	}
	if err := r.prIntentNudge(); err != nil {
		return 0, err
	}
	if err := r.demoteAlreadyResolved(); err != nil {
		return 0, err
	}
	// Only a self-contained dispatch has no clone to scan; a crashed run can
	// still have committed a stale lockfile (issue #3199).
	if !env.SelfContained {
		// Revert first: an armed working tree names the Forwarder by design.
		// The scan also reads each lockfile's HEAD blob, so a committed stale
		// pin still shows.
		revertRegistry()
		d.WarnLockfiles(d.Stdout, r.in.WorkDir)
	}
	if err := r.bundleOut(); err != nil {
		return 0, err
	}
	r.say("==> entrypoint complete for %s", env.DispatchKey)
	return r.st.rc, nil
}

func (r *boxRun) say(format string, a ...any) {
	fmt.Fprintf(r.d.Stdout, format+"\n", a...)
}

func (r *boxRun) warn(phase string, err error) {
	if err != nil {
		fmt.Fprintf(r.d.Stderr, "box: %s: %v\n", phase, err)
	}
}

// outcomeNudge resumes the pinned session when a clean exit left no accepted
// SPINDRIFT_OUTCOME marker (issues #1607, #2044, #2511, #2978), up to the
// configured marker format-retry cap. Research pins no session and a non-zero
// exit is the launcher's retry path. It returns how many resumes ran.
func (r *boxRun) outcomeNudge() (int, error) {
	retries := r.in.Assembly.Passthrough.Caps.MarkerFormatRetries
	resumed := 0
	for resumed < retries {
		if r.st.rc != 0 || r.adviseOnly {
			break
		}
		cfg := markergate.NudgeConfig{
			Marker:        markergate.MarkerOutcome,
			Issue:         r.env.IssueNumber,
			Landing:       r.env.Branch,
			LogPath:       r.st.textLog,
			SignalCarrier: r.carrier,
			SignalStatus:  r.d.SignalStatus,
		}
		should, serr := markergate.ShouldNudgeOutcome(cfg)
		r.warn("marker-gate", serr)
		if !should {
			break
		}
		prompt, reason, perr := markergate.RenderOutcomeNudge(cfg)
		r.warn("marker-gate", perr)
		resumed++
		r.say("==> required marker missing or rejected — resuming the session with a nudge (attempt %d of %d)", resumed, retries)
		fmt.Fprint(r.d.Stdout, hostop.EncodeSpindriftOp(hostop.SpindriftOp{
			Op:      hostop.OpMarkerRetry,
			Marker:  string(markergate.MarkerOutcome),
			Attempt: resumed,
			Reason:  reason,
		}))
		if err := r.resume(prompt); err != nil {
			return resumed, err
		}
	}
	return resumed, nil
}

// backstop keeps a clean exit from going unreported. A non-zero exit
// propagates untouched: forcing zero would turn a retryable transient failure
// into a terminal blocked run (issue #593).
func (r *boxRun) backstop(recoveryAttempts int) error {
	if r.st.rc != 0 || r.st.outcomeLine != "" {
		return nil
	}
	r.say("==> driver produced no SPINDRIFT_OUTCOME line — emitting synthetic backstop")
	cfg, err := r.backstopConfig(recoveryAttempts)
	if err != nil {
		return phaseErr("outcome-backstop", err)
	}
	line, err := r.capture(func(w io.Writer) error { return r.d.Backstop(cfg, w) })
	if err != nil {
		return phaseErr("outcome-backstop", err)
	}
	r.say("%s", line)
	r.st.outcomeLine = line
	r.st.viaBackstop = true
	return nil
}

// prIntentNudge covers a read-only Box that reached status=ready without the
// SPINDRIFT_PR_INTENT marker, which leaves hostMediateDraftPR nothing to relay
// (issues #2045, #2036, #2511, #2978). An advise-only kind never opens a PR
// (issue #3906).
func (r *boxRun) prIntentNudge() error {
	for attempts := 1; attempts <= prIntentNudgeCap; attempts++ {
		if r.st.rc != 0 || r.adviseOnly || !r.relay {
			return nil
		}
		cfg := markergate.NudgeConfig{
			Marker:              markergate.MarkerPRIntent,
			Nonce:               r.env.RunNonce,
			OriginalOutcomeLine: r.st.outcomeLine,
			LogPath:             r.st.streamLog,
			SignalCarrier:       r.carrier,
			SignalStatus:        r.d.SignalStatus,
		}
		prompt, perr := markergate.RenderNudgePrompt(cfg)
		r.warn("marker-gate", perr)
		should, serr := markergate.ShouldNudgePRIntent(cfg)
		r.warn("marker-gate", serr)
		if !should {
			return nil
		}

		original := r.st.outcomeLine
		r.say("==> PR-intent marker missing — resuming the session once with a nudge")
		if err := r.resume(prompt); err != nil {
			return err
		}

		// Both logs were reassigned by the resume, so the scans below see the
		// resumed pass's own output.
		res, rerr := markergate.Resolve(markergate.ResolveConfig{
			Attempts:                 attempts,
			LogPath:                  r.st.streamLog,
			Nonce:                    r.env.RunNonce,
			ResumedOutcomeLine:       r.st.outcomeLine,
			ResumedDriverTextLogPath: r.st.textLog,
			OriginalOutcomeLine:      original,
			OutcomeViaBackstop:       r.st.viaBackstop,
			ResumeExitCode:           r.st.rc,
			SignalCarrier:            r.carrier,
			SignalStatus:             r.d.SignalStatus,
		})
		r.warn("marker-gate", rerr)

		// A crash in this best-effort nudge must not undo a terminal
		// backstop-declared ready run (issues #593, #2448).
		if res.ForceExitZero {
			r.say("==> PR-intent nudge resume failed (rc=%d) after a backstop-declared ready outcome — staying terminal (issue #593, #2448)", r.st.rc)
			r.st.rc = 0
		}
		if op := trimNewlines(res.OpLine); op != "" {
			r.say("%s", op)
		}
		// The line must stay emitted exactly once: reprint the original only
		// when the resume shadowed it with a near-miss, and leave a genuine
		// resumed verdict alone (issue #2448).
		if r.st.outcomeLine == "" {
			r.st.outcomeLine = original
			if restore := trimNewlines(res.OutcomeLine); restore != "" {
				r.say("==> resumed pass did not repeat the original SPINDRIFT_OUTCOME line — restoring it")
				r.say("%s", restore)
			}
		}
	}
	return nil
}

// demoteAlreadyResolved stops a commit-carrying branch behind a
// status=already-resolved claim from skipping review, CI and the merge gate
// while still closing the issue (issue #4016). Unguarded by the exit code: a
// crashed run's claim would close too.
func (r *boxRun) demoteAlreadyResolved() error {
	if r.adviseOnly || r.st.outcomeLine == "" {
		return nil
	}
	cfg, err := r.backstopConfig(0)
	if err != nil {
		return phaseErr("outcome-demotion", err)
	}
	line, err := r.capture(func(w io.Writer) error { return r.d.Demote(cfg, r.st.outcomeLine, w) })
	if err != nil {
		return phaseErr("outcome-demotion", err)
	}
	if line != "" {
		r.say("%s", line)
		r.st.outcomeLine = line
	}
	return nil
}

// bundleOut is the harness-owned code-out (ADR 0033, issues #1808, #2082). An
// advise-only kind never cuts the branch it would resolve.
func (r *boxRun) bundleOut() error {
	if r.adviseOnly || !r.needsBox {
		return nil
	}
	if r.in.WorkDir == "" || r.env.Branch == "" || r.in.OutboxDir == "" {
		return phaseErr("bundle-out", fmt.Errorf("work dir, BRANCH, and outbox dir are all required"))
	}
	err := r.d.BundleOut(bundleout.Config{
		Repo:             r.in.WorkDir,
		Base:             "origin/" + r.env.BaseBranch,
		Branch:           r.env.Branch,
		OutboxDir:        r.in.OutboxDir,
		Issue:            r.env.IssueNumber,
		PriorOutcomeLine: r.st.outcomeLine,
	}, r.d.Stdout)
	if err != nil {
		return phaseErr("bundle-out", err)
	}
	return nil
}

func (r *boxRun) backstopConfig(recoveryAttempts int) (outcomebackstop.Config, error) {
	if r.in.WorkDir == "" || r.env.Branch == "" {
		return outcomebackstop.Config{}, fmt.Errorf("work dir and BRANCH are required")
	}
	return outcomebackstop.Config{
		Repo:               r.in.WorkDir,
		Issue:              r.env.DispatchKey,
		Branch:             r.env.Branch,
		Base:               "origin/" + r.env.BaseBranch,
		Kind:               r.kind,
		HostMediatedRemote: r.env.HostMediatedRemote,
		RelayCapable:       r.forgeDescriptor().RelayCapable,
		RecoveryAttempts:   recoveryAttempts,
		RunStateFilePath:   r.in.RunStateFile,
	}, nil
}

// capture mirrors bash's `$(...)`: the verb's whole stdout with trailing
// newlines trimmed.
func (r *boxRun) capture(fn func(io.Writer) error) (string, error) {
	var buf bytes.Buffer
	err := fn(&buf)
	return trimNewlines(buf.String()), err
}

func trimNewlines(s string) string { return strings.TrimRight(s, "\n") }

// firstRun is the Box's first Driver run: the shared handoff as-is, the prompt
// assembly wrote, and the session mode the handoff names. Its exit code
// seeds the run's, so unlike a resume it replaces the zero value unconditionally.
func (r *boxRun) firstRun() error {
	h, err := promptassembly.LoadHandoffFile(r.handoffFile)
	if err != nil {
		return phaseErr("first-run handoff", err)
	}
	prompt, err := os.ReadFile(h.PromptFile)
	if err != nil {
		return phaseErr("first-run", err)
	}
	subject := "issue #" + r.env.IssueNumber
	switch r.env.DispatchKeying {
	case dispatchkind.ByChore.String():
		subject = "chore " + r.env.ChoreName
	}
	suffix := " on " + r.env.Branch
	if r.adviseOnly {
		suffix = ""
	}
	r.say(dispatchkind.AnnouncePrefix+"%s %s%s", r.env.DispatchAnnounceVerb, subject, suffix)
	rc, err := r.pass(r.handoffFile, h.Driver, string(prompt), h.SessionMode)
	r.st.rc = rc
	return err
}

// resume runs one corrective orchestrator pass against the pinned session.
func (r *boxRun) resume(prompt string) error {
	h, err := promptassembly.LoadHandoffFile(r.handoffFile)
	if err != nil {
		return phaseErr("resume handoff", err)
	}
	stripped, err := strippedHandoff(h)
	if err != nil {
		return phaseErr("resume handoff", err)
	}
	// `cmd || claude_rc=$?`: a zero exit leaves the earlier code in place.
	rc, err := r.pass(stripped, h.Driver, prompt, "resume")
	if rc != 0 {
		r.st.rc = rc
	}
	return err
}

// pass runs one orchestrator pass and refreshes the state the gates read: the
// stream log, the unwrapped text log, and the outcome line, which it prints
// when the pass reported one. A failed extraction after the pass still reports
// the orchestrator's exit code.
func (r *boxRun) pass(handoff, driverName, prompt, sessionMode string) (int, error) {
	d, err := r.in.Assembly.Drivers.New(driverName)
	if err != nil {
		return 0, phaseErr("driver", err)
	}

	// Prompt and session cross into the orchestrator as file paths. Both go
	// once the pass is done; the logs outlive it for the gates below.
	promptFile, err := writeTemp("box-prompt-", trimNewlines(prompt))
	if err != nil {
		return 0, phaseErr("driver", err)
	}
	defer os.Remove(promptFile)
	// A resume renders here, not before the first run: only then does the
	// session's transcript exist for it to resume.
	flags, err := d.SessionFlags(sessionMode, r.d.Getenv("REPO_SLUG"), r.env.IssueNumber, r.d.Getenv("HOME"))
	if err != nil {
		return 0, phaseErr("driver", err)
	}
	argv, err := r.in.Assembly.Drivers.SessionArgs(d.Name(), flags)
	if err != nil {
		return 0, phaseErr("driver", err)
	}
	sessionArgs, err := driverkit.EncodeSessionArgs(argv)
	if err != nil {
		return 0, phaseErr("driver", err)
	}
	sessionFile, err := writeTemp("box-session-", sessionArgs)
	if err != nil {
		return 0, phaseErr("driver", err)
	}
	defer os.Remove(sessionFile)

	// The PR-intent gate scans the stream log later.
	streamLog, err := writeTemp("box-stream-", "")
	if err != nil {
		return 0, phaseErr("driver", err)
	}

	// "initial" pins a fresh session under the issue's fixed id, so the last
	// run's cumulative figures for that id are void (issue #6706).
	if sessionMode == "initial" {
		if p := r.usageBaselineFile(); p != "" {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				r.warn("usage baselines", err)
			}
		}
	}

	rc := r.d.Orchestrate(r.orchestratorArgv(handoff, promptFile, sessionFile, streamLog))

	text, err := r.resultText(driverName, streamLog)
	if err != nil {
		return rc, phaseErr("driver extract", err)
	}
	stripped := outcome.StripResultText(text)
	textLog, err := writeTemp("box-text-", stripped)
	if err != nil {
		return rc, phaseErr("driver extract", err)
	}

	r.st.outcomeLine = outcome.ExtractOutcomeLine(stripped)
	r.st.streamLog = streamLog
	r.st.textLog = textLog
	if r.st.outcomeLine != "" {
		r.say("%s", r.st.outcomeLine)
	}
	return rc, nil
}

func writeTemp(pattern, content string) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// strippedHandoff writes a throwaway copy of the shared handoff with
// ReviewPromptFile cleared, so the resume stays a narrow single pass instead of
// re-entering the full review loop (issues #2065, #2975). Left on disk: this
// Box exits after one run.
func strippedHandoff(h promptassembly.Handoff) (string, error) {
	h.ReviewPromptFile = ""

	f, err := os.CreateTemp("", "box-handoff-")
	if err != nil {
		return "", err
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(h); err != nil {
		f.Close()
		return "", err
	}
	return f.Name(), f.Close()
}

// decideToolchain prints the toolchain hint, probes the Target for a devShell
// and warms dependencies with the prefetch hook, then records whether the
// Driver runs inside nix develop on the assembly inputs. A self-contained
// dispatch has no clone, so all three are skipped. A prefetch failure is a
// warning: the Driver still runs on whatever the hook warmed. Running it again
// is safe: it resets the recorded choice, then re-probes and re-prefetches.
func (r *boxRun) decideToolchain() {
	p := &r.in.Assembly.Passthrough
	p.Devshell, p.DevshellName = false, "default"
	if r.env.SelfContained {
		return
	}
	d, workDir, prefetch := r.d, r.in.WorkDir, r.d.Getenv("PREFETCH")
	dec := toolchain.Decide(context.Background(), d.Stdout, workDir, ecosystem.Registered(),
		d.Getenv("DEV_SHELL_NAME"), d.Getenv("DEV_SHELL_PROBE_TIMEOUT"), prefetch, d.Nix)
	if line := dec.Line(); line != "" {
		r.say("%s", line)
	}
	if cmd := dec.PrefetchCmd(prefetch, workDir, d.Getenv("PATH")); cmd != nil {
		cmd.Stdout, cmd.Stderr = d.Stdout, d.Stderr
		if err := d.RunCmd(cmd); err != nil {
			r.say("%s", toolchain.PrefetchWarning(err))
		}
	}
	// The name rides the handoff only for a devShell run.
	if dec.Devshell() {
		p.Devshell, p.DevshellName = true, dec.Name
	}
}

// layOutHome populates the Driver skills dir and HOME's agent files.
func (r *boxRun) layOutHome() error {
	in := r.in
	// An empty HOME would join the staged tree onto box's working directory,
	// the cloned repo.
	home := r.d.Getenv("HOME")
	if home == "" {
		return phaseErr("home-layout", errors.New("HOME is unset"))
	}
	if err := homelayout.PopulateSkills(in.Assembly.SkillsDir, in.HarnessSkillsDir, in.OperatorSkillsDir); err != nil {
		return phaseErr("home-layout", err)
	}
	if err := homelayout.PopulateHome(home, in.HarnessHomeAgentDir, in.DriverSessionCacheDir); err != nil {
		return phaseErr("home-layout", err)
	}
	if err := homelayout.WriteEnvFiles(home, in.DriverEnvFiles, r.d.Getenv); err != nil {
		return phaseErr("home-layout", err)
	}
	return nil
}

// orchestratorArgv is the one place an orchestrator pass's argv is built, so
// every pass (main, nudge, conflict-resolve) forwards the same shared flags,
// including the run-state path (issue #4468).
func (r *boxRun) orchestratorArgv(handoff, prompt, session, streamLog string) []string {
	argv := []string{
		"--handoff-file", handoff,
		"--prompt-file", prompt,
		"--session-file", session,
		"--log-path", streamLog,
		"--state-file", r.in.RunStateFile,
	}
	if p := r.usageBaselineFile(); p != "" {
		argv = append(argv, "--usage-baseline-file", p)
	}
	if r.needsBox {
		argv = append(argv, "--manifest-path", r.in.OutboxDir+"/"+passmanifest.FileName)
	}
	return argv
}

// usageBaselineFileName is the basename of the file below.
const usageBaselineFileName = ".spindrift-usage-baselines.json"

// usageBaselineFile is where the orchestrator keeps each session's last
// cumulative result (issue #6706). It lives beside the Driver's transcripts
// because those carry the cumulative figures it rebases against, and share
// their lifetime across Boxes. Empty when the Driver has no session cache.
func (r *boxRun) usageBaselineFile() string {
	if r.in.DriverSessionCacheDir == "" {
		return ""
	}
	return filepath.Join(r.in.DriverSessionCacheDir, usageBaselineFileName)
}
