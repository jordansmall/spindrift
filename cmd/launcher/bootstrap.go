package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/lockeddir"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// errConfigInvalid wraps validate's own error (issue #2568) so a caller can tell
// a failed config validation from any other bootstrap failure via errors.Is.
// bootstrap never rewrites validate's message, so its text reaches stderr intact.
var errConfigInvalid = errors.New("config invalid")

// errBoxAbsent marks a `--no-build` start that found its Box or Connector
// sandbox absent, so a caller can tell it from any other bootstrap failure via
// errors.Is.
var errBoxAbsent = errors.New("box absent")

// launchContext bundles the wiring every top-level dispatch entry point shares,
// including the independently wired IssueTracker and CodeForge (ADR 0013).
// bootstrap is the only place that constructs one; tests build it directly with
// fakes to exercise subcommand logic without going through bootstrap.
type launchContext struct {
	config       config
	pwd          string
	runner       runner.Runner
	issueTracker forge.IssueTracker
	codeForge    forge.CodeForge
	// bootstrap copies capabilities out of gc at construction (issue #2946) so
	// reconcileAfterDispatch's callers need not each re-resolve it.
	capabilities forge.Capabilities
	factory      *dispatch.Factory
	// merge settles work, recover and the Butler (whose SettleLedger falls to the
	// merge gate); verdict settles research. newSettlers sets exactly one.
	merge   settle.MergeSettler
	verdict *settle.ResearchSettle
	// terminated is the merge settler's own registry, written by every marker
	// (the waves and an abort's Reclaim), so an abort and a settle goroutine
	// polling CI agree on an issue's fate (#3521) and a recover cannot replace
	// it and strand later marks where no settle looks (#3522). Under research no
	// settler reads it (the verdict arm mints its own); the waves still mark it.
	terminated *terminate.Registry
	cleanup    func()
}

