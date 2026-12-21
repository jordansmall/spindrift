package runner

// NetworkMode is the NETWORK_MODE knob (issue #2562), shared by the OCI and
// bwrap adapters and the launcher's runtime gate in cmd/launcher/main.go.
type NetworkMode string

const (
	NetworkModeOpen           NetworkMode = "open"
	NetworkModeNoHostLoopback NetworkMode = "no-host-loopback"
	NetworkModeNone           NetworkMode = "none"

	// NetworkModeHost is a bwrap-only opt-out (issue #2666) that restores
	// sharing the host's network namespace. It has no OCI rendering:
	// Config.OCINetwork resolves it like "open".
	NetworkModeHost NetworkMode = "host"
)

// NetworkModes returns every non-zero NETWORK_MODE value, in the schema's
// choice order, in a fresh slice the caller may modify; a launcher test pins
// it to the schema. The zero value "" is not a choice: a directly built
// Config may leave it empty and each family renders it exactly as it renders
// open.
func NetworkModes() []NetworkMode {
	return []NetworkMode{
		NetworkModeOpen,
		NetworkModeNoHostLoopback,
		NetworkModeNone,
		NetworkModeHost,
	}
}

// DeniesHostLoopback reports whether m denies a Box the host-loopback
// route: pasta without --map-gw blocks it, and "none" has no network at all.
func (m NetworkMode) DeniesHostLoopback() bool {
	return m == NetworkModeNoHostLoopback || m == NetworkModeNone
}

// Config carries the subset of launcher config the runner constructors need.
// pwd is a per-invocation runtime dependency, so the adapter constructors take it separately.
type Config struct {
	// Runtime is one of ValidValues ("podman", "docker", "rancher", or
	// "bwrap"). For OCI adapters it also names the CLI binary (via BinaryFor).
	Runtime string

	// NetworkMode is the NETWORK_MODE knob. The raw PODMAN_NETWORK and
	// BWRAP_UNSHARE_NET escape hatches are family row knobs, not Config fields.
	// nix eval rejects pairing NETWORK_MODE with either (mkHarness's
	// networkModeCoherenceOk), but OCINetwork still lets raw win since Go
	// cannot observe that invariant.
	NetworkMode NetworkMode
	PidsLimit   string
	MemoryLimit string

	// MaxParallel is MAX_PARALLEL; only the podman-machine prerequisite reads
	// it, to size the podman machine.
	MaxParallel int

	// MountParams carries the mount-gating facts the run adapters share; the
	// build adapters ignore them.
	MountParams

	// Revision is the launcher's own build revision (its -X main.revision):
	// the rev a daemon child was pinned to, which the bwrap host pre-build
	// resolves rather than trusting pwd's HEAD.
	Revision string

	// NoBuild is --no-build: the run must not realize or load what it finds
	// absent. The Box needs no help from this field: bootstrap checks it
	// with IsReady instead of calling EnsureReady, and checks the Connector
	// sandbox up front the same way. The sandbox's own start still reads
	// NoBuild, so an absence appearing after that check is refused, not built.
	NoBuild bool
}
