# Eval-level pins for lib/security-source-catalog.nix, the single declaration
# of the built-in Security sources (ADR 0083).
{ pkgs, ... }:
let
  inherit (pkgs.lib) assertMsg;
  catalog = import ../../lib/security-source-catalog.nix;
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
  # names.
  security-source-catalog-dependency-row =
    assert assertMsg
      (
        catalog.names == [ "dependency" ]
        && catalog.alertKinds.dependency == "dependency"
        &&
          catalog.classLists.dependency == [
            "dependency-bump"
            "no-patch"
            "other"
          ]
      )
      "lib/security-source-catalog.nix must declare the dependency source reading the dependency alert kind with its three classes";
    pkgs.runCommand "security-source-catalog-dependency-row" { } "touch $out";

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
