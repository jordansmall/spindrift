package forge

// SeedScope is the opaque seed-branch scope a dependent's blocker gate is
// resolved against under CODE_FORGE=local. A zero SeedScope means no scope, as
// on every non-local forge, so the blocker is judged by PR/issue state alone.
type SeedScope struct {
	parent string // sanitized parent token the containment query keys on
	branch string // operator-facing branch label, rendered by the local adapter
}

// NewSeedScope pairs a resolver's sanitized parent token with the
// adapter-rendered branch label. Production code builds a non-zero one only
// in package localloop; tests build scopes directly.
func NewSeedScope(parent, branch string) SeedScope { return SeedScope{parent: parent, branch: branch} }

// String renders the adapter-supplied branch label for hold diagnostics.
func (s SeedScope) String() string { return s.branch }

// Parent returns the sanitized parent token the local adapter builds its
// containment query's Integration branch from.
func (s SeedScope) Parent() string { return s.parent }
