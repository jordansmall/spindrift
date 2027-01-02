// Package runner manages agent sandbox life-cycles. It holds the Runner
// contract, the shared Box and Config, and the mount plan; the oci and bwrap
// subpackages implement Runner, so the orchestration loop never branches on
// runtime.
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
	// Driver's declared session-cache dir (ADR 0009), so the Driver can resume
	// a session on a fix pass. Scope it to that dir, never its parent, or it
	// shadows the baked skills dir.
	DriverCacheDir string

	// OutboxDir is a host path mounted writable at /outbox: a Box with no
	// writable remote writes its finished branch here as a git bundle for the
	// launcher to relay. Dispatch's needsOutbox alone decides whether it is
	// set.
	OutboxDir string

	// MirrorDir is the host path of the bare repo mounted read-only at /repo,
	// which the Box clones from. Seeded fresh each Pass, so the Box sees the
	// base branch as it stands now. Empty omits the mount.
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

	// OnOOMKill, when non-nil, is called after the Box exits if the kernel
	// OOM-killed a process inside its cgroup, even on a clean exit. Only the
	// bwrap runner calls it: OCI runtimes report an OOM kill only for the main
	// process.
	OnOOMKill func(OOMKill)
}

// RegistryProxyLocation describes where the launcher-side registry-credential
// proxy (ADR 0044) is reachable from inside this Box: a unix Endpoint where the
// runtime can carry a connectable socket into the guest, else TCP. The zero
// value means the feature is off.
type RegistryProxyLocation struct {
	// Endpoint is the unix-socket or TCP host the proxy is reachable at (ADR
	// 0045). It is not the mount source: the mount layer reads the minted host
	// socket path from Box.Sockets.
	Endpoint registrymanifest.Endpoint

	// TCPSecret is the per-run secret (registrymanifest.TCPSecretHeader) every
	// TCP request must carry alongside a TCP Endpoint. It stays out of
	// Endpoint because it never crosses the ADR-0045 manifest.
	TCPSecret string

	// TCPAddHost reports whether reaching Endpoint's TCP host requires an
	// explicit --add-host mapping. It is probed: plain Linux docker needs it,
	// but on a VM-backed runtime it would override working resolution.
	TCPAddHost bool
}

// SignalSocketLocation describes where the launcher-side Signal listener is
// reachable from inside this Box, mirroring RegistryProxyLocation's TCP half.
// The listener's secret travels in box.Env, not here.
type SignalSocketLocation struct {
	// Endpoint is the TCP host the Signal listener is reachable at; zero when
	// the feature is off or the verdict was unix, where the socket travels as a
	// Box.Sockets entry.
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
	// building. Each error carries a build hint.
	IsReady() error

	// Run dispatches box and blocks until it exits; a non-zero exit is an
	// error, and a sandbox already running for this box gives ErrAlreadyRunning.
	Run(box Box) error

	// Kill force-stops and removes the sandbox named name, whether running or
	// not (ADR 0024). A sandbox already gone is not an error. A runner may
	// (bwrap does) let a Kill that lands before Run tracks the process cancel
	// the launch, making Run return ErrKilled.
	Kill(name string) error

	// RemoveHostTree removes a host directory tree a Box wrote into through a
	// writable mount, including entries owned by a remapped Box uid. A path
	// already gone is not an error.
	RemoveHostTree(path string) error

	// IsRunning reports whether a sandbox exists here that another launcher
	// invocation may own: under OCI, "running" or young enough that a sibling
	// could be mid-`podman run`; under bwrap, resident PIDs. A caller skips a
	// dispatch on it before touching artifacts.
	IsRunning(name string) bool

	// ListRunning returns the names of every sandbox running under this
	// runtime. Narrower than IsRunning: a created-not-started container is not
	// listed, and bwrap returns nothing without cgroup v2.
	ListRunning() ([]string, error)

	// RegistryProxyTransport reports how a Box reaches the registry proxy (ADR
	// 0044/0045): a unix Endpoint with no path or a TCP Endpoint with no port,
	// since the caller mints both. Probe it, never infer it from runtime.GOOS,
	// which misses the operator's VM and mount setup.
	RegistryProxyTransport() (endpoint registrymanifest.Endpoint, tcpAddHost bool, err error)

	// StartConnectorSandbox starts the long-lived Connector sandbox named name
	// and returns its stdio pipes without waiting. The sandbox holds only
	// connector-host. Stop it by closing Stdin and calling Kill(name); a runner
	// that cannot isolate one fails closed here.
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
// running, a sibling's created-not-started container included. It is a dispatch
// outcome, not a failure: the caller skips the issue, leaving the live run's
// claim and log untouched.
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
// *RunError carrying the exit code. A child signalled directly reaches Go as
// ExitCode() == -1, so the signal is mapped to 128+N, as podman/docker report.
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
