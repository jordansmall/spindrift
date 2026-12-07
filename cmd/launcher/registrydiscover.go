package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/credresolver"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/profileprobe"
	"spindrift.dev/launcher/internal/registrydiscover"
)

// runRegistryDiscover is the testable core of `spindrift registry discover`.
// Errors go to stderr so a caller piping stdout to a report file still sees
// them. The report prints on the error and zero-route paths too; only the
// `route ...` lines mean a file was written. Zero proposed routes writes no
// file (a header-only file fails registryroutes.Parse), and is a failure unless
// known public hosts alone explain it and no config was skipped.
func runRegistryDiscover(stdout, stderr io.Writer, rows []ecosystem.Strategy, repoDir, outPath string, force bool, stores []registrydiscover.Store, lookup registrydiscover.Lookup, probe registrydiscover.Probe) int {
	routes, report, err := registrydiscover.Discover(repoDir, rows, stores, lookup, probe)
	if err != nil {
		// An Extract error carries a zero Report, which prints nothing:
		// every printRegistryDiscoverReport section is guarded by len > 0.
		printRegistryDiscoverReport(stdout, report)
		fmt.Fprintf(stderr, "registry discover: %s\n", err)
		return 1
	}

	// A public route is a comment, not a route: a file of only comments fails
	// registryroutes.Parse.
	var public, proposed []registrydiscover.Route
	for _, r := range routes {
		if r.Public {
			public = append(public, r)
		} else {
			proposed = append(proposed, r)
		}
	}

	if len(proposed) == 0 {
		printRegistryDiscoverReport(stdout, report)
		printRegistryDiscoverPublic(stdout, public)
		// A skipped or unreadable note is a registry the operator declared but
		// discovery could not use, so "nothing to configure" would be untrue.
		if slices.ContainsFunc(report.NoRegistry, func(n ecosystem.Note) bool {
			return n.Skipped || len(n.Unreadable) > 0
		}) {
			fmt.Fprintf(stderr, "registry discover: found registry declarations under %s that discovery cannot use (see the report above); nothing to write\n", repoDir)
			return 1
		}
		if len(public) == 0 {
			fmt.Fprintf(stderr, "registry discover: no registry declarations found under %s; nothing to write\n", repoDir)
			return 1
		}
		fmt.Fprintln(stdout, "nothing to configure; no routes file written")
		return 0
	}

	if err := registrydiscover.WriteFile(outPath, routes, force); err != nil {
		fmt.Fprintf(stderr, "registry discover: %s\n", err)
		return 1
	}

	for _, r := range proposed {
		fmt.Fprintf(stdout, "route %s (auth %s, credential %s) from %s\n", r.MatchHost, r.AuthScheme, r.CredentialSource, strings.Join(r.ConfigPaths, ", "))
	}
	printRegistryDiscoverPublic(stdout, public)
	printRegistryDiscoverReport(stdout, report)
	printRegistryDiscoverEnvHint(stdout, proposed)

	fmt.Fprintf(stdout, "wrote routes file %s\n", outPath)
	return 0
}

// printRegistryDiscoverPublic prints one line per known public host, which
// proposes no route.
func printRegistryDiscoverPublic(w io.Writer, public []registrydiscover.Route) {
	for _, r := range public {
		fmt.Fprintf(w, "public %s (host profile %q): %s\n", r.MatchHost, r.Profile.Name, r.Profile.Note)
	}
}

