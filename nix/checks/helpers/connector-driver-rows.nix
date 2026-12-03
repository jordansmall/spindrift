# Shared bindings of the connector-driver-rows checks: the harness constructor
# over the fixture and first-party Connectors' Driver rows, the opencode
# shadow fixtures, and the `evaluates` probes. connector-driver-rows.nix and
# connector-driver-rows-linux.nix both take their bindings from here.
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
  # opencode rejects the schema's bare claude ids (issue #5355), so each
  # Harness selecting it names its models; the worker's is dropped silently.
  opencodeDefaults = fixtures.opencodeNamespacedDefaults;
  opencodeModels = {
    models.default = fixtures.opencodeDefaultModel;
    models.roster = (import ../../../lib/roster.nix { inherit (pkgs) lib; }).defaultRoster {
      models = {
        scout = opencodeDefaults.scoutModel;
        filer = opencodeDefaults.filerModel;
        reviewer = opencodeDefaults.reviewModel;
        worker = "";
      };
    };
  };
  # claude has no native Strategy (issue #6799), so shadow and primary mode
  # are exercised on a native Driver, opencode, whose Connector row is core's
  # row plus a wasm: the fixture's, which is not the batteries build.
  opencodeRow = registry.entries.opencode // {
    module = fixtureRow.module;
  };
  shadowOn = mkHarness {
    driver = "opencode";
    defaults = opencodeDefaults;
    driverRows.opencode = opencodeRow;
    shadowDrivers = [ "opencode" ];
  };
  # A Consumer module wiring opencode's Connector row, as a Connector's own
  # data would, with the Consumer's `extra` switches on it.
  opencodeConnectorModule = extra: {
    spindrift.connectorData = [
      {
        name = "opencode";
        driver = opencodeRow;
      }
    ];
    spindrift.connectors.opencode = extra;
    perSystem.spindrift.agents.drivers.opencode = opencodeModels;
  };
  # Forces the validation chain without a build.
  evaluates =
    h: (builtins.tryEval (builtins.seq h.internals.runInputDocumentFile.drvPath true)).success;
  preambleEvaluates =
    h: (builtins.tryEval (builtins.seq h.internals.driverPreambleFile.drvPath true)).success;
}
