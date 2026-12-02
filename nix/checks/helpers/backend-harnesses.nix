# The github-default baseline Harness and one Harness per backend selection,
# shared by forge-cli-closure.nix and forge-cli-closure-linux.nix.
fixtures:
let
  # nonRustHarness is the github-default baseline; it also differs from the
  # backend fixtures in model defaults and imageCompressor, neither of which
  # reaches agentEnv (the compressor only reaches the image).
  baseline = fixtures.nonRustHarness;
  backends = {
    github-default = baseline;
    forgejo-tracker = fixtures.forgejoHarness;
    forgejo-forge = fixtures.forgejoForgeHarness;
    forgejo-both-axes = fixtures.forgejoBothHarness;
    jira-tracker = fixtures.jiraHarness;
  };
in
{
  inherit baseline backends;
}
