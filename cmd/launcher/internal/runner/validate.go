package runner

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// ValidateRuntime checks that runtime ("podman", "docker", "rancher", or
// "bwrap") names a binary on PATH. Each family's prerequisites run it on
// Config.Runtime through RuntimePrerequisite, the same field the OCI
// constructor resolves through BinaryFor. RUNNER_KIND, not this value, selects
// the runner family.
func ValidateRuntime(runtime string) error {
	return ValidateRuntimeWithLookup(runtime, exec.LookPath)
}

// ValidateRuntimeWithLookup is ValidateRuntime with the PATH lookup injected,
// so callers with their own lookPath abstraction (quickstart's
// Environment.LookPath) reuse this logic and message text instead of
// hand-rolling a check that drifts from it (issue #2561).
func ValidateRuntimeWithLookup(runtime string, lookPath func(string) (string, error)) error {
	if runtime == "" {
		return fmt.Errorf("RUNTIME is not set")
	}
	cli := BinaryFor(runtime)
	if _, err := lookPath(cli); err != nil {
		if hint := runtimeAliases[runtime].missingHint; hint != "" {
			return fmt.Errorf("%s not found on PATH — %s", cli, hint)
		}
		return fmt.Errorf("%s not found on PATH", cli)
	}
	return nil
}

// RuntimePrerequisiteName is the Name of the RuntimePrerequisite row.
const RuntimePrerequisiteName = "runtime"

// RuntimePrerequisite declares that runtime's CLI is on PATH. Every family
// declares it first; the launcher enforces it with its config checks, ahead of
// the launch gates.
func RuntimePrerequisite(runtime string) Prerequisite {
	return Prerequisite{
		Name:     RuntimePrerequisiteName,
		Launch:   LaunchWithConfig,
		Required: true,
		Remedy:   "set RUNTIME to podman, docker, rancher, or bwrap, and ensure the matching CLI is on PATH",
		Probe: func() (any, error) {
			return nil, ValidateRuntime(runtime)
		},
		SuccessMsg: func(output any) string {
			return fmt.Sprintf("runtime %q found on PATH", runtime)
		},
	}
}

// RuntimeStartPrerequisiteName is the Name of each family's advisory row
// proving the runtime can start a sandbox on this host, with no Box image.
const RuntimeStartPrerequisiteName = "runtime-start"

// CgroupDelegationPrerequisiteName is the Name of the bwrap family's
// doctor-only row that `doctor --require-cgroup-delegation` promotes. It lives
// here, not in the bwrap package, so the launcher can name it without
// importing a family.
const CgroupDelegationPrerequisiteName = "bwrap-cgroup-delegation"

// runtimeStartTimeout bounds a start probe so a wedged daemon cannot hang
// doctor. A var so a test can shrink it.
var runtimeStartTimeout = 30 * time.Second

// RunRuntimeStartProbe runs argv and, on failure, returns an error carrying
// the probe's combined output verbatim, so the runtime's own diagnosis (an
// AppArmor denial, a missing newuidmap) reaches the operator unparaphrased.
// A missing binary has no output and reports the exec error instead.
func RunRuntimeStartProbe(argv ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), runtimeStartTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	detail := strings.TrimSpace(string(out))
	if detail == "" {
		detail = err.Error()
	}
	if ctx.Err() == context.DeadlineExceeded {
		detail += fmt.Sprintf(" (timed out after %s)", runtimeStartTimeout)
	}
	return fmt.Errorf("%s: %s", strings.Join(argv, " "), detail)
}
