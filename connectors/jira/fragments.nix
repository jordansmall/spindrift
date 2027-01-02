# The prompt fragment files the jira Connector contributes to the tracker axis:
# `dir` is laid out `<folder>/<fragment>`, and `shipped` declares which folders
# carry each file (lib/fragment-paths.nix).
{
  name = "jira";
  dir = ./fragments;
  shipped = {
    # Jira has no in-Box comment client, so the shared root step naming a
    # forge token would be wrong for it.
    "issue-blocked-comment-relay.md" = [ "jira" ];
  };
}
