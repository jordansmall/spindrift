package runner

import (
	"fmt"
	"os"

	"spindrift.dev/launcher/internal/agentpaths"
	"spindrift.dev/launcher/internal/runtimetrust"
)

// operatorSkillsDir is the staging path SPINDRIFT_SKILLS_DIR mounts onto
// (issue #2489). Mounting over the Driver's own DRIVER_SKILLS_DIR would erase
// the harness-owned skills baked there, so the box program (cmd/launcher/box)
// instead copies both paths into DRIVER_SKILLS_DIR at startup, which merges.
const operatorSkillsDir = "/operator-skills"

// RegistryProxySocketTarget is the in-box path the registry proxy's unix
// socket mounts onto (ADR 0044, issue #2849); the Forwarder expects it there,
// so it is not configurable. Exported (issue #3141) so dispatch/box.go can
// name this in-box path in REGISTRY_PROXY_MANIFEST, not the host-side source.
const RegistryProxySocketTarget = "/registry-proxy.sock"

// MirrorTarget is the in-box path Box.MirrorDir mounts read-only onto; the
// Box clones from it.
const MirrorTarget = "/repo"

// TrustBundleTarget is the in-Box path of the per-Box trust bundle, mounted
// read-only: the image's public roots plus the Box CA certificate. Pointing
// TLS clients at it is the Runtime trust table's job, not the mount's.
const TrustBundleTarget = runtimetrust.BundlePath

// TrustBundleFile names the bundle in the per-launch directory a Runner
// writes it to before binding it at TrustBundleTarget.
const TrustBundleFile = "trust-bundle.crt"

// CredentialsTarget is the in-box path MountParams.CredentialDir mounts
// read-only onto: launcher-kept secret files (the pi models token) a Box reads
// by path, never through env or argv.
const CredentialsTarget = "/credentials"

// SignalSocketTarget is the in-box path the Signal socket's unix socket
// mounts onto (issue #3725); the listener expects it there, so it is not
// configurable. Mirrors RegistryProxySocketTarget above.
const SignalSocketTarget = "/signal-socket.sock"

// SocketMount names one launcher-owned unix socket BuildMountSpecs mounts
// into a Box (issue #3723): Source is the launcher-side host path, Target the
// fixed in-Box path it always lands at. No ReadOnly or Message field: every
// socket mount goes through candidateSocketMount, which always returns a
// writable, silent spec.
type SocketMount struct {
	Source string
	Target string
}

// MountSpec describes one host-to-box mount. Whether a mount applies is
// decided once by BuildMountSpecs, independent of runtime backend; each
// adapter only renders a MountSpec into its own flag syntax.
type MountSpec struct {
	Source   string // host path
	Target   string // in-box path
	ReadOnly bool
	// Message is the operator message to print when this mount applies, or
	// empty when the mount is silent. Includes a trailing newline.
	Message string
}

// MountParams is the subset of Config and Driver-declared paths (ADR 0009)
// that BuildMountSpecs needs.
type MountParams struct {
	PromptDir             string
	SkillsDir             string
	DriverSessionCacheDir string
	// CredentialDir is the host dir of launcher-kept secret files; empty or
	// missing mounts nothing.
	CredentialDir string
}

// IsDir reports whether path names an existing directory, following
// symlinks. butlerPreflight shares it so its SPINDRIFT_PROMPT_DIR check
// agrees with candidateMount on when the override applies (issue #3905).
func IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func candidateMount(source, target string, readOnly bool) (MountSpec, bool) {
	if source == "" || target == "" || !IsDir(source) {
		return MountSpec{}, false
	}
	return MountSpec{Source: source, Target: target, ReadOnly: readOnly}, true
}

// candidateSocketMount requires an already-existing socket at source, not a
// directory or regular file, and always returns a writable spec: connecting
// to a unix socket needs write access.
func candidateSocketMount(source, target string) (MountSpec, bool) {
	if source == "" || target == "" {
		return MountSpec{}, false
	}
	info, err := os.Stat(source)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return MountSpec{}, false
	}
	return MountSpec{Source: source, Target: target, ReadOnly: false}, true
}

func BuildMountSpecs(p MountParams, box Box) []MountSpec {
	var specs []MountSpec

	if spec, ok := candidateMount(p.PromptDir, agentpaths.PromptsDir, true); ok {
		spec.Message = fmt.Sprintf("==> SPINDRIFT_PROMPT_DIR set; mounting %s over the baked prompt\n", spec.Source)
		specs = append(specs, spec)
	}

	if p.DriverSessionCacheDir != "" {
		if spec, ok := candidateMount(box.DriverCacheDir, p.DriverSessionCacheDir, false); ok {
			specs = append(specs, spec)
		}
	}

	if spec, ok := candidateMount(p.SkillsDir, operatorSkillsDir, true); ok {
		spec.Message = fmt.Sprintf("==> SPINDRIFT_SKILLS_DIR set; mounting %s over %s\n", spec.Source, spec.Target)
		specs = append(specs, spec)
	}

	if spec, ok := candidateMount(box.MirrorDir, MirrorTarget, true); ok {
		specs = append(specs, spec)
	}
	if spec, ok := candidateMount(p.CredentialDir, CredentialsTarget, true); ok {
		specs = append(specs, spec)
	}
	// No access or kind gate here: dispatch's needsOutbox already decided by
	// setting box.OutboxDir, and a second copy of that rule could disagree.
	if spec, ok := candidateMount(box.OutboxDir, "/outbox", false); ok {
		specs = append(specs, spec)
	}

	for _, s := range box.Sockets {
		if spec, ok := candidateSocketMount(s.Source, s.Target); ok {
			specs = append(specs, spec)
		}
	}

	return specs
}
