package bwrap

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
	"spindrift.dev/launcher/internal/runner/runnertest/contract"
)

func TestRenderingContract(t *testing.T) {
	contract.Rendering(t, &bwrapRenderingHarness{})
}

// The adapter's baked closure, which the decoder compares a launch against to
// tell "no generation bound" from "the baked one".
const (
	bakedAgentFiles    = "/nix/store/baked-agent-files"
	bakedNixConfigFile = "/nix/store/baked-nix-conf"
	bakedGeneration    = "baked-gen"
)

// bwrapRenderingHarness carries the last Render's /etc/hosts and trust bundle
// content, which Run removes with its etc dir before Decode runs: Decode reads
// only argv. agentEnv is the baked agentEnv, a real directory so the adapter
// can read the image roots under it.
type bwrapRenderingHarness struct {
	hosts    string
	bundle   []byte
	agentEnv string
}

// imageRoots is what the fake agentEnv holds as the image's public roots.
const imageRoots = "contract-image-roots\n"

func (h *bwrapRenderingHarness) ImageRoots() []byte { return []byte(imageRoots) }

// snapshotShell copies the files the launch binds at /etc/hosts and at
// runner.TrustBundleTarget into the fake CLI's dir while it runs, since Run
// removes them on return.
const (
	hostsSnapshot  = "hosts.snapshot"
	bundleSnapshot = "bundle.snapshot"
	snapshotShell  = `prev=; for a in "$@"; do [ "$a" = /etc/hosts ] && cp "$prev" ` + hostsSnapshot +
		`; [ "$a" = ` + runner.TrustBundleTarget + ` ] && cp "$prev" ` + bundleSnapshot + `; prev=$a; done`
)

func (h *bwrapRenderingHarness) Family() string { return runner.KindBwrap }

// Baked is what a launch renders whatever the Box. nix.conf and resolv.conf
// are conditional in the adapter, but Render sets nixConfigFile and stubs
// statResolvConf, so both are baked here. Values vary per generation and run,
// so only keys and targets are named.
func (h *bwrapRenderingHarness) Baked(l contract.Launch) contract.BakedSet {
	baked := contract.BakedSet{
		EnvKeys:      []string{"HOME", "PATH", "PREFETCH", "SSL_CERT_FILE", "GIT_SSL_CAINFO"},
		MountTargets: []string{"/nix/store", "/etc/passwd", "/etc/group", "/etc/nix/nix.conf", "/bin", "/agent", "/home-agent-staged"},
	}
	if l.Network != runner.NetworkModeNone {
		baked.MountTargets = append(baked.MountTargets, "/etc/resolv.conf")
	}
	// Absent when Intercept is off, so the off row proves no /etc/hosts bind.
	if l.Box.Intercept.On() {
		baked.MountTargets = append(baked.MountTargets, "/etc/hosts")
	}
	return baked
}

