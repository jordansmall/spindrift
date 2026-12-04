package bwrap

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// pastaChildPollInterval is how often waitPasta looks for pasta's main child.
var pastaChildPollInterval = time.Second

// pastaExitGrace is how long pasta's main child must stay continuously absent
// from its children, as polls see it, before waitPasta concludes pasta lost the
// child's exit status and kills it. docs/reference.md quotes the value.
var pastaExitGrace = 5 * time.Second

// pastaStartGrace bounds how long pasta may run without waitPasta ever seeing
// its main child: a Box command that exits before the first poll leaves no
// trace in /proc. docs/reference.md quotes the value.
var pastaStartGrace = 60 * time.Second

// isPastaMainChild reports whether childPID, a child of pasta, is the wrapped
// command rather than one of pasta's helpers; readable is false when the host
// cannot tell. Seam for tests, whose stub pasta has no PID namespaces.
var isPastaMainChild = procIsPastaMainChild

// procIsPastaMainChild reads both /proc/<pid>/status files for classifyMainChild.
// A child that vanished between listing and reading is simply not the main
// child.
func procIsPastaMainChild(pastaPID, childPID int) (main, readable bool) {
	pasta, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pastaPID))
	if err != nil {
		return false, false
	}
	child, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", childPID))
	if err != nil {
		return false, true
	}
	return classifyMainChild(string(pasta), string(child))
}

// classifyMainChild tells the Box apart by PID-namespace depth: pasta clones
// its main child with CLONE_NEWPID, so it sits one level deeper than pasta,
// while the once-a-second NS_CALL helper clones stay in pasta's own namespace.
// A zombie counts as gone: the Box has exited and pasta has yet to reap it. A
// pasta status with no NSpid line (kernel before 4.1) is unreadable, not proof
// that no child is the Box.
func classifyMainChild(pastaStatus, childStatus string) (main, readable bool) {
	pastaDepth, _ := parseProcStatus(pastaStatus)
	if pastaDepth == 0 {
		return false, false
	}
	childDepth, zombie := parseProcStatus(childStatus)
	return childDepth > pastaDepth && !zombie, true
}

// parseProcStatus extracts the PID-namespace depth (the entry count of the
// NSpid line) and whether the process is a zombie from /proc/<pid>/status.
func parseProcStatus(text string) (nsDepth int, zombie bool) {
	for _, line := range strings.Split(text, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch key {
		case "NSpid":
			nsDepth = len(strings.Fields(val))
		case "State":
			zombie = strings.HasPrefix(strings.TrimSpace(val), "Z")
		}
	}
	return nsDepth, zombie
}

// watchPastaMainChild closes gone once pasta's main child has been continuously
// absent (or a zombie) for pastaExitGrace after it was seen, or for
// pastaStartGrace if it never was. Any poll that finds it, or cannot tell,
// restarts the clock, so one spurious miss cannot kill a healthy Box. A host
// that cannot list pasta's children (no CONFIG_PROC_CHILDREN, no NSpid, a
// non-Linux host) never fires: the worst case is an unbounded wait, never a
// killed Box. Scanning pasta's own children also makes PID reuse harmless.
func watchPastaMainChild(pastaPID int, stop <-chan struct{}, gone chan<- struct{}) {
	ticker := time.NewTicker(pastaChildPollInterval)
	defer ticker.Stop()
	absentSince := time.Now()
	grace := pastaStartGrace
	for {
		select {
		case <-stop:
			return
		case now := <-ticker.C:
			found, readable := pastaHasMainChild(pastaPID)
			switch {
			case !readable:
				// Never fire on a host that cannot tell.
				absentSince = now
			case found:
				absentSince, grace = now, pastaExitGrace
			case now.Sub(absentSince) >= grace:
				close(gone)
				return
			}
		}
	}
}

// pastaHasMainChild reports whether pasta has a main child; readable is false
// when pasta's children cannot be listed or told apart.
func pastaHasMainChild(pastaPID int) (found, readable bool) {
	// pasta is single-threaded, so its main thread's list is all its children.
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pastaPID, pastaPID))
	if err != nil {
		return false, false
	}
	readable = true
	for _, f := range strings.Fields(string(data)) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		main, ok := isPastaMainChild(pastaPID, pid)
		if main {
			return true, true
		}
		readable = readable && ok
	}
	return false, readable
}

// waitPasta waits on cmd, pasta on the pasta chain, but kills it once its main
// child has been gone for pastaExitGrace and pasta has not exited. passt's
// pasta_child_handler can reap that child with a blind waitid and drop its
// status, after which pasta never exits (issue #7884). A wall-clock bound would
// be wrong, as Boxes run for hours.
func waitPasta(cmd *exec.Cmd, boxName string) error {
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	stop := make(chan struct{})
	defer close(stop)
	gone := make(chan struct{})
	go watchPastaMainChild(cmd.Process.Pid, stop, gone)

	select {
	case err := <-waited:
		return err
	case <-gone:
	}
	fmt.Printf("==> bwrap runner: warning: pasta outlived box %q's command by %s, likely the passt SIGCHLD race (issue #7884); killing pasta. Run a patched or newer passt\n", boxName, pastaExitGrace)
	_ = cmd.Process.Kill()
	<-waited
	// Not a RunError: runner.KilledBySignal would read pasta's SIGKILL as the
	// finished Box having been killed from outside.
	return fmt.Errorf("box %q exited but pasta lost its exit status and was killed (issue #7884)", boxName)
}
