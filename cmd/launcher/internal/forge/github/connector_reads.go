package github

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorrecord"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
)

// errNoCapability marks a Connector whose handshake lacks a capability a read
// needs.
var errNoCapability = errors.New("connector does not declare the capability")

// routedRow is the github backend row of rt, when it holds one.
func routedRow(rt *connectorruntime.Runtime) (backendrows.Row, bool) {
	return rt.Row(backend.GitHub.Name)
}

// ErrNoRoute is wrapped by every call that has no Connector row to go through,
// and by NewLedger at construction (the tracker and Code Forge build without a
// row and fail per call). The Connector is github's only implementation, so
// the call fails rather than falling back to gh.
var ErrNoRoute = errors.New("github has no Connector route")

// routeRow is routedRow for a call that needs one: the routed row, or
// ErrNoRoute naming which of the two causes left none.
func routeRow(rt *connectorruntime.Runtime) (backendrows.Row, error) {
	if row, ok := routedRow(rt); ok {
		return row, nil
	}
	if host := Host(); !strings.EqualFold(host, DefaultHost) {
		return backendrows.Row{}, fmt.Errorf("%w: GH_HOST=%s is not %s and the github Connector's routes pin api.github.com, so GitHub Enterprise is not served", ErrNoRoute, host, DefaultHost)
	}
	return backendrows.Row{}, fmt.Errorf("%w: no github backend row in the runtime; import spindrift.flakeModules.default (the root module), not core's module directly", ErrNoRoute)
}

// noteRouted records the error a routed read or write returned and returns
// it unchanged.
func noteRouted(op string, err error) error {
	return connectorrecord.Note(backend.GitHub.Name, op, err)
}

// connectorOp resolves the routed row itself, returning ErrNoRoute unrecorded
// when there is none, then runs fn over e's session with it and records a
// failure. A Connector lacking what the operation needs (the
// missing sentinel, or a capability fn names through errNoCapability) is
// unsupported, never a reason to fall back to gh. A viaRead, or trackerOp's
// capability check, can hold a Connector another call then kills and see
// connectorhost.ErrUnusable from it; the next call reloads.
func (e *execClient) connectorOp(missing error, verb string, fn func(row backendrows.Row, spec connectorruntime.SessionSpec) error) error {
	row, err := routeRow(e.connectors)
	if err != nil {
		return err // no route is not a Connector fault, so it stays out of the record
	}
	routed, spec, err := e.sessionSpec(row)
	if err == nil {
		err = unsupportedWithout(fn(routed, spec), verb, missing, errNoCapability)
	}
	return noteRouted(verb, err)
}

// sessionSpec is the session both axes open, and row narrowed to the
// repository's routes. github tolerates a missing capability per operation (it
// is unsupported), so nothing is required at load.
func (e *execClient) sessionSpec(row backendrows.Row) (backendrows.Row, connectorruntime.SessionSpec, error) {
	if e.connectors == nil {
		return row, connectorruntime.SessionSpec{}, connectorruntime.ErrNoRuntime
	}
	row, target, err := routeTarget(row, e.repo)
	if err != nil {
		return row, connectorruntime.SessionSpec{}, err
	}
	return row, targetSession(target), nil
}

// targetSession is the session spec over target.
func targetSession(target connectortracker.Target) connectorruntime.SessionSpec {
	return connectorruntime.SessionSpec{
		Target:  target,
		Record:  backend.GitHub.Name,
		Options: connectorOptions,
		// connectorOp notes each failed operation by its own verb, and some guest
		// failures are benign to it (an already-deleted branch).
		NotesOperations: true,
	}
}

// requireRemoteOnGHHost returns the host of the row's gitRemote, failing closed
// when that host is not GH_HOST's. Core derives the clone URL and PR web host
// from the remote, but the row's Routes and gate see only GH_HOST, so a remote
// elsewhere would send git and the GH_TOKEN credential where the reads do not
// look; this runs before any credential read.
func requireRemoteOnGHHost(row backendrows.Row) (string, error) {
	u, err := url.Parse(row.GitRemote)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%w: the %s backend row's gitRemote %q does not parse to a host", ErrNoRoute, row.Name, row.GitRemote)
	}
	if want := Host(); !strings.EqualFold(u.Host, want) {
		return "", fmt.Errorf("%w: the %s backend row's gitRemote %q is on host %q, not GH_HOST %q", ErrNoRoute, row.Name, row.GitRemote, u.Host, want)
	}
	return u.Host, nil
}

// apiTarget is the Target on repo over the API host of row's first Route.
func apiTarget(row backendrows.Row, repo string) (connectortracker.Target, error) {
	if len(row.Routes) == 0 {
		return connectortracker.Target{}, fmt.Errorf("the %s backend row has no Route, so its API host is unknown", row.Name)
	}
	return connectortracker.Target{API: "https://" + row.Routes[0].Host, Repo: repo}, nil
}

