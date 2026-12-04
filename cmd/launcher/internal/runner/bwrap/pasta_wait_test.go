package bwrap

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/runner"
)

func TestParseProcStatus(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		depth      int
		zombie     bool
	}{
		{"main child", "Name:\tbwrap\nState:\tS (sleeping)\nNSpid:\t4242\t1\n", 2, false},
		{"helper clone", "Name:\tpasta\nState:\tR (running)\nNSpid:\t4243\n", 1, false},
		{"zombie", "Name:\tbwrap\nState:\tZ (zombie)\nNSpid:\t4242\t1\n", 2, true},
		{"no NSpid", "State:\tS (sleeping)\n", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			depth, zombie := parseProcStatus(tc.text)
			if depth != tc.depth || zombie != tc.zombie {
				t.Errorf("parseProcStatus = (%d, %v), want (%d, %v)", depth, zombie, tc.depth, tc.zombie)
			}
		})
	}
}

func TestClassifyMainChild(t *testing.T) {
	const pasta = "State:\tS (sleeping)\nNSpid:\t100\n"
	for _, tc := range []struct {
		name, pasta, child     string
		wantMain, wantReadable bool
	}{
		{"main child", pasta, "State:\tS (sleeping)\nNSpid:\t101\t1\n", true, true},
		{"helper clone", pasta, "State:\tR (running)\nNSpid:\t102\n", false, true},
		{"zombie main child", pasta, "State:\tZ (zombie)\nNSpid:\t101\t1\n", false, true},
		// A kernel before 4.1 has no NSpid line: the depth comparison is
		// meaningless, so the host must never be taken for "no main child".
		{"pasta without NSpid", "State:\tS (sleeping)\n", "State:\tS (sleeping)\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main, readable := classifyMainChild(tc.pasta, tc.child)
			if main != tc.wantMain || readable != tc.wantReadable {
				t.Errorf("classifyMainChild = (%v, %v), want (%v, %v)", main, readable, tc.wantMain, tc.wantReadable)
			}
		})
	}
}

// requireProcChildren skips tests that need the watcher to read a process's
// children from /proc, which darwin and kernels without CONFIG_PROC_CHILDREN
// lack.
func requireProcChildren(t *testing.T) {
	t.Helper()
	pid := os.Getpid()
	if _, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid)); err != nil {
		t.Skipf("needs /proc/<pid>/task/<pid>/children: %v", err)
	}
}

// stubPasta writes a "pasta" that runs childCmd as its main child, waits for
// it, then runs tail. The stub has no PID namespaces, so the test treats any
// live child as the main child.
func stubPasta(t *testing.T, childCmd, tail string) {
	t.Helper()
	script := filepath.Join(t.TempDir(), "pasta")
	body := "#!/bin/sh\n" + childCmd + " &\nwait $!\nst=$?\n" + tail + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	origExec, origMain := execCommand, isPastaMainChild
	origPoll, origGrace, origStart := pastaChildPollInterval, pastaExitGrace, pastaStartGrace
	t.Cleanup(func() {
		execCommand, isPastaMainChild = origExec, origMain
		pastaChildPollInterval, pastaExitGrace, pastaStartGrace = origPoll, origGrace, origStart
	})
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(script, args...) }
	isPastaMainChild = func(_, childPID int) (bool, bool) {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(childPID) + "/status")
		if err != nil {
			return false, true
		}
		_, zombie := parseProcStatus(string(data))
		return !zombie, true
	}
	pastaChildPollInterval = 50 * time.Millisecond
	pastaExitGrace = 500 * time.Millisecond
	pastaStartGrace = time.Second
}

func newPastaStubAdapter() *bwrapAdapter {
	return &bwrapAdapter{network: testNet(""), agentFiles: "/fake/agent", agentEnv: "/fake/env", bakedPrefetch: "echo ok"}
}

// Issue #7884: passt's SIGCHLD race can reap pasta's main child and discard
// its status, leaving pasta alive forever. Run must release the Box once the
// command has exited, without reporting the SIGKILL it sent pasta.
func TestBwrapRun_PastaThatLostItsChildIsReleasedAfterGrace(t *testing.T) {
	requireProcChildren(t)
	runLostChild(t, "lost-child", "sleep 1")
}

// The command is gone before the first poll, so the watcher never sees it.
func TestBwrapRun_PastaThatLostAFastChildIsReleased(t *testing.T) {
	requireProcChildren(t)
	runLostChild(t, "lost-fast-child", "true")
}

// runLostChild runs a Box whose stub pasta never exits after childCmd does.
func runLostChild(t *testing.T, name, childCmd string) {
	t.Helper()
	stubPasta(t, childCmd, "exec sleep 600")
	a := newPastaStubAdapter()
	box := runner.Box{Name: name, Env: map[string]string{}}

	done := make(chan error, 1)
	go func() { done <- a.Run(box) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(stubTestBound):
		t.Fatalf("Run still waiting on pasta %s after the Box's command exited", stubTestBound)
	}

	if err == nil {
		t.Fatal("Run = nil, want an error that pasta lost the exit status")
	}
	var re *runner.RunError
	if errors.As(err, &re) || runner.KilledBySignal(err) {
		t.Errorf("Run = %v, want a plain error, not pasta's SIGKILL as a RunError", err)
	}
	if a.alreadyRunning(box.Name) {
		t.Error("Box still tracked as running after Run returned")
	}
}

// One poll that misses a live Box command must not get pasta killed: a healthy
// Box can run for hours. Only a continuous absence of pastaExitGrace fires.
func TestBwrapRun_PastaWithOneMissedPollIsNotKilled(t *testing.T) {
	requireProcChildren(t)
	stubPasta(t, "sleep 1.5", "exit $st")
	real := isPastaMainChild
	var polls atomic.Int32
	isPastaMainChild = func(pastaPID, childPID int) (bool, bool) {
		if n := polls.Add(1); n == 3 || n == 4 {
			return false, true
		}
		return real(pastaPID, childPID)
	}

	if err := newPastaStubAdapter().Run(runner.Box{Name: "missed-poll", Env: map[string]string{}}); err != nil {
		t.Fatalf("Run = %v, want nil: a healthy Box must survive a spurious missed poll", err)
	}
}

// A pasta that exits on its own carries the Box's exit status, which the
// watcher must leave alone.
func TestBwrapRun_PastaThatExitsKeepsTheBoxStatus(t *testing.T) {
	stubPasta(t, "sh -c 'sleep 0.3; exit 3'", "exit $st")
	a := newPastaStubAdapter()

	err := a.Run(runner.Box{Name: "exits", Env: map[string]string{}})

	var re *runner.RunError
	if !errors.As(err, &re) || re.ExitCode != 3 {
		t.Fatalf("Run = %v, want a RunError with exit code 3", err)
	}
}
