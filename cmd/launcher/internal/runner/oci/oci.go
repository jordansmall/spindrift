package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/panicguard"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryprobe"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/unixsocket"
)

// ociAdapter implements Runner for OCI container runtimes; podman and docker
// are one adapter differing only by CLI name.
type ociAdapter struct {
	cli               string    // "podman" or "docker"
	boxImg            imageSpec // the image the Box runs
	sandboxImg        imageSpec // the Connector sandbox image (connector-host only, no Env)
	nixBuilderImage   string    // fallback container image that carries nix
	noBuilderFallback bool      // inverted: a literal that never sets it keeps the fallback on
	nixVolume         string    // named volume for /nix (incremental rebuilds)
	pwd               string    // $PWD; container-fallback mounts this as /workspace
	noBuild           bool      // --no-build: an absent sandbox image is an error, not a load
	// mountParams passes host-mount facts from Config to BuildMountSpecs
	// unmodified. DriverSessionCacheDir is ADR 0009; the CODE_FORGE=local
	// mount specs are issue #1697.
	mountParams runner.MountParams
	network     runner.OCINetwork // from runner.Config.OCINetwork + PODMAN_NETWORK
	pidsLimit   string            // --pids-limit value; empty disables the flag
	memoryLimit string            // --memory value; empty disables the flag

	// roots caches the Box image's public roots from a successful trust bundle
	// probe (Intercept Binding); nil probes every launch. A pointer so the
	// adapter stays comparable.
	roots *rootsCache
}

// execCommand is the test seam for the host `nix build` EnsureReady runs.
var execCommand = exec.Command

// imageLockWaitHook is the test seam fired once lockImage's waiter has found
// the lock held.
var imageLockWaitHook = func() {}

// Strategy is the oci family's entry in the runner registry; New and NewBuild
// construct the same adapter.
var Strategy = runner.Strategy{
	Name:     runner.KindOCI,
	New:      newRunner,
	NewBuild: newRunner,
	Prerequisites: func(cfg runner.Config, _ inputdoc.Artifacts, l runner.KnobLookup) []runner.Prerequisite {
		return Prerequisites(cfg, l)
	},
	EnsureConnectorSandbox: func(cfg runner.Config, art inputdoc.Artifacts, l runner.KnobLookup, pwd string) error {
		a, err := newAdapter(cfg, ociPart(art), l, pwd)
		if err != nil {
			return err
		}
		_, err = a.ensureSandboxImage()
		return err
	},
	RawNetworkKnobs: RawNetworkKnobs,
}

func newRunner(cfg runner.Config, art inputdoc.Artifacts, l runner.KnobLookup, pwd string) (runner.Runner, error) {
	return New(cfg, ociPart(art), l, pwd)
}

// ociPart returns the oci family's artifacts, or the zero part when there are
// none: the document selected another RUNNER_KIND, or a direct binary
// invocation passed no --input document.
func ociPart(art inputdoc.Artifacts) inputdoc.OCIArtifacts {
	if art.OCI == nil {
		return inputdoc.OCIArtifacts{}
	}
	return *art.OCI
}

