package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/reconcile"
	"spindrift.dev/launcher/internal/settle"
)

// recordLateMerges upgrades Records whose PR was left open at settle and has
// merged since, printing a line only when it upgraded any. A nil pr (a
// PR-less code forge: git, local) has no PR state to read, so it does
// nothing. Per-Record warnings go to stderr, like the settle gate's.
func recordLateMerges(caps forge.Capabilities, drivers *driver.Set, pwd string, w io.Writer) error {
	if caps.PRForge == nil {
		return nil
	}
	merged, err := settle.LateMerges(pwd, drivers, caps.PRForge, caps.MergeCommitReader, time.Now(), os.Stderr)
	if len(merged) > 0 {
		fmt.Fprintf(w, "reconcile: recorded %d late merge(s): %s\n", len(merged), strings.Join(merged, ", "))
	}
	return err
}

// runReconcile is the standalone `spindrift reconcile` verb. It records late
// merges whatever the tracker, since `spindrift stats` counts a PR merged
// after settle as a landing no other way; a stats-store failure is joined
// into the result but never skips the issue bookkeeping.
func runReconcile(c config, it forge.IssueTracker, cf forge.CodeForge, lp reconcile.LivenessProbe, caps forge.Capabilities, pwd string, w io.Writer) error {
	lateErr := recordLateMerges(caps, c.connectors.Drivers(), pwd, w)
	return errors.Join(reconcileIssues(c, it, cf, lp, caps, pwd, w), lateErr)
}

// reconcileIssues runs surfaceAfterDispatch on a clean sweep: closing a
// ticket's last seam is the moment that can newly complete it (ADR 0033).
// Only an in-box-unreachable tracker reconciles issues (ADR 0029).
func reconcileIssues(c config, it forge.IssueTracker, cf forge.CodeForge, lp reconcile.LivenessProbe, caps forge.Capabilities, pwd string, w io.Writer) error {
	if !caps.TrackerDescriptor.InBoxUnreachableTracker {
		fmt.Fprintf(w, "reconcile: issue bookkeeping is an in-box-unreachable-tracker concern (ISSUE_TRACKER=%q) — no issues to close.\n", c.IssueTracker)
		return nil
	}
	lw := localloop.Wire(localloopConfig(c), it)
	res, err := reconcile.Run(it, cf, lp, caps, lw.SeedScopeOf, c.BranchPrefix)
	if err != nil {
		if len(res.Closed) > 0 {
			fmt.Fprintf(w, "reconcile: closed %d issue(s) before error: %s\n", len(res.Closed), strings.Join(res.Closed, ", "))
		}
		if len(res.Abandoned) > 0 {
			fmt.Fprintf(w, "reconcile: flagged %d issue(s) abandoned before error: %s\n", len(res.Abandoned), strings.Join(res.Abandoned, ", "))
		}
		if len(res.Reset) > 0 {
			fmt.Fprintf(w, "reconcile: reset %d issue(s) despite errors: %s\n", len(res.Reset), strings.Join(res.Reset, ", "))
		}
		return err
	}
	if len(res.Closed) == 0 && len(res.Abandoned) == 0 {
		fmt.Fprintln(w, "reconcile: no issues closed.")
	} else {
		if len(res.Closed) > 0 {
			fmt.Fprintf(w, "reconcile: closed %d issue(s): %s\n", len(res.Closed), strings.Join(res.Closed, ", "))
		}
		if len(res.Abandoned) > 0 {
			fmt.Fprintf(w, "reconcile: flagged %d issue(s) abandoned: %s\n", len(res.Abandoned), strings.Join(res.Abandoned, ", "))
		}
	}
	if len(res.Reset) == 0 {
		fmt.Fprintln(w, "reconcile: no issues reset.")
	} else {
		fmt.Fprintf(w, "reconcile: reset %d issue(s): %s\n", len(res.Reset), strings.Join(res.Reset, ", "))
	}
	return surfaceAfterDispatch(c, lw, caps, pwd, w, res.Stuck)
}

