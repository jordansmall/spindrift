# Runs the release-body helper's tests against release-please's own parser
# (issue #8130): a raw `<name>` in release notes makes release-please drop later
# components from the release. node_modules comes from the lockfile's integrity
# hashes, so the pinned release-please version is exactly what runs.
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatStringsSep
    filter
    hasInfix
    removePrefix
    splitString
    trim
    ;
  root = ../../.github/scripts/release-body;
  src = pkgs.lib.fileset.toSource {
    inherit root;
    fileset = pkgs.lib.fileset.difference root (root + "/.gitignore");
  };
  nodeModules = pkgs.importNpmLock.buildNodeModules {
    npmRoot = src;
    inherit (pkgs) nodejs;
  };

  # googleapis/release-please-action tag -> the release-please and node-html-parser
  # versions its package-lock resolves. package.json pins node-html-parser directly
  # because release-please declares it as a range, and the parser version decides how
  # `<name>` is read. Bumping the action means looking up that lock's versions and
  # updating this row plus package.json.
  actionBundles = {
    "v4.4.1" = {
      release-please = "17.3.0";
      node-html-parser = "6.1.11";
    };
  };
  actionPrefix = "uses: googleapis/release-please-action@";
  actionTags = map (l: removePrefix actionPrefix (trim (removePrefix "- " (trim l)))) (
    filter (hasInfix actionPrefix) (
      splitString "\n" (builtins.readFile ../../.github/workflows/release-please.yml)
    )
  );
  pinned = (builtins.fromJSON (builtins.readFile (root + "/package.json"))).dependencies;
in
{
  release-body-pin-parity =
    assert assertMsg (builtins.length actionTags == 1)
      "release-please.yml must use googleapis/release-please-action exactly once, got: ${concatStringsSep ", " actionTags}";
    let
      tag = builtins.head actionTags;
    in
    assert assertMsg (actionBundles ? ${tag})
      "release-please.yml pins release-please-action@${tag}, which nix/checks/release-body.nix does not map to a bundled release-please version";
    assert assertMsg (actionBundles.${tag} == pinned)
      "release-please-action@${tag} bundles ${
        builtins.toJSON actionBundles.${tag}
      } but .github/scripts/release-body/package.json pins ${builtins.toJSON pinned}";
    pkgs.runCommand "release-body-pin-parity" { } "touch $out";

  release-body-test = pkgs.runCommand "release-body-test" { nativeBuildInputs = [ pkgs.nodejs ]; } ''
    cp -r ${src} work
    chmod -R u+w work
    ln -s ${nodeModules}/node_modules work/node_modules
    cd work
    node --test
    touch $out
  '';
}
