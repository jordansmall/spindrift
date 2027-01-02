// Package runner manages agent sandbox life-cycles. It holds the Runner
// contract, the shared Box and Config, and the mount plan; the OCI adapter
// (podman/docker) lives in the oci subpackage and the bubblewrap adapter in the
// bwrap subpackage, both implementing Runner so the orchestration loop never
// branches on runtime.
package runner

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"

	"spindrift.dev/launcher/internal/registrymanifest"
)

// AgentGeneration names one agent-closure generation a Box launch binds: the
// store path bwrap ro-binds for /agent plus its snapshot label (issue #2681).
type AgentGeneration struct {
	AgentFiles string
	// AgentEnv is the realized agentEnv store path a swap binds for
	// PATH/SSL_CERT_FILE/GIT_SSL_CAINFO, overriding the adapter's own
	// startup-baked default (issue #2682).
	AgentEnv string
	// NixConfigFile is the realized nix.conf store path a swap binds over
	// /etc/nix/nix.conf, overriding the startup-baked default (issue #2682).
	NixConfigFile string
	// PrefetchFile names the realized "prefetch" child a swap reads PREFETCH's
	// --setenv value from (issue #2954). It deliberately skips the pick helper.
	PrefetchFile string
	Generation   string
}

// Box describes a single disposable agent sandbox.
type Box struct {
	Issue  string            // issue number, e.g. "42"
	Name   string            // container/sandbox name, e.g. "agent-<checkout hash>-issue-42"
	Env    map[string]string // env vars to forward into the box
	Output io.Writer         // where stdout+stderr go; nil discards them

	// DriverCacheDir is an optional host path mounted writable over the
	// Driver's declared session-cache dir (Config.DriverSessionCacheDir; ADR
	// 0009, issue #427/#448) so the Driver can pin a session and resume it on
	// a fix pass. Scope it to that dir, never its parent, or it shadows the
	// baked skills dir. Empty, or no declared dir, omits the mount.
	DriverCacheDir string

	// OutboxDir is a host path mounted writable at /outbox, empty-at-start and
	// throwaway: a Box with no writable remote writes its finished branch here
	// as a git bundle for the launcher to relay. Dispatch's needsOutbox alone
	// decides whether it is set (backend.RelaysBundle; issues #3957, #6898).
	// Empty omits the mount.
	OutboxDir string

	// MirrorDir is the host path of the bare repo (issue #1726) mounted
	// read-only at /repo, which the Box clones from: local's Accumulation repo,
	// a read-only git Box's scratch mirror, or a per-Pass host-fetched mirror
	// for read-only github/forgejo. Seeded fresh each Pass, so the Box sees
	// the base branch as it stands now. Empty omits the mount.
	MirrorDir string

	// RegistryProxy locates the launcher-side registry-credential proxy.
	RegistryProxy RegistryProxyLocation

	// Intercept is the Intercept Binding rendering (ADR 0079); zero is Config
	// Binding.
	Intercept Intercept

	// Sockets lists launcher-owned unix sockets mounted read-write at fixed
	// in-Box paths (issue #3723); an entry exists only when the Dispatch's
	// transport verdict was unix.
	Sockets []SocketMount

	// SignalSocket locates the launcher-side Signal listener (issue #3725)
	// when it is reachable over TCP. A unix-verdict Signal socket travels as
	// a Sockets entry instead, leaving Endpoint zero so it adds no --add-host.
	SignalSocket SignalSocketLocation

	// ClosureGeneration optionally names the agent-closure generation this
	// launch binds (issue #2681); nil binds the adapter's own default.
	ClosureGeneration *AgentGeneration

	// OnOOMKill, when non-nil, is called after the Box's process exits if the
	// kernel OOM-killed at least one process inside the Box's own cgroup, even
	// when the Box exited cleanly. Only the bwrap runner calls it: OCI runtimes
	// report an OOM kill only for the container's main process.
	OnOOMKill func(OOMKill)
}

// RegistryProxyLocation describes where the launcher-side registry-credential
// proxy (ADR 0044, issue #2849) is reachable from inside this Box. A runtime
// that can carry a connectable unix domain socket into the guest gets a unix
// Endpoint, one that cannot gets a TCP Endpoint (issue #3111). The zero value
// means the feature is off for this Box.
type RegistryProxyLocation struct {
	// Endpoint is the unix-socket or TCP host the proxy is reachable at (ADR
	// 0045); exactly one of IsUnix()/IsTCP() holds once the feature is on. It
	// is not the mount source: dispatch lists the minted host socket path in
	// Box.Sockets, which is what the mount layer reads.
	Endpoint registrymanifest.Endpoint

	// TCPSecret is the per-run secret (registrymanifest.TCPSecretHeader) every
	// TCP request must carry alongside a TCP Endpoint. It stays out of
	// Endpoint because it never crosses the ADR-0045 manifest.
	TCPSecret string

	// TCPAddHost reports whether reaching Endpoint's TCP host requires an
	// explicit --add-host <host>:host-gateway mapping. It is probed: plain
	// Linux docker needs it, but on a VM-backed runtime (Docker Desktop, Lima)
	// it would override working resolution with the in-VM bridge gateway.
	TCPAddHost bool
}

// SignalSocketLocation describes where the launcher-side Signal listener
// (issue #3725) is reachable from inside this Box, mirroring
// RegistryProxyLocation's TCP half. It carries no Endpoint/TCPSecret pairing
// beyond what add-host needs: dispatch forwards the listener's secret through
// box.Env (SIGNAL_SOCKET_SECRET) rather than a field here.
type SignalSocketLocation struct {
	// Endpoint is the TCP host the Signal listener is reachable at when the
	// transport verdict is TCP; the zero value means no TCP location (either
	// the feature is off or the verdict was unix, in which case the socket
	// travels as a Box.Sockets entry instead).
	Endpoint registrymanifest.Endpoint

	// TCPAddHost reports whether reaching Endpoint's host requires an
	// explicit --add-host <host>:host-gateway mapping, mirroring
	// RegistryProxyLocation.TCPAddHost.
	TCPAddHost bool
}

