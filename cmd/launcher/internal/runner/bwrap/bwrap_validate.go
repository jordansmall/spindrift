package bwrap

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"spindrift.dev/launcher/internal/runner"
)

// hostNetOptOut is the shared tail of every refusal that offers
// --network-mode host as the way out of the pasta requirement. The
// NETWORK_MODE env var is refused by the launcher, so never name it here.
const hostNetOptOut = "pass --network-mode host (or set infra.network.mode = \"host\") to explicitly opt into the shared-network-namespace behaviour"

// pastaProbeTimeout bounds a whole pasta-wrapped probe. A healthy probe takes
// well under a second; the margin only absorbs a starved CI runner. A var so a
// test can shrink it. docs/reference.md quotes the value.
var pastaProbeTimeout = 60 * time.Second

// pastaProbeWaitDelay is how long runPastaProbe waits, after killing the
// process group, for a descendant that escaped it to release the output pipe.
const pastaProbeWaitDelay = 5 * time.Second

// runPastaProbe runs cmd under a deadline, because pasta can outlive its child
// and hang forever. cmd cannot carry a Context, so the timer kills the process
// group and WaitDelay bounds a descendant that escaped it.
func runPastaProbe(cmd *exec.Cmd, timeout time.Duration) (timedOut bool, err error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = pastaProbeWaitDelay
	if err := cmd.Start(); err != nil {
		return false, err
	}
	var fired atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		fired.Store(true)
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	})
	defer timer.Stop()
	err = cmd.Wait()
	return fired.Load() && err != nil, err
}

// ValidatePasta checks that pasta is on PATH and leaves a network namespace
// with an UP interface, an IPv4 address and a default route. The launcher
// refuses to start otherwise rather than fall back to the shared host netns.
func ValidatePasta() error {
	return validatePastaWith(exec.LookPath, execCommand, pastaFlags())
}

// validatePastaWith is ValidatePasta with its PATH lookup, exec and flag
// seams injected. It re-executes this binary under pasta (see init in
// netns_probe.go) so the check needs no host tool inside the namespace.
func validatePastaWith(lookPath func(string) (string, error), run func(string, ...string) *exec.Cmd, flags []string) error {
	if _, err := lookPath("pasta"); err != nil {
		return errors.New("pasta not found on PATH — required to give a bwrap Box its own network namespace with the host loopback blocked (issue #2666); install pasta (the passt project) on PATH, or " + hostNetOptOut)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("pasta network namespace probe: cannot locate this executable to re-exec under pasta: %w", err)
	}
	cmd := run("pasta", append(append([]string{}, flags...), "--", exe, netnsProbeArg)...)
	cmd.Env = append(os.Environ(), netnsProbeEnv+"=1")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	timedOut, runErr := runPastaProbe(cmd, pastaProbeTimeout)
	out := buf.Bytes()
	if timedOut {
		return fmt.Errorf("pasta did not exit within %s of starting the network namespace probe (output: %s) — likely the passt SIGCHLD race in which pasta loses its child's exit and never exits (issue #7884); run a patched or newer passt, or "+hostNetOptOut, pastaProbeTimeout, strings.TrimSpace(string(out)))
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, netnsProbeMarker) {
			continue
		}
		if line == netnsProbeOK {
			return nil
		}
		reason := strings.TrimSpace(strings.TrimPrefix(line, netnsProbeMarker))
		return fmt.Errorf("pasta created a network namespace for the bwrap Box but it is unusable (%s) — a bwrap Box launched here would have no egress to its Provider (issue #5981); use a pasta (passt) that honours the launcher's --config-net, or check the passt install, or "+hostNetOptOut, reason)
	}
	output := strings.TrimSpace(string(out))
	if runErr == nil {
		return fmt.Errorf("pasta exited without running the in-namespace network probe (output: %s) — check the passt install, or "+hostNetOptOut, output)
	}
	return fmt.Errorf("pasta could not create a network namespace to run the probe in (%v; output: %s) — either pasta rejected one of the launcher's flags (check the passt version) or this host or sandbox bars unprivileged user/network namespaces; run on a host that allows them, or "+hostNetOptOut, runErr, output)
}

// ValidateOverlay checks that the host kernel allows an unprivileged user
// namespace to mount an overlayfs, which a writable in-box /nix/store needs
// (ADR 0042). Without it the mount fails deep inside sandbox startup.
func ValidateOverlay() error {
	return ValidateOverlayWithExec(execCommand)
}

