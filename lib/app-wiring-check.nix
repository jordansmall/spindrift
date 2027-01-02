# The shape two checks guard (regen-app-wiring in nix/checks/schema-drift.nix,
# regen-goldens-app-wiring in nix/checks/promptassembly-linux.nix): flake.nix's
# apps.<name> must resolve to the derivation the check itself built. Each
# `*Reason` is a sentence fragment the shared diagnostic tail continues, so it
# takes no trailing punctuation.
{ pkgs }:
{
  name,
  apps,
  package,
  exposedReason,
  sameEnvReason,
}:
let
  inherit (pkgs.lib) assertMsg;
  expectedProgram = "${package}/bin/${name}";
in
assert assertMsg (builtins.hasAttr name apps)
  "${exposedReason}, got top-level app names: ${builtins.toJSON (builtins.attrNames apps)}";
assert assertMsg (
  apps.${name}.type == "app"
) "flake.nix's top-level apps.${name} must be a real app, got: ${builtins.toJSON apps.${name}}";
assert assertMsg (
  apps.${name}.program == expectedProgram
) "${sameEnvReason}: ${apps.${name}.program} != ${expectedProgram}";
pkgs.runCommand "${name}-app-wiring" { } ''
  [ -x ${expectedProgram} ]
  touch $out
''
