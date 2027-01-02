# Each quickstart wizard knob's canonical nix option path, single-sourced so
# quickstart_paths_gen.go's Nix literals cannot drift from lib/env-schema.nix's
# group/nixSubPath taxonomy (ADR 0037 Pass 2).
let
  schema = import ./env-schema.nix;
  resolveNixPath = import ./nixpath.nix;
  structuralPaths = import ./structural-paths.nix;
  driverMap = import ./driver-map.nix;
  # rosterDefaults never touches lib; mapAttrs is the one function the file's
  # other bindings use, so extend this stub if it grows another.
  rosterDefaults =
    (import ./roster-schema-defaults.nix { lib = { inherit (builtins) mapAttrs; }; }).rosterDefaults;
  knobNames = [
    "repoSlug"
    "gitUserName"
    "gitUserEmail"
    "issueTracker"
    "codeForge"
  ];
  schemaRootedPaths = builtins.listToAttrs (
    map (
      name:
      assert schema.${name}.flakeOption or false; # else resolveNixPath resolves a path the flake module never declares
      {
        inherit name;
        value = resolveNixPath name schema.${name};
      }
    ) knobNames
  );
  dotted = builtins.concatStringsSep ".";
  # Neither is a lib/env-schema.nix entry, so resolveNixPath cannot resolve
  # them: `runtime` comes from lib/structural-paths.nix and `drivers` from
  # lib/driver-map.nix, joined with "." the way resolveNixPath joins.
  structuralRootedPaths = {
    runtime = dotted structuralPaths.runtime;
    drivers = dotted driverMap.optionPaths.drivers;
  };
in
{
  paths = schemaRootedPaths // structuralRootedPaths;
  # Relative to one Driver's entry under `drivers`, not to the option root.
  driverEntryPaths = {
    driverModel = dotted driverMap.paths.model;
    driverByName = dotted driverMap.paths.byName;
  };
  # Every role a Driver entry's byName may set a model for. review-axis is
  # included: lib/roster.nix's modelFor honours byName.<name>.model before it
  # falls back to tracking the reviewer.
  rosterRoles = builtins.attrNames rosterDefaults;
  # The host `git config` keys the wizard reads to pre-fill the git identity
  # prompts: every schema member carrying a hostGitConfigKey.
  hostGitConfigKeys = builtins.listToAttrs (
    map (name: {
      inherit name;
      value = schema.${name}.hostGitConfigKey;
    }) (builtins.filter (name: schema.${name} ? hostGitConfigKey) (builtins.attrNames schema))
  );
}
