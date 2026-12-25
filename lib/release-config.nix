# The release-please settings, the owner handle and the Connector directory
# names: nix/regen-artifacts.nix renders .release-please-config.json,
# .github/CODEOWNERS and VERSIONING.md's changelog section table from these.
# Never write .release-please-manifest.json: release-please owns its versions.
let
  dirs = builtins.readDir ../connectors;
in
{
  connectors = builtins.filter (n: dirs.${n} == "directory") (builtins.attrNames dirs);
  owner = "@jordansmall";
  settings = {
    "$schema" = "https://raw.githubusercontent.com/googleapis/release-please/main/schemas/config.json";
    release-type = "simple";
    bump-minor-pre-major = true;
    bump-patch-for-minor-pre-major = true;
    commit-search-depth = 2000;
    changelog-sections = [
      {
        type = "feat";
        section = "Features";
      }
      {
        type = "fix";
        section = "Bug Fixes";
      }
      {
        type = "perf";
        section = "Performance Improvements";
      }
      {
        type = "security";
        section = "Security";
      }
      {
        type = "revert";
        section = "Reverts";
      }
      {
        type = "docs";
        section = "Documentation";
      }
      {
        type = "refactor";
        section = "Code Refactoring";
      }
      {
        type = "test";
        section = "Tests";
      }
      {
        type = "build";
        section = "Build System";
      }
      {
        type = "ci";
        section = "Continuous Integration";
      }
      {
        type = "chore";
        section = "Miscellaneous Chores";
      }
      {
        type = "style";
        section = "Styles";
      }
      {
        type = "deps";
        section = "Dependencies";
      }
    ];
    packages."." = {
      exclude-paths = [ "connectors" ];
    };
  };
}
