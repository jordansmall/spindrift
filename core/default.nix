# Plain-Nix core entry point (ADR 0073): the root batteries flake plain-imports
# this and core/flake.nix wraps it. Reads ../lib in place.
{
  lib.mkHarness = import ../lib/mkHarness.nix;

  lib.credentialNames = import ../lib/credential-names.nix;

  # The SDK's Go source (ADR 0073): a compiled Connector builds against it
  # through `core`, never a relative path out of its own directory.
  lib.sdkSrc = ../sdk;

  # A Connector's conformance suite (go fmt/vet/test plus the launcher's
  # conformance test against its wasm), returned per system for its own
  # subflake's `checks`.
  lib.connectorChecks = import ../lib/connector-checks.nix;

  # The core Driver rows (ADR 0073): a Connector contributes its Driver's row
  # through `core`, never a relative path out of its own directory.
  lib.driverEntries = { lib }: (import ../lib/drivers { inherit lib; }).entries;

  # Roster helpers (issue #2560). normalizeRosterResult stays internal
  # test-support machinery, so it is deliberately not exported here.
  lib.rosterLib =
    args:
    let
      roster = import ../lib/roster.nix args;
    in
    {
      inherit (roster) normalizeRoster dropOptedOut defaultRoster;
    };

  # What each runner family ignores (issue #8445), keyed by family name, for a
  # mkHarness caller to read at evaluation time. Derived from the runner rows.
  lib.unhonouredSettings = (import ../lib/runners/index.nix { }).unhonoured;

  # The flake-parts shim, for Consumer flakes that want the declarative
  # options (ADR 0001).
  flakeModules.default = ../lib/flakeModule.nix;
}
