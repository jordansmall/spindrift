# The Security kind (ADR 0083): an issue-less dispatch whose Box only advises,
# triaging one Security source's forge alerts and settling to its own Ledger as
# the Butler does. The unit is a source, not a Chore. It has a promotion rung
# off its own knobs but no patch rung. A source's prompt is
# prompts/security/<source>.md, never chores/, so BUTLER_CHORES cannot sweep it.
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
