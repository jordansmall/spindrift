// Package runtimetrust is the Runtime trust table: how each kind of TLS client
// is made to trust the per-Box trust bundle under Intercept Binding (ADR 0079).
// Rows are keyed by runtime, never by ecosystem name, so every Box gets them
// whichever Ecosystem Strategies are present; an Ecosystem Strategy only names
// the runtime it runs on.
package runtimetrust

import (
	"fmt"
	"os"
	"path/filepath"
)

// BundlePath is the in-Box path of the per-Box trust bundle every Table
// variable names; the Runners mount the bundle there.
const BundlePath = "/trust-bundle.crt"

// Runtime names, for an Ecosystem Strategy to say which row its toolchain uses.
const (
	OpenSSL = "OpenSSL-based tools"
	Git     = "git"
	Node    = "Node"
	JVM     = "JVM"
	DotNet  = ".NET"
	Go      = "Go"
	Cargo   = "cargo"
)

// Runtime is one TLS client family and what makes it trust the per-Box bundle:
// variables naming the bundle itself, and optionally a generated Artifact for
// a runtime that cannot read a PEM bundle.
type Runtime struct {
	Name     string
	Vars     []string
	Artifact *Artifact
}

// Artifact is a trust file derived from the bundle in a format the runtime
// reads, written into the per-Box directory; Var is then exported as
// Value(path).
type Artifact struct {
	File     string
	Generate func(bundle []byte) ([]byte, error)
	Var      string
	Value    func(path string) string
}

// Table lists every Runtime the Box can make trust the per-Box bundle.
var Table = []Runtime{
	{Name: OpenSSL, Vars: []string{"SSL_CERT_FILE"}},
	{Name: Git, Vars: []string{"GIT_SSL_CAINFO"}},
	{Name: Node, Vars: []string{"NODE_EXTRA_CA_CERTS"}},
	{Name: Go, Vars: []string{"SSL_CERT_FILE"}},
	{Name: DotNet, Vars: []string{"SSL_CERT_FILE"}},
	{Name: Cargo, Vars: []string{"CARGO_HTTP_CAINFO"}},
	{Name: JVM, Artifact: &Artifact{
		File: "truststore.jks",
		// The JVM reads no PEM bundle, and naming a truststore replaces the
		// JDK's defaults, so it is built from the whole bundle, public roots
		// included. No password: the JDK then skips the integrity check, and
		// the store holds only public certificates.
		Generate: JKS,
		Var:      "JAVA_TOOL_OPTIONS",
		Value: func(path string) string {
			return "-Djavax.net.ssl.trustStore=" + path + " -Djavax.net.ssl.trustStoreType=JKS"
		},
	}},
}

// Lookup returns the row for a runtime name.
func Lookup(name string) (Runtime, bool) {
	for _, rt := range Table {
		if rt.Name == name {
			return rt, true
		}
	}
	return Runtime{}, false
}

// Apply exports each row's variables through setenv, pointing at bundlePath,
// and for each row with an Artifact generates it from the bundle into dir
// first. An Artifact variable is appended after any value getenv reports, so
// an operator's flags survive and ours come last; plain variables overwrite.
// An error names the row it came from.
func Apply(rows []Runtime, bundlePath, dir string, getenv func(string) string, setenv func(key, value string) error) error {
	for _, rt := range rows {
		for _, v := range rt.Vars {
			if err := setenv(v, bundlePath); err != nil {
				return fmt.Errorf("trust bundle variable %s for %s could not be exported: %w", v, rt.Name, err)
			}
		}
		a := rt.Artifact
		if a == nil {
			continue
		}
		artifactErr := func(err error) error {
			return fmt.Errorf("trust artifact %s for %s: %w", a.File, rt.Name, err)
		}
		bundle, err := os.ReadFile(bundlePath)
		if err != nil {
			return artifactErr(err)
		}
		out, err := a.Generate(bundle)
		if err != nil {
			return artifactErr(err)
		}
		path := filepath.Join(dir, a.File)
		if err := os.WriteFile(path, out, 0o644); err != nil {
			return artifactErr(err)
		}
		val := a.Value(path)
		// The JVM takes the last of duplicate -D flags, so ours goes last.
		if prior := getenv(a.Var); prior != "" {
			val = prior + " " + val
		}
		if err := setenv(a.Var, val); err != nil {
			return fmt.Errorf("trust bundle variable %s for %s could not be exported: %w", a.Var, rt.Name, err)
		}
	}
	return nil
}
