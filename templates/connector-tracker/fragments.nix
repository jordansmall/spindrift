# The prompt fragment files the connectorname Connector contributes to the
# tracker axis: `dir` is laid out `<folder>/<fragment>` like
# templates/default/prompts/fragments, `shipped` names each file's folders.
{
  name = "connectorname";
  dir = ./fragments;
  shipped = {
    # The Connector registers no comment writer, so the shared root step naming
    # a forge token would be wrong for it. Drop this entry once it posts comments.
    "issue-blocked-comment-relay.md" = [ "connectorname" ];
    # A Connector declaring the tracker axis owes these three, which core ships
    # for its own trackers only.
    "filer-dedup.md" = [ "connectorname" ];
    "pr-body-issue-ref.md" = [ "connectorname" ];
    "pr-body-no-issue-ref.md" = [ "connectorname" ];
  };
}
