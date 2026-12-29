package main

import (
	"errors"
	"fmt"
	"io"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
)

// forgejoVersionGateName names the gate in gateRegistry.
const forgejoVersionGateName = "forgejo-version"

// forgejoReviewFloor is the oldest Forgejo major whose review-thread reply
// route PR_REVIEW_FEEDBACK needs (ADR 0081). The floor is a fact about the
// server, not the backend row, so it is checked against the live version. Keep
// it in step with connectors/forgejo's minReplyMajor.
const forgejoReviewFloor = 15

// forgejoVersionGate refuses a launch whose Forgejo server is too old to reply
// in a review thread, before any Dispatch.
var forgejoVersionGate = launchGate{
	Name:       forgejoVersionGateName,
	Applicable: forgejoVersionApplies,
	Network:    true,
	Check: func(c config, _ forge.Capabilities, w io.Writer) error {
		return checkForgejoVersionGate(c, w)
	},
}

// forgejoVersionApplies reports whether PR review feedback runs against the
// forgejo code forge. With the knob off the gate makes no version call. A
// forgejo forge not read through its Connector is refused by the Check, not
// skipped, so the floor never fails open.
func forgejoVersionApplies(c config) bool {
	return c.PrReviewFeedback && c.CodeForge == backend.Forgejo.Name
}

// checkForgejoVersionGate reads the server's version through the forgejo
// Connector and refuses one below forgejoReviewFloor. A Connector that cannot
// report a version cannot prove the floor, so it refuses too.
func checkForgejoVersionGate(c config, _ io.Writer) error {
	refuse := func(why string) error {
		return newLaunchGateConfigError("PR_REVIEW_FEEDBACK needs Forgejo v%d or later to reply in a review thread, but %s", forgejoReviewFloor, why)
	}
	row, ok := c.connectors.Row(backend.Forgejo.Name)
	if !ok || !backendkit.ForgeReadsThroughConnector(row) {
		return refuse("the forgejo code forge is not read through a forgejo Connector")
	}
	strategy, ok := backendkit.ByName(backend.Forgejo.Name)
	if !ok || strategy.ServerVersion == nil {
		return refuse("the forgejo backend cannot report its server's version")
	}
	v, err := strategy.ServerVersion(backendShared(c), c.knobLookup)
	if errors.Is(err, connectorforge.ErrNoServerVersion) {
		return refuse("the forgejo Connector does not report its server's version")
	}
	if err != nil {
		// Only a failed Connector call that is not a content refusal (a Permanent
		// class or a refused answer, which a retry will not change) is
		// connectivity; a setup failure before the call is config.
		if !errors.Is(err, connectorhost.ErrCall) || errors.Is(err, connectorforge.ErrAnswer) || connectorhost.ErrorClass(err) == connectorhost.Permanent {
			return refuse(fmt.Sprintf("the server's version could not be read: %q", err.Error()))
		}
		return fmt.Errorf("%w: reading the Forgejo server version failed: %w", doctor.ErrConnectivity, err)
	}
	if v.Major < forgejoReviewFloor {
		return refuse(fmt.Sprintf("the server reports version %s", v.Version))
	}
	return nil
}