// New constructs an OCI adapter from cfg, art (the OCI part of the Launcher
// input artifacts) and the family knobs read through l; the error is a
// malformed family knob. pwd is the working directory the container-fallback
// build mounts as /workspace, a per-invocation dependency passed separately
// from cfg.
func New(cfg runner.Config, art inputdoc.OCIArtifacts, l runner.KnobLookup, pwd string) (runner.Runner, error) {
	a, err := newAdapter(cfg, art, l, pwd)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func newAdapter(cfg runner.Config, art inputdoc.OCIArtifacts, l runner.KnobLookup, pwd string) (*ociAdapter, error) {
	k, err := ReadKnobs(l)
	if err != nil {
		return nil, err
	}
	// An absent key means on: documents older than the switch never carry it.
	builderFallback, fallbackSet := art.BuilderFallback.LookupBool()
	return &ociAdapter{
		cli: runner.BinaryFor(cfg.Runtime),
		boxImg: imageSpec{
			tag: art.ImageTag.String(), archive: art.ImageArchive.String(),
			drv: art.ImageDrv.String(), flakeAttr: art.FlakeImageAttr.String(),
		},
		sandboxImg: imageSpec{
			tag: art.ConnectorSandboxImageTag.String(), archive: art.ConnectorSandboxImageArchive.String(),
			drv: art.ConnectorSandboxImageDrv.String(), flakeAttr: art.ConnectorSandboxFlakeAttr.String(),
			sandbox: true,
		},
		nixBuilderImage:   art.NixBuilderImage.String(),
		noBuilderFallback: fallbackSet && !builderFallback,
		nixVolume:         art.NixVolume.String(),
		pwd:               pwd,
		noBuild:           cfg.NoBuild,
		mountParams:       cfg.MountParams,
		network:           cfg.OCINetwork(k.PodmanNetwork, noHostLoopbackNetwork(runner.BinaryFor(cfg.Runtime))),
		pidsLimit:         cfg.PidsLimit,
		memoryLimit:       cfg.MemoryLimit,
		roots:             &rootsCache{},
	}, nil
}

// imagePresent inspects rather than asking `image exists`, which docker has
// no verb for. Shared by IsReady's one-shot check and EnsureReady's
// double-checked probe/re-probe around the realize lock.
func (a *ociAdapter) imagePresent(image string) bool {
	inspect := exec.Command(a.cli, "image", "inspect", image)
	inspect.Stdout = io.Discard
	inspect.Stderr = io.Discard
	return inspect.Run() == nil
}

// IsReady reports whether the Box image and the Connector sandbox image are
// already loaded, without building them. An unset sandbox tag is skipped, as
// bwrap skips an unset artifact path.
func (a *ociAdapter) IsReady() error {
	if !a.imagePresent(a.boxImg.tag) {
		return absentImageErr(a.boxImg.tag)
	}
	if a.sandboxImg.tag != "" && !a.imagePresent(a.sandboxImg.tag) {
		return absentImageErr(a.sandboxImg.tag)
	}
	return nil
}

func absentImageErr(tag string) error {
	return fmt.Errorf("image absent (%s); run `spindrift build`", tag)
}

// lockImage acquires the per-image realize lock (issue #3632) and returns a
// closure that releases it. A failed acquire or release only warns: without
// the lock a child merely duplicates the build, which beats refusing to build.
func lockImage(img imageSpec) func() {
	onWait := func() {
		fmt.Fprintf(img.out(), "==> image '%s' is being realized elsewhere — waiting\n", img.tag)
		imageLockWaitHook()
	}
	lock, err := acquireImageLock(img.tag, onWait)
	if err != nil {
		fmt.Fprintf(os.Stderr, "==> WARNING: could not lock image '%s' for realize (%v); continuing unlocked\n", img.tag, err)
		return func() {}
	}
	return func() {
		if err := lock.Release(); err != nil {
			fmt.Fprintf(os.Stderr, "==> WARNING: could not release image lock for '%s': %v\n", img.tag, err)
		}
	}
}

// imageSpec describes one image realizeImage brings into the runtime. The Box
// and the Connector sandbox differ only in these fields; the zero value is
// the Box.
type imageSpec struct {
	tag       string
	archive   string // baked store path to the OCI tarball
	drv       string // baked .drv path for the host `nix build`
	flakeAttr string // flake attr the container-build fallback builds
	// sandbox marks the Connector sandbox image, which is realized mid-run
	// while stdout carries the dispatch's own output, and outside the
	// pre-dispatch image_build state the daemon shows in slot status.
	sandbox bool
}

// label names the image in messages.
func (s imageSpec) label() string {
	if s.sandbox {
		return "Connector sandbox image"
	}
	return "spindrift image"
}

// out receives progress and the child commands' stdout: os.Stdout for the
// Box, os.Stderr for the sandbox. It reads the os var at call time so a test
// that swaps it sees the output.
func (s imageSpec) out() io.Writer {
	if s.sandbox {
		return os.Stderr
	}
	return os.Stdout
}

// reportBuild reports whether the cold build is reported to the daemon (as
// image_build_since in slot status) via report.ImageBuild; only the Box is.
func (s imageSpec) reportBuild() bool { return !s.sandbox }

// EnsureReady checks that the OCI image is present and builds it if not. The
// warm path returns before touching the lock; once absent, the lock is taken
// and presence re-checked, so a child that waited out the winner does not
// repeat the build, load and tag.
func (a *ociAdapter) EnsureReady() error {
	if a.imagePresent(a.boxImg.tag) {
		fmt.Printf("==> image '%s' already loaded\n", a.boxImg.tag)
		return nil
	}
	return a.realizeImage(a.boxImg)
}

// realizeImage is the cold path shared by the Box and the Connector sandbox:
// lock, re-probe, realize the derivation on the host, and fall back to a Nix
// builder container when the host has no Linux builder.
func (a *ociAdapter) realizeImage(img imageSpec) error {
	release := lockImage(img)
	defer release()

	if a.imagePresent(img.tag) {
		fmt.Fprintf(img.out(), "==> image '%s' already realized elsewhere; skipping the build\n", img.tag)
		return nil
	}

	// Only the cold path reports: a warm or sibling-realised run builds nothing,
	// so there is no "building image" state to show. The deferred finish clears
	// it on every exit, failures included.
	if img.reportBuild() {
		report.ImageBuild(report.ImageBuildStarted)
		defer report.ImageBuild(report.ImageBuildFinished)
	}

	fmt.Fprintf(img.out(), "==> image '%s' not found — building first\n", img.tag)

	// Tee stderr so a failure is both visible and inspectable below.
	var hostStderr bytes.Buffer
	nixBuild := execCommand("nix", "build", img.drv+"^*", "--no-link")
	nixBuild.Stdout = img.out()
	nixBuild.Stderr = io.MultiWriter(os.Stderr, &hostStderr)
	nixErr := nixBuild.Run()
	if nixErr == nil {
		fmt.Fprintln(img.out(), "==> realized image derivation on the host")
		return a.loadImage(img, img.archive)
	}

	// Only a missing builder justifies the container fallback: a genuine
	// derivation error is already on stderr, and a slow doomed retry buries it.
	if !isNoBuilderError(hostStderr.String()) {
		return fmt.Errorf("nix build of the %s failed: %w", img.label(), nixErr)
	}
	// The fallback mounts the working directory into a builder container,
	// which builderFallback = false opts out of.
	if a.noBuilderFallback {
		return fmt.Errorf("nix build of the %s failed with no Linux builder, and builderFallback = false skips the container build: %w", img.label(), nixErr)
	}

	if _, err := exec.LookPath(a.cli); err == nil {
		top, err := gitexec.IsCheckoutTop(a.pwd)
		if err != nil {
			return fmt.Errorf("nix build of the %s failed with no Linux builder (%v), and the container fallback could not check the working directory: %w", img.label(), nixErr, err)
		}
		if !top {
			return fmt.Errorf("nix build of the %s failed with no Linux builder, and the container fallback cannot run: working directory %s is not a git checkout, so there is no flake to mount and build from: %w", img.label(), a.pwd, nixErr)
		}
		return a.buildInContainer(img)
	}

	// Reachable only from `build`, which skips main.go's validate(); the
	// bootstrap commands (recover, dispatch, research, butler) call
	// validate() first, which guarantees the runtime, so the container
	// fallback above would have succeeded.
	fmt.Fprintf(os.Stderr, `==> cannot build the %s.

The image is a Linux (OCI) derivation, and this host can neither realize it
directly nor fall back to a container build:

  * No Linux builder: 'nix build' could not realize the image. On macOS, enable
    nix-darwin's 'nix.linux-builder.enable = true;', or point nix at a remote
    Linux builder via 'nix.buildMachines' / '--builders'.

  * No container runtime: '%s' was not found on PATH. Install it (or set
    'runtime = "docker"' in your mkHarness call) so 'build' can build the image
    inside an ephemeral Nix container.

Run 'build' from your Consumer flake's directory.
`, img.label(), a.cli)
	return fmt.Errorf("cannot build image: no Linux builder and no container runtime")
}

// isDigestPinned reports whether image is pinned by an immutable digest
// (@sha256:…) rather than a mutable tag like :latest.
func isDigestPinned(image string) bool {
	return strings.Contains(image, "@sha256:")
}

// isNoBuilderError reports whether nix stderr means a missing Linux builder
// rather than a genuine derivation error, which must be reported at once
// instead of triggering the container fallback.
func isNoBuilderError(stderr string) bool {
	return strings.Contains(stderr, "required to build") ||
		strings.Contains(stderr, "no build machines") ||
		strings.Contains(stderr, "Reason: platform mismatch")
}

// isTransientRegistryError reports whether stderr indicates a network hiccup,
// rate limit or 5xx reaching the registry rather than a genuine failure, so a
// caller can retry or skip (issue #2015). Only the integration test calls it,
// but it lives untagged so checks-inbox unit-tests it without a runtime.
func isTransientRegistryError(stderr string) bool {
	for _, s := range []string{
		"i/o timeout",
		"no such host",
		"connection refused",
		"TLS handshake timeout",
		"toomanyrequests",
		"invalid status code from registry 5",
	} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// isRuntimeUnusableError reports whether stderr means the low-level runtime
// (crun/runc) failed to start the container at all. requireRealOCI only probes
// `<cli> info`, so a broken runtime ("crun: unknown version specified") slips
// past that gate; the integration probes skip on it rather than fail, since a
// runtime that cannot start a container can never hide a hardening regression.
func isRuntimeUnusableError(stderr string) bool {
	return strings.Contains(stderr, "OCI runtime error")
}

func (a *ociAdapter) loadImage(img imageSpec, archive string) error {
	out, image := img.out(), img.tag
	fmt.Fprintf(out, "==> loading %s from %s\n", img.label(), archive)
	// Every archive names itself "<repo>:latest", shared by every Box of one
	// Driver, so loading it as-is and re-tagging that name could tag a sibling's
	// image. Load it untagged and tag the ID the runtime reports instead.
	src, err := untaggedArchive(archive)
	if err != nil {
		return fmt.Errorf("load failed: open archive: %w", err)
	}
	// os/exec does not close a non-File Stdin; closing unblocks the writer
	// goroutine (and its open file) if the CLI exits before reading it all.
	defer src.Close()
	var loaded bytes.Buffer
	load := exec.Command(a.cli, "load")
	load.Stdin = src
	load.Stdout = io.MultiWriter(out, &loaded)
	load.Stderr = os.Stderr
	if err := load.Run(); err != nil {
		return fmt.Errorf("load failed: %w", err)
	}
	id, err := loadedImageID(loaded.String())
	if err != nil {
		return fmt.Errorf("load failed: read image ID: %w", err)
	}
	// The image is untagged until here, so a host-side dangling-image prune in
	// this window can delete it and the tag then fails loudly.
	tag := exec.Command(a.cli, "tag", id, image)
	tag.Stdout = out
	tag.Stderr = os.Stderr
	if err := tag.Run(); err != nil {
		return fmt.Errorf("tag failed: %w", err)
	}
	fmt.Fprintf(out, "==> done: %s + %s\n", id, image)
	return nil
}

// gitSafeDirectoryPrelude marks the bind-mounted /workspace safe so Nix's
// libgit2 dubious-ownership guard accepts a host repo owned by a UID other
// than container-root. printf writes the config directly because the builder
// image need not carry a git CLI (issue #2196).
const gitSafeDirectoryPrelude = `export HOME=/build-output/home; ` +
	`mkdir -p "$HOME"; ` +
	`printf '[safe]\n\tdirectory = *\n\tdirectory = /workspace\n' > "$HOME/.gitconfig"`

// containerBuildCmd assembles the `sh -euc` command the Nix builder container
// runs to build the image and stage it for the host. Split out of
// buildInContainer so tests can check it without spawning docker/podman.
func containerBuildCmd(flakeImageAttr string) string {
	return gitSafeDirectoryPrelude + "; " + fmt.Sprintf(
		"nix --extra-experimental-features 'nix-command flakes' build '%s' --print-out-paths --no-link >/build-output/image-path && cp \"$(cat /build-output/image-path)\" /build-output/image.tar",
		flakeImageAttr,
	)
}

func (a *ociAdapter) buildInContainer(img imageSpec) error {
	// Stage under a temp dir so interruption never litters the consumer tree.
	tmpDir, err := os.MkdirTemp("", "spindrift-build-*")
	if err != nil {
		return fmt.Errorf("mktemp: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if !isDigestPinned(a.nixBuilderImage) {
		fmt.Fprintf(os.Stderr, "==> WARNING: nixBuilderImage %q is not digest-pinned; use @sha256:… for supply-chain safety\n", a.nixBuilderImage)
	}
	fmt.Fprintf(img.out(), "==> no host Linux builder; building the image inside a %s container\n", a.nixBuilderImage)
	fmt.Fprintf(img.out(), "    (reusing the '%s' volume for /nix so rebuilds are incremental)\n", a.nixVolume)

	shCmd := containerBuildCmd(img.flakeAttr)
	build := exec.Command(a.cli, "run", "--rm",
		"-v", a.nixVolume+":/nix",
		"-v", a.pwd+":/workspace",
		"-v", tmpDir+":/build-output",
		"-w", "/workspace",
		a.nixBuilderImage,
		"sh", "-euc", shCmd,
	)
	build.Stdout = img.out()
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "==> container build failed — see the %s output above.\n", a.cli)
		return fmt.Errorf("container build failed")
	}
	return a.loadImage(img, filepath.Join(tmpDir, "image.tar"))
}

// container is one inspectContainer observation: ID, status and creation
// time together, so a caller can classify and act from a single observation
// (see inspectContainer).
type container struct {
	id      string
	status  string
	created time.Time
}

// midCreationGrace bounds how long a non-terminal, non-running container
// (usually "created", between `podman run`'s create and start) counts as a
// sibling launcher's in-flight container rather than abandoned. create→start
// is sub-second and two minutes is far past it, so anything older was left by
// a launcher that died mid-create (issue #3633).
const midCreationGrace = 2 * time.Minute

// reapable reports whether c is safe to rm -f as of now. Terminal states
// always are; "running" never is; any other status only once it has outlived
// midCreationGrace, since it may belong to a sibling about to start it.
func (c container) reapable(now time.Time) bool {
	switch c.status {
	case "exited", "stopped", "dead":
		return true
	case "running":
		return false
	default:
		// A zero created (an unparseable timestamp) reads as arbitrarily old
		// and reaps, rather than wedging the issue permanently undispatchable.
		return now.Sub(c.created) > midCreationGrace
	}
}

// inspectContainer runs a single inspect and decodes it into a container, so
// Run, reap and Kill (via inspect) classify and act on one observation:
// acting on the ID it returns, never re-resolving the name, keeps a removal
// off a container a sibling launcher created in between (issue #3633). ok means the inspect
// succeeded, even if the body will not decode: reporting absent would send Run
// into the name collision. Podman and docker both emit Created as RFC3339Nano
// under `--format={{json .}}`.
func (a *ociAdapter) inspectContainer(name string) (container, bool) {
	c, ok, _ := a.inspect(name)
	return c, ok
}

// inspect is inspectContainer plus the one distinction its bool drops: err is
// non-nil when the inspect failed for a reason other than the container not
// existing (daemon unreachable, ...), so existence is unknown rather than
// absent. Run, reap and IsRunning treat that as absent; Kill must not, or it
// reports success over a Box that may still be running. Not-found is matched
// on stderr, not exit code: podman exits 125, docker 1.
func (a *ociAdapter) inspect(name string) (container, bool, error) {
	out, err := exec.Command(a.cli, "inspect", "--format={{json .}}", name).Output()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return container{}, false, err
		}
		stderr := strings.TrimSpace(string(ee.Stderr))
		if low := strings.ToLower(stderr); strings.Contains(low, "no such object") || strings.Contains(low, "no such container") {
			return container{}, false, nil
		}
		if stderr == "" {
			return container{}, false, err
		}
		return container{}, false, fmt.Errorf("%w: %s", err, stderr)
	}
	var raw struct {
		ID      string
		Created string
		State   struct {
			Status string
		}
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		fmt.Fprintf(os.Stderr, "==> WARNING: container %s: inspect output did not decode as JSON: %v\n", name, err)
		return container{}, true, nil
	}
	c := container{id: raw.ID, status: raw.State.Status}
	if t, err := time.Parse(time.RFC3339Nano, raw.Created); err == nil {
		c.created = t
	} else {
		fmt.Fprintf(os.Stderr, "==> WARNING: container %s: unparseable Created timestamp %q: %v\n", name, raw.Created, err)
	}
	return c, true, nil
}

