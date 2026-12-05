// Package runtimetrust is the Runtime trust table: which variables point each
// kind of TLS client at the per-Box trust bundle under Intercept Binding
// (ADR 0079). Rows are values only and ecosystem-neutral, so every Box gets
// them whichever Ecosystem Strategies are present.
package runtimetrust

// BundlePath is the in-Box path of the per-Box trust bundle every Table
// variable names; the Runners mount the bundle there.
const BundlePath = "/trust-bundle.crt"

// Runtime is one TLS client family and the variables that make it trust the
// per-Box bundle.
type Runtime struct {
	Name string
	Vars []string
}

// Table lists every Runtime the Box exports bundle-pointing variables for.
var Table = []Runtime{
	{Name: "OpenSSL-based tools", Vars: []string{"SSL_CERT_FILE"}},
	{Name: "git", Vars: []string{"GIT_SSL_CAINFO"}},
	{Name: "Node", Vars: []string{"NODE_EXTRA_CA_CERTS"}},
}
