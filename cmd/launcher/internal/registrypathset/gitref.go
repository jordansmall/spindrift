package registrypathset

import (
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrydiscover"
)

// DeriveFromGitRef is Derive for a git ref rather than a checkout on disk: the
// Accumulation repo (ADR 0033) is bare, so there is no working tree for Derive
// to read. It reads the config files committed at ref, so no uncommitted or
// divergent working-tree state can reach the result.
func DeriveFromGitRef(repoDir, ref string, rows []ecosystem.Strategy) ([]HostPathSet, error) {
	declared, _, err := registrydiscover.ExtractFromGitRef(repoDir, ref, rows)
	if err != nil {
		return nil, err
	}
	return fromDeclarations(declared), nil
}
