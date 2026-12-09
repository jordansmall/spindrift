package forge

// ServerVersion is what a forge server reports of its own release: Version is
// the raw string, Major the number its Connector parsed from it.
type ServerVersion struct {
	Version string
	Major   int
}
