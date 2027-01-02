# Eval-level pin for nix/eval-probe.nix. The probe lives under legacyPackages,
# which `nix flake check` never evaluates, so a rename of an attr it forces
# would break it silently. Every element of `one` and `expiredSurfaces` is
# forced because the lists are lazy.
{
  pkgs,
  nixpkgs,
  system,
  ...
}:
let
  probe = import ../eval-probe.nix { inherit nixpkgs system; };
  inherit (pkgs.lib) assertMsg;
in
{
  eval-probe-evaluates =
    assert assertMsg (builtins.all builtins.isString probe.one)
      "nix/eval-probe.nix `one` must evaluate, every forced element a string";
    assert assertMsg (
      builtins.isList probe.expiredSurfaces && builtins.all builtins.isString probe.expiredSurfaces
    ) "nix/eval-probe.nix `expiredSurfaces` must be a list of strings";
    pkgs.runCommand "eval-probe-evaluates" { } "touch $out";
}
