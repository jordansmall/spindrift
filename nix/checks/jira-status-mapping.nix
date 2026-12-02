# Eval-level pins for lib/jira-status-mapping.nix (issue #2539), mirroring
# cmd/launcher/internal/forge/jira/jira.go's ParseStatusMapping. No
# malformed-JSON check: builtins.fromJSON raises a builtin type error that
# builtins.tryEval cannot catch, so forcing it here would abort the whole
# checks-inbox aggregate instead of failing one assert. The error text is
# pinned by the shared corpus check, which compares jsm.error, not tryEval.
{ pkgs, ... }:
let
  jsm = import ../../lib/jira-status-mapping.nix;
  inherit (pkgs.lib) assertMsg splitString;

  # The key list is hand-mirrored from jira.go, the runtime source of truth
  # (issue #2645). Extraction scans spans, not lines, so a gofmt reflow of the
  # map literal does not break it. A missing marker yields [ ] rather than
  # indexing past the split: builtins.elemAt out of bounds is not catchable by
  # tryEval and would abort the whole checks-inbox aggregate.
  jiraGoSrc = builtins.readFile ../../cmd/launcher/internal/forge/jira/jira.go;

  mapMarker = "statusMappingKeys = map[string]forge.DispatchState{";
  errMarker = "JIRA_STATUS_MAPPING: unknown key %q (want one of ";

  extractMapKeys =
    src:
    let
      parts = splitString mapMarker src;
      span = builtins.head (splitString "}" (builtins.elemAt parts 1));
      firstQuoted =
        entry:
        let
          toks = splitString "\"" entry;
        in
        if builtins.length toks >= 3 then [ (builtins.elemAt toks 1) ] else [ ];
    in
    if builtins.length parts < 2 then [ ] else builtins.concatMap firstQuoted (splitString "," span);

  extractErrorKeys =
    src:
    let
      parts = splitString errMarker src;
    in
    if builtins.length parts < 2 then
      [ ]
    else
      splitString ", " (builtins.head (splitString ")" (builtins.elemAt parts 1)));

  sortKeys = builtins.sort builtins.lessThan;

  checkKeys =
    validKeys: src:
    let
      mapKeys = extractMapKeys src;
      errKeys = extractErrorKeys src;
      show = builtins.concatStringsSep ", ";
    in
    assert assertMsg (mapKeys != [ ]) (
      "jira.go statusMappingKeys extraction yielded no keys: extractMapKeys no longer matches "
      + "jira.go's shape — fix the extractor"
    );
    assert assertMsg (errKeys != [ ]) (
      "jira.go unknown-key error extraction yielded no keys: extractErrorKeys no longer matches "
      + "jira.go's shape — fix the extractor"
    );
    assert assertMsg (sortKeys mapKeys == sortKeys validKeys) (
      "lib/jira-status-mapping.nix validKeys [${show validKeys}] drifted from "
      + "jira.go statusMappingKeys [${show mapKeys}]"
    );
    assert assertMsg (sortKeys errKeys == sortKeys mapKeys) (
      "jira.go's unknown-key error lists [${show errKeys}] but statusMappingKeys has [${show mapKeys}]"
    );
    true;

  # Same hand-mirroring for the object-value field list (jsm.validFields).
  fieldsMarker = "statusTargetFields = []string{";
  fieldErrMarker = "unknown field %q (want ";

  extractFields =
    src:
    let
      parts = splitString fieldsMarker src;
      firstQuoted =
        entry:
        let
          toks = splitString "\"" entry;
        in
        if builtins.length toks >= 3 then [ (builtins.elemAt toks 1) ] else [ ];
    in
    if builtins.length parts < 2 then
      [ ]
    else
      builtins.concatMap firstQuoted (
        splitString "," (builtins.head (splitString "}" (builtins.elemAt parts 1)))
      );

  extractErrorFields =
    src:
    let
      parts = splitString fieldErrMarker src;
    in
    if builtins.length parts < 2 then
      [ ]
    else
      splitString ", " (builtins.head (splitString ")" (builtins.elemAt parts 1)));

  checkFields =
    validFields: src:
    let
      goFields = extractFields src;
      errFields = extractErrorFields src;
      show = builtins.concatStringsSep ", ";
    in
    assert assertMsg (goFields != [ ]) (
      "jira.go statusTargetFields extraction yielded no fields: extractFields no longer matches "
      + "jira.go's shape — fix the extractor"
    );
    assert assertMsg (errFields != [ ]) (
      "jira.go unknown-field error extraction yielded no fields: extractErrorFields no longer matches "
      + "jira.go's shape — fix the extractor"
    );
    assert assertMsg (sortKeys goFields == sortKeys validFields) (
      "lib/jira-status-mapping.nix validFields [${show validFields}] drifted from "
      + "jira.go statusTargetFields [${show goFields}]"
    );
    assert assertMsg (sortKeys errFields == sortKeys goFields) (
      "jira.go's unknown-field error lists [${show errFields}] but statusTargetFields has [${show goFields}]"
    );
    true;

  fieldsLiteral = "statusTargetFields = []string{\"status\", \"resolution\"}";
  fieldsErrTail = "(want status, resolution)";
  fieldDriftCases = {
    field-added = [
      {
        from = fieldsLiteral;
        to = "statusTargetFields = []string{\"status\", \"resolution\", \"note\"}";
      }
      {
        from = fieldsErrTail;
        to = "(want status, resolution, note)";
      }
    ];
    field-renamed = [
      {
        from = fieldsLiteral;
        to = "statusTargetFields = []string{\"status\", \"resolutions\"}";
      }
      {
        from = fieldsErrTail;
        to = "(want status, resolutions)";
      }
    ];
    field-dropped = [
      {
        from = fieldsLiteral;
        to = "statusTargetFields = []string{\"status\"}";
      }
      {
        from = fieldsErrTail;
        to = "(want status)";
      }
    ];
    error-string-only = [
      {
        from = fieldsErrTail;
        to = "(want status, resolutions)";
      }
    ];
  };

  corpus = builtins.fromJSON (
    builtins.readFile ../../cmd/launcher/internal/forge/jira/testdata/status-mapping-cases.json
  );

  lifecycleCorpus = builtins.fromJSON (
    builtins.readFile ../../cmd/launcher/internal/forge/jira/testdata/lifecycle-cases.json
  );

  mapEntry = "\t\"ambiguous\":    forge.Ambiguous,\n";
  errTail = "inProgress, complete, failed, ambiguous)";
  patchGoSrc = pairs: builtins.replaceStrings (map (p: p.from) pairs) (map (p: p.to) pairs) jiraGoSrc;

  # By construction the map and error string are rewritten together (except
  # error-string-only), so the error list stays consistent with the map and
  # only the validKeys comparison diverges.
  driftCases = {
    key-added = [
      {
        from = mapEntry;
        to = mapEntry + "\t\"blocked\":      forge.Failed,\n";
      }
      {
        from = errTail;
        to = "inProgress, complete, failed, ambiguous, blocked)";
      }
    ];
    key-renamed = [
      {
        from = "\"complete\":     forge.Complete";
        to = "\"completed\":    forge.Complete";
      }
      {
        from = errTail;
        to = "inProgress, completed, failed, ambiguous)";
      }
    ];
    key-dropped = [
      {
        from = mapEntry;
        to = "";
      }
      {
        from = errTail;
        to = "inProgress, complete, failed)";
      }
    ];
    error-string-only = [
      {
        from = "dispatchable, inProgress, complete";
        to = "dispatchable, in-progress, complete";
      }
    ];
  };
