package registrypathset

import (
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrydiscover"
)

// DeriveFromGitRef is Derive over the config files committed at ref: the
// Accumulation repo (ADR 0033) is bare, and no uncommitted working-tree state
// may reach the result.
func DeriveFromGitRef(repoDir, ref string, rows []ecosystem.Strategy) ([]HostPathSet, error) {
	declared, _, err := registrydiscover.ExtractFromGitRef(repoDir, ref, rows)
	if err != nil {
		return nil, err
	}
	return fromDeclarations(declared), nil
}
