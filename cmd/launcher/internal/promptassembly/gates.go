package promptassembly

// Gates computes every gate the prompt fragment registry (lib/fragments.nix)
// reads, with no I/O. Each key is the name the registry's gate column uses,
// so the two must stay in step.
func Gates(e Env) map[string]bool {
	g := map[string]bool{}

	// Each gate fires when its skill was baked at DRIVER_SKILLS_DIR/<name>/SKILL.md.
	// BEGIN GENERATED SKILL-BAKED GATES -- nix run .#regen -- DO NOT EDIT
	g["CAVEMAN_BAKED"] = e.CavemanSkillBaked
	g["TDD_BAKED"] = e.TDDSkillBaked
	g["COMMIT_BAKED"] = e.CommitSkillBaked
	g["CODE_REVIEW_BAKED"] = e.CodeReviewSkillBaked
	g["AUTO_FORMAT_BAKED"] = e.AutoFormatSkillBaked
	g["AUTO_LINT_BAKED"] = e.AutoLintSkillBaked
	g["CHECK_HYGIENE_BAKED"] = e.CheckHygieneSkillBaked
	g["CODE_COMMENTS_BAKED"] = e.CodeCommentsSkillBaked
	g["NIX_CHECKS_BAKED"] = e.NixChecksSkillBaked
	g["PRINCIPLE_FIX_ROOT_CAUSES_BAKED"] = e.PrincipleFixRootCausesSkillBaked
	g["PRINCIPLE_LAZINESS_PROTOCOL_BAKED"] = e.PrincipleLazinessProtocolSkillBaked
	g["PRINCIPLE_REDESIGN_FROM_FIRST_PRINCIPLES_BAKED"] = e.PrincipleRedesignFromFirstPrinciplesSkillBaked
	// END GENERATED SKILL-BAKED GATES

	// Baking the tdd skill subtracts the inline red/green/refactor fallback
	// rather than adding to it (issue #3219), so the off arm needs a gate of
	// its own to render.
	g["TDD_UNBAKED"] = !e.TDDSkillBaked

	// Baking the commit skill subtracts the inline Conventional Commits format
	// rules rather than deferring to the skill on top of them (issue #3222).
	g["COMMIT_UNBAKED"] = !e.CommitSkillBaked

	// The skill carries the timing-failure diagnosis; without it the CHECK
	// slice restates it inline (issue #7699).
	g["CHECK_HYGIENE_UNBAKED"] = !e.CheckHygieneSkillBaked

	// The hunt dimensions render unconditionally (issue #3226), so this pair
	// only picks execution mode: fan out to the baked skill's two axes, or
	// hunt every dimension solo (issue #3222).
	g["CODE_REVIEW_UNBAKED"] = !e.CodeReviewSkillBaked

	// FILER_ENABLED, WORKER_PROVISIONED, and SCOUT_PROVISIONED all key off
	// roster membership (issues #5330, #5331) — see lib/mkHarness.nix's
	// scoutProvisioned comment.
	g["FILER_ENABLED"] = e.FilerEnabled
	g["FILER_ABSENT"] = !e.FilerEnabled
	g["WORKER_PROVISIONED"] = e.WorkerProvisioned
	g["SCOUT_PROVISIONED"] = e.ScoutProvisioned

	g["SCOUT_ABSENT"] = !e.ScoutProvisioned

	// An advise-only dispatch is scout-less by construction, so either brief
	// gate would dangle a "read the brief" instruction on a file that kind
	// never writes. The registry allows one gate per row, so the conjunctions
	// live here.
	landsCode := !e.descriptor().AdviseOnly
	g["COORDINATOR_SCOUT_BRIEF"] = e.WorkerProvisioned && e.ScoutProvisioned && landsCode
	g["WORKER_SCOUT_BRIEF"] = e.ScoutProvisioned && landsCode

	for k, v := range trackerGates(e) {
		g[k] = v
	}

	for k, v := range accessForgeGates(e) {
		g[k] = v
	}

	// Empty or unknown means log although the schema default is "socket"
	// (issue #4376): an older host launcher forwards nothing and still speaks
	// the log carrier.
	socket := e.SignalCarrier == "socket"
	g["SIGNAL_CARRIER_SOCKET"] = socket

	// Presence is the gate, like CI_FAILURE_SUMMARY below: the host forwards
	// review text only when the open PR has threads to answer. Set ahead of the
	// loop so its _LOG/_SOCKET pair picks the carrier-correct disposition step.
	g["PR_REVIEW_TEXT"] = e.PRReviewText != ""
	g["PR_REVIEW_AUTOMATED"] = e.PRReviewAutomated

	// Each signal-carrying gate splits into a log/socket pair so one registry
	// row per fragment can pick the carrier variant. Both are false when the
	// base gate is off: a plain conjunction, not lib/fragment-pairs.nix's
	// exactly-one-on inverseOf.
	for _, base := range []string{
		"PR_FORGE_READ_ONLY",
		"FILER_FILE_RELAY",
		"RESEARCH_VERDICT_RELAYED",
		"PR_REVIEW_TEXT",
	} {
		g[base+"_LOG"] = g[base] && !socket
		g[base+"_SOCKET"] = g[base] && socket
	}

	// The carrier pair of the Box-side PR-intent and landing steps. No base
	// gate: every Box is read-only, so the carrier alone picks the arm.
	g["BOX_ACCESS_READ_ONLY_LOG"] = !socket
	g["BOX_ACCESS_READ_ONLY_SOCKET"] = socket

	g["AUTO_FORMAT"] = e.AutoFormat
	g["AUTO_LINT"] = e.AutoLint

	// The forwarded value's presence is the gate; there is no separate boolean
	// knob (issue #426).
	g["CI_FAILURE_SUMMARY"] = e.CIFailureSummary != ""

	// Same presence-is-the-gate shape (ADR 0057, issue #4073).
	g["CHORE_PATCH_CLASSES"] = e.ChorePatchClasses != ""

	// Same shape; set only for a records-scoped Chore (issue #5008).
	g["CHORE_INPUT"] = e.ChoreInput != ""

	return g
}
