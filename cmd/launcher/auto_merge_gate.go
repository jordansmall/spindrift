package main

import (
	"io"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/forge"
)

// autoMergeGateName names the gate in gateRegistry.
const autoMergeGateName = "auto-merge"

// autoMergeGate refuses a launch that would land a PR under MERGE_MODE=auto
// when the repo does not allow the forge's native auto-merge. It keys on the
// kind's LandsPR axis, not a kind name, so every verb that can land a PR is
// held to it; doctor and preview carry the default kind.
var autoMergeGate = launchGate{
	Name:       autoMergeGateName,
	Applicable: func(c config) bool { return c.MergeMode == "auto" && c.kind().LandsPR },
	Network:    true,
	Check:      checkAutoMergeGate,
}

func checkAutoMergeGate(c config, caps forge.Capabilities, _ io.Writer) error {
	if caps.PRForge == nil {
		return newLaunchGateConfigError("MERGE_MODE=auto requires CODE_FORGE=%s (got %q) — auto-merge is a native PR-forge feature with no meaning off a PR forge; switch to MERGE_MODE=manual or immediate", backendkit.AutoMergeForges(backendkit.Strategies()), c.CodeForge)
	}
	canAuto, err := caps.PRForge.CanAutoMerge()
	if err != nil {
		return newLaunchGateConnectivityError(err, "MERGE_MODE=auto: auto-merge capability check failed: %v", err)
	}
	if !canAuto {
		s, _ := backendkit.ByName(c.CodeForge)
		return newLaunchGateConfigError("MERGE_MODE=auto: the repo does not allow auto-merge%s; or switch to MERGE_MODE=manual", s.AutoMergeRemedyClause(backendShared(c)))
	}
	return nil
}
