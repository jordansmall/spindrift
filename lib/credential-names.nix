# The credential names a Harness reads, from one exported `mkHarness` argument
# set; pure, it never forces a Harness. It does not re-run mkHarness's
# backend-row checks, so a refused set can yield names for a Harness that never
# builds. Any one name in a `driver.credentials` entry's `anyOf` satisfies it;
# `envMerges` lists `env` names only, as `into` is no credential.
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
