package main

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/golden"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// demandStage is one staged queue: the tracker and forge the work kind reads,
// and the pwd holding recover's locks and bundles.
type demandStage struct {
	c       config
	tracker forge.IssueTracker
	cf      forge.CodeForge
	dir     string
}

// demandRouteLabel is the Issue route the route-blocker queues are staged under.
const demandRouteLabel = "team-a"

// stageDemandQueue builds a fresh fake of the named queue, so a dispatch run
// that mutates labels never leaks into the demand run.
func stageDemandQueue(t *testing.T, name string) demandStage {
	t.Helper()
	if name == "recover" {
		x := newQueueRecoverFixture(t)
		x.addLabeled("1")
		x.addFailed(t, "2", "ready")
		return demandStage{c: x.c, tracker: x.tracker, cf: x.cf, dir: x.dir}
	}
	c := reconcileConfig()
	fc := forge.NewFake(dispatchLabels(c))
	ready := func(n string, extra ...string) forge.Issue {
		return forge.Issue{Number: n, Labels: append([]string{c.Label}, extra...)}
	}
	blocked := func(blocker forge.Issue) {
		fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: demandRouteLabel}}
		fc.SetIssue(ready("1", demandRouteLabel))
		fc.NativeDeps = map[string][]string{"1": {"2"}}
		if blocker.Number != "" {
			fc.SetIssue(blocker)
		}
	}
	switch name {
	case "ready":
		fc.SetIssue(ready("1"))
	case "blocked-on-route":
		blocked(forge.Issue{Number: "2", Labels: []string{demandRouteLabel}})
	case "blocked-off-route":
		blocked(forge.Issue{Number: "2"})
	case "blocked-cross-repo":
		blocked(forge.Issue{})
		fc.NativeDeps = map[string][]string{"1": {"acme/x#4"}}
		fc.Foreign = map[string]forge.Issue{"acme/x#4": {Number: "4", State: forge.IssueOpen}}
	case "unreadable-blocker":
		blocked(forge.Issue{}) // #2 is never staged, so reading it fails
	case "other-family-held":
		fc.SetIssue(ready("1", forge.ResearchDispatchLabels().InProgress))
	}
	return demandStage{c: c, tracker: fc, cf: fc, dir: tempLogDir(t)}
}

func (s demandStage) workContext() readContext {
	return readContext{config: applyDispatchKind(s.c, dispatchkind.Work), issueTracker: s.tracker, codeForge: s.cf, capabilities: capsFor(s.tracker, s.cf)}
}

// oneIssueConfig is s's config under the daemon child's argv, the flags that
// make a dispatch run take exactly one issue.
func oneIssueConfig(t *testing.T, s demandStage) config {
	t.Helper()
	cmd, err := daemon.ChildCommand(daemon.ChildSpec{
		RepoPath: "/repo", AppAttr: ".#", Revision: strings.Repeat("a", 40), Kind: daemon.KindOf(dispatchkind.Work),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, schemaArgs, err := parseFlags(cmd.Argv[slices.Index(cmd.Argv, "--")+1:])
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := inputdoc.Resolve(schemaArgs, &inputdoc.Document{Settings: map[string]string{"CONTINUOUS_DISPATCH": "1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := applyDispatchKind(s.c, dispatchkind.Work)
	c.MaxJobs, c.MaxParallel, c.ContinuousDispatch = resolved.Knobs.MaxJobs, resolved.Knobs.MaxParallel, resolved.Knobs.ContinuousDispatch
	return c
}

// The record's work count is whether a one-issue dispatch run takes an issue,
// for each queue shape, and a blocked queue's readiness reasons stay off stdout.
func TestDemandReport_GoldenQueuesAgreeWithDispatch(t *testing.T) {
	for _, name := range []string{"ready", "blocked-on-route", "blocked-off-route", "blocked-cross-repo", "unreadable-blocker", "other-family-held", "recover"} {
		t.Run(name, func(t *testing.T) {
			// Absolute: the recover stage chdirs into its temp dir.
			goldenPath, err := filepath.Abs(filepath.Join("testdata", "golden", "demand-"+name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			s := stageDemandQueue(t, name)
			research := demandFakeContext(forge.NewFake(forge.ResearchDispatchLabels()), dispatchkind.Research)
			var stdout, stderr bytes.Buffer
			// In production the record goes to os.Stdout, so a readiness path
			// that prints there would corrupt it without touching the buffer.
			var code int
			if leaked := captureStdout(t, func() { code = demandReport(s.workContext(), research, s.dir, noSandboxFailure, &stdout, &stderr) }); leaked != "" {
				t.Errorf("demandReport wrote to os.Stdout: %q", leaked)
			}
			if code != 0 {
				t.Fatalf("code = %d; stderr = %q", code, stderr.String())
			}
			rec := decodeOneRecord(t, stdout.String())
			if err := golden.CompareOrUpdateJSON(goldenPath, stdout.Bytes(), golden.Update()); err != nil {
				t.Error(err)
			}

			s = stageDemandQueue(t, name)
			fr := runner.NewFake()
			lc := &launchContext{
				config: oneIssueConfig(t, s), pwd: s.dir, issueTracker: s.tracker, codeForge: s.cf,
				factory: testFactory(t, s.dir, fr), merge: settle.NewFake(), terminated: terminate.NewRegistry(),
			}
			runErr := run(lc, io.Discard, io.Discard)
			if taken := len(fr.RunCalls) > 0; taken != (rec.Kinds.Work.Ready > 0) {
				t.Errorf("dispatch took an issue = %t (run err %v), but demand work = %d", taken, runErr, rec.Kinds.Work.Ready)
			}
		})
	}
}