// bootstrap wires the prologue shared by recover, dispatch, research and
// butler. ensureReady picks EnsureReady() over an up-front IsReady()
// (--no-build); kind selects labels, blocker handling and Settle (ADR 0022);
// selfContained is research's no-repo sub-mode (issue #2202). Defers release what
// an early error return would leak: the probe runner's generation lock, the
// accumulation lock, the credentials and the real runner.
func bootstrap(connectors *connectorruntime.Runtime, stdout io.Writer, ensureReady bool, kind *dispatchkind.Descriptor, selfContained bool) (lc *launchContext, err error) {
	pwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}

	// The two steps below must run before newGatedContext's gate walk: the seed
	// has to hold the accumulation lock by the time a gate can fail.
	// newGatedContext loads config again, and the two loads agree because
	// loadConfig is a deterministic function of env vars and host git config.
	seedConfig := applyDispatchKind(loadConfig(connectors), kind)
	seedConfig.selfContained = selfContained

	// Duplicates newGatedContext's own validate below: the seed has a real git
	// side effect, and an invalid REPO_SLUG under CODE_FORGE=local must fail as
	// validate's error, not as a confusing git-push failure. Nothing in between
	// mutates env or config, so the two calls agree.
	if err := validate(seedConfig); err != nil {
		return nil, fmt.Errorf("%w: %w", errConfigInvalid, err)
	}

	// Ahead of every gate so a start that fails one still reaps.
	sweepOrphanedSandboxes(seedConfig, os.Stderr)
	sweepOrphanedLockedDirs(pwd, os.Stderr)

	// One-time relocation (issue #2138): fold a legacy top-level logs/ into
	// .spindrift/logs before anything reads or creates a log path this run.
	if err := migrateLegacyLogsInCheckout(pwd); err != nil {
		return nil, err
	}
	// Ahead of the first Connector load, so an absent Box exits 8 with no
	// tracker call. seedConfig already carries everything IsReady reads. The
	// probe keeps its generation lock until the real runner is built, so a
	// concurrent build cannot reclaim the checked snapshot in between.
	var probe runner.Runner
	defer func() { closeRunner(probe) }()
	if !ensureReady {
		probe, err = runnerForKind(seedConfig, runnerConfig(seedConfig), pwd)
		if err != nil {
			return nil, err
		}
		if readyErr := probe.IsReady(); readyErr != nil {
			return nil, fmt.Errorf("%w: %w", errBoxAbsent, readyErr)
		}
	}
	accumLock, err := seedAccumulationRepoIfHostSeeded(seedConfig, pwd)
	if err != nil {
		return nil, err
	}
	if accumLock != nil {
		// Covers every early error return below. Once launchContext is
		// constructed err is nil, so cleanup becomes the lock's sole owner.
		defer func() {
			if err != nil {
				_ = accumLock.Release()
			}
		}()
	}

	gc, err := newGatedContext(connectors, stdout, kind, selfContained)
	if err != nil {
		return nil, err
	}
	// c diverges from gc.config below (registryProxyRoutes is set on c only),
	// which is safe only because gc.config is never read again.
	c := gc.config

	// Resolution mutates env (os.Unsetenv on the env-var form, see
	// credresolver.New) and must run exactly once per route, so it cannot run
	// before newGatedContext's validate peek re-reads the same vars (issue
	// #2944). validate(seedConfig) above still fails a bad credential ahead of
	// the git push and network gates, since peek and resolve share logic (#3139).
	routes, binding, err := buildRegistryProxyRoutes(c, ecosystem.Registered())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errConfigInvalid, err)
	}
	c.registryProxyRoutes = routes
	c.registryProxyBinding = binding

	// Before the runner is built (it reads MountParams from rc), so the
	// refresher is already writing when the first Box starts.
	credDir, releaseCredentials, err := startPiModelsToken(pwd, c.PiModelsToken, secretKnobCmds["PI_MODELS_TOKEN"], piModelsTokenRefresh, piModelsTokenRetry, os.Stderr)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			releaseCredentials()
		}
	}()
	c.credentialDir = credDir

	rc := runnerConfig(c)
	r, err := runnerForKind(c, rc, pwd)
	if err != nil {
		return nil, err
	}
	closeRunner(probe)
	probe = nil
	defer func() {
		if err != nil {
			closeRunner(r)
		}
	}()
	if ensureReady {
		if err := r.EnsureReady(); err != nil {
			return nil, err
		}
	}

	lw := localloop.Wire(localloopConfig(c), gc.issueTracker)
	mergeSettle, verdict, terminated, err := newSettlers(c.kind().Settle, c, gc.issueTracker, lw, gc.codeForge, gc.capabilities)
	if err != nil {
		return nil, err
	}
	f, err := newDispatchFactory(c, pwd, r, gc.issueTracker, lw, gc.codeForge, gc.capabilities)
	if err != nil {
		return nil, err
	}
	var merge settle.MergeSettler
	if mergeSettle != nil {
		merge = mergeSettle
	}

	return &launchContext{
		config:       c,
		pwd:          pwd,
		runner:       r,
		issueTracker: gc.issueTracker,
		codeForge:    gc.codeForge,
		capabilities: gc.capabilities,
		factory:      f,
		merge:        merge,
		verdict:      verdict,
		terminated:   terminated,
		cleanup: func() {
			f.Cleanup()
			closeRunner(r)
			removeScratchMirrors()
			releaseCredentials()
			// Held for the whole run rather than only the seed, so a
			// concurrent process cannot seed or mount the same Accumulation
			// repo while this one still uses it (issue #2441). The OS releases
			// the flock on process exit anyway, so a Release error is ignored.
			if accumLock != nil {
				_ = accumLock.Release()
			}
		},
	}, nil
}

// closeRunner releases what a runner holds for the launcher's lifetime (the
// bwrap runner's shared generation lock); runners holding nothing do not
// implement io.Closer. An OS exit releases it anyway, so the error is ignored.
func closeRunner(r runner.Runner) {
	if c, ok := r.(io.Closer); ok {
		_ = c.Close()
	}
}