// Runner manages agent sandbox life-cycles for one runtime.
type Runner interface {
	// EnsureReady builds or realizes the sandbox image/closure if absent.
	EnsureReady() error

	// IsReady reports whether the sandbox is usable right now, without
	// building. bwrap errors on a missing artifact path or connector-host, and
	// with nixInBox on also on a missing store snapshot; OCI errors when the
	// Box image or the Connector sandbox image is absent. Each error carries a
	// build hint.
	IsReady() error

	// Run dispatches box and blocks until it exits; a non-zero exit is an
	// error, and a sandbox already running for this box gives ErrAlreadyRunning.
	Run(box Box) error

	// Kill force-stops and removes the sandbox named name, whether running or
	// not (ADR 0024, issue #649). A sandbox already gone is not an error.
	// Optionally (bwrap does), a Kill landing before Run tracks the sandbox's
	// process cancels the launch and makes Run return ErrKilled.
	Kill(name string) error

	// RemoveHostTree removes a host directory tree a Box wrote into through a
	// writable mount, including entries owned by a remapped Box uid that the
	// invoking user cannot remove itself (issue #5387). A path already gone is
	// not an error.
	RemoveHostTree(path string) error

	// IsRunning reports whether a sandbox exists here that another launcher
	// invocation may own: not terminal and, under OCI, either "running" or
	// young enough that a sibling could be mid-`podman run` (issue #3633). A
	// caller skips a dispatch on it before touching artifacts (issue #562).
	// bwrap still checks literal resident PIDs.
	IsRunning(name string) bool

	// ListRunning returns the names of every sandbox running under this
	// runtime, for reconcile's live-Box lookup and the Connector sandbox
	// orphan sweep. Narrower than IsRunning: a created-not-started container
	// is not listed. bwrap uses the named per-Box cgroup (issue #2669) and
	// returns nothing without cgroup v2.
	ListRunning() ([]string, error)

	// RegistryProxyTransport reports how a Box reaches the registry proxy (ADR
	// 0044/0045) when one is configured: a unix Endpoint with no path or a TCP
	// Endpoint with no port, since the caller mints both; tcpAddHost says nothing
	// alongside unix. Probe it, never infer it from runtime.GOOS, which misses
	// the operator VM and mount setup (#3111; doctor #3114, ociAdapter cache #3113).
	RegistryProxyTransport() (endpoint registrymanifest.Endpoint, tcpAddHost bool, err error)

	// StartConnectorSandbox starts the long-lived Connector sandbox named name
	// (a ConnectorSandboxPrefix name) with its stdio attached and returns the
	// pipes without waiting for it. The sandbox holds only connector-host: no
	// network, environment, mounts or credentials. Stop it by closing Stdin and
	// calling Kill(name); a runner that cannot isolate one fails closed here.
	StartConnectorSandbox(name string) (ConnectorSandbox, error)
}

// ConnectorSandboxPrefix starts every Connector sandbox name. It is distinct
// from the Box name scheme, so the orphan sweep never reaps a Box.
const ConnectorSandboxPrefix = "spindrift-connector-sandbox-"

// ConnectorSandbox is a started Connector sandbox's attached stdio.
type ConnectorSandbox struct {
	Stdin  io.WriteCloser
	Stdout io.Reader
	// Wait returns once the sandbox process has exited.
	Wait func() error
	// Stderr returns the tail of the runtime's stderr so far, for naming a
	// failure.
	Stderr func() string
}

// ErrAlreadyRunning is returned by Run when a sandbox for this box is already
// running. It is a dispatch outcome, not a failure: the caller skips the issue
// with no failure transition, leaving the live run's claim and log untouched
// (issue #562). A sibling's created-not-started container (issue #3633) and a
// lost create race (the runtime refuses the taken name) report it too.
var ErrAlreadyRunning = errors.New("box: a container/sandbox for this issue is already running")

// ErrKilled is returned by Run when Kill landed before the Box's process was
// tracked (cancelled before start, or SIGKILLed right after), so it reads as
// a kill, not a failure.
var ErrKilled = errors.New("box: killed during launch")

// RunError wraps a non-zero exit from a box.
type RunError struct {
	ExitCode int
	Msg      string
	Err      error
}

func (e *RunError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("box exited with code %d", e.ExitCode)
}

func (e *RunError) Unwrap() error {
	return e.Err
}

// Exit codes under the shell's 128+N killed-by-signal convention.
const (
	ExitSIGKILL = 128 + int(syscall.SIGKILL)
	ExitSIGTERM = 128 + int(syscall.SIGTERM)
)

// AsRunError translates an error that unwraps to *exec.ExitError into a
// *RunError carrying the box process's exit code; other errors pass through. A
// child signalled directly (bwrap's Kill) reaches Go as ExitCode() == -1, so
// the signal is mapped to 128+N, matching what podman/docker report.
func AsRunError(err error) error {
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = 128 + int(ws.Signal())
		}
		return &RunError{ExitCode: code, Msg: err.Error(), Err: exitErr}
	}
	return err
}

// KilledBySignal reports whether err unwraps to a *RunError whose ExitCode
// matches the 128+N convention for SIGKILL or SIGTERM.
func KilledBySignal(err error) bool {
	var runErr *RunError
	if !errors.As(err, &runErr) {
		return false
	}
	return runErr.ExitCode == ExitSIGKILL || runErr.ExitCode == ExitSIGTERM
}