// IsRunning reports whether a container named name exists, is not terminal,
// and — if not yet "running" — is still young enough that a sibling launcher
// could be mid-`podman run` with it (within midCreationGrace, issue #3633),
// so it may be owned by another launcher invocation. Absent or a failed
// inspect reports false.
func (a *ociAdapter) IsRunning(name string) bool {
	c, ok := a.inspectContainer(name)
	if !ok {
		return false
	}
	return !c.reapable(time.Now())
}

// ListRunning returns the names of every running container under this runtime,
// for reconcile and the Connector sandbox orphan sweep. Unlike IsRunning's
// not-terminal-and-not-too-young check, it omits a container still
// mid-creation.
func (a *ociAdapter) ListRunning() ([]string, error) {
	out, err := exec.Command(a.cli, "ps", "--filter", "status=running", "--format", "{{.Names}}").Output()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			names = append(names, line)
		}
	}
	return names, nil
}

// mountSpecs computes the host-to-box mounts for box, shared with the bwrap
// adapter; only the rendering below differs.
func (a *ociAdapter) mountSpecs(box runner.Box) []runner.MountSpec {
	return runner.BuildMountSpecs(a.mountParams, box)
}

// buildRunArgs assembles the argument slice for `podman/docker run`. Split out
// of Run so the arg construction can be tested without exec.
func (a *ociAdapter) buildRunArgs(box runner.Box) []string {
	return a.runArgs(box, "")
}