// ValidateOverlayWithExec is ValidateOverlay with the exec seam injected for
// tests. No PATH check can answer this one: overlayfs-in-userns support shows
// up only under a real bwrap invocation, so this probes with one.
func ValidateOverlayWithExec(run func(string, ...string) *exec.Cmd) error {
	dir, err := os.MkdirTemp("", "spindrift-overlay-probe-")
	if err != nil {
		return fmt.Errorf("nixStoreWritable overlay smoke test: failed to create a temp dir to probe with: %w", err)
	}
	defer os.RemoveAll(dir)

	// --ro-bind / / gives the sandboxed root a real filesystem to resolve
	// "true" from; an empty root fails to exec whether or not the overlay
	// mounted.
	cmd := run("bwrap", "--unshare-user", "--uid", "1000", "--gid", "1000", "--ro-bind", "/", "/", "--overlay-src", dir, "--tmp-overlay", dir, "--", "true")
	stderr, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nixStoreWritable/NIX_STORE_WRITABLE is set but this host's kernel does not appear to allow an unprivileged user namespace to mount overlayfs (bwrap --overlay-src/--tmp-overlay smoke test failed: %w; output: %s) — either unset nixStoreWritable, or check kernel support for unprivileged user namespaces + overlayfs (e.g. the unprivileged_userns_clone sysctl on some distros)", err, stderr)
	}
	return nil
}

// statCgroupControllerFile is os.Stat, swapped in tests: a temp-dir-backed
// test has no kernel to populate pids.max/memory.max the way a delegated
// cgroup v2 subtree would, so tests fake their presence through this seam.
var statCgroupControllerFile = os.Stat

// cgroupControlFiles maps a controller to the file provisionCgroup writes its
// limit to, so the probe below checks for exactly the file the runner needs.
var cgroupControlFiles = map[string]string{
	"pids":   "pids.max",
	"memory": "memory.max",
}

// ValidateCgroupDelegation checks that a cgroup v2 subtree is delegated to this
// process with each controller in controllers (ADR 0042). It creates and
// removes a throwaway subtree. An empty slice checks writability only.
func ValidateCgroupDelegation(controllers []string) error {
	// cgroupParentDir is the seam provisionCgroup anchors through, so what
	// this probe reports and what the runner enforces cannot disagree, on
	// either the anchor or the controllers it must carry (issue #3273).
	parent, err := cgroupParentDir(controllers)
	if err != nil {
		return fmt.Errorf("cgroup v2 delegation cannot be determined (%w) — this host may be missing a unified cgroup v2 mount", err)
	}
	dir := filepath.Join(parent, fmt.Sprintf("spindrift-doctor-probe-%d", os.Getpid()))
	mkErr := os.Mkdir(dir, 0o755)
	if errors.Is(mkErr, os.ErrExist) {
		// A doctor run killed between Mkdir and Remove (or a reused PID)
		// leaves this directory behind; clear it and retry once rather than
		// misreporting a delegated host as non-delegated forever.
		if rmErr := os.Remove(dir); rmErr == nil {
			mkErr = os.Mkdir(dir, 0o755)
		}
	}
	if mkErr != nil {
		return fmt.Errorf("cgroup v2 subtree %s is not writable — this process's cgroup does not appear to be delegated to it (%w)", dir, mkErr)
	}
	for _, ctrl := range controllers {
		ctrlFile, ok := cgroupControlFiles[ctrl]
		if !ok {
			continue
		}
		if _, statErr := statCgroupControllerFile(filepath.Join(dir, ctrlFile)); statErr != nil {
			_ = os.Remove(dir)
			return fmt.Errorf("cgroup v2 subtree %s was created but is missing %s — this host's cgroup.subtree_control does not delegate that controller, so PIDS_LIMIT/MEMORY_LIMIT enforcement would silently fail even though subtree creation itself succeeded (%w)", dir, ctrlFile, statErr)
		}
	}
	// The answer is settled above, so removing the probe dir is best-effort.
	_ = os.Remove(dir)
	return nil
}

// ValidateRuntimeStart starts a trivial sandbox with the namespace flags a Box
// passes and no image, so a host that bars them fails here with bwrap's own
// message rather than deep in a launch.
func ValidateRuntimeStart() error {
	argv := append(append([]string{"bwrap", "--ro-bind", "/", "/"}, boxUnshareFlags...), "--", "true")
	return runner.RunRuntimeStartProbe(argv...)
}
