# The one registry of seam fixture names (issue #8574). `nix run .#regen`
# renders the names into cmd/launcher/internal/seamtest/fixtures.json. Regen
# calls this with a throwing scope and reads only builtins.attrNames, so keys
# must stay literal: a key computed from the scope fails regen.
scope:
let
  inherit (scope)
    pkgs
    internals
    dockerHarness
    bwrapHarness
    butlerHarness
    opencodeHarness
    ;
  # The registries box hands prompt assembly, so the Go golden test assembles
  # from the exact bytes the goldens were produced under.
  registryJson = pkgs.writeText "fragments-registry.json" (
    builtins.toJSON (import ../lib/fragments.nix)
  );
  gateVocabularyJson = pkgs.writeText "gate-vocabulary.json" (
    builtins.toJSON (builtins.attrNames (import ../lib/gate-vocabulary.nix).gates)
  );
  promptContractRegistryJson = pkgs.writeText "prompt-contract-registry.json" (
    builtins.toJSON (import ../lib/prompt-contract.nix).validateMarkers
  );
  forbiddenMarkersRegistryJson = pkgs.writeText "forbidden-markers-registry.json" (
    builtins.toJSON (import ../lib/prompt-contract.nix).forbiddenMarkers
  );
  researchVerdictsParity = import ./research-verdicts-parity.nix { inherit pkgs; };
  promptContractParityFixtures = pkgs.writeText "prompt-contract-parity-fixtures.json" (
    builtins.toJSON (import ../lib/prompt-contract.nix).parityFixtures
  );
in
{
  "outcome-contract.md" = internals.outcomeContractFile;
  "comms-contract.md" = internals.commsContractFile;
  "check-contract.md" = internals.checkContractFile;
  "research-outcome-contract.md" = internals.researchOutcomeContractFile;
  "driver-preamble.sh" = internals.driverPreambleFile;
  "agent-paths-preamble.sh" = internals.agentPathsPreambleFile;
  "fragments-registry.json" = registryJson;
  "forbidden-markers-registry.json" = forbiddenMarkersRegistryJson;
  "gate-vocabulary.json" = gateVocabularyJson;
  "prompt-contract-registry.json" = promptContractRegistryJson;
  "prompt-contract-parity-fixtures.json" = promptContractParityFixtures;
  "research-verdicts-parity.json" = researchVerdictsParity;
  "launcher-run-input.json" = internals.runInputDocumentFile;
  "launcher-run-input-docker.json" = dockerHarness.internals.runInputDocumentFile;
  "launcher-run-input-bwrap.json" = bwrapHarness.internals.runInputDocumentFile;
  "launcher-run-input-butler.json" = butlerHarness.internals.runInputDocumentFile;
  "prompts" = internals.promptDir;
  "agent-files-claude" = internals.homeLayoutDir;
  "agent-files-opencode" = opencodeHarness.internals.homeLayoutDir;
  "nix-checks-skill.md" = ../skills/nix-checks/SKILL.md;
  "connector-tracker-filer-dedup.md" =
    ../templates/connector-tracker/fragments/connectorname/filer-dedup.md;
}