// runArgs is buildRunArgs with trustBundle, when non-empty, the host file
// bound read-only at runner.TrustBundleTarget: Run passes the composed bundle,
// the probe a marker file, and a Config Binding Box none.
func (a *ociAdapter) runArgs(box runner.Box, trustBundle string) []string {
	args := []string{"run", "--name", box.Name}
	if a.network.Arg != "" {
		args = append(args, "--network", a.network.Arg)
	}
	for k, v := range box.Env {
		if runner.IsOffArgvKey(k) {
			// Bare "-e KEY" forwards KEY's value from the CLI process's own
			// environment, which ociRunEnv sets, so the value never lands in
			// argv, where ps/proc exposes it to any local user for the
			// container's whole lifetime (issue #3111 finding A).
			args = append(args, "-e", k)
			continue
		}
		args = append(args, "-e", k+"="+v)
	}
	// Mount decisions are computed once in BuildMountSpecs, shared with the
	// bwrap adapter; OCI only renders each spec as a -v flag. The driver-cache
	// spec is scoped to the Driver's declared session-cache dir, never the
	// whole .claude, which would shadow the baked .claude/skills the image
	// ships.
	specs := a.mountSpecs(box)
	if trustBundle != "" {
		specs = append(specs, runner.MountSpec{Source: trustBundle, Target: runner.TrustBundleTarget, ReadOnly: true})
	}
	for _, m := range specs {
		if m.Message != "" {
			fmt.Print(m.Message)
		}
		dst := m.Target
		if m.ReadOnly {
			dst += ":ro"
		}
		args = append(args, "-v", m.Source+":"+dst)
	}
	// A TCP-transport Box may need an explicit host-gateway mapping to resolve
	// its listener's host on plain Linux docker. Never unconditional: on a
	// VM-backed runtime (Docker Desktop, Rancher Desktop/Lima) the mapping
	// overrides the real host with the in-VM bridge gateway (issue #3111).
	// addHostTargets covers the registry proxy and the Signal socket (issue
	// #3725), since either alone can leave box.RegistryProxy zero.
	for _, host := range addHostTargets(box) {
		args = append(args, "--add-host", host+":host-gateway")
	}
	for _, host := range box.Intercept.RouteHosts {
		args = append(args, "--add-host", host+":127.0.0.1")
	}
	if box.Intercept.On() {
		args = append(args, "--sysctl", fmt.Sprintf("%s=%d", runner.PortFloorSysctl, runner.InterceptPortFloor))
	}
	args = append(args, hardeningArgs...)
	if a.pidsLimit != "" {
		args = append(args, "--pids-limit="+a.pidsLimit)
	}
	if a.memoryLimit != "" {
		args = append(args, "--memory="+a.memoryLimit)
	}
	args = append(args, a.boxImg.tag, "/agent/entrypoint.sh")
	return args
}

// hardeningArgs are applied unconditionally, so no consumer knob can weaken a
// sandbox.
var hardeningArgs = []string{"--cap-drop=all", "--security-opt=no-new-privileges"}

// buildSandboxArgs assembles `run` for the Connector sandbox. It shares no
// Box state: no network config, env, mounts or add-host, and no -t, which
// would corrupt the binary frame stream. image is a sha256: reference the
// runtime's `run` resolves locally (see sandboxImageID): a loaded archive has
// no registry digest, and --pull=never keeps the runtime from ever fetching
// the sandbox image.
func (a *ociAdapter) buildSandboxArgs(name, image string) []string {
	args := []string{"run", "-i", "--rm", "--name", name, "--network=none", "--pull=never"}
	args = append(args, hardeningArgs...)
	return append(args, "--read-only", "--pids-limit="+runner.SandboxPidsLimit, "--memory="+runner.SandboxMemoryLimit, image)
}

// sandboxImageID returns the sha256:<hex> reference `run` resolves for the
// local sandbox image. podman's {{.Id}} prints the hex bare, docker's with the
// sha256: prefix. nerdctl's {{.Id}} is the image config digest, which its `run`
// cannot look up (it matches the containerd target digest), so under nerdctl
// inspect the target digest instead.
func (a *ociAdapter) sandboxImageID() (string, error) {
	args := []string{"image", "inspect", "--format", "{{.Id}}", a.sandboxImg.tag}
	if a.cli == "nerdctl" {
		args = []string{"image", "inspect", "--mode=native", "--format", "{{.Image.Target.Digest}}", a.sandboxImg.tag}
	}
	out, err := exec.Command(a.cli, args...).Output()
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return "", errors.New("the runtime reported no image ID")
	}
	return "sha256:" + strings.TrimPrefix(id, "sha256:"), nil
}

// ensureSandboxImage returns the sandbox image's ID, loading the image exactly
// as EnsureReady loads the Box image when absent (realizeImage: lock, host
// build or container-build fallback, load, re-tag), minus the image_build
// report.
func (a *ociAdapter) ensureSandboxImage() (string, error) {
	if a.sandboxImg.tag == "" {
		return "", errors.New("no Connector sandbox image in the input document")
	}
	if id, err := a.sandboxImageID(); err == nil {
		return id, nil
	}
	if a.noBuild {
		return "", fmt.Errorf("the Connector sandbox image %s is absent and --no-build forbids building it; run `spindrift build` to make it ready", a.sandboxImg.tag)
	}
	if err := a.realizeImage(a.sandboxImg); err != nil {
		return "", err
	}
	id, err := a.sandboxImageID()
	if err != nil {
		return "", fmt.Errorf("Connector sandbox image %s is not in the %s image store after realizing it: %w", a.sandboxImg.tag, a.cli, err)
	}
	return id, nil
}

