package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/runtimetrust"
)

// spawnHTTPForwarder spawns the HTTP TCP Forwarder through driver-exec: box
// cannot serve forward-registry-tcp itself.
var spawnHTTPForwarder = viaDriverExec(bindregistry.SpawnHTTPForwarder)

// spawnTCPRelayForwarder is spawnHTTPForwarder's Intercept Binding sibling.
var spawnTCPRelayForwarder = viaDriverExec(bindregistry.SpawnRawRelayForwarder)

// viaDriverExec adapts a bindregistry spawn func to run against the
// driver-exec binary on PATH.
func viaDriverExec(spawn func(binary, upstreamHost string, upstreamPort int, secret string, port int) (int, error)) func(upstreamHost string, upstreamPort int, secret string, port int) (int, error) {
	return func(upstreamHost string, upstreamPort int, secret string, port int) (int, error) {
		bin, err := exec.LookPath("driver-exec")
		if err != nil {
			return 0, err
		}
		return spawn(bin, upstreamHost, upstreamPort, secret, port)
	}
}

// registryDeps are the registry proxy binding steps (ADR 0044, ADR 0045),
// split out so tests can drive each outcome without a live Forwarder.
type registryDeps struct {
	// Gate resolves REGISTRY_PROXY_MANIFEST and ensures the Forwarder is
	// listening, once for the whole run.
	Gate func(w io.Writer) bindregistry.Gate
	// Every step reports success.
	BindHomes   func(w io.Writer, gate bindregistry.Gate, publish bindregistry.PublishFunc) bool
	ApplyInTree func(w io.Writer, workDir string, gate bindregistry.Gate, publish bindregistry.PublishFunc) bool
	// Placeholders publishes the inert credential placeholders without the
	// in-tree rewrite ApplyInTree bundles them with.
	Placeholders func(w io.Writer, workDir string, gate bindregistry.Gate, publish bindregistry.PublishFunc) bool
	Revert       func(workDir string, w io.Writer) bool
	// Setenv exports a binding to box's environment, which every child inherits.
	Setenv func(key, value string) error
	// ApplyTrust points the Runtime trust table at the per-Box bundle file through
	// setenv, generating any trust artifact into a per-Box directory.
	ApplyTrust func(bundlePath string, setenv func(key, value string) error) error
}

func realRegistryDeps() registryDeps {
	return registryDeps{
		Gate: func(w io.Writer) bindregistry.Gate {
			return bindregistry.ResolveGate(w, bindregistry.GateDeps{
				Probe:         bindregistry.DialProbe,
				Spawn:         bindregistry.SpawnSocat,
				LookPath:      exec.LookPath,
				SpawnTCP:      spawnHTTPForwarder,
				SpawnTCPRelay: spawnTCPRelayForwarder,
				Timeout:       bindregistry.ForwarderReadyTimeout,
				PollInterval:  bindregistry.ForwarderPollInterval,
			})
		},
		BindHomes: func(w io.Writer, gate bindregistry.Gate, publish bindregistry.PublishFunc) bool {
			return bindregistry.BindHomes(w, ecosystem.Registered(), gate, publish, os.Getenv)
		},
		ApplyInTree: func(w io.Writer, workDir string, gate bindregistry.Gate, publish bindregistry.PublishFunc) bool {
			if !bindregistry.ApplyInTree(w, workDir, ecosystem.Registered(), gate, publish) {
				return false
			}
			// Without driver-exec, or on a failed arm, only the filter is skipped:
			// the in-tree rewrite stands and lockfile URLs stay as committed.
			bin, err := exec.LookPath("driver-exec")
			if err != nil {
				fmt.Fprintln(w, "==> WARNING: driver-exec not found — "+bindregistry.LockfileFilterSkippedWarning)
				return true
			}
			bindregistry.ArmLockfileFilter(w, workDir, ecosystem.Registered(), gate, bin)
			return true
		},
		Placeholders: func(w io.Writer, workDir string, gate bindregistry.Gate, publish bindregistry.PublishFunc) bool {
			return bindregistry.PublishPlaceholders(w, workDir, ecosystem.Registered(), gate, publish)
		},
		Revert: func(workDir string, w io.Writer) bool {
			// Both always run: a failed in-tree revert must not strand the filter.
			treeFailed := bindregistry.RevertInTreeBindings(workDir, bindregistry.InTreeBindings(ecosystem.Registered()), w)
			filterFailed := bindregistry.DisarmLockfileFilter(workDir, w)
			return !treeFailed && !filterFailed
		},
		Setenv: os.Setenv,
		ApplyTrust: func(bundlePath string, setenv func(key, value string) error) error {
			// Never removed: the exported variables point into it for every
			// child the Box runs, so it must outlive them; it dies with the Box.
			dir, err := os.MkdirTemp("", "spindrift-trust-")
			if err != nil {
				return fmt.Errorf("trust artifact directory: %w", err)
			}
			return runtimetrust.Apply(runtimetrust.Table, bundlePath, dir, os.Getenv, setenv)
		},
	}
}