// sweepLateMergesThrottled is the one throttled late-merge sweep, shared by
// reconcileAfterDispatch and cmdLateMergeSweep: it claims the sweep for this
// settle.LateMergeSweepInterval across processes sharing pwd and records
// late merges only when the claim is won.
func sweepLateMergesThrottled(caps forge.Capabilities, drivers *driver.Set, pwd string, w io.Writer) error {
	if caps.PRForge == nil {
		return nil
	}
	ok, err := settle.ClaimLateMergeSweep(pwd, time.Now())
	if ok {
		err = recordLateMerges(caps, drivers, pwd, w)
	}
	return err
}

// skipLateMergeSweepEnv is the operator-set switch that makes a dispatch run
// skip its end-of-run late-merge sweep. It is not a schema knob: the inputdoc
// resolver rejects any non-secret schema row's env name set in the environment.
const skipLateMergeSweepEnv = "SPINDRIFT_SKIP_LATE_MERGE_SWEEP"

// reconcileAfterDispatch runs the sweep at the end of a dispatch run (ADR
// 0029). Late-merge recording is throttled and best-effort: a failure only
// warns. A daemon pool child and a SPINDRIFT_SKIP_LATE_MERGE_SWEEP=1 run skip
// it but still run the local-tracker issue bookkeeping.
func reconcileAfterDispatch(c config, it forge.IssueTracker, cf forge.CodeForge, lp reconcile.LivenessProbe, caps forge.Capabilities, pwd string, w io.Writer) error {
	if !daemon.InPoolChild() && os.Getenv(skipLateMergeSweepEnv) != "1" {
		if err := sweepLateMergesThrottled(caps, c.connectors.Drivers(), pwd, w); err != nil {
			fmt.Fprintf(w, "    ?? late merges: %v\n", err)
		}
	}
	if caps.TrackerDescriptor.InBoxUnreachableTracker {
		return reconcileIssues(c, it, cf, lp, caps, pwd, w)
	}
	return nil
}

// surfaceAfterDispatch surfaces a completed broad ticket's Integration branch
// into pwd once all its seam issues are closed (ADR 0033). stuck spares
// Surface the ancestry check, and the caller's lw spares a second Wired
// resolving the same parents.
func surfaceAfterDispatch(c config, lw *localloop.Wired, caps forge.Capabilities, pwd string, w io.Writer, stuck map[string]string) error {
	if !caps.ForgeDescriptor.HostMediatedRemote {
		return nil
	}
	return lw.Surface(pwd, w, stuck, caps)
}

// cmdReconcile is the `reconcile` subcommand, the late-merge and local-tracker
// bookkeeping sweep (ADR 0029). It needs no EnsureReady gate, dispatch
// factory, or settle wiring, so it builds its seams through newReadContext
// rather than bootstrap (issue #2941).
func cmdReconcile(connectors *connectorruntime.Runtime, stdout, stderr io.Writer) int {
	return withRepoReadContext(connectors, stderr, func(rc readContext, pwd string) error {
		lp, err := rc.reconcileLivenessProbe(pwd)
		if err != nil {
			return err
		}
		return runReconcile(rc.config, rc.issueTracker, rc.codeForge, lp, rc.capabilities, pwd, stdout)
	})
}

// withRepoReadContext runs a read-only command body against the read context
// and the working directory, owning the setup and the 0/1 exit mapping the
// reconcile commands share.
func withRepoReadContext(connectors *connectorruntime.Runtime, stderr io.Writer, run func(rc readContext, pwd string) error) int {
	// These commands never dispatch, so they carry no dispatch kind (issue #2944).
	rc, err := newReadContext(connectors, nil, false)
	if err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return 1
	}

	pwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return 1
	}
	if err := run(rc, pwd); err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return 1
	}
	return 0
}

// cmdLateMergeSweep backs the public `late-merges` verb and the hidden
// daemon.LateMergeSweepVerb the daemon execs, since pool children skip the
// sweep. It shares reconcileAfterDispatch's throttle, so a stray extra
// invocation is cheap.
func cmdLateMergeSweep(connectors *connectorruntime.Runtime, stdout, stderr io.Writer) int {
	return withRepoReadContext(connectors, stderr, func(rc readContext, pwd string) error {
		return sweepLateMergesThrottled(rc.capabilities, connectors.Drivers(), pwd, stdout)
	})
}
