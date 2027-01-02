# Per-file scan results for the default prompt corpus. It takes no arguments, so
# Nix's import cache hands every harness instance the same value and each file
# is scanned at most once per evaluation. A consumer whose input equals `text`
# or the default dir uses the cached result; otherwise it calls `scan` on the
# overridden text.
let
  builtinsCompat = import ./builtins-compat.nix;
  promptContract = import ./prompt-contract.nix;

  promptsDir = ../templates/default/prompts;
  fragmentsDir = promptsDir + "/fragments";
  choresDir = promptsDir + "/chores";

  # `forbidden` is the lib/prompt-contract.nix forbiddenMarkers substring rows
  # the text contains, in row order.
  scan = text: {
    inherit text;
    # Not lib.hasInfix: its `.*X.*` regex recurses per character under a
    # std::regex Nix (CI's) and overflows the stack on a whole prompt. The name
    # class excludes `$`, `{` and `}` so `${${CAVEMAN_STEP}}` still captures
    # CAVEMAN_STEP; registry keys must fit the class.
    vars = builtins.listToAttrs (
      map (m: {
        name = builtins.head m;
        value = true;
      }) (builtins.filter builtins.isList (builtins.split "\\$[{]([A-Za-z0-9_]+)[}]" text))
    );
    forbidden = promptContract.forbiddenMarkersIn text;
  };

  scanFile = file: scan (builtins.readFile file);

  isMarkdown = name: builtinsCompat.hasSuffix ".md" name;

  # The top-level non-directory *.md files of a directory, by file name.
  topLevelMarkdown =
    dir:
    let
      entries = builtins.readDir dir;
    in
    builtins.listToAttrs (
      map (name: {
        inherit name;
        value = scanFile (dir + "/${name}");
      }) (builtins.filter (n: entries.${n} != "directory" && isMarkdown n) (builtins.attrNames entries))
    );

  # Every regular *.md file under the fragments tree, keyed by its path
  # relative to the root ("auto-format.md", "github/fix-ci-read.md"), the
  # spelling lib/fragment-paths.nix's pathsIn produces.
  fragmentFiles =
    let
      walk =
        rel:
        let
          entries = builtins.readDir (if rel == "" then fragmentsDir else fragmentsDir + "/${rel}");
        in
        builtins.concatMap (
          n:
          let
            path = if rel == "" then n else "${rel}/${n}";
          in
          if entries.${n} == "directory" then
            walk path
          else if entries.${n} == "regular" && isMarkdown n then
            [ path ]
          else
            [ ]
        ) (builtins.attrNames entries);
    in
    builtins.listToAttrs (
      map (path: {
        name = path;
        value = scanFile (fragmentsDir + "/${path}");
      }) (walk "")
    );
in
{
  inherit scan fragmentsDir choresDir;
  # An overridden chores directory scans through the same filter.
  scanDir = topLevelMarkdown;
  prompts = topLevelMarkdown promptsDir;
  chores = topLevelMarkdown choresDir;
  fragments = fragmentFiles;
}
