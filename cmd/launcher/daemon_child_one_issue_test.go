package main

import (
	"io"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// A Launcher input that enables continuous dispatch must not let a daemon
// child drain the queue: the continuous path ignores --max-jobs, so the child
// argv itself has to switch it off.
func TestDaemonChild_ContinuousInput_TakesExactlyOneIssue(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind *dispatchkind.Descriptor
	}{
		{"dispatch", dispatchkind.Work},
		{"research", dispatchkind.Research},
	} {
		t.Run(tc.name, func(t *testing.T) {
			takesExactlyOneIssue(t, tc.kind)
		})
	}
}

func takesExactlyOneIssue(t *testing.T, kind *dispatchkind.Descriptor) {
	labels := forge.FamilyLabels(kind.Labels, testDispatchLabels)
	cmd, err := daemon.ChildCommand(daemon.ChildSpec{
		RepoPath: "/repo", AppAttr: ".#", Revision: strings.Repeat("a", 40), Kind: daemon.KindOf(kind),
	})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(cmd.Argv, "--")
	if i < 0 {
		t.Fatalf("argv %v has no -- separator", cmd.Argv)
	}
	launcherArgv := cmd.Argv[i+1:]
	// The contract argv is Published (ADR 0084); ChildCommand must match it.
	contractArgv := []string{string(daemon.KindOf(kind)), "--max-jobs", "1", "--max-parallel", "1", "--continuous-dispatch=0"}
	if !slices.Equal(launcherArgv, contractArgv) {
		t.Fatalf("ChildCommand launcher argv = %v, want the Published contract argv %v", launcherArgv, contractArgv)
	}
	_, schemaArgs, err := parseFlags(contractArgv)
	if err != nil {
		t.Fatalf("parseFlags(%v): %v", contractArgv, err)
	}
	doc := &inputdoc.Document{Settings: map[string]string{"CONTINUOUS_DISPATCH": "1"}}
	resolved, err := inputdoc.Resolve(schemaArgs, doc, nil)
	if err != nil {
		t.Fatalf("Resolve(%v): %v", schemaArgs, err)
	}

	c := baseConfig()
	c.Knobs = resolved.Knobs
	c.dispatchKind = kind
	c.Label = labels.Dispatchable
	dir := tempLogDir(t)
	fc := forge.NewFake(labels)
	for _, n := range []string{"1", "2", "3"} {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{c.Label}})
	}
	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactoryOfKind(t, dir, fr, kind),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if err := run(lc, io.Discard, io.Discard); err != nil {
		t.Fatalf("run(lc): %v", err)
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls = %v, want exactly one issue taken", fr.RunCalls)
	}
}
