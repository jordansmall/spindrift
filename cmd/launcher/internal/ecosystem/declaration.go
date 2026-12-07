package ecosystem

// Declaration is one registry declaration extracted from a committed config file.
type Declaration struct {
	Ecosystem       string // stamped by the walker from the matching Strategy's Name
	ConfigPath      string // repo-relative path it came from
	Host            string // url.URL.Host (hostname, plus ":port" if present)
	UpstreamBaseURL string // absolute http(s) URL, trailing "/" trimmed
	RegistryName    string // named sub-registry it came from (e.g. cargo's [registries.<name>]), else ""
	Scoped          bool   // npm-family scoped registry (e.g. "@org:registry="); the npm-family binding skips it
	Public          bool   // a public default the Strategy never routes; Extract notes it only when nothing else in the file is routed
	// Unreadable is the raw source expression of a registry URL the parser saw
	// but could not read literally (a variable, a property, interpolation). Such
	// a Declaration carries no Host or UpstreamBaseURL and is never routed:
	// Extract moves it onto its file's Note instead of returning it.
	Unreadable string
}

// Note reports a config file that exists but yields no Declaration row, or one
// that routes some Declarations but also names registry URLs it cannot read.
type Note struct {
	ConfigPath string
	Ecosystem  string
	// Skipped false means the file names no registry at all; true means every
	// registry it named was unusable (non-http(s), userinfo, or an unparseable
	// URL), which an operator must not mistake for "nothing declared".
	Skipped bool
	// Public holds the public defaults the file names, which no route serves.
	Public []Declaration
	// Unreadable holds the source expressions of registry URLs the file names but
	// discovery cannot read literally. A file with only these is Skipped; one
	// that also routes other URLs still reports them rather than guessing.
	Unreadable []string
}
