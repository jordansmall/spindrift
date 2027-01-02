package main

import (
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/reconcile"
)

// readContext is the read-only startup wiring doctor and reconcile share (ADR
// 0013). Unlike launchContext it never takes the accumulation lock, builds no
// runner and runs no check: the liveness probe and validation are lazy.
type readContext struct {
	config       config
	issueTracker forge.IssueTracker
	codeForge    forge.CodeForge
	capabilities forge.Capabilities
}

// newReadContext loads config and wires the tracker and forge, applying kind
// and selfContained the way bootstrap() does. It builds the adapters before
// any validate(), so an unregistered ISSUE_TRACKER or CODE_FORGE is an error
// here rather than a github fallback.
func newReadContext(connectors *connectorruntime.Runtime, kind *dispatchkind.Descriptor, selfContained bool) (rc readContext, err error) {
	c := applyDispatchKind(loadConfig(connectors), kind)
	c.selfContained = selfContained
	if err := checkBackendsRegistered(c); err != nil {
		// Carried so doctor can still report the bad name as a config finding.
		return readContext{config: c}, err
	}
	it, err := newIssueTracker(c)
	if err != nil {
		return readContext{config: c}, err
	}
	cf, err := newCodeForge(c, local.SanitizedParent{}, it)
	if err != nil {
		return readContext{config: c}, err
	}

	// CODE_FORGE and ISSUE_TRACKER select their backend.Descriptor rows
	// independently (ADR 0013).
	fs, _ := forgeStrategy(c.CodeForge)
	forgeDesc := fs.Descriptor
	tracker, _ := trackerStrategy(c.IssueTracker)
	trackerDesc := tracker.Descriptor
	caps := forge.ResolveCapabilities(cf, it, forgeDesc, trackerDesc)

	return readContext{
		config:       c,
		issueTracker: it,
		codeForge:    cf,
		capabilities: caps,
	}, nil
}

// reconcileLivenessProbe builds reconcile's LivenessProbe only for an
// in-box-unreachable tracker (issue #2941 AC2). The runner it wraps matters
// only for the probe's container check, which reconcile reaches for such a
// tracker alone, so any other tracker skips building a runner entirely.
func (rc readContext) reconcileLivenessProbe(pwd string) (reconcile.LivenessProbe, error) {
	if !rc.capabilities.TrackerDescriptor.InBoxUnreachableTracker {
		return nil, nil
	}
	runnerCfg := runnerConfig(rc.config)
	r, err := runnerForKind(rc.config, runnerCfg, pwd)
	if err != nil {
		return nil, err
	}
	return reconcile.NewFSProbe(pwd, r), nil
}

// readValidation pairs the full-report verdict with the report half of the
// doctorCheckSets call that produced it, so doctorReport does not call it
// again and re-Peek every route credential.
type readValidation struct {
	configErr    error
	reportChecks []doctor.Check
}

// validation classifies rc.config through validateConfigChecks, never
// validate()'s fail-fast dispatch gating. It is a method so that reconcile,
// which never calls it, pays no validation I/O.
func (rc readContext) validation() readValidation {
	classify, report := doctorCheckSets(rc.config)
	return readValidation{
		configErr:    validateConfigChecks(rc.config, classify),
		reportChecks: report,
	}
}
