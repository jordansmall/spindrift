# Queue-mode `spindrift recover`: it relays a finished work Box's stranded
# outbox bundle through the work merge gate and runs no Box, so its Box-facing
# fields mirror work's. PriorityFirst lands stranded work before a new Box
# starts. The host's count of eligible bundles is an upper bound, so a child may
# still exit 2. Demand also includes any open issue carrying triggerLabel.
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
