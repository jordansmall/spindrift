# The prompt fragment files the connectorname Connector contributes to the
# forge axis: `dir` is laid out `<folder>/<fragment>` like
# templates/default/prompts/fragments, `shipped` names each file's folders.
{
  name = "connectorname";
  dir = ./fragments;
  shipped = {
    "fix-ci-read.md" = [ "connectorname" ];
  };
}
