# The label registry: every label family the Harness writes, rendered into
# cmd/launcher/internal/doctor/labelmeta_gen.go. A plain attrset with no `{ lib
# }:` wrapper, so it imports with zero arguments.
let
  schema = import ./env-schema.nix;
  verdicts = import ./research-verdicts.nix;

  # Colors keyed by verdict token, paired below against research-verdicts.nix's
  # defaultVerdicts so the label name is never retyped. Only the name is shared:
  # that file's descriptions are prompt prose for the research agent.
  verdictColors = {
    recommend = "2cbe4e";
    reject = "e11d21";
    unclear = "d4c5f9";
  };
  verdictDescriptions = {
    recommend = "Relevant and enriched — promote it";
    reject = "False positive, not worth it, or a duplicate — close it";
    unclear = "Needs a human answer — answer, then re-apply agent-research";
  };
  # Go role names keyed by verdict token. A fourth verdict token with no role
  # here throws below, same as an unknown backend field in
  # lib/backends/default.nix.
  verdictRoles = {
    recommend = "ResearchVerdictRecommend";
    reject = "ResearchVerdictReject";
    unclear = "ResearchVerdictUnclear";
  };
in
rec {
  # Work-tier names are operator-configurable, so the schema knobs flow through.
  # role is the Go identifier suffix of the generated Meta<Role> var, so
  # doctor.go resolves a label's metadata by role even after a rename.
  work = [
    {
      role = "Dispatchable";
      name = schema.label.default;
      color = "0075ca";
      description = "Fully specified; ready for an AFK agent";
    }
    {
      role = "InProgress";
      name = schema.inProgressLabel.default;
      color = "e4e669";
      description = "An AFK agent is actively working this issue";
    }
    {
      role = "Failed";
      name = schema.failedLabel.default;
      color = "d93f0b";
      description = "Box failed or blocked, or its PR could not land; needs human triage";
    }
    {
      role = "Complete";
      name = schema.completeLabel.default;
      color = "0e8a16";
      description = "Agent work merged and green";
    }
  ];

  # Research standing/in-progress/failed: fixed names (ADR 0022), never
  # operator-configurable.
  research = [
    {
      role = "ResearchDispatchable";
      name = "agent-research";
      color = "fbca04";
      description = "Standing research queue; spindrift research and the daemon draw from it";
    }
    {
      role = "ResearchInProgress";
      name = "agent-research-in-progress";
      color = "bfd4f2";
      description = "A Box is reviewing this issue";
    }
    {
      role = "ResearchFailed";
      name = "agent-research-failed";
      color = "b60205";
      description = "Box crashed or produced no verdict; needs human triage";
    }
  ];

  # name comes from research-verdicts.nix's defaultVerdicts, never retyped here;
  # color, description and role come from the maps above, keyed by the same
  # verdict token.
  researchVerdicts = map (v: {
    role = verdictRoles.${v.verdict};
    name = v.label;
    color = verdictColors.${v.verdict};
    description = verdictDescriptions.${v.verdict};
  }) verdicts.defaultVerdicts;

  # Fixed names (ADR 0040), never operator-configurable.
  priority = [
    {
      role = "PriorityCritical";
      name = "agent-priority-critical";
      color = "d73a4a";
      description = "Drop everything — highest dispatch priority";
    }
    {
      role = "PriorityHigh";
      name = "agent-priority-high";
      color = "ff8c00";
      description = "Dispatch ahead of normal-priority issues";
    }
    {
      role = "PriorityLow";
      name = "agent-priority-low";
      color = "8a9ba8";
      description = "Dispatch behind normal-priority issues";
    }
  ];

  # A distinct shade from agent-research-unclear's d4c5f9 so the two never
  # collide in the GitHub label UI (TestTriageLabelMeta_ColorsAreDistinct).
  ambiguous = [
    {
      role = "Ambiguous";
      name = "agent-ambiguous-spec";
      color = "e0cffc";
      description = "An internally-contradictory issue; needs a human decision — not a crash";
    }
  ];

  # Research-finding provenance (ADR 0041): the label a research Box's Filer
  # applies to every issue it files. Unlike reviewFinding it renders into
  # TriageLabelMeta, so doctor offers to create it. Its color must stay distinct
  # from reviewFinding's d4c5f9, or TestTriageLabelMeta_ColorsAreDistinct trips.
  researchFinding = [
    {
      role = "ResearchFinding";
      name = "agent-research-finding";
      color = "c5def5";
      description = "Filed from a research finding";
    }
  ];

  # Butler-finding provenance (ADR 0056): the label a butler run's Filer applies
  # to every Chore finding it files. Doctor-visible and advisory like
  # researchFinding, with a distinct TriageLabelMeta color likewise.
  butlerFinding = [
    {
      role = "ButlerFinding";
      name = "agent-butler-finding";
      color = "f9d0c4";
      description = "Filed from a butler Chore finding";
    }
  ];

  # Butler-patch provenance (ADR 0057): the label the host applies alongside
  # butlerFinding's when it lands the finding itself as a patch PR rather than
  # leaving it for a worker to promote. Treated like butlerFinding.
  butlerPatch = [
    {
      role = "ButlerPatch";
      name = "agent-butler-patch";
      color = "5319e7";
      description = "Butler finding the host landed as a patch PR (ADR 0057)";
    }
  ];

  # Security-finding provenance (ADR 0083): the label a security run's Filer
  # applies to every finding it files. Doctor-visible and advisory like
  # butlerFinding, with a distinct TriageLabelMeta color likewise.
  securityFinding = [
    {
      role = "SecurityFinding";
      name = "agent-security-finding";
      color = "bf3989";
      description = "Filed from a security source finding";
    }
  ];

  # Tuning Chore finding provenance (ADR 0062): a PR closing an issue with this
  # label merges by hand. Treated like butlerFinding.
  tuningFinding = [
    {
      role = "TuningFinding";
      name = "agent-tuning-finding";
      color = "1d76db";
      description = "Filed from a tuning Chore finding; a PR closing it merges by hand (ADR 0062)";
    }
  ];

  # Flake finding provenance: settle files one when a no-op fix pass's single CI
  # re-run at an unchanged head goes green. Never carries a dispatch label.
  flakeFinding = [
    {
      role = "FlakeFinding";
      name = "agent-flake-finding";
      color = "006b75";
      description = "Filed from a CI check that failed then passed on a re-run at the same head";
    }
  ];

  # A local-tracker-only frontmatter marker, never a created label:
  # forge.DispatchLabels.AllLabels() excludes it, and the Go renderer must not
  # emit it into TriageLabelMeta or any doctor-visible create path.
  recoverable = [
    {
      role = "Recoverable";
      name = "agent-recoverable";
      color = "ededed";
      description = "Work is salvageable; run `spindrift recover` instead of a fresh dispatch";
    }
  ];

  # Review-finding provenance (ADR 0041), which doctor requires when a read-only
  # work deployment relays findings. Its color collides with
  # agent-research-unclear's, so it renders as the standalone
  # doctor.ReviewFindingLabelMeta.
  reviewFinding = [
    {
      role = "ReviewFinding";
      name = "agent-review-finding";
      color = "d4c5f9";
      description = "Filed from a non-blocking review finding";
    }
  ];

  # The closed bug/enhancement/chore vocabulary for a filed issue-intent's
  # `type` field (ADR 0041). It needs its own Go map, FindingTypeLabels: in
  # TriageLabelMeta, a lookup of "ready-for-agent" would be a finding type.
  findingType = [
    {
      role = "FindingTypeBug";
      name = "bug";
      color = "ee0701";
      description = "Filed as a bug finding";
    }
    {
      role = "FindingTypeEnhancement";
      name = "enhancement";
      color = "a2eeef";
      description = "Filed as an enhancement finding";
    }
    {
      role = "FindingTypeChore";
      name = "chore";
      color = "fef2c0";
      description = "Filed as a chore finding";
    }
  ];

  # agent-recover is the queue-mode label: it asks the host's recover kind to
  # adopt one issue's open PR and run the merge gate, and the claim clears it.
  # agent-recover-trigger only fires the Actions recover workflows. doctor lists
  # both as advisory, so each color must stay distinct from the other rows'.
  recoverTrigger = [
    {
      role = "RecoverTrigger";
      name = "agent-recover";
      color = "5ebeff";
      description = "Recover this issue: adopt its open PR and run the merge gate";
    }
    {
      role = "RecoverWorkflowTrigger";
      name = "agent-recover-trigger";
      color = "7057ff";
      description = "Fire the recover workflow: adopt this issue's open PR and run the merge gate";
    }
  ];

  # Fires a workflow dispatch run: the workflows write and clear it, and doctor
  # never creates or colors it (agent-recover-trigger lives in recoverTrigger so
  # doctor can). nix/checks/dispatch-labels.nix's requiredLabels reads it.
  triggerOnly = [
    "agent-trigger"
  ]
  ++ map (r: r.name) (builtins.filter (r: r.role == "RecoverWorkflowTrigger") recoverTrigger);
}
