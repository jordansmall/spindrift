package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrydiscover"
	"spindrift.dev/launcher/internal/registrypathset"
	"spindrift.dev/launcher/internal/registryroutes"
)

// registryRouteDriftRepoDirFn resolves the git checkout root enclosing the
// launcher's working directory, or "" when none is found. Callers must confirm
// the candidate with checkoutIsTargetRepo; requiring a real checkout matters
// because registrydiscover.Extract returns (nil, nil, nil) both for a
// config-less directory and for a checkout that declares no registries.
var registryRouteDriftRepoDirFn = func() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return gitCheckoutRoot(cwd), nil
}

// registryRouteDriftOriginRemoteFn returns root's "origin" remote URL, or ""
// when there is no origin remote or git is unavailable. A seam var so a test
// can stub git without a real git binary on PATH.
var registryRouteDriftOriginRemoteFn = func(root string) string {
	out, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// checkoutIsTargetRepo reports whether root is a checkout of the Target repo
// configured by c, by matching root's origin remote against c's Code Forge
// identity. Without this guard the check would report a cwd checkout that is
// really the Consumer flake as the Target repo's drift. A Code Forge with no
// remote identity never matches.
func checkoutIsTargetRepo(root string, c config) bool {
	remote := registryRouteDriftOriginRemoteFn(root)
	if remote == "" {
		return false
	}
	row, ok := forgeStrategy(c.CodeForge)
	return ok && row.RemoteMatch != nil && row.RemoteMatch(backendShared(c), c.knobLookup, remote)
}

// gitCheckoutRoot walks up from dir to the directory holding a ".git" entry,
// or "" if the walk reaches the filesystem root. A successful os.Stat is
// enough: a plain checkout has a ".git" directory and a worktree has a ".git"
// file, and either one marks dir as inside a checkout.
func gitCheckoutRoot(dir string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// targetRepoSource names where the Target repo's committed config is read
// from: a cwd checkout (ref == "") or a host-mediated forge's Accumulation repo
// at ref. Every route-advisory row resolves it through resolveTargetRepoSource,
// so they cannot disagree on which snapshot they read.
type targetRepoSource struct {
	dir, ref string
}

// derive reads the source's derived path sets: the committed config at ref for
// a host-mediated forge, else the cwd checkout.
func (src targetRepoSource) derive(rows []ecosystem.Strategy) func() ([]registrypathset.HostPathSet, error) {
	return func() ([]registrypathset.HostPathSet, error) {
		if src.ref != "" {
			return registrypathset.DeriveFromGitRef(src.dir, src.ref, rows)
		}
		return registrypathset.Derive(src.dir, rows)
	}
}

// resolveTargetRepoSource keys on forgeStrategy(c.CodeForge).HostMediatedRemote,
// the lookup checkoutIsTargetRepo also uses, not a codeForge == "local" compare
// a future host-mediated backend would break. A host-mediated forge reads the
// bare Accumulation repo at c.BaseBranch, the snapshot the launch derives
// host-rooted routes from. Only ResolveRef runs eagerly and it materializes
// nothing, so a fail-fast run that never reaches a Probe leaks no snapshot
// dir. ok is false when no Target repo resolves.
func resolveTargetRepoSource(c config) (src targetRepoSource, ok bool) {
	row, _ := forgeStrategy(c.CodeForge)
	if row.HostMediatedRemote {
		if err := registrydiscover.ResolveRef(c.hostRepoDir(), c.BaseBranch); err != nil {
			return targetRepoSource{}, false
		}
		return targetRepoSource{dir: c.hostRepoDir(), ref: c.BaseBranch}, true
	}

	repoDir, err := registryRouteDriftRepoDirFn()
	if err != nil || repoDir == "" || !checkoutIsTargetRepo(repoDir, c) {
		return targetRepoSource{}, false
	}
	return targetRepoSource{dir: repoDir}, true
}

// registryRouteDriftCheckForRoutes builds the drift row for the resolved Target
// repo source, or nil when none resolves.
func registryRouteDriftCheckForRoutes(c config, routes []registryroutes.Route, rows []ecosystem.Strategy) []doctor.Check {
	src, ok := resolveTargetRepoSource(c)
	if !ok {
		return nil
	}
	if src.ref != "" {
		return []doctor.Check{registryRouteDriftCheckForRef(src.dir, src.ref, routes, rows)}
	}
	return []doctor.Check{registryRouteDriftCheckFor(src.dir, routes, rows)}
}

// registryRouteDriftCheckForRef builds the drift row for a host-mediated
// forge's Accumulation repo. The Probe materializes the ref itself and cleans
// up, at the cost of a repeated rev-parse.
func registryRouteDriftCheckForRef(repoDir, ref string, routes []registryroutes.Route, rows []ecosystem.Strategy) doctor.Check {
	return registryRouteDriftRow(routes, func(covered []string) ([]string, error) {
		return registrydiscover.UncoveredHostsFromGitRef(repoDir, ref, covered, rows)
	})
}

// registryRouteDriftCheckName keeps the row's Name and its SuccessMsg closure
// from drifting apart on a rename (issue #2853).
const registryRouteDriftCheckName = "registry-route-drift"

// registryRouteDriftCheckFor builds the drift row for an already-resolved cwd
// checkout, so a test can hand it a fixture dir directly.
func registryRouteDriftCheckFor(dir string, routes []registryroutes.Route, rows []ecosystem.Strategy) doctor.Check {
	return registryRouteDriftRow(routes, func(covered []string) ([]string, error) {
		return registrydiscover.UncoveredHosts(dir, covered, rows)
	})
}

// registryRouteDriftRow builds the drift row shared by both sources, which
// differ only in the probeUncovered they supply.
func registryRouteDriftRow(routes []registryroutes.Route, probeUncovered func(covered []string) ([]string, error)) doctor.Check {
	covered := make([]string, len(routes))
	for i, r := range routes {
		covered[i] = r.MatchHost
	}
	return doctor.Check{
		Name:   registryRouteDriftCheckName,
		Tier:   doctor.Advisory,
		Remedy: "add a route for each listed host to the routes file by hand, or regenerate the whole file by running `" + subcommandSynopsis("registry") + "` with --force (required to overwrite the existing file) -- discarding hand edits (ADR 0045)",
		Probe: func() (any, error) {
			hosts, err := probeUncovered(covered)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", err, doctor.ErrDegraded)
			}
			if len(hosts) > 0 {
				return nil, fmt.Errorf("repo names %s; no route covers it", strings.Join(hosts, ", "))
			}
			return "no drift", nil
		},
		SuccessMsg: func(output any) string {
			return fmt.Sprintf("%s (%s)", registryRouteDriftCheckName, output)
		},
	}
}
