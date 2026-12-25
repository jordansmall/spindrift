# Issue #6770: every Connector subflake under connectors/<name> is its own
# release-please package with its own CODEOWNERS entry. `nix run .#regen` writes
# both the config and CODEOWNERS (regen-clean fails on a stale file); this check
# covers what regen cannot: that nix/connector-dirs.nix registers every
# directory, the manifest, which release-please owns, and that the renderers
# give a new Connector its package and line.
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatStringsSep
    hasInfix
    lessThan
    sort
    ;
  renderers = import ../../lib/renderers.nix;
  releaseConfig = import ../../lib/release-config.nix;
  manifest = builtins.fromJSON (builtins.readFile ../../.release-please-manifest.json);

  names = releaseConfig.connectors;
  registered = map baseNameOf (import ../connector-dirs.nix);

  unversioned = builtins.filter (name: !(manifest ? "connectors/${name}")) names;

  # A Connector no directory backs yet, to prove the renderers wire any new one.
  rendered = builtins.fromJSON (
    renderers.renderReleaseConfig releaseConfig.settings (names ++ [ "demo" ])
  );
  codeowners = renderers.renderCodeowners releaseConfig.owner [ "demo" ];
  root = rendered.packages.".";
  realRoot = releaseConfig.settings.packages.".";
in
{
  connector-ownership =
    assert assertMsg (sort lessThan registered == sort lessThan names)
      "connectors/ holds [${concatStringsSep ", " names}] but nix/connector-dirs.nix registers [${concatStringsSep ", " registered}]: add the directory to nix/connector-dirs.nix (CONTRIBUTING.md \"Adding a Connector\").";
    assert assertMsg (unversioned == [ ])
      "Connector(s) ${concatStringsSep ", " unversioned} have no version in .release-please-manifest.json: add `\"connectors/<name>\": \"0.1.0\"` for each (release-please owns the file, so regen does not write it).";
    assert assertMsg (
      !(builtins.elem (realRoot.component or null) names)
    ) "the root release-please package must not take a Connector's component name.";
    assert assertMsg
      (
        rendered.packages."connectors/demo".component or null == "demo"
        && builtins.elem "connectors" (root."exclude-paths" or [ ])
      )
      "renderReleaseConfig must give connectors/<name> its own component and keep \"connectors\" in the root package's exclude-paths (lib/renderers.nix).";
    assert assertMsg
      (hasInfix "\n* ${releaseConfig.owner}\n/connectors/demo/ ${releaseConfig.owner}\n" codeowners)
      "renderCodeowners must emit `/connectors/<name>/ <owner>` after the `* <owner>` line (lib/renderers.nix).";
    pkgs.runCommand "connector-ownership" { } "touch $out";
}
