package promptassembly

// accessForgeGates computes the code-forge gate family.
func accessForgeGates(e Env) map[string]bool {
	g := map[string]bool{}

	// The IF BLOCKED PR step and landing line name a PR; OutboxRelayCapable
	// stands in for "this forge has PRs". A third-party forge is a fixed
	// host-mediated arm: the host relays its PRs and its branch goes out as an
	// outbox bundle, whatever capability bits were forwarded.
	relayCapable := e.OutboxRelayCapable || thirdParty(e.CodeForge)
	hostMediated := e.HostMediatedRemote && !thirdParty(e.CodeForge)
	g["PR_FORGE_READ_ONLY"] = relayCapable
	// The name carries no access infix, so lib/mkHarness.nix's
	// readOnlyReachableFragmentRows scans its fragments for forbidden markers:
	// keep them free of `git push`/`gh pr` text.
	g["NO_PR_FORGE"] = !relayCapable

	// On a host-mediated forge (ADR 0033) the clone source is a read-only mount
	// and the launcher lands the branch host-side; elsewhere, and always on a
	// third-party forge, the Box writes its branch to the outbox as a bundle.
	g["HOST_MEDIATED_PUSH"] = hostMediated
	g["OUTBOX_PUSH_READ_ONLY"] = !hostMediated

	return g
}
