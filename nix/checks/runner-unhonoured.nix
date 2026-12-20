# Pins the runner rows' `unhonoured` declaration (issue #8445): what a family
# ignores is derived from the registry, never hand-copied, and every
# hand-declared entry names something real. Reads rows only, so no family or
# runtime name is quoted (runner-names-guard).
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatMap
    hasPrefix
    removePrefix
    ;
  rows = import ../../lib/runners/default.nix;
  index = rs: import ../../lib/runners/index.nix { rows = rs; };
  realIndex = index rows;
  others = rs: row: builtins.filter (o: o.name != row.name) rs;
  asDefault = k: "defaults.${k}";
  knobKeys = row: builtins.attrNames (row.knobs or { });
  mkHarnessArgs = builtins.functionArgs (import ../../lib/mkHarness.nix);
  schema = import ../../lib/env-schema.nix;

  missing =
    rs: ix:
    concatMap (
      row:
      concatMap (
        o:
        concatMap (
          k:
          if builtins.elem (asDefault k) ix.unhonoured.${row.name}.settings then
            [ ]
          else
            [ "${row.name} lacks ${asDefault k} (owned by ${o.name})" ]
        ) (knobKeys o)
      ) (others rs row)
    ) rs;

  stub = import ../fixtures/stub-runner-row.nix // {
    knobs.fooKnob = { };
  };
  withStub = rows ++ [ stub ];
  stubbed = index withStub;

  # A row with a mode in the enum it does not list, so a bad per-runtime mode exists.
  rowMissingAMode = builtins.head (
    builtins.filter (r: builtins.any (m: !(builtins.elem m r.networkModes)) realIndex.networkModes) rows
  );
  otherRow = builtins.head (others rows rowMissingAMode);
  forceUnhonoured = rs: builtins.tryEval (builtins.deepSeq (index rs).unhonoured "forced");
  withUnhonoured =
    declaration: [ (rowMissingAMode // { unhonoured = declaration; }) ] ++ others rows rowMissingAMode;
  handDeclared = concatMap (
    row: map (setting: { inherit row setting; }) row.unhonoured.settings
  ) rows;
in
{
  runner-unhonoured-completeness =
    assert assertMsg (missing rows real == [ ])
      "lib/runners/index.nix unhonoured must list every other row's knob: ${builtins.concatStringsSep "; " (missing rows real)}";
    pkgs.runCommand "runner-unhonoured-completeness" { } "touch $out";

  runner-unhonoured-derived-not-hand-copied =
    assert assertMsg (builtins.all (
      r: builtins.elem "defaults.fooKnob" stubbed.unhonoured.${r.name}.settings
    ) rows) "a knob on a third row must land in every other family's unhonoured settings";
    assert assertMsg (
      !builtins.elem "defaults.fooKnob" stubbed.unhonoured.${stub.name}.settings
    ) "a row must not list its own knobs as unhonoured";
    assert assertMsg (missing withStub stubbed == [ ])
      "unhonoured must stay complete with a third row: ${builtins.concatStringsSep "; " (missing withStub stubbed)}";
    pkgs.runCommand "runner-unhonoured-derived-not-hand-copied" { } "touch $out";

  runner-unhonoured-settings-are-real =
    let
      bad = builtins.filter (
        e:
        if hasPrefix "defaults." e.setting then
          !(schema ? ${removePrefix "defaults." e.setting})
        else
          !(mkHarnessArgs ? ${e.setting})
      ) handDeclared;
    in
    assert assertMsg (bad == [ ])
      "unhonoured names a setting that is not an mkHarness argument or env-schema key: ${
        builtins.concatStringsSep ", " (map (e: "${e.row.name}:${e.setting}") bad)
      }";
    pkgs.runCommand "runner-unhonoured-settings-are-real" { } "touch $out";

  runner-unhonoured-validation-throws =
    let
      unlistedMode = builtins.head (
        builtins.filter (m: !(builtins.elem m rowMissingAMode.networkModes)) realIndex.networkModes
      );
      okRuntime = builtins.head rowMissingAMode.runtimes;
    in
    assert assertMsg (forceUnhonoured rows).success "the real rows must pass unhonoured validation";
    assert assertMsg (
      !(forceUnhonoured (withUnhonoured {
        settings = [ ];
        networkModes.${okRuntime} = [ unlistedMode ];
      })).success
    ) "a per-runtime mode outside the row's networkModes must throw";
    assert assertMsg (
      !(forceUnhonoured (withUnhonoured {
        settings = [ ];
        networkModes.not-a-runtime = [ "open" ];
      })).success
    ) "a runtime key outside the row's runtimes must throw";
    assert assertMsg (
      !(forceUnhonoured (withUnhonoured {
        settings = map asDefault (knobKeys otherRow);
        networkModes = { };
      })).success
    ) "a hand-declared other-row knob must throw";
    pkgs.runCommand "runner-unhonoured-validation-throws" { } "touch $out";
}