// settler is the Settler the generic waves path (work and research dispatch)
// drives. It tests the concrete verdict pointer so a nil one never becomes a
// non-nil interface.
func (lc *launchContext) settler() settle.Settler {
	if lc.verdict != nil {
		return lc.verdict
	}
	return lc.merge
}

// hostSeedsMirror reports whether c's Box clones from a registry-row
// host-seeded mirror mounted at /repo (Descriptor.HostSeededMirror). Research
// needs it too, unless it is self-contained (issue #2439). A github or forgejo
// Box's per-Pass fetched mirror is a different arm of seedMirrorHook, gated on
// a forge.MirrorSeeder rather than the registry row.
func hostSeedsMirror(c config) bool {
	row, _ := backendkit.ByName(c.CodeForge)
	return row.HostSeededMirror && !c.selfContained
}

// seedAccumulationRepoIfHostSeeded makes the bare Accumulation repo (ADR 0033)
// from pwd's checkout at launch and holds an exclusive lock on it (issue
// #2441): host-side landing needs it before any Box runs (issue #1726). Only a
// HostMediatedRemote forge has one; a forge that merely seeds a mirror (git
// under read-only) lands on its remote.
func seedAccumulationRepoIfHostSeeded(c config, pwd string) (*local.AccumulationLock, error) {
	row, _ := backendkit.ByName(c.CodeForge)
	if !row.HostMediatedRemote || c.selfContained {
		return nil, nil
	}
	repoDir := c.hostRepoDir()
	lock, err := local.AcquireAccumulationLock(repoDir)
	if err != nil {
		return nil, err
	}
	if err := local.SeedAccumulationRepo(repoDir, pwd, c.BaseBranch); err != nil {
		_ = lock.Release()
		return nil, err
	}
	return lock, nil
}

// seedMirrorMu serialises every in-process Pass's seed of the one mirror,
// across parallel Boxes and across the work and research factories. It also
// guards scratchMirrors.
var seedMirrorMu sync.Mutex

// scratchMirror is one scratch mirror dir with the lock fd that marks it live.
type scratchMirror struct {
	lock *os.File
	dir  string
}

// scratchMirrors are the per-process mirror dirs seedMirrorHook made for a
// forge with no HostRepoDir of its own; removeScratchMirrors deletes them.
var scratchMirrors []scratchMirror

// removeScratchMirrors deletes every scratch mirror dir and its lock, on the
// launch context's cleanup.
func removeScratchMirrors() {
	seedMirrorMu.Lock()
	defer seedMirrorMu.Unlock()
	for _, m := range scratchMirrors {
		lockeddir.Release(m.lock, m.dir)
	}
	scratchMirrors = nil
}

const scratchMirrorPrefix = "mirror-"

// sweepOrphanedLockedDirs reaps the per-process scratch mirror and credentials
// dirs a SIGKILLed launcher left behind, which only that launcher's own
// release would have removed. Best-effort and unconditional, like
// sweepOrphanedSandboxes.
func sweepOrphanedLockedDirs(pwd string, stderr io.Writer) {
	lockeddir.Sweep(hostpaths.ScratchMirrorRoot(pwd), scratchMirrorPrefix, "scratch mirror", stderr)
	lockeddir.Sweep(hostpaths.CredentialRoot(pwd), credentialRunPrefix, "credentials dir", stderr)
}

// newScratchMirrorDir makes a fresh dir under pwd's .spindrift for a mirror and
// returns the bare repo path inside it. It is not under /tmp: a podman machine
// on macOS shares $HOME with the VM, not /tmp, so only a path in the checkout
// is mountable. The caller holds seedMirrorMu.
func newScratchMirrorDir(pwd string) (string, error) {
	root := hostpaths.ScratchMirrorRoot(pwd)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	lock, d, err := lockeddir.Create(root, scratchMirrorPrefix)
	if err != nil {
		return "", err
	}
	scratchMirrors = append(scratchMirrors, scratchMirror{lock: lock, dir: d})
	return filepath.Join(d, "repo.git"), nil
}