// StartConnectorSandbox runs the Connector sandbox image detached from any
// terminal, with stdin and stdout piped to the caller.
func (a *ociAdapter) StartConnectorSandbox(name string) (runner.ConnectorSandbox, error) {
	image, err := a.ensureSandboxImage()
	if err != nil {
		return runner.ConnectorSandbox{}, err
	}
	cmd := exec.Command(a.cli, a.buildSandboxArgs(name, image)...)
	// Own process group: a terminal Ctrl-C must not reach the sandbox before
	// settle (issue #7302).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return runner.ConnectorSandbox{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return runner.ConnectorSandbox{}, err
	}
	stderr := &runner.BoundedWriter{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return runner.ConnectorSandbox{}, fmt.Errorf("start %s: %w", a.cli, err)
	}
	return runner.ConnectorSandbox{Stdin: stdin, Stdout: stdout, Wait: cmd.Wait, Stderr: stderr.String}, nil
}

// probeSocketDir returns a fresh directory for the throwaway probe socket.
func probeSocketDir() (string, error) {
	return socketBaseTempDir("spindrift-registry-probe-*", "registry proxy probe dir")
}

// socketBaseTempDir makes a fresh directory from pattern in the base a socket
// dir gets: os.TempDir(), falling back to /tmp when that base would overflow
// AF_UNIX's sun_path limit (issue #3077), as macOS's per-user $TMPDIR under nix
// develop's nix-shell.XXXXXX/ prefix does. The trust bundle dirs use it too,
// because that base is the one known to work with runtimes that reject the
// default temp dir. The fallback duplicates dispatch.registryProxySocketDir
// because runner cannot import dispatch.
func socketBaseTempDir(pattern, what string) (string, error) {
	dir, err := os.MkdirTemp("", pattern)
	if err != nil {
		return "", fmt.Errorf("mktemp %s: %w", what, err)
	}
	if !unixsocket.TooLong(filepath.Join(dir, "probe.sock")) {
		return dir, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("remove over-long %s: %w", what, err)
	}
	// A too-long path from this fallback is net.Listen's error to raise, not
	// this function's.
	dir, err = os.MkdirTemp("/tmp", pattern)
	if err != nil {
		return "", fmt.Errorf("mktemp %s under /tmp: %w", what, err)
	}
	return dir, nil
}

// hostGatewayHostname returns the hostname a Box resolves to reach the
// launcher's loopback interface over TCP (issue #3111). podman has its own
// convention; nerdctl follows docker's host.docker.internal.
func hostGatewayHostname(cli string) string {
	if cli == cliPodman {
		return "host.containers.internal"
	}
	return "host.docker.internal"
}

// noHostLoopbackNetwork returns the `--network` value that denies a Box the
// host-loopback route under NETWORK_MODE=no-host-loopback. docker/nerdctl
// render "bridge", their own default, so only podman's pasta without --map-gw
// denies it.
func noHostLoopbackNetwork(cli string) string {
	if cli == cliPodman {
		return "pasta"
	}
	return "bridge"
}

// probeArgsFromRunArgs strips buildRunArgs' trailing "<image> <entrypoint>"
// pair off full, leaving the mount, network and hardening flags a throwaway
// probe reuses verbatim. It is the only place coupled to that trailing shape.
func probeArgsFromRunArgs(full []string) []string {
	return full[1 : len(full)-2]
}

// registryProbeEntrypoint replaces the image's own /bin/bash entrypoint for
// throwaway probe containers. Under bash the probe verb resolves to the Go
// binary on PATH and bash exits 126 reading an ELF file as a script, which is
// neither reserved verdict code, so RegistryProxyTransport would read every
// probe as an infrastructure failure and abort before any Box log exists.
const registryProbeEntrypoint = "driver-exec"

// registrySocketProbeArgs assembles the run args for a throwaway container
// that checks whether hostSocketPath reaches the guest as a connectable unix
// socket. Reusing buildRunArgs sandboxes the probe exactly like a real Box;
// --rm is added because a probe must leave no stopped container behind, unlike
// a real Box, which the caller reaps explicitly.
func (a *ociAdapter) registrySocketProbeArgs(hostSocketPath, containerName string) []string {
	box := runner.Box{Name: containerName, Sockets: []runner.SocketMount{{Source: hostSocketPath, Target: runner.RegistryProxySocketTarget}}}
	full := a.buildRunArgs(box)
	args := append([]string{full[0], "--rm", "--entrypoint", registryProbeEntrypoint}, probeArgsFromRunArgs(full)...)
	return append(args, a.boxImg.tag, "probe-registry-socket", "-path", runner.RegistryProxySocketTarget)
}

// registryTCPProbeArgs assembles the run args for a throwaway container that
// checks whether the launcher's TCP fallback listener at host:port is
// reachable from the guest over the --add-host host-gateway route (issue #3111
// finding B). Setting a TCP Endpoint on the throwaway Box fires buildRunArgs'
// own --add-host branch, wiring the probe like a real TCP-transport Box.
func (a *ociAdapter) registryTCPProbeArgs(host string, port int, containerName string, addHost bool) []string {
	box := runner.Box{Name: containerName, RegistryProxy: runner.RegistryProxyLocation{Endpoint: registrymanifest.NewTCPEndpoint(host, ""), TCPAddHost: addHost}}
	full := a.buildRunArgs(box)
	args := append([]string{full[0], "--rm", "--entrypoint", registryProbeEntrypoint}, probeArgsFromRunArgs(full)...)
	return append(args, a.boxImg.tag, "probe-registry-tcp", "-host", host, "-port", strconv.Itoa(port))
}

// cliWaitDelay bounds Cmd.WaitDelay for this package's container-CLI
// shell-outs. A killed CLI's grandchild can hold the output pipe open past the
// context deadline, and Go kills only the direct child, so without WaitDelay
// CombinedOutput blocks until that grandchild exits. ErrWaitDelay means the CLI
// itself exited 0.
const cliWaitDelay = time.Second

// registryProxyProbeTimeout bounds one throwaway probe container's start,
// probe and exit, never a real Box's runtime, so a wedged container daemon
// fails the probe in seconds instead of hanging every registry-proxy dispatch
// (issue #3111). A var, not a const, so tests can shorten it.
var registryProxyProbeTimeout = 30 * time.Second