// bindRegistry points cargo/npm/pnpm/yarn/Go at the in-Box Forwarder, and for a
// cloned repo applies the in-tree bindings. It runs before anything that could
// first build with them, the prefetch hook included. Under Config Binding a
// failed step warns and the run carries on without it, so the error is always
// nil; under Intercept Binding a Forwarder that never becomes ready is returned
// as an error, since the Box has no other path to the registry, and so is a
// leftover Config Binding that cannot be reverted. The returned
// func reverts the in-tree bindings and the lockfile filter, reporting whether
// it succeeded; call it on every exit, and before the settle lockfile scan.
func (r *boxRun) bindRegistry() (revert func() bool, err error) {
	reg, w := r.d.Registry, r.d.Stdout
	gate := reg.Gate(w)

	// An export reaches the environment only once its step succeeded: a failed
	// step is skipped whole, never half-applied.
	step := func(run func(publish bindregistry.PublishFunc) bool, failure string) bool {
		var exports []ecosystem.EnvExport
		ok := run(func(e []ecosystem.EnvExport) bool { exports = e; return true })
		if !ok {
			r.say("%s", failure)
			return false
		}
		for _, e := range exports {
			if err := reg.Setenv(e.Name, e.Value); err != nil {
				r.say("==> WARNING: registry proxy binding %s could not be exported: %v", e.Name, err)
			}
		}
		return true
	}

	revert = func() bool {
		if !reg.Revert(r.in.WorkDir, w) {
			r.say("==> WARNING: in-tree registry binding revert failed")
			return false
		}
		return true
	}

	if gate.Intercept() {
		return func() bool { return true }, r.bindIntercept(gate, step, revert)
	}

	step(func(p bindregistry.PublishFunc) bool { return reg.BindHomes(w, gate, p) },
		"==> WARNING: registry proxy home binding failed — skipping registry proxy bindings")
	if r.env.SelfContained {
		return func() bool { return true }, nil
	}
	if !step(func(p bindregistry.PublishFunc) bool { return reg.ApplyInTree(w, r.in.WorkDir, gate, p) },
		"==> WARNING: in-tree registry binding apply failed — skipping in-tree registry binding") {
		// No partial apply may stay on disk (issues #2932, #3027).
		revert()
	}
	return revert, nil
}

// bindIntercept is Intercept Binding's side: package manager config stays as
// committed, so nothing is rewritten or filtered and only the Runtime trust
// table points TLS clients at the per-Box bundle. A Config Binding an earlier
// run left in the tree is reverted first, since it would point fetches at a
// Config Forwarder nothing listens on. A trust variable that cannot be set is
// fatal for the same reason a Forwarder that is never ready is.
func (r *boxRun) bindIntercept(gate bindregistry.Gate, step func(func(bindregistry.PublishFunc) bool, string) bool, revert func() bool) error {
	reg, w := r.d.Registry, r.d.Stdout
	if !r.env.SelfContained && !revert() {
		return errors.New("a leftover Config Binding could not be reverted before Intercept Binding")
	}
	if !gate.Ready() {
		return fmt.Errorf("the Intercept Binding Forwarder is not ready: %s", gate.Reason())
	}
	if !r.env.SelfContained {
		step(func(p bindregistry.PublishFunc) bool { return reg.Placeholders(w, r.in.WorkDir, gate, p) },
			"==> WARNING: registry proxy credential placeholders failed — skipping them")
	}
	return reg.ApplyTrust(r.in.TrustBundlePath, reg.Setenv)
}
