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
	cmd, err := daemon.ChildCommand(daemon.ChildSpec{
		RepoPath: "/repo", AppAttr: ".#", Revision: strings.Repeat("a", 40), Kind: daemon.KindOf(dispatchkind.Work),
	})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(cmd.Argv, "--")
	if i < 0 {
		t.Fatalf("argv %v has no -- separator", cmd.Argv)
	}
	launcherArgv := cmd.Argv[i+1:]
	_, schemaArgs, err := parseFlags(launcherArgv)
	if err != nil {
		t.Fatalf("parseFlags(%v): %v", launcherArgv, err)
	}
	doc := &inputdoc.Document{Settings: map[string]string{"CONTINUOUS_DISPATCH": "1"}}
	resolved, err := inputdoc.Resolve(schemaArgs, doc, nil)
	if err != nil {
		t.Fatalf("Resolve(%v): %v", schemaArgs, err)
	}

	c := baseConfig()
	c.Knobs = resolved.Knobs
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake(testDispatchLabels)
	for _, n := range []string{"1", "2", "3"} {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{c.Label}})
	}
	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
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
