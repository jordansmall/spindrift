# Shared bindings of the connector-driver-rows checks: the harness constructor
# over the fixture and first-party Connectors' Driver rows, and the `evaluates`
# probes. connector-driver-rows.nix and connector-driver-rows-linux.nix both
# take their bindings from here.
{
  pkgs,
  fixtures,
  nixpkgs,
  system,
}:
rec {
  registry = import ../../../lib/drivers/default.nix { inherit (pkgs) lib; };
  core = import ../../../core;
  mkHarness =
    extra:
    import ../../../lib/mkHarness.nix (
      {
        inherit nixpkgs system;
        packages = p: [ p.hello ];
      }
      // extra
    );
  # The fixture Driver Connector's own row: a full lib/drivers row plus
  # `module`, with a credential env already in core's generated scrub set.
  fixtureConnector = (import ../../fixtures/connector).lib.connector { inherit core; };
  fixtureRow = (import ../../fixtures/connector/data.nix { inherit core; }).driver;
  withRows = rows: mkHarness { driverRows = rows; };
  claudeConnector = (import ../../../connectors/claude).lib.connector { inherit core; };
  claudeRow = claudeConnector.data.driver pkgs.lib;
  piConnector = (import ../../../connectors/pi).lib.connector { inherit core; };
  piRow = piConnector.data.driver pkgs.lib;
  opencodeConnector = (import ../../../connectors/opencode).lib.connector { inherit core; };
  opencodeRow = opencodeConnector.data.driver pkgs.lib;
  # Forces the validation chain without a build.
  evaluates =
    h: (builtins.tryEval (builtins.seq h.internals.runInputDocumentFile.drvPath true)).success;
  preambleEvaluates =
    h: (builtins.tryEval (builtins.seq h.internals.driverPreambleFile.drvPath true)).success;
}