// missingBaseError names the absent base branch and, when the mirror's HEAD
// (the remote's default branch after a bare clone) is readable, that default.
func missingBaseError(c config, dir string) error {
	msg := fmt.Sprintf("base branch %q is not on the %s Target repo", c.BaseBranch, c.CodeForge)
	if out, err := gitexec.Cmd(nil, "-C", dir, "symbolic-ref", "--short", "HEAD").Output(); err == nil {
		if def := strings.TrimSpace(string(out)); def != "" {
			msg += fmt.Sprintf(", whose default branch is %q", def)
		}
	}
	return errors.New(msg)
}

// seedMirrorHook is dispatch.Config.SeedMirror: it prepares the dir mounted
// read-only at /repo before each Pass, so a Box clones the base as it stands
// now (issue #6896). In production nil only for a self-contained Box; a nil
// seeder is defensive, since no registered forge reaches it
// (TestDispatchConfig_SeedMirror_SetPerBackend). A host-seeded backend
// (local, git) re-seeds one shared mirror via the forge Strategy's SeedMirror
// (the Accumulation repo, else a per-process scratch dir) without taking the
// Accumulation lock: bootstrap's flock holds it all run and a second open
// would conflict. Otherwise the launcher fetches a fresh bare mirror with its
// own credential through seeder, since the Box has none (issue #6897).
func seedMirrorHook(c config, pwd string, seeder forge.MirrorSeeder) func() (string, func(), error) {
	if hostSeedsMirror(c) {
		row, _ := backendkit.ByName(c.CodeForge)
		dir := c.hostRepoDir()
		return func() (string, func(), error) {
			seedMirrorMu.Lock()
			defer seedMirrorMu.Unlock()
			if dir == "" {
				d, err := newScratchMirrorDir(pwd)
				if err != nil {
					return "", nil, err
				}
				dir = d
			}
			return dir, func() {}, row.SeedMirror(backendShared(c), c.knobLookup, pwd, dir)
		}
	}
	if c.selfContained || seeder == nil {
		return nil
	}
	return func() (string, func(), error) {
		// Under pwd, not /tmp: a podman machine on macOS shares only the
		// operator's tree, like the outbox (dispatch.OutboxDirFor).
		root := hostpaths.MirrorRoot(pwd)
		if err := os.MkdirAll(root, 0o755); err != nil {
			return "", nil, err
		}
		tmp, err := os.MkdirTemp(root, "pass-")
		if err != nil {
			return "", nil, err
		}
		dir := filepath.Join(tmp, "repo.git")
		if err := seeder.SeedMirror(dir); err != nil {
			_ = os.RemoveAll(tmp)
			return "", nil, fmt.Errorf("host-side fetch of the %s Target repo: %w", c.CodeForge, err)
		}
		ok, err := gitexec.HasBranch(dir, c.BaseBranch)
		if err != nil {
			err = fmt.Errorf("could not verify base branch %q in the %s Target repo mirror: %w", c.BaseBranch, c.CodeForge, err)
		} else if !ok {
			err = missingBaseError(c, dir)
		}
		if err != nil {
			_ = os.RemoveAll(tmp)
			return "", nil, err
		}
		return dir, func() { _ = os.RemoveAll(tmp) }, nil
	}
}

// migrateLegacyLogsInCheckout runs the legacy logs/ move only when pwd is the
// top of a git checkout: elsewhere a logs/ directory is the user's own. A
// missing git is returned, as the seed and gates after this need git anyway.
func migrateLegacyLogsInCheckout(pwd string) error {
	top, err := gitexec.IsCheckoutTop(pwd)
	if err != nil || !top {
		return err
	}
	return dispatch.MigrateLegacyLogDir(pwd)
}