func printRegistryDiscoverReport(w io.Writer, report registrydiscover.Report) {
	if len(report.Matched) > 0 {
		fmt.Fprintln(w, "matched:")
		for _, m := range report.Matched {
			fmt.Fprintf(w, "  %s found in %s (%s)\n", m.Host, m.StoreName, m.StorePath)
		}
	}

	if len(report.Unmatched) > 0 {
		fmt.Fprintln(w, "unmatched:")
		for _, u := range report.Unmatched {
			fmt.Fprintf(w, "  %s: searched %s\n", u.Host, strings.Join(u.StoresSearched, ", "))
		}
	}

	var empty, skipped []ecosystem.Note
	for _, n := range report.NoRegistry {
		if n.Skipped && len(n.Unreadable) == 0 {
			skipped = append(skipped, n)
		} else if len(n.Unreadable) == 0 {
			empty = append(empty, n)
		}
	}

	if len(empty) > 0 {
		fmt.Fprintln(w, "config present, no registry declared:")
		for _, n := range empty {
			fmt.Fprintf(w, "  %s (%s)\n", n.ConfigPath, n.Ecosystem)
		}
	}

	if len(skipped) > 0 {
		fmt.Fprintln(w, "config declares only non-http/unusable registry URLs:")
		for _, n := range skipped {
			fmt.Fprintf(w, "  %s (%s)\n", n.ConfigPath, n.Ecosystem)
		}
	}

	// Listed apart from the sections above: the expression is what the operator
	// needs to see to write the matching route by hand. It is untrusted repo
	// text, so it prints quoted: a multi-line expression must not forge report
	// lines nor carry control characters to the terminal.
	if slices.ContainsFunc(report.NoRegistry, func(n ecosystem.Note) bool { return len(n.Unreadable) > 0 }) {
		fmt.Fprintln(w, "registry URLs discovery cannot read literally (declare a [routes.ecosystems.<eco>] path for them):")
		for _, n := range report.NoRegistry {
			for _, expr := range n.Unreadable {
				fmt.Fprintf(w, "  %s (%s): %q\n", n.ConfigPath, n.Ecosystem, expr)
			}
		}
	}
}

// printRegistryDiscoverEnvHint warns that a route with the "env" placeholder
// credential source does nothing until the named variable is set.
func printRegistryDiscoverEnvHint(w io.Writer, routes []registrydiscover.Route) {
	var placeholders []string
	for _, r := range routes {
		if r.CredentialSource == "env" {
			placeholders = append(placeholders, r.CredentialValue)
		}
	}
	if len(placeholders) > 0 {
		fmt.Fprintf(w, "set these environment variables before relying on the affected routes: %s\n", strings.Join(placeholders, ", "))
	}
}

// cmdRegistryDiscover is the `registry discover` subcommand: parse its args and
// hand runRegistryDiscover Strategies plus the production stores, StoreLookup, and
// HTTP probe (production passes ecosystem.Registered()).
func cmdRegistryDiscover(rows []ecosystem.Strategy, args []string, stdout, stderr io.Writer) int {
	force := false
	var positional []string
	for _, a := range args {
		if a == "--force" {
			force = true
			continue
		}
		positional = append(positional, a)
	}
	if len(positional) != 2 {
		fmt.Fprintln(stderr, subcommandUsage("registry"))
		return 1
	}

	stores, err := defaultRegistryDiscoverStores()
	if err != nil {
		fmt.Fprintf(stderr, "registry discover: %s\n", err)
		return 1
	}

	probe := profileprobe.Fill(func(u string) registrydiscover.ProbeResult {
		return registrydiscover.HTTPProbe(registrydiscover.DefaultProbeClient(), u)
	})

	return runRegistryDiscover(stdout, stderr, rows, positional[0], positional[1], force, stores, registrydiscover.StoreLookup, probe)
}

// defaultRegistryDiscoverStores names the operator credential stores discovery
// searches, in the documented order. A missing file is fine: StoreLookup
// answers not-found and the store is still reported as searched. A failing
// os.UserHomeDir is not, since zero stores would make every unmatched-host
// line name no stores searched at all.
func defaultRegistryDiscoverStores() ([]registrydiscover.Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	kinds := credresolver.StoreKinds()
	stores := make([]registrydiscover.Store, 0, len(kinds))
	for _, kind := range kinds {
		segments := append([]string{home}, kind.StorePath...)
		stores = append(stores, registrydiscover.Store{Name: kind.SourceKey, Path: filepath.Join(segments...)})
	}
	return stores, nil
}