func (h *bwrapRenderingHarness) Render(t *testing.T, l contract.Launch) []string {
	t.Helper()
	script, dir := runnertest.NewFakeCLI(t, runnertest.Call{Stdout: contract.Stdout, Shell: snapshotShell})

	// Whichever program Run picks (bwrap, or pasta wrapping bwrap) runs the fake.
	origExec := execCommand
	t.Cleanup(func() { execCommand = origExec })
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(script, args...) }

	// An erroring self-cgroup read makes provisionCgroup warn and skip, so Run
	// never touches the real cgroupfs or attempts CLONE_INTO_CGROUP.
	origSelf := readSelfCgroup
	t.Cleanup(func() { readSelfCgroup = origSelf })
	readSelfCgroup = func() (string, error) { return "", errors.New("no cgroup in contract test") }
	t.Cleanup(stubResolvConfPresent())

	h.agentEnv = t.TempDir()
	rootsFile := filepath.Join(h.agentEnv, runner.ImageRootsPath)
	if err := os.MkdirAll(filepath.Dir(rootsFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rootsFile, h.ImageRoots(), 0o644); err != nil {
		t.Fatal(err)
	}

	// Run locks the generation it mounts and writes a missing current-version
	// snapshot, so each carries a db-1-1 (the stubbed host version) db.sqlite.
	snapshotRoot := t.TempDir()
	dirs := []string{bakedGeneration}
	if g := l.Box.ClosureGeneration; g != nil {
		dirs = append(dirs, g.Generation)
	}
	for _, d := range dirs {
		seedSnapshot(t, snapshotDBPath(snapshotVersionDir(filepath.Join(snapshotRoot, d), testHostVersion)), "snapshot")
	}

	r, err := New(
		runner.Config{
			NetworkMode: l.Network,
			MountParams: runner.MountParams{DriverSessionCacheDir: runnertest.DriverSessionCacheTarget},
		},
		inputdoc.BwrapArtifacts{
			AgentFiles:    inputdoc.ValueOf(bakedAgentFiles),
			AgentEnv:      inputdoc.ValueOf(h.agentEnv),
			PasswdFile:    inputdoc.ValueOf("/nix/store/contract-passwd"),
			GroupFile:     inputdoc.ValueOf("/nix/store/contract-group"),
			BakedPrefetch: inputdoc.ValueOf("echo ok"),
			NixConfigFile: inputdoc.ValueOf(bakedNixConfigFile),
		},
		runnertest.Lookup(nil), t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := r.(*bwrapAdapter)
	// The seeded snapshot lives in its own root, and the contract run roots
	// no artifacts.
	a.nixVarSnapshotRoot = snapshotRoot
	a.nixVarSnapshotDir = filepath.Join(snapshotRoot, bakedGeneration)
	a.nixGCRootsRoot = ""
	if err := a.Run(l.Box); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := runnertest.CallCount(t, dir); n != 1 {
		t.Fatalf("fake CLI recorded %d invocations, want 1", n)
	}
	h.hosts = ""
	if b, err := os.ReadFile(filepath.Join(dir, hostsSnapshot)); err == nil {
		h.hosts = string(b)
	}
	h.bundle = nil
	if b, err := os.ReadFile(filepath.Join(dir, bundleSnapshot)); err == nil {
		h.bundle = b
	}
	return runnertest.ReadCall(t, dir, 0)
}

// portFloorWrite matches the write the pasta wrapper makes into the Box's own
// network namespace.
var portFloorWrite = regexp.MustCompile(`echo (\d+) >` + regexp.QuoteMeta(runner.PortFloorProcPath()) + ` `)

func (h *bwrapRenderingHarness) Decode(t *testing.T, argv []string) contract.Decoded {
	t.Helper()
	d := contract.Decoded{Env: map[string]string{}, Network: runner.NetworkModeHost}

	// pasta wraps bwrap as `<pasta flags> -- bwrap <bwrap argv>`.
	if len(argv) > 0 && argv[0] == "-t" {
		i := slices.Index(argv, "--")
		if i < 0 || i+1 >= len(argv) {
			t.Fatalf("pasta argv has no wrapped command: %v", argv)
		}
		rest := argv[i+1:]
		// Under Intercept Binding the command is an `sh -c <script> _ ...`
		// wrapper that lowers the port floor before it execs bwrap.
		if rest[0] == "sh" && len(rest) > 3 && rest[1] == "-c" {
			m := portFloorWrite.FindStringSubmatch(rest[2])
			if m == nil {
				t.Fatalf("pasta wrapper script writes no port floor: %q", rest[2])
			}
			d.PortFloor = m[1]
			rest = rest[3:]
			j := slices.Index(rest, "bwrap")
			if j < 0 {
				t.Fatalf("pasta wrapper never execs bwrap: %v", argv)
			}
			rest = rest[j:]
		}
		if rest[0] != "bwrap" {
			t.Fatalf("pasta argv has no `-- bwrap`: %v", argv)
		}
		argv = rest[1:]
		d.Network = runner.NetworkModeNoHostLoopback
	}

	var overlaySrc, agentFilesAgent, agentEnvPath, binSource, nixConf string
	arg := func(i, n int) []string {
		if i+n >= len(argv) {
			t.Fatalf("flag %s is missing %d value(s): %v", argv[i], n, argv)
		}
		return argv[i+1 : i+1+n]
	}
	for i := 0; i < len(argv); i++ {
		switch flag := argv[i]; flag {
		case "--":
			i = len(argv)
		case "--bind", "--bind-try", "--dev-bind", "--dev-bind-try", "--ro-bind", "--ro-bind-try":
			v := arg(i, 2)
			i += 2
			ro := strings.HasPrefix(flag, "--ro-")
			d.Mounts = append(d.Mounts, contract.Mount{Source: v[0], Target: v[1], ReadOnly: ro})
			switch {
			case ro && v[1] == "/agent":
				agentFilesAgent = v[0]
			case ro && v[1] == "/etc/nix/nix.conf":
				nixConf = v[0]
			case v[1] == "/bin":
				if !ro {
					t.Fatalf("/bin must be bound read-only: %v", argv)
				}
				binSource = v[0]
			}
		case "--setenv":
			v := arg(i, 2)
			i += 2
			if err := contract.PutEnv(d.Env, v[0], v[1]); err != nil {
				t.Fatalf("%v: %v", err, argv)
			}
			if v[0] == "PATH" {
				agentEnvPath = v[1]
			}
		case "--overlay-src":
			if v := arg(i, 1); v[0] != "/nix/store" {
				overlaySrc = v[0]
			}
			i++
		case "--symlink", "--chmod":
			i += len(arg(i, 2))
		case "--dir", "--tmpfs", "--proc", "--dev", "--tmp-overlay", "--uid", "--gid", "--seccomp":
			i += len(arg(i, 1))
		case "--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--die-with-parent":
		case "--unshare-net":
			if d.Network == runner.NetworkModeHost {
				d.Network = runner.NetworkModeNone
			}
		default:
			t.Fatalf("unrecognised bwrap flag %q at %d: %v", flag, i, argv)
		}
	}

	// A /bin bind from any other closure than PATH's would let shebangs and
	// libc system() run different binaries than the agent's own PATH resolves.
	if binSource == "" || binSource != agentEnvPath {
		t.Fatalf("/bin bind source %q must equal PATH %q: %v", binSource, agentEnvPath, argv)
	}

	g := runner.AgentGeneration{
		AgentFiles:    strings.TrimSuffix(agentFilesAgent, "/agent"),
		AgentEnv:      strings.TrimSuffix(agentEnvPath, "/bin"),
		NixConfigFile: nixConf,
		Generation:    filepath.Base(filepath.Dir(overlaySrc)),
	}
	baked := runner.AgentGeneration{
		AgentFiles:    bakedAgentFiles,
		AgentEnv:      h.agentEnv,
		NixConfigFile: bakedNixConfigFile,
		Generation:    bakedGeneration,
	}
	if g != baked {
		d.ClosureGeneration = &g
		prefetch, ok := d.Env["PREFETCH"]
		if !ok {
			t.Fatalf("bound generation renders no --setenv PREFETCH (bwrap keeps the launcher's ambient env): %v", argv)
		}
		d.ClosurePrefetch = prefetch
	}
	d.LoopbackHosts = loopbackHosts(t, h.hosts)
	d.TrustBundle = h.bundle
	return d
}

// loopbackHosts reads the route hosts out of a synthesised /etc/hosts: every
// name mapped to 127.0.0.1 other than localhost.
func loopbackHosts(t *testing.T, hosts string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(hosts, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 2 {
			t.Fatalf("malformed /etc/hosts line %q", line)
		}
		for _, name := range f[1:] {
			if f[0] == "127.0.0.1" && name != "localhost" {
				out = append(out, name)
			}
		}
	}
	return out
}