in
{
  jira-status-mapping-keys-match-go-source =
    assert checkKeys jsm.validKeys jiraGoSrc;
    pkgs.runCommand "jira-status-mapping-keys-match-go-source" { } "touch $out";

  jira-status-mapping-fields-match-go-source =
    assert checkFields jsm.validFields jiraGoSrc;
    pkgs.runCommand "jira-status-mapping-fields-match-go-source" { } "touch $out";

  # The corpus is shared with the Go test TestParseStatusMapping_Corpus, so the
  # eval-time parse and the launcher's startup parse agree on text, not just on
  # accept/reject.
  jira-status-mapping-corpus-matches-go =
    let
      expected = row: if row.error == "" then null else row.error;
      mismatched = builtins.filter (row: jsm.error row.input != expected row) corpus;
    in
    assert assertMsg (corpus != [ ]) "jira-status-mapping-corpus-matches-go: the corpus is empty";
    assert assertMsg (mismatched == [ ])
      "jira-status-mapping-corpus-matches-go: lib/jira-status-mapping.nix's error diverges from the shared corpus for row(s) ${
        builtins.concatStringsSep ", " (map (r: r.name) mismatched)
      }";
    pkgs.runCommand "jira-status-mapping-corpus-matches-go" { } "touch $out";

  # Shared with the Go test TestCheckLifecycle_Corpus.
  jira-status-mapping-lifecycle-corpus-matches-go =
    let
      expected = row: if row.error == "" then null else row.error;
      mismatched = builtins.filter (
        row: jsm.lifecycleError row.lifecycle row.mapping != expected row
      ) lifecycleCorpus;
    in
    assert assertMsg (
      lifecycleCorpus != [ ]
    ) "jira-status-mapping-lifecycle-corpus-matches-go: the corpus is empty";
    assert assertMsg (mismatched == [ ])
      "jira-status-mapping-lifecycle-corpus-matches-go: lib/jira-status-mapping.nix's lifecycleError diverges from the shared corpus for row(s) ${
        builtins.concatStringsSep ", " (map (r: r.name) mismatched)
      }";
    pkgs.runCommand "jira-status-mapping-lifecycle-corpus-matches-go" { } "touch $out";

  # One accept case per extractor (a gofmt reflow of the map literal) and one
  # reject table over both. Each line names the checker it runs.
  jira-status-mapping-extractors-regression =
    let
      oldLiteral =
        mapMarker
        + "\n\t\"dispatchable\": forge.Dispatchable,\n\t\"inProgress\":   forge.InProgress,\n"
        + "\t\"complete\":     forge.Complete,\n\t\"failed\":       forge.Failed,\n"
        + "\t\"ambiguous\":    forge.Ambiguous,\n}";
      newLiteral =
        mapMarker
        + "\"dispatchable\": forge.Dispatchable, \"inProgress\": forge.InProgress, "
        + "\"complete\": forge.Complete, \"failed\": forge.Failed, \"ambiguous\": forge.Ambiguous}";
      reformatted = builtins.replaceStrings [ oldLiteral ] [ newLiteral ] jiraGoSrc;

      doctored =
        prefix: check: valid: cases:
        pkgs.lib.mapAttrsToList (n: pairs: {
          name = "${prefix}-${n}";
          inherit pairs;
          run = check valid (patchGoSrc pairs);
        }) cases;
      cases =
        doctored "keys" checkKeys jsm.validKeys driftCases
        ++ doctored "fields" checkFields jsm.validFields fieldDriftCases
        ++ [
          {
            name = "keys-validKeys-added";
            pairs = [ ];
            run = checkKeys (jsm.validKeys ++ [ "blocked" ]) jiraGoSrc;
          }
          {
            name = "fields-validFields-added";
            pairs = [ ];
            run = checkFields (jsm.validFields ++ [ "note" ]) jiraGoSrc;
          }
        ];

      names = builtins.concatStringsSep ", ";
      stale = builtins.filter (c: builtins.any (p: !pkgs.lib.hasInfix p.from jiraGoSrc) c.pairs) cases;
      accepts = [
        {
          name = "keys-reformatted";
          run = checkKeys jsm.validKeys reformatted;
        }
        {
          name = "fields-reformatted";
          run = checkFields jsm.validFields reformatted;
        }
      ];
      wrongRejected = builtins.filter (c: !(builtins.tryEval c.run).success) accepts;
      wrongAccepted = builtins.filter (c: (builtins.tryEval c.run).success) cases;
    in
    assert assertMsg (reformatted != jiraGoSrc)
      "jira-status-mapping-extractors-regression: the map literal no longer matches the reformat pattern; update oldLiteral";
    assert assertMsg (
      sortKeys (extractMapKeys reformatted) == sortKeys jsm.validKeys
    ) "extractMapKeys must still find all five keys in a one-line map literal";
    assert assertMsg (wrongRejected == [ ])
      "jira-status-mapping-extractors-regression: a checker rejected a gofmt-legal reflow of the map literal for case(s) ${
        names (map (c: c.name) wrongRejected)
      }";
    assert assertMsg (stale == [ ])
      "jira-status-mapping-extractors-regression: a doctoring needle no longer matches jira.go for case(s) ${names (map (c: c.name) stale)}";
    assert assertMsg (wrongAccepted == [ ])
      "jira-status-mapping-extractors-regression: a checker accepted divergent input for case(s) ${
        names (map (c: c.name) wrongAccepted)
      }";
    pkgs.runCommand "jira-status-mapping-extractors-regression" { } "touch $out";
}
