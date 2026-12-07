# Runs the release-body helper's tests against release-please's own parser
# (issue #8130): a raw `<name>` in release notes makes release-please drop later
# components from the release. node_modules comes from the lockfile's integrity
# hashes, so the pinned release-please version is exactly what runs.
{ pkgs, ... }:
let
  root = ../../.github/scripts/release-body;
  src = pkgs.lib.fileset.toSource {
    inherit root;
    fileset = pkgs.lib.fileset.difference root (root + "/.gitignore");
  };
  nodeModules = pkgs.importNpmLock.buildNodeModules {
    npmRoot = src;
    inherit (pkgs) nodejs;
  };
in
{
  release-body-test = pkgs.runCommand "release-body-test" { nativeBuildInputs = [ pkgs.nodejs ]; } ''
    cp -r ${src} work
    chmod -R u+w work
    ln -s ${nodeModules}/node_modules work/node_modules
    cd work
    node --test
    touch $out
  '';
}
