# The Security kind (ADR 0083): an issue-less, advise-only dispatch that
# triages one Security source's forge alerts and files findings, settling to
# its own Ledger the way the Butler does. The unit is a source, not a Chore:
# the units knob lists the sources a Consumer opts into, empty by default, and
# EnabledBySources draws the kind only while one is listed. PriorityFirst,
# listed after recover in lib/dispatch-kinds/default.nix, so a due sweep takes
# the next free slot ahead of work and research. It has no patch rung (no
# patchRef, patchLabel or unclaimedGate) and names no every, patchClasses or
# patch knob; ledgerString and ledgerInt read an unnamed knob as ""/0. Its
# promotion rung is the Butler's, off the kind's own knobs: classes is
# SECURITY_SOURCE_CLASSES (a per-source allow-list, default dependency-bump
# only) and maxPromotionsPerDay is SECURITY_MAX_PROMOTIONS_PER_DAY (0 is off),
# counted apart from the Butler's under the kind's own ref namespace. Its
# findings need the reviewer's concurrence to promote, so the kind keeps an
# in-Box `reviewer` under its own prompt, as the Butler does. severityFloor and
# severityPriorities name the knobs for the alert-severity floor and the
# severity-to-priority-label map the host applies to findings (ADR 0083); an
# unnamed one reads as ""/0. A
# source's prompt is prompts/security/<source>.md, never chores/, so
# BUTLER_CHORES can not sweep it as a tree Chore.
rec {
  name = "security";
  verb = "security";
  keying = "ByChore";
  ledgerRefNamespace = "refs/spindrift/security/";
  keyPrefix = "security-";
  unitPromptDir = "security";
  doctorAdr = "0083";
  knobs = {
    units = "SECURITY_SOURCES";
    maxSweepsPerDay = "SECURITY_MAX_SWEEPS_PER_DAY";
    maxFindingsPerDay = "SECURITY_MAX_FINDINGS_PER_DAY";
    maxFindingsPerSweep = "SECURITY_MAX_FINDINGS_PER_SWEEP";
    classes = "SECURITY_SOURCE_CLASSES";
    maxPromotionsPerDay = "SECURITY_MAX_PROMOTIONS_PER_DAY";
    severityFloor = "SECURITY_SEVERITY_FLOOR";
    severityPriorities = "SECURITY_SEVERITY_PRIORITIES";
    dailyTokenCeiling = "SECURITY_DAILY_TOKEN_CEILING";
  };
  labels = "LabelsNone";
  prompts = {
    base = "security-prompt.md";
    reviewer = "security-review-prompt.md";
  };
  settle = "SettleLedger";
  adviseOnly = true;
  completeBanner = "findings filed";
  daemonPriority = "PriorityFirst";
  enablement = "EnabledBySources";
  demandSource = "DemandChildReported";
  findingLabel = (builtins.head (import ../labels.nix).securityFinding).name;
  contract = "ContractInline";
  filerRelayGate = "FILER_FILE_RELAY_SECURITY";
  tracker = "TrackerWork";
  announceVerb = "triaging";
  preflight = {
    when = "drawn";
    flag = "--security";
  };
  statuses = (import ../prompt-contract.nix).outcomeStatusesFor name;
  goVar = "Security";
}
