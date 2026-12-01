# Eval-level pins over CONTEXT.md's entry rule (issue #7694): an entry stays
# short and cites no issue number. File paths and function names go
# unchecked; no rule detects them without false positives.
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatStringsSep
    dropEnd
    elemAt
    filter
    genList
    isList
    length
    sublist
    ;

  # Leaves headroom over the trimmed entries; trim an entry that outgrows it
  # rather than raising the cap.
  maxLines = 40;

  # A loose floor guarding the parse: an entry rule that matched nothing
  # would pass vacuously.
  minEntries = 50;

  isBlank = line: builtins.match "[[:space:]]*" line != null;

  # `**Term**:` or `**A** / **B**:`.
  termOf = line: builtins.match "(\\*\\*.*\\*\\*):" line;

  # Every `#<digits>` on the line. A preceding `&` (HTML entities like
  # `&#123;`) or a following alphanumeric (`#0f0`, `#1st`) disqualifies it;
  # anchors like `md#label` never match since a digit must follow `#`.
  citationsOf =
    line:
    let
      parts = builtins.split "#([0-9]+)" line;
    in
    builtins.concatMap (
      i:
      let
        p = elemAt parts i;
      in
      if
        isList p
        && builtins.match ".*&" (elemAt parts (i - 1)) == null
        && builtins.match "[[:alnum:]].*" (elemAt parts (i + 1)) == null
      then
        p
      else
        [ ]
    ) (genList (i: i) (length parts));

  trimTrailingBlank =
    body:
    if body != [ ] && isBlank (elemAt body (length body - 1)) then
      trimTrailingBlank (dropEnd 1 body)
    else
      body;

  # Each entry runs from its term line to the next entry or `#` heading,
  # trailing blanks excluded; the preamble before the first one is not an entry.
  entriesIn =
    text:
    let
      lines = filter builtins.isString (builtins.split "\n" text);
      n = length lines;
      at = elemAt lines;
      indices = genList (i: i) n;
      # Only after a blank line: a bare column-0 bold line inside an entry body
      # does not start an entry.
      isStart = i: i > 0 && isBlank (at (i - 1)) && termOf (at i) != null;
      isHeading = i: builtins.match "#+ .*" (at i) != null;
      bounds = filter (j: isStart j || isHeading j) indices;
      endOf =
        s:
        let
          after = filter (j: j > s) bounds;
        in
        if after == [ ] then n else builtins.head after;
    in
    map (s: {
      term = builtins.head (termOf (at s));
      body = trimTrailingBlank (sublist s (endOf s - s) lines);
    }) (filter isStart indices);

  violationsIn =
    text:
    builtins.concatMap (
      { term, body }:
      let
        count = length body;
      in
      (
        if count > maxLines then
          [ "${term} is ${toString count} lines, over the ${toString maxLines}-line cap" ]
        else
          [ ]
      )
      ++ map (n: "${term} cites an issue number (#${n})") (builtins.concatMap citationsOf body)
    ) (entriesIn text);

  fixture = body: ''
    A preamble that may cite #1 freely.

    ## Section

    ${body}

    ## Next section

    **After**:
    Tail.
  '';

  lineBlock = count: concatStringsSep "\n" (genList (i: "line ${toString i}") count);

  pin = name: text: expected: {
    ${name} =
      let
        found = violationsIn text;
      in
      assert assertMsg (
        found == expected
      ) "${name}: expected ${builtins.toJSON expected}, got ${builtins.toJSON found}";
      pkgs.runCommand name { } "touch $out";
  };
in
{
  context-entry-shape =
    let
      text = builtins.readFile ../../CONTEXT.md;
      found = violationsIn text;
    in
    assert assertMsg (
      length (entriesIn text) > minEntries
    ) "context-entry-shape parsed too few CONTEXT.md entries";
    assert assertMsg (
      found == [ ]
    ) "CONTEXT.md entries break the entry rule: ${concatStringsSep "; " found}";
    pkgs.runCommand "context-entry-shape" { } "touch $out";
}
//
  pin "context-entry-shape-rejects-over-long"
    # 41 lines; the mid-entry `**Inner**:` after text must not split the entry.
    (fixture "**Long**:\n${lineBlock 9}\n**Inner**:\n${lineBlock 30}")
    [ "**Long** is 41 lines, over the 40-line cap" ]
// pin "context-entry-shape-accepts-cap-length" (fixture "**Cap**:\n${lineBlock 39}") [ ]
// pin "context-entry-shape-rejects-issue-citation" (fixture "**Foo**:\nSee #7694 for why.") [
  "**Foo** cites an issue number (#7694)"
]
//
  pin "context-entry-shape-rejects-repo-citation" (fixture "**Foo**:\nSee spindrift#1234 for why.")
    [
      "**Foo** cites an issue number (#1234)"
    ]
//
  pin "context-entry-shape-rejects-every-citation-on-a-line" (fixture "**Foo**:\nSee #12 and #34.")
    [
      "**Foo** cites an issue number (#12)"
      "**Foo** cites an issue number (#34)"
    ]
// pin "context-entry-shape-accepts-non-issue-hash" (fixture ''
  **Foo**:
  Entity &#123; and reference.md#label-lifecycle and C# and #tag and #0f0 and #1st.
'') [ ]
