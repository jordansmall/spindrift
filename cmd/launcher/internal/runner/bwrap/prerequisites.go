package bwrap

import (
	"fmt"
	"os"
	"strings"

	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
)

// Seams so a test can substitute a distinguishable fake per capability.
// Without them, swapping ValidateOverlay and ValidatePasta between the two
// rows would leave every test green (issue #2671).
var (
	validateOverlayFn          = ValidateOverlay
	validatePastaFn            = ValidatePasta
	validateCgroupDelegationFn = ValidateCgroupDelegation
	validateRuntimeStartFn     = ValidateRuntimeStart

	// readAppArmorRestrictUserns reads Ubuntu 24.04's sysctl gating
	// unprivileged user namespaces, so a test need not own the host's.
	readAppArmorRestrictUserns = func() ([]byte, error) {
		return os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	}
)

// RuntimeStartRemedy is the fix when bwrap cannot start a sandbox on a host
// whose AppArmor does not restrict unprivileged user namespaces.
const RuntimeStartRemedy = "ensure bwrap is installed and the host allows unprivileged user namespaces (e.g. the unprivileged_userns_clone sysctl on some distros)"

// Prerequisites declares the runtime check and the three bwrap-capability
// checks, in report order (issue #2671). The two LaunchGate rows are also
// enforced at launch when Required; bwrap-cgroup-delegation has no launch gate
// (ADR 0042) and is always Advisory. A launch-gate Probe returns the raw
// Validate* error, which the launch path surfaces verbatim.
func Prerequisites(cfg runner.Config, art inputdoc.BwrapArtifacts, l runner.KnobLookup) []runner.Prerequisite {
	// The overlay flags only render under this AND-gate in bwrap.go, so the
	// check is enforced exactly when they would.
	overlayRequired := art.NixStoreWritable.Bool() && art.NixConfigFile.String() != ""

	// The Pasta decision comes from network, the same helper New renders from,
	// so the check never fires for a Box that will not invoke pasta. A malformed
	// knob, which New would also refuse, fails the network row rather than
	// guess at the decision.
	k, knobErr := ReadKnobs(l)
	networkAdvisory := knobErr == nil && !network(cfg, k).Pasta

	overlayRemedy := "ensure the host kernel allows an unprivileged user namespace to mount overlayfs (e.g. the unprivileged_userns_clone sysctl on some distros)"
	if overlayRequired {
		overlayRemedy = "unset nixStoreWritable, or " + overlayRemedy
	}

	networkRemedy := "make pasta (the passt project) available on PATH and able to bring up a working network namespace on this host"
	if !networkAdvisory {
		networkRemedy += ", or " + hostNetOptOut
	}

	startRemedy := RuntimeStartRemedy
	if v, err := readAppArmorRestrictUserns(); err == nil && strings.TrimSpace(string(v)) == "1" {
		startRemedy = "this host's AppArmor restricts unprivileged user namespaces (kernel.apparmor_restrict_unprivileged_userns=1, the Ubuntu 24.04 default): install an AppArmor profile granting bwrap the userns permission, or run sysctl kernel.apparmor_restrict_unprivileged_userns=0"
	}

	return []runner.Prerequisite{
		// RUNTIME=bwrap names the bwrap binary, which this check validates.
		runner.RuntimePrerequisite(cfg.Runtime),
		{
			// Launch refuses rather than let bwrap fail deep in sandbox startup
			// when the in-box /nix/store needs an ephemeral tmpfs overlay (ADR
			// 0042, issue #2665) but the host kernel bars an unprivileged user
			// namespace from mounting overlayfs.
			Name: "bwrap-overlay-support",
			// Launch checks pasta before overlay, while doctor reports
			// overlay first.
			LaunchOrder: 1,
			Launch:      runner.LaunchGate,
			Required:    overlayRequired,
			Remedy:      overlayRemedy,
			Probe: func() (any, error) {
				return nil, validateOverlayFn()
			},
		},
		{
			// Launch refuses rather than silently share the host network
			// namespace when pasta is missing (issue #2666), or start a Box
			// whose pasta namespace has no working network (issue #5983).
			Name:     "bwrap-network-isolation",
			Launch:   runner.LaunchGate,
			Required: !networkAdvisory,
			Remedy:   networkRemedy,
			Probe: func() (any, error) {
				if knobErr != nil {
					return nil, knobErr
				}
				return nil, validatePastaFn()
			},
		},
		{
			Name:   runner.CgroupDelegationPrerequisiteName,
			Launch: runner.DoctorOnly,
			Remedy: "delegate a writable cgroup v2 subtree with the memory and pids controllers to this process (ADR 0042) -- without it, bwrap continues without PIDS_LIMIT/MEMORY_LIMIT enforcement and without the Connector sandbox caps",
			Probe: func() (any, error) {
				// The Connector sandbox always writes its fixed pids and memory
				// caps, whatever the Box's own limits are, and CgroupControllers
				// only ever yields those two, so this set covers every Box's too.
				want := CgroupControllers(runner.SandboxMemoryLimit, runner.SandboxPidsLimit)
				if err := validateCgroupDelegationFn(want); err != nil {
					return nil, fmt.Errorf("%w; Connector sandboxes need %s delegated to enforce their fixed caps (%s processes, %s memory)", err, strings.Join(want, " and "), runner.SandboxPidsLimit, runner.SandboxMemoryLimit)
				}
				return nil, nil
			},
		},
		{
			// Advisory proof that bwrap can start a sandbox at all, with no
			// Box image or /nix/store needed.
			Name:   runner.RuntimeStartPrerequisiteName,
			Launch: runner.DoctorOnly,
			Remedy: startRemedy,
			Probe: func() (any, error) {
				return nil, validateRuntimeStartFn()
			},
		},
	}
}

// network resolves the plan's Box network from cfg and the already-read family
// knobs k. New and Prerequisites share it so the doctor check inspects the
// decision the adapter renders.
func network(cfg runner.Config, k Knobs) runner.BwrapNetwork {
	return cfg.BwrapNetwork(k.BwrapUnshareNet)
}

// RawNetworkKnobs names BwrapUnshareNetEnv when l sets it.
func RawNetworkKnobs(l runner.KnobLookup) ([]string, error) {
	k, err := ReadKnobs(Lookup(l))
	if err != nil {
		return nil, err
	}
	if k.BwrapUnshareNet {
		return []string{BwrapUnshareNetEnv}, nil
	}
	return nil, nil
}
