# Names a Box must never carry (issue #6902), shared by the image scan
# (image.nix) and the closure scan (forge-cli-closure-linux.nix).
lib:
let
  alt = lib.concatStringsSep "|";
  rowTokens = builtins.concatMap (r: lib.optional (r ? tokenEnvVar) r.tokenEnvVar) (
    import ../../../lib/backends/default.nix
  );
in
rec {
  forgeCLIs = [
    "gh"
    "fj"
    "tea"
    "glab"
    "hub"
    "jira"
    "acli"
  ];
  # Store-path pnames of those CLIs; exact names, so ghc or ghostscript
  # never match.
  forgeCLIPackages = [
    "gh"
    "forgejo-cli"
    "tea"
    "glab"
    "hub"
    "jira-cli"
    "acli"
  ];
  forgeTokens = lib.unique (
    rowTokens
    ++ [
      "GITHUB_TOKEN"
      "BOX_GH_TOKEN"
      "BOX_FORGEJO_TOKEN"
      "SPINDRIFT_GH_TOKEN"
      "SPINDRIFT_FORGEJO_CONNECTOR_TOKEN"
      "SPINDRIFT_JIRA_CONNECTOR_TOKEN"
    ]
  );
  forgeCLIPackageRe = "nix/store/[a-z0-9]{32}-(${alt forgeCLIPackages})-[0-9]";
  forgeCLIBinRe = "(^|/)bin/(${alt forgeCLIs})$";
  forgeTokenRe = alt forgeTokens;
}
