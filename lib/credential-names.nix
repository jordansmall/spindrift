# The credential names a Harness reads, from one exported `mkHarness` argument
# set (issue #8443): `legacyPackages.<system>.spindriftHarnessArguments.drivers.<name>`.
# Pure over `args.nixpkgs.lib`; it never forces a Harness.
#
# It assumes an argument set mkHarness accepts and does not re-run mkHarness's
# backend-row checks, so a refused set can yield names for a Harness that never
# builds. Driver rows do go through the checks mkHarness applies.
#
# `driver.credentials` has one entry per rule, and any one name in `anyOf`
# satisfies it. `envMerges` lists the `env` names only: `into` is a scrub-list
# name, not a credential.
args:
let
  lib = args.nixpkgs.lib;
  connectorNames = import ./connector-names.nix;
  driverRegistry = import ./drivers/default.nix { inherit lib; };
  entry =
    (driverRegistry.resolveDriverRows (args.driverRows or { }) (
      args.driver or driverRegistry.shorthandDriver
    )).entry;
in
{
  driver = {
    credentials = map (
      rule:
      { anyOf = rule.env; } // lib.optionalAttrs (rule ? modelPrefix) { inherit (rule) modelPrefix; }
    ) entry.credentials;
    envFiles = driverRegistry.envFileNames entry;
    envMerges = driverRegistry.envMergeNames entry;
  };
  # A third-party row cannot set `credentialEnv` (connector-names.nix refuses
  # it), so a string one marks a first-party row without the wasm comparison
  # mkHarness's `backendFirstParty` needs pkgs for.
  backends = lib.mapAttrs (
    name: r:
    if builtins.isString (r.credentialEnv or null) then
      r.credentialEnv
    else
      connectorNames.derivedCredentialEnv name
  ) (args.backendRows or { });
}
