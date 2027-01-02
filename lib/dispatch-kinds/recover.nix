# Queue-mode `spindrift recover` relays a work Box's stranded outbox bundle
# through the work merge gate and runs no Box, so its Box-facing fields mirror
# work's. PriorityFirst lands stranded work before a new Box starts. The host's
# eligible-bundle count is an upper bound, so a child may still exit 2.
let
  labelRegistry = import ../labels.nix;
in
rec {
  name = "recover";
  verb = "recover";
  keying = "ByIssue";
  labels = "LabelsConfigured";
  settle = "SettleMerge";
  daemonPriority = "PriorityFirst";
  enablement = "EnabledByOutboxRelay";
  demandSource = "DemandHostOutbox";
  findingLabel = "agent-review-finding";
  triggerLabel =
    (builtins.head (builtins.filter (r: r.role == "RecoverTrigger") labelRegistry.recoverTrigger)).name;
  contract = "ContractLanding";
  filerRelayGate = "FILER_FILE_RELAY_WORK";
  tracker = "TrackerWork";
  announceVerb = "recovering";
  preflight = {
    when = "none";
  };
  statuses = (import ../prompt-contract.nix).outcomeStatusesFor name;
  goVar = "Recover";
}