// routeTarget is row narrowed to repo's routes, and the Target on its first.
func routeTarget(row backendrows.Row, repo string) (backendrows.Row, connectortracker.Target, error) {
	target, err := apiTarget(row, repo)
	if err != nil {
		return row, target, err
	}
	row.Routes = connectortracker.Routes(row.Routes, repo)
	return row, target, nil
}

// memo returns *slot, building it under mu until built reports it set. A failed
// build stores nothing, so the next call builds again.
func memo[T any](mu *sync.Mutex, slot *T, built func() bool, build func() (T, error)) (T, error) {
	mu.Lock()
	defer mu.Unlock()
	var zero T
	if built() {
		return *slot, nil
	}
	v, err := build()
	if err != nil {
		return zero, err
	}
	*slot = v
	return v, nil
}

// trackerView is the tracker over the session, built by the first operation
// that needs it.
func (e *execClient) trackerView(row backendrows.Row, spec connectorruntime.SessionSpec) (forge.IssueTracker, error) {
	return memo(&e.mu, &e.tracker, func() bool { return e.tracker != nil }, func() (forge.IssueTracker, error) {
		return e.connectors.Tracker(row, connectorruntime.TrackerSpec{
			SessionSpec: spec,
			Lifecycle:   connectortracker.Lifecycle{Labels: e.labels, VerdictLabels: e.verdictLabels, Route: e.route, IssueURL: issueURL(Host())},
		})
	})
}

// readerView is the read-only PR forge view over the session, with its
// optional interfaces resolved. Its web host is the one the PR URLs carry
// (the row's Git remote host, the one writes use).
func (e *execClient) readerView(row backendrows.Row, spec connectorruntime.SessionSpec) (forge.CodeForge, forge.Capabilities, error) {
	r, err := memo(&e.mu, &e.reader, func() bool { return e.reader.cf != nil }, func() (readerForge, error) {
		host, err := requireRemoteOnGHHost(row)
		if err != nil {
			return readerForge{}, err
		}
		cf, err := e.connectors.ForgeReader(row, spec, host)
		if err != nil {
			return readerForge{}, err
		}
		return readerForge{cf: cf, caps: forge.ResolveCodeForge(cf)}, nil
	})
	return r.cf, r.caps, err
}

// coreTracker as trackerOp's capName names an operation of the core tracker
// contract, which every tracker Connector serves.
const coreTracker = ""

// trackerOp runs fn over the tracker view, which must serve the capability
// capName names (or coreTracker) and each of alsoCaps. A capability the
// Connector does not serve fails with errNoCapability.
func (e *execClient) trackerOp(capName, verb string, fn func(forge.IssueTracker) error, alsoCaps ...string) error {
	return e.connectorOp(connectortracker.ErrNotTracker, verb, func(routed backendrows.Row, spec connectorruntime.SessionSpec) error {
		if caps := slices.DeleteFunc(append([]string{capName}, alsoCaps...), func(c string) bool { return c == coreTracker }); len(caps) > 0 {
			conn, err := e.connectors.Connector(routed, spec)
			if err != nil {
				return err
			}
			for _, c := range caps {
				if !slices.Contains(conn.Capabilities, c) {
					return fmt.Errorf("%w: %s", errNoCapability, c)
				}
			}
		}
		tr, err := e.trackerView(routed, spec)
		if err != nil {
			return err
		}
		return fn(tr)
	})
}

// trackerCapOp is trackerOp for an operation through the optional interface T
// that the capability capName puts on the tracker view.
func trackerCapOp[T any](e *execClient, capName, verb string, fn func(T) error) error {
	return e.trackerOp(capName, verb, func(tr forge.IssueTracker) error {
		v, ok := forge.As[T](tr)
		if !ok {
			return fmt.Errorf("%w: %s", errNoCapability, capName)
		}
		return fn(v)
	})
}

// forgeRead runs fn over the read-only PR forge view, with its PR-side and
// optional-interface handles resolved; a read the Connector does not serve
// fails.
func (e *execClient) forgeRead(verb string, fn func(forge.CodeForge, forge.Capabilities) error) error {
	return e.connectorOp(connectorforge.ErrNotForge, verb, func(routed backendrows.Row, spec connectorruntime.SessionSpec) error {
		cf, caps, err := e.readerView(routed, spec)
		if err != nil {
			return err
		}
		return fn(cf, caps)
	})
}

// prRead is forgeRead for the reads on forge.PRForge.
func (e *execClient) prRead(verb string, fn func(forge.PRForge) error) error {
	return e.forgeRead(verb, func(_ forge.CodeForge, caps forge.Capabilities) error { return fn(caps.PRForge) })
}

// The via* helpers are the connectorOp, trackerOp, trackerCapOp, forgeRead and
// prRead entry points for a read that returns one value; the reads that return
// several call those directly.

func viaRead[R any](e *execClient, missing error, verb string, fn func(*connectorhost.Connector, connectorforge.Target) (R, error)) (v R, err error) {
	err = e.connectorOp(missing, verb, func(routed backendrows.Row, spec connectorruntime.SessionSpec) error {
		conn, cerr := e.connectors.Connector(routed, spec)
		if cerr != nil {
			return cerr
		}
		var rerr error
		v, rerr = fn(conn, connectorforge.Target{API: spec.Target.API, Repo: e.repo})
		return rerr
	})
	return v, err
}