// RegistryProxyTransport reports this runtime's registry-proxy transport
// decision, reading the on-disk cache before a live probe that costs up to four
// throwaway containers (issue #3113). The cache replays only a verdict from
// probeRegistryProxyTransport under the same runtime+image+networkMode key, so
// dispatch and the doctor row (#3114) agree; an error is never cached.
func (a *ociAdapter) RegistryProxyTransport() (registrymanifest.Endpoint, bool, error) {
	key := registryProbeCacheKey{runtime: a.cli, image: a.boxImg.tag, networkMode: a.network.Mode}
	if endpoint, tcpAddHost, ok := loadRegistryProbeCache(a.pwd, key); ok {
		return endpoint, tcpAddHost, nil
	}

	endpoint, tcpAddHost, err := a.probeRegistryProxyTransport()
	if err != nil {
		return registrymanifest.Endpoint{}, false, err
	}
	// An unwritable .spindrift dir must degrade to probing every time, never
	// fail a dispatch that would otherwise have succeeded.
	_ = storeRegistryProbeCache(a.pwd, key, endpoint, tcpAddHost)
	return endpoint, tcpAddHost, nil
}

// runRegistrySocketProbe runs one throwaway probe container and reads its exit
// code as a verdict. hostSocketPath == "" is the control probe: with nothing to
// mount, candidateSocketMount drops the socket flag. It mints its own timeout
// and container name so socket and control probes each get a full budget. Only
// a reserved code returns nil; every other outcome wraps errProbeNoVerdict.
func (a *ociAdapter) runRegistrySocketProbe(hostSocketPath string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), registryProxyProbeTimeout)
	defer cancel()

	containerName := fmt.Sprintf("spindrift-registry-probe-%d-%d", os.Getpid(), time.Now().UnixNano())
	args := a.registrySocketProbeArgs(hostSocketPath, containerName)
	cmd := exec.CommandContext(ctx, a.cli, args...)
	cmd.WaitDelay = cliWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return 0, fmt.Errorf("registry proxy transport probe: %s: timed out after %s: %s: %w", a.cli, registryProxyProbeTimeout, out, errProbeNoVerdict)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			switch exitErr.ExitCode() {
			case registryprobe.ExitCapable:
				return registryprobe.ExitCapable, nil
			case registryprobe.ExitIncapable:
				return registryprobe.ExitIncapable, nil
			default:
				return 0, fmt.Errorf("registry proxy transport probe: %s: probe container exited %d, want %d (capable) or %d (incapable) -- possible launcher/image version mismatch: %s: %w", a.cli, exitErr.ExitCode(), registryprobe.ExitCapable, registryprobe.ExitIncapable, out, errProbeNoVerdict)
			}
		}
		return 0, fmt.Errorf("registry proxy transport probe: %s: %w: %s: %w", a.cli, err, out, errProbeNoVerdict)
	}
	// Exit 0 is not registryprobe.ExitCapable: only that reserved code is the
	// capable verdict (issue #3120), so a clean exit is no verdict either.
	return 0, fmt.Errorf("registry proxy transport probe: %s: probe container exited 0, want %d (capable) or %d (incapable) -- possible launcher/image version mismatch: %w", a.cli, registryprobe.ExitCapable, registryprobe.ExitIncapable, errProbeNoVerdict)
}

// controlProbeNoSocket is the hostSocketPath that selects the control probe:
// with nothing to mount, candidateSocketMount skips the socket mount entirely.
const controlProbeNoSocket = ""

// probeRegistryProxyTransport probes the runtime live: it listens on a
// throwaway unix socket and reads a probe container's reserved exit code as the
// verdict. A no-verdict result triggers one control probe with nothing mounted,
// since some runtimes reject the socket mount before the container ever runs
// (Rancher Desktop with virtiofs exits 125 before start, issue #3466).
func (a *ociAdapter) probeRegistryProxyTransport() (registrymanifest.Endpoint, bool, error) {
	probeDir, err := probeSocketDir()
	if err != nil {
		return registrymanifest.Endpoint{}, false, fmt.Errorf("registry proxy transport probe: %w", err)
	}
	defer os.RemoveAll(probeDir)

	probeSocketPath := filepath.Join(probeDir, "probe.sock")
	listener, err := net.Listen("unix", probeSocketPath)
	if err != nil {
		return registrymanifest.Endpoint{}, false, fmt.Errorf("registry proxy transport probe: listen on %s: %w", probeSocketPath, err)
	}
	defer listener.Close()
	panicguard.Go(func() {
		conn, err := listener.Accept()
		if err == nil {
			conn.Close()
		}
	})

	exitCode, socketErr := a.runRegistrySocketProbe(probeSocketPath)
	if socketErr != nil {
		controlExit, controlErr := a.runRegistrySocketProbe(controlProbeNoSocket)
		if controlErr != nil {
			return registrymanifest.Endpoint{}, false, fmt.Errorf("%w; control probe without the socket mount also produced no verdict: %w", socketErr, controlErr)
		}
		if controlExit == registryprobe.ExitCapable {
			return registrymanifest.Endpoint{}, false, fmt.Errorf("registry proxy transport probe: %s: control probe without the socket mount unexpectedly reported capable (exit %d), which should be impossible with nothing mounted", a.cli, registryprobe.ExitCapable)
		}
		exitCode = controlExit
	}

	// The no-verdict branch above already returned, so exitCode is one of the
	// two reserved codes.
	if exitCode == registryprobe.ExitCapable {
		// Path is left unset; the caller mints the real per-Box socket path
		// once it knows the transport decision.
		return registrymanifest.NewUnixEndpoint(""), false, nil
	}
	if a.network.Mode.DeniesHostLoopback() {
		// Falling back silently would either leave a pasta Box unable to
		// reach the proxy with no diagnostic, or wire a host-loopback route
		// the operator's NETWORK_MODE explicitly denied (issue #3111
		// finding B).
		return registrymanifest.Endpoint{}, false, fmt.Errorf("registry proxy transport probe: %s: socket transport unavailable and NETWORK_MODE=%s denies the host-loopback route the TCP fallback requires", a.cli, a.network.Mode)
	}
	host := hostGatewayHostname(a.cli)
	addHost, err := a.probeRegistryTCPReachable(host)
	if err != nil {
		return registrymanifest.Endpoint{}, false, err
	}
	// Port is left unset; the caller binds the real listener and learns the
	// ephemeral port after this call returns.
	return registrymanifest.NewTCPEndpoint(host, ""), addHost, nil
}

// probeRegistryTCPReachable reports whether host is reachable from a guest and
// which --add-host wiring gets it there. The runtime's own resolution is tried
// FIRST because the mapping is not additive: on a VM-backed runtime it replaces
// a working route to the real host with the in-VM bridge gateway. A no-verdict
// first sub-probe short-circuits, since that route was never tested (#3120).
func (a *ociAdapter) probeRegistryTCPReachable(host string) (bool, error) {
	withoutErr := a.probeRegistryTCPOnce(host, false)
	if withoutErr == nil {
		return false, nil
	}
	if errors.Is(withoutErr, errProbeNoVerdict) {
		return false, withoutErr
	}
	withErr := a.probeRegistryTCPOnce(host, true)
	if withErr == nil {
		return true, nil
	}
	if errors.Is(withErr, errProbeNoVerdict) {
		return false, withErr
	}
	return false, fmt.Errorf("registry proxy transport probe: %s: host %s is unreachable from the guest both with and without an --add-host host-gateway mapping; without: %v; with: %v", a.cli, host, withoutErr, withErr)
}

