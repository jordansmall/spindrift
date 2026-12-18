# The Security kind (ADR 0083): an issue-less, advise-only dispatch that
# triages one Security source's forge alerts and files findings, settling to
# its own Ledger the way the Butler does. The unit is a source, not a Chore:
# the units knob lists the sources a Consumer opts into, empty by default, and
# EnabledBySources draws the kind only while one is listed. PriorityFirst,
# listed after recover in lib/dispatch-kinds/default.nix, so a due sweep takes
# the next free slot ahead of work and research. It has no patch rung (no
# patchRef, patchLabel or unclaimedGate) and names no every, classes,
# patchClasses, promotion or patch knob; ledgerString and ledgerInt read an
# unnamed knob as ""/0. A source's prompt is prompts/security/<source>.md, never
# chores/, so BUTLER_CHORES can not sweep it as a tree Chore.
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
    dailyTokenCeiling = "SECURITY_DAILY_TOKEN_CEILING";
  };
  labels = "LabelsNone";
  prompts = {
    base = "security-prompt.md";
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
