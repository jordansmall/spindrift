# Eval-level pins for lib/security-source-catalog.nix, the single declaration
# of the built-in Security sources (ADR 0083).
{ pkgs, ... }:
let
  inherit (pkgs.lib) assertMsg;
  catalog = import ../../lib/security-source-catalog.nix;
  promptsDir = ../../templates/default/prompts/security;
  promptStems = pkgs.lib.sort pkgs.lib.lessThan (
    map (pkgs.lib.removeSuffix ".md") (
      builtins.filter (n: pkgs.lib.hasSuffix ".md" n) (builtins.attrNames (builtins.readDir promptsDir))
    )
  );
  # Not under chores/: BUTLER_CHORES would sweep a source prompt as a tree Chore.
  catalogNames = pkgs.lib.sort pkgs.lib.lessThan catalog.names;
  row = builtins.head catalog.sources;
  throwsFor =
    name: rows: msg:
    let
      broken = builtins.tryEval (builtins.deepSeq (catalog.checkSources rows) "unreached");
    in
    assert assertMsg (!broken.success) msg;
    pkgs.runCommand name { } "touch $out";
in
{
  # The Go loader reads these names, kinds and classes verbatim: dependency
  # reads the dependency alerts and classifies into the closed list the issue
  # names. A no-patch or other finding has nothing for a worker to bump, so
  # the allow-list may never name one (ADR 0083 decision 4); the default
  # allows only the class a worker can act on. The code source reads the code
  # alerts; the host never dismisses an alert, so a false-positive finding is
  # advice for a human and may never be allow-listed, and no code class
  # promotes by default.
  security-source-catalog-rows =
    assert assertMsg
      (
        catalog.names == [
          "dependency"
          "code"
        ]
        && catalog.alertKinds.dependency == "dependency"
        &&
          catalog.classLists.dependency == [
            "dependency-bump"
            "no-patch"
            "other"
          ]
        &&
          catalog.neverPromote.dependency == [
            "no-patch"
            "other"
          ]
        && catalog.alertKinds.code == "code"
        &&
          catalog.classLists.code == [
            "code-fix"
            "false-positive"
            "other"
          ]
        &&
          catalog.neverPromote.code == [
            "false-positive"
            "other"
          ]
        && catalog.classesDefault == "dependency=dependency-bump"
      )
      "lib/security-source-catalog.nix must declare the dependency source (three classes, never promoting no-patch or other, default dependency=dependency-bump) and the code source (code-fix, false-positive, other; never promoting false-positive or other; no default class)";
    pkgs.runCommand "security-source-catalog-rows" { } "touch $out";

  security-source-catalog-never-promote-off-class-list-throws =
    throwsFor "security-source-catalog-never-promote-off-class-list-throws"
      [ (row // { neverPromote = [ "ghost" ]; }) ]
      "checkSources must throw on a neverPromote class that is not on the classList";

  security-source-catalog-default-class-never-promotable-throws =
    throwsFor "security-source-catalog-default-class-never-promotable-throws"
      [
        (
          row
          // {
            defaultClasses = [ "no-patch" ];
          }
        )
      ]
      "checkSources must throw on a default allow-list class that is in neverPromote";

  security-source-catalog-default-class-off-class-list-throws =
    throwsFor "security-source-catalog-default-class-off-class-list-throws"
      [ (row // { defaultClasses = [ "ghost" ]; }) ]
      "checkSources must throw on a default allow-list class that is not on the classList";

  # The Box resolves a source's prompt from prompts/security/<name>.md, so a
  # source with no file fails every sweep and a stray file is dead weight.
  security-source-catalog-names-match-prompt-dir =
    assert assertMsg (catalogNames == promptStems)
      "lib/security-source-catalog.nix's names (${builtins.concatStringsSep ", " catalogNames}) must equal templates/default/prompts/security/*.md stems (${builtins.concatStringsSep ", " promptStems})";
    pkgs.runCommand "security-source-catalog-names-match-prompt-dir" { } "touch $out";

  security-source-catalog-duplicate-name-throws =
    throwsFor "security-source-catalog-duplicate-name-throws"
      [
        row
        row
      ]
      "checkSources must throw on a repeated source name";

  security-source-catalog-bad-name-throws = throwsFor "security-source-catalog-bad-name-throws" [
    (row // { name = "../x"; })
  ] "checkSources must throw on a name that is not a slug";

  security-source-catalog-bad-class-throws = throwsFor "security-source-catalog-bad-class-throws" [
    (row // { classList = [ "Not A Slug" ]; })
  ] "checkSources must throw on a class that is not a slug";

  security-source-catalog-empty-class-list-throws =
    throwsFor "security-source-catalog-empty-class-list-throws" [ (row // { classList = [ ]; }) ]
      "checkSources must throw on an empty classList";

  security-source-catalog-duplicate-class-throws =
    throwsFor "security-source-catalog-duplicate-class-throws"
      [
        (
          row
          // {
            classList = [
              "a"
              "a"
            ];
          }
        )
      ]
      "checkSources must throw on a repeated class";
}