// errProbeNoVerdict is wrapped as the last %w of every error meaning the route
// was never actually tested, as opposed to tested and found unreachable.
// probeRegistryTCPReachable tells the two apart with errors.Is (issue #3120).
var errProbeNoVerdict = errors.New("no probe verdict")

// listenTCPProbe binds the throwaway TCP listener the probe container dials
// back into; a var so a test can force the bind to fail without exhausting
// file descriptors (issue #3120). It binds every interface like the real
// listeners, the registry proxy and Signal socket (issue #3772), so the probe
// tests the route they serve; it only accepts and closes, carrying no secret.
var listenTCPProbe = func() (net.Listener, error) {
	return net.Listen("tcp", "0.0.0.0:0")
}

// probeRegistryTCPOnce runs one throwaway container verifying that the route to
// host actually reaches the launcher (issue #3111 finding B): a plain Linux
// docker bridge resolves host-gateway to the bridge IP, and a remote daemon
// runs on another machine entirely, so trusting the fallback unconfirmed would
// strand the Box. ExitIncapable is an error here: no fallback is left.
func (a *ociAdapter) probeRegistryTCPOnce(host string, addHost bool) error {
	listener, err := listenTCPProbe()
	if err != nil {
		// A listener that never bound means nothing was ever dialled: the
		// route is untested, not tested and unreachable (issue #3120).
		return fmt.Errorf("registry proxy transport probe: tcp-reachability sub-probe: listen: %w: %w", err, errProbeNoVerdict)
	}
	defer listener.Close()
	panicguard.Go(func() {
		conn, err := listener.Accept()
		if err == nil {
			conn.Close()
		}
	})

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return fmt.Errorf("registry proxy transport probe: tcp-reachability sub-probe: listener address %v is not a *net.TCPAddr: %w", listener.Addr(), errProbeNoVerdict)
	}

	ctx, cancel := context.WithTimeout(context.Background(), registryProxyProbeTimeout)
	defer cancel()

	containerName := fmt.Sprintf("spindrift-registry-tcp-probe-%d-%d", os.Getpid(), time.Now().UnixNano())
	args := a.registryTCPProbeArgs(host, tcpAddr.Port, containerName, addHost)
	cmd := exec.CommandContext(ctx, a.cli, args...)
	cmd.WaitDelay = cliWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("registry proxy transport probe: %s: tcp-reachability sub-probe timed out after %s: %s: %w", a.cli, registryProxyProbeTimeout, out, errProbeNoVerdict)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			switch exitErr.ExitCode() {
			case registryprobe.ExitCapable:
				return nil
			case registryprobe.ExitIncapable:
				return fmt.Errorf("registry proxy transport probe: %s: host %s is not reachable from the guest (add-host=%t): %s", a.cli, host, addHost, out)
			default:
				return fmt.Errorf("registry proxy transport probe: %s: tcp-reachability sub-probe container exited %d, want %d (capable) or %d (incapable) -- possible launcher/image version mismatch: %s: %w", a.cli, exitErr.ExitCode(), registryprobe.ExitCapable, registryprobe.ExitIncapable, out, errProbeNoVerdict)
			}
		}
		return fmt.Errorf("registry proxy transport probe: %s: tcp-reachability sub-probe: %w: %s: %w", a.cli, err, out, errProbeNoVerdict)
	}
	// Exit 0 is not registryprobe.ExitCapable: only that reserved code is the
	// reachable verdict (issue #3120), so a clean exit is no verdict either.
	return fmt.Errorf("registry proxy transport probe: %s: tcp-reachability sub-probe container exited 0, want %d (capable) or %d (incapable) -- possible launcher/image version mismatch: %w", a.cli, registryprobe.ExitCapable, registryprobe.ExitIncapable, errProbeNoVerdict)
}

// orphanedRebaseDirAge is generous because forge.Rebase's clone and sync are
// unbounded; a killed launcher's leftover just lingers a day longer. The dir's
// mtime is roughly when the clone started, not its last activity (writes under
// .git/ do not touch it), so it is not a liveness signal.
const orphanedRebaseDirAge = 24 * time.Hour

// rebaseTempRoot is where forge.Rebase makes its clones; a var so this
// package's tests can keep Run's reap out of the shared temp dir.
var rebaseTempRoot = os.TempDir

// orphanedTempDirPrefixes name the dirs a killed launcher leaves behind:
// forge.Rebase's clones and this package's trust bundle and probe dirs.
var orphanedTempDirPrefixes = []string{"spindrift-rebase-", "spindrift-trust-"}

// reapOrphanedTempDirs removes leftover spindrift-rebase-* and
// spindrift-trust-* directories in root. Both are cleaned up with defer, which
// a killed launcher skips. It only takes dirs older than orphanedRebaseDirAge:
// root is shared, so a concurrent launcher's live dirs also live there (issue
// #4658). A trust dir that fell back to /tmp (a $TMPDIR too long for a socket
// path) is not reaped.
func reapOrphanedTempDirs(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !slices.ContainsFunc(orphanedTempDirPrefixes, func(p string) bool { return strings.HasPrefix(e.Name(), p) }) {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < orphanedRebaseDirAge {
			continue
		}
		path := filepath.Join(root, e.Name())
		if err := os.RemoveAll(path); err == nil {
			fmt.Printf("==> reaped orphaned temp dir: %s\n", path)
		}
	}
}

