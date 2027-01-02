# The prompt fragment files the forgejo Connector contributes to the tracker
# and forge axes: `dir` is laid out `<folder>/<fragment>`, and `shipped`
# declares which folders carry each file (lib/fragment-paths.nix).
{
  name = "forgejo";
  dir = ./fragments;
  shipped = {
    "filer-dedup.md" = [ "forgejo" ];
    "fix-ci-read.md" = [ "forgejo" ];
  };
}