func viaTracker[R any](e *execClient, capName, verb string, fn func(forge.IssueTracker) (R, error)) (v R, err error) {
	err = e.trackerOp(capName, verb, func(tr forge.IssueTracker) (rerr error) {
		v, rerr = fn(tr)
		return rerr
	})
	return v, err
}

func viaTrackerCap[T, R any](e *execClient, capName, verb string, fn func(T) (R, error)) (v R, err error) {
	err = trackerCapOp(e, capName, verb, func(t T) (rerr error) {
		v, rerr = fn(t)
		return rerr
	})
	return v, err
}

func viaForge[R any](e *execClient, verb string, fn func(forge.CodeForge, forge.Capabilities) (R, error)) (v R, err error) {
	err = e.forgeRead(verb, func(cf forge.CodeForge, caps forge.Capabilities) (rerr error) {
		v, rerr = fn(cf, caps)
		return rerr
	})
	return v, err
}

func viaPR[R any](e *execClient, verb string, fn func(forge.PRForge) (R, error)) (v R, err error) {
	err = e.prRead(verb, func(pf forge.PRForge) (rerr error) {
		v, rerr = fn(pf)
		return rerr
	})
	return v, err
}

// classifyProbeErr gives a failed probe the sentinels callers match on:
// anything but an auth failure, a rate limit, an unsupported Connector or a
// missing route means the repository is unreachable.
func classifyProbeErr(err error, repoSlug string) error {
	if errors.Is(err, forge.ErrAuthFailure) || errors.Is(err, forge.ErrRateLimit) || errors.Is(err, backendkit.ErrUnsupported) || errors.Is(err, ErrNoRoute) {
		return err
	}
	return fmt.Errorf("%w: probe of %s: %w", forge.ErrRepoNotFound, repoSlug, err)
}

// unsupportedWithout maps an err matching any of missing, the sentinels of a
// Connector that does not declare the capability a read needs, to
// backendkit.ErrUnsupported, and passes any other error through: a refused read is
// a failed one, not an unsupported one.
func unsupportedWithout(err error, verb string, missing ...error) error {
	for _, m := range missing {
		if errors.Is(err, m) {
			return fmt.Errorf("the %s connector cannot %s: %w: %w", backend.GitHub.Name, verb, err, backendkit.ErrUnsupported)
		}
	}
	return err
}

// mergeCommitFrom reads the merge commit through the optional reader, which a
// forge view may lack.
func mergeCommitFrom(caps forge.Capabilities, prURL string) (string, error) {
	if caps.MergeCommitReader == nil {
		return "", fmt.Errorf("%w: merge commit read", errNoCapability)
	}
	return caps.MergeCommitReader.MergeCommit(prURL)
}

// issueURL is the Lifecycle.IssueURL template for a GitHub web host.
func issueURL(host string) string { return "https://" + host + "/{repo}/issues/{n}" }

// maxForeignRepos caps the other repos one process opens: each is a live
// Connector instance in the github row's shared sandbox
// (runner.SandboxMemoryLimit) for the rest of the run, growing toward
// connectorhost's memoryCapBytes, and a body editor chooses the slugs.
// docs/reference.md (cross-repo blockers) names this value.
const maxForeignRepos = 6

// foreignTracker is the tracker over a read-only session on repo, another
// repository on the same host, built once per repo. The row keeps only its GET
// routes bound to repo, so the session cannot write to a repository the
// operator never named; its Target is repo, so the runtime opens it apart from
// the Target repo's session.
func (e *execClient) foreignTracker(row backendrows.Row, repo string) (forge.IssueTracker, error) {
	if e.connectors == nil {
		return nil, connectorruntime.ErrNoRuntime
	}
	target, err := apiTarget(row, repo)
	if err != nil {
		return nil, err
	}
	var tr forge.IssueTracker
	return memo(&e.mu, &tr, func() bool { tr = e.foreign[repo]; return tr != nil }, func() (forge.IssueTracker, error) {
		if len(e.foreign) >= maxForeignRepos {
			return nil, fmt.Errorf("foreign repo cap reached: this process reads at most %d other repos; %s is not one of them", maxForeignRepos, repo)
		}
		routes, err := connectortracker.ReadRoutes(row.Routes, repo)
		if err != nil {
			return nil, err
		}
		if len(routes) == 0 {
			return nil, fmt.Errorf("the %s backend row has no read Route, so another repository cannot be read", row.Name)
		}
		row.Routes = routes
		// Issue(num) is all this session serves, so it needs no labels or route.
		t, err := e.connectors.Tracker(row, connectorruntime.TrackerSpec{
			SessionSpec: targetSession(target),
			Lifecycle:   connectortracker.Lifecycle{IssueURL: issueURL(Host())},
		})
		if err != nil {
			return nil, err
		}
		if e.foreign == nil {
			e.foreign = map[string]forge.IssueTracker{}
		}
		e.foreign[repo] = t
		return t, nil
	})
}