// ociRunEnv returns the environment the docker/podman CLI itself runs with:
// os.Environ() plus each OffArgvKeys value present in boxEnv. The CLI needs its
// own ambient PATH to run at all, so this extends os.Environ() rather than
// replacing it as bwrap's allowlist-only resolvedRunEnv does. The appended
// values exist only for buildRunArgs' bare "-e KEY" entries to forward.
func ociRunEnv(boxEnv map[string]string) []string {
	keys := runner.OffArgvKeys()
	env := os.Environ()
	for _, k := range keys {
		if v, ok := boxEnv[k]; ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Run launches a single issue into a podman/docker container.
func (a *ociAdapter) Run(box runner.Box) error {
	if err := box.Intercept.Validate(); err != nil {
		return err
	}
	if box.Intercept.On() && (a.network.Arg == "host" || strings.HasPrefix(a.network.Arg, "container:")) {
		return fmt.Errorf("intercept: --network %s shares another network namespace, so the Box's unprivileged-port floor cannot be lowered to %d; Intercept Binding needs a network of its own (unset PODMAN_NETWORK)", a.network.Arg, runner.InterceptPortFloor)
	}
	reapOrphanedTempDirs(rebaseTempRoot())
	// Never touch a live container: a concurrent launcher may own one still
	// within midCreationGrace, and a force-remove would silently destroy its
	// run; it would also collide on the name, so report ErrAlreadyRunning
	// (issues #562, #3633). The removal below targets the observed ID.
	c, ok := a.inspectContainer(box.Name)
	if ok {
		if !c.reapable(time.Now()) {
			return runner.ErrAlreadyRunning
		}
		_ = a.remove(c)
	}

	// After the live-container check, so a Box that is already running never
	// pays for a probe; before the run, so a runtime that rejects the bundle
	// mount fails the launch with a clear message instead of a half-started Box.
	var trustBundle string
	if box.Intercept.On() {
		file, dir, err := a.writeTrustBundle(box)
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		trustBundle = file
	}

	out := box.Output
	if out == nil {
		out = io.Discard
	}

	// A lost create race: our inspect missed the container, but the runtime
	// refuses the taken name (issue #3633). Retain a bounded head of the
	// output to check for that refusal, never removing by name, which would
	// race a sibling's in-flight create.
	head := &headTee{w: out, limit: collisionHeadLimit}
	cmd := exec.Command(a.cli, a.runArgs(box, trustBundle)...)
	cmd.Env = ociRunEnv(box.Env)
	cmd.Stdout = head
	cmd.Stderr = head
	err := cmd.Run()
	// Collision text alone is not proof: the Box's transcript flows through
	// this tee and may echo an untrusted comment quoting the refusal. Only a
	// fresh inspect finding the name held by a live container proves it; a
	// Box that started and failed leaves its container exited or gone, so it
	// reaps through to RunError (issue #3633).
	if err != nil && looksLikeNameCollision(head.String(), box.Name) {
		if c, ok := a.inspectContainer(box.Name); ok && !c.reapable(time.Now()) {
			return runner.ErrAlreadyRunning
		}
	}
	if reapAfterSuccess(err) {
		a.reap(box.Name)
	}
	return runner.AsRunError(err)
}

// collisionHeadLimit bounds headTee's retained prefix: enough to hold the
// runtime's pre-launch name-collision refusal line, small enough that
// retaining it costs nothing.
const collisionHeadLimit = 4096

// headTee forwards every write to w unchanged while retaining up to limit
// bytes of what passed through, for post-hoc inspection (e.g. matching the
// runtime's name-collision refusal, which it prints before any Box output).
type headTee struct {
	w     io.Writer
	limit int
	head  bytes.Buffer
}

func (h *headTee) Write(p []byte) (int, error) {
	if room := h.limit - h.head.Len(); room > 0 {
		n := room
		if n > len(p) {
			n = len(p)
		}
		h.head.Write(p[:n])
	}
	return h.w.Write(p)
}

// String returns the retained head: the prefix, not the tail as
// BoundedWriter keeps, because the runtime's refusal prints first.
func (h *headTee) String() string {
	return h.head.String()
}

// looksLikeNameCollision reports whether out could be the runtime refusing to
// create a container named name: podman and docker both print "is already in
// use" and the name. It is only a pre-filter over Box-controlled text; Run
// never treats it as proof.
func looksLikeNameCollision(out, name string) bool {
	return strings.Contains(out, "is already in use") && strings.Contains(out, name)
}

// reapAfterSuccess reports whether to reap the container after cmd.Run. Any
// non-nil error retains it so a human can recover locally.
func reapAfterSuccess(err error) bool {
	return err == nil
}

// reap removes a named container (best-effort). Never removes a live
// container — one another launcher may own, per the same not-terminal-and-
// not-too-young check as IsRunning (issue #3633) — and removes only the ID
// inspectContainer observed (see its doc comment).
func (a *ociAdapter) reap(name string) {
	c, ok := a.inspectContainer(name)
	if ok && c.reapable(time.Now()) {
		_ = a.remove(c)
	}
}

// removeHostTreeTimeout bounds the `podman unshare rm -rf` fallback so a stuck
// removal cannot hang Dispatch.Close or Factory.Cleanup. A var so tests can
// shorten it.
var removeHostTreeTimeout = 2 * time.Minute

// RemoveHostTree removes path, falling back to `podman unshare rm -rf` when
// the plain removal fails. Rootless podman remaps the Box's uid to a host
// subuid, so subdirs the Box created are not removable by the invoking user;
// unshare runs rm as root of the user's own namespace, which owns them.
// Docker has no equivalent, so its RemoveAll error is returned unchanged.
func (a *ociAdapter) RemoveHostTree(path string) error {
	err := os.RemoveAll(path)
	if err == nil || a.cli != cliPodman {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), removeHostTreeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.cli, "unshare", "rm", "-rf", "--", path)
	cmd.WaitDelay = cliWaitDelay
	if out, uerr := cmd.CombinedOutput(); uerr != nil && !errors.Is(uerr, exec.ErrWaitDelay) {
		return fmt.Errorf("%w; podman unshare rm: %v: %s", err, uerr, strings.TrimSpace(string(out)))
	}
	return nil
}

// Kill force-stops and removes name once confirmed to exist. Unlike reap it
// is unconditional (Reclaim, ADR 0024, issue #649, removes a live container
// too), but it still removes the ID inspect observed, not the name. A
// container confirmed absent is not an error: the common settle-phase case,
// where Run's reap already removed the Box. An inspect that could not tell, or found no ID to
// remove, is an error: nil would let Reclaim report a live Box as reclaimed.
func (a *ociAdapter) Kill(name string) error {
	c, ok, err := a.inspect(name)
	if err != nil {
		return fmt.Errorf("kill %s: could not determine whether the container exists: %w", name, err)
	}
	if !ok {
		return nil
	}
	if c.id == "" {
		return fmt.Errorf("kill %s: inspect found the container but yielded no ID to remove; nothing removed", name)
	}
	return a.remove(c)
}

// remove force-removes an observed container by ID, the single removal path
// behind Run, reap and Kill. With no ID (an undecodable inspect) it removes
// nothing rather than race a sibling's create by name, leaving Run's
// name-collision path to report ErrAlreadyRunning, which skips the issue
// rather than failing it (issue #3633).
func (a *ociAdapter) remove(c container) error {
	if c.id == "" {
		return nil
	}
	return exec.Command(a.cli, "rm", "-f", c.id).Run()
}

// addHostTargets returns the distinct TCP hosts needing an explicit
// --add-host <host>:host-gateway mapping, in registry-proxy-then-Signal-socket
// order, skipping a duplicate when both resolve to the same host (they share
// one transport verdict, so that is the normal TCP case).
func addHostTargets(box runner.Box) []string {
	var hosts []string
	add := func(want bool, host string) {
		if !want {
			return
		}
		for _, h := range hosts {
			if h == host {
				return
			}
		}
		hosts = append(hosts, host)
	}
	add(box.RegistryProxy.TCPAddHost, box.RegistryProxy.Endpoint.Host())
	add(box.SignalSocket.TCPAddHost, box.SignalSocket.Endpoint.Host())
	return hosts
}
