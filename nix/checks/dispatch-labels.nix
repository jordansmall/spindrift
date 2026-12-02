# The agent workflows hand-maintain their label literals in YAML, so a rename in
# lib/labels.nix could orphan a `gh issue edit --add-label` call unnoticed
# (issue #460). The checks here guard both directions: registry to workflows,
# and registry covers every label the harness writes or creates outside the
# registry-derived path (issue #2528).
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    all
    any
    assertMsg
    concatMap
    concatStringsSep
    elem
    filter
    hasInfix
    mapAttrs
    replaceStrings
    splitString
    stringAsChars
    unique
    ;
  labels = import ../../lib/labels.nix;
  lifecycleLabels = map (r: r.name) labels.work;
  # agent-trigger and agent-recover are dispatch trigger vocabulary, not
  # user-tunable knobs, so they have no lib/env-schema.nix entry and are
  # anchored here against the two workflows' own
  # `if: github.event.label.name == '...'` guards instead of a schema default.
  triggerOnlyLabels = labels.triggerOnly;
  # agent-research.yml is the one workflow that reads and writes the research
  # vocabulary, so it must carry every literal too (issue #2528 AC1).
  researchLabels = map (r: r.name) (labels.research ++ labels.researchVerdicts);
  requiredLabels = lifecycleLabels ++ triggerOnlyLabels ++ researchLabels;
  # The GitHub set and the Forgejo Actions mirror (issue #1967) must anchor the
  # same vocabulary. Each set is checked independently so a label present only
  # in the github set cannot mask its absence from the forgejo set.
  workflowSets = {
    github =
      builtins.readFile ../../.github/workflows/agent-dispatch.yml
      + builtins.readFile ../../.github/workflows/agent-recover.yml
      + builtins.readFile ../../.github/workflows/agent-research.yml;
    forgejo =
      builtins.readFile ../../.forgejo/workflows/agent-dispatch.yml
      + builtins.readFile ../../.forgejo/workflows/agent-recover.yml
      + builtins.readFile ../../.forgejo/workflows/agent-research.yml;
  };
  # Tokenizes a workflow source into exact label-shaped words by blanking every
  # character outside [a-z0-9-]. A hasInfix substring check would pin
  # `agent-research` vacuously: it is a prefix of five other required tokens, so
  # any longer label still present keeps the check true even after the standalone
  # trigger usage is renamed away. Exact token membership closes that gap.
  tokenize =
    src:
    filter (s: s != "") (
      splitString " " (stringAsChars (c: if builtins.match "[a-z0-9-]" c == null then " " else c) src)
    );
  # Takes workflowSets as a parameter so the reject table below can exercise
  # this assertion path against a doctored set without touching the real
  # workflow files.
  assertLabelsPinned =
    { requiredLabels, workflowSets }:
    let
      workflowTokens = mapAttrs (_: tokenize) workflowSets;
      missingBySet = mapAttrs (_: toks: filter (l: !(elem l toks)) requiredLabels) workflowTokens;
      offenders = filter (name: missingBySet.${name} != [ ]) (builtins.attrNames missingBySet);
    in
    assert assertMsg (offenders == [ ])
      "agent-dispatch.yml/agent-recover.yml/agent-research.yml missing label literal(s) — schema rename, trigger-vocab rename, or research-label rename not propagated to the workflows: ${
        concatStringsSep "; " (map (n: "${n}: ${concatStringsSep ", " missingBySet.${n}}") offenders)
      }";
    offenders;
  # Pins each workflow's own `if:` label guard (issue #2528 AC3), per guard
  # line: the literal reappears dozens of times per file, so a file-wide token
  # check survives the guard pointing elsewhere. Any `if:` line mentioning
  # `github.event.label.name` is a guard; one not shaped `== '<literal>'`
  # yields null, so it fails rather than vanishing (issue #2641). A legitimate
  # second label means widening the expectation to a list checked by
  # membership. Block-scalar (`if: >-`) guards put the reference on a later
  # line and are not seen.
  triggerGuardLabels =
    src:
    map (
      l:
      let
        literals = concatMap (m: if builtins.isList m then m else [ ]) (
          builtins.split "github\\.event\\.label\\.name == '([^']*)'" l
        );
        # builtins.split alternates strings and match lists: n matches give 2n+1 elements.
        references = (builtins.length (builtins.split "github\\.event\\.label\\.name" l) - 1) / 2;
      in
      literals ++ builtins.genList (_: null) (references - builtins.length literals)
    ) (filter (l: hasInfix "if:" l && hasInfix "github.event.label.name" l) (splitString "\n" src));
  triggerGuardExpectations = {
    "github:agent-dispatch.yml" = "agent-trigger";
    "github:agent-recover.yml" = "agent-recover";
    "github:agent-research.yml" = "agent-research-trigger";
    "forgejo:agent-dispatch.yml" = "agent-trigger";
    "forgejo:agent-recover.yml" = "agent-recover";
    "forgejo:agent-research.yml" = "agent-research-trigger";
    # Not a dispatch trigger: the reject verdict is what fires the close, so
    # this guard is pinned to a *verdict* label. Renaming the verdict without
    # updating the workflow would leave rejected issues silently unclosed.
    "github:agent-research-close.yml" = "agent-research-reject";
    "forgejo:agent-research-close.yml" = "agent-research-reject";
  };
  realTriggerGuardSrcs = {
    "github:agent-dispatch.yml" = builtins.readFile ../../.github/workflows/agent-dispatch.yml;
    "github:agent-recover.yml" = builtins.readFile ../../.github/workflows/agent-recover.yml;
    "github:agent-research.yml" = builtins.readFile ../../.github/workflows/agent-research.yml;
    "forgejo:agent-dispatch.yml" = builtins.readFile ../../.forgejo/workflows/agent-dispatch.yml;
    "forgejo:agent-recover.yml" = builtins.readFile ../../.forgejo/workflows/agent-recover.yml;
    "forgejo:agent-research.yml" = builtins.readFile ../../.forgejo/workflows/agent-research.yml;
    "github:agent-research-close.yml" =
      builtins.readFile ../../.github/workflows/agent-research-close.yml;
    "forgejo:agent-research-close.yml" =
      builtins.readFile ../../.forgejo/workflows/agent-research-close.yml;
  };
  # Takes triggerGuardSrcs as a parameter so the reject table below can
  # exercise this assertion path against a doctored source map without touching
  # the real workflow files.
  assertTriggerGuardsPinned =
    triggerGuardSrcs:
    let
      foundByName = mapAttrs (
        name: _: triggerGuardLabels triggerGuardSrcs.${name}
      ) triggerGuardExpectations;
      mismatches = filter (
        name:
        let
          found = foundByName.${name};
        in
        found == [ ]
        || any (labelsOnLine: any (l: l != triggerGuardExpectations.${name}) labelsOnLine) found
      ) (builtins.attrNames triggerGuardExpectations);
    in
    assert assertMsg (mismatches == [ ])
      "workflow label guard(s) don't match their expected label: ${
        concatStringsSep "; " (
          map (
            name:
            let
              found = foundByName.${name};
            in
            "${name}: want ${builtins.toJSON triggerGuardExpectations.${name}}, but "
            + (
              if found == [ ] then
                "no `if:` guard line mentioning github.event.label.name found"
              else
                "guard lines compare ${builtins.toJSON found} (one list per guard line; null = a label.name reference not compared to a quoted literal)"
            )
          ) mismatches
        )
      }";
    mismatches;
  # Every name lib/labels.nix's families carry, plus the trigger-only pair. This
  # is the set label-registry-covers-harness-writes checks membership against.
  allRegistryLabels =
    map (r: r.name) (
      labels.work
      ++ labels.research
      ++ labels.researchVerdicts
      ++ labels.researchFinding
      ++ labels.priority
      ++ labels.ambiguous
      ++ labels.recoverable
      ++ labels.reviewFinding
      ++ labels.butlerFinding
      ++ labels.butlerPatch
      ++ labels.tuningFinding
      ++ labels.flakeFinding
    )
    ++ labels.triggerOnly;
  # The finding and patch labels the launcher's settle filers write, read from
  # the kind rows that render the dispatchkind descriptor (issues #3989, #4897,
  # #5669) rather than scraped from the generated Go. Only the butler row sets
  # a patchLabel; the others omit it.
  dispatchKinds = import ../../lib/dispatch-kinds;
  kindRowSurface = kinds: {
    src = "";
    extract =
      _:
      concatMap (
        k:
        filter (l: l != "") [
          (k.findingLabel or "")
          (k.patchLabel or "")
        ]
      ) kinds;
  };
  # The surfaces that write or create a label literal outside the
  # registry-derived TriageLabelMeta path (issues #2528, #2749). The source-file
  # extracts pull literals from known syntactic positions, span-scanned so a
  # reformat cannot hide them; the kind-row surface reads the rows'
  # findingLabel/patchLabel directly.
  harnessSurfaces = {
    "lib/dispatch-kinds" = kindRowSurface dispatchKinds;
    "cmd/launcher/internal/doctor/doctor.go" = {
      src = builtins.readFile ../../cmd/launcher/internal/doctor/doctor.go;
      extract = extractDoctorLabels;
    };
  };
  # doctor.go is all-or-nothing: either extractor coming back empty
  # empties the surface rather than leaving the other half to pass alone.
  extractDoctorLabels =
    src:
    let
      researchLabels = extractResearchLabelNamesLiteral src;
      sliceLabels = extractReturnStringSliceLabels src;
    in
    if researchLabels == [ ] || sliceLabels == [ ] then [ ] else researchLabels ++ sliceLabels;
  # Shared span-scanned quote-split used by both Go label-literal extractors
  # below: splits the whole source on the marker, not line by line, and takes
  # everything up to the next quote in each following segment.
  labelLiteralAfterMarker =
    marker: src:
    let
      labelFromSegment =
        segment:
        let
          quoteParts = splitString "\"" segment;
        in
        if builtins.length quoteParts < 2 then
          [ ]
        else
          let
            value = builtins.head quoteParts;
          in
          if builtins.match "[a-z0-9-]+" value != null then [ value ] else [ ];
    in
    concatMap labelFromSegment (builtins.tail (splitString marker src));
  # Like labelLiteralAfterMarker, but for a Go `[]string{"a", "b"}` literal:
  # every quoted item up to the closing brace. The span must open with a quote
  # after optional whitespace, else (a named constant in the first slot, or an
  # empty `{}`, deliberately) the whole extraction is [ ] and emptyOffenders
  # fires. Past that quote, splitting on `"` puts items at even indices and
  # separators at odd; a separator holding anything but whitespace and commas
  # also yields [ ].
  labelLiteralsInSpanAfterMarker =
    marker: src:
    let
      labelsFromSegment =
        segment:
        let
          opened = builtins.match "[ \t\n]*\"([^}]*)" (builtins.head (splitString "}" segment));
          quoteParts = splitString "\"" (builtins.head opened);
          at = builtins.elemAt quoteParts;
          items = builtins.genList (i: at (2 * i)) ((builtins.length quoteParts + 1) / 2);
          separators = builtins.genList (i: at (2 * i + 1)) (builtins.length quoteParts / 2);
        in
        if opened == null then
          null
        else if builtins.all (sep: builtins.match "[ \t\n,]*" sep != null) separators then
          filter (value: builtins.match "[a-z0-9-]+" value != null) items
        else
          null;
      perSegment = map labelsFromSegment (builtins.tail (splitString marker src));
    in
    if elem null perSegment then [ ] else concatMap (l: l) perSegment;
  # doctor.go's ResearchLabelNamesFor() literal (ADR 0041). The marker is unique in
  # that file: its other append(names, ...) calls have no quote after the comma.
  extractResearchLabelNamesLiteral = labelLiteralAfterMarker ''append(names, "'';
  # doctor.go's AmbiguousLabelNames() literal (issue #2817). This marker
  # matches every `return []string{...}` span in doctor.go, ButlerLabelNames()'s
  # (ADR 0056) too, and cannot cross-match ResearchLabelNamesFor()'s
  # `append(names, "...")` shape. Every literal in each span is extracted; a
  # non-literal item in a span, first slot included, empties the whole result.
  extractReturnStringSliceLabels = labelLiteralsInSpanAfterMarker "return []string{";
  labelsWrittenBy = surface: unique (surface.extract surface.src);
  # Checks emptyOffenders before registryOffenders: every surface writes at
  # least one label today, so an empty extraction means the extractor's marker
  # no longer matches the source (or the kind rows stopped carrying
  # findingLabel/patchLabel), and a broken extractor must not pass vacuously.
  assertHarnessWritesInRegistry =
    { harnessSurfaces, registryLabels }:
    let
      extractedBySurface = mapAttrs (_: labelsWrittenBy) harnessSurfaces;
      emptyOffenders = filter (name: extractedBySurface.${name} == [ ]) (
        builtins.attrNames extractedBySurface
      );
    in
    assert assertMsg (emptyOffenders == [ ])
      "a harnessSurfaces extractor found zero label literal(s) for: ${concatStringsSep ", " emptyOffenders} — every known surface writes at least one label today, so an empty extraction means the extractor's marker/shape no longer matches the source (requoted, reformatted, or renamed), not that the surface stopped writing labels; fix the extractor in nix/checks/dispatch-labels.nix before trusting label-registry-covers-harness-writes again";
    let
      missingFromRegistryBySurface = mapAttrs (
        _: labels: filter (l: !(elem l registryLabels)) labels
      ) extractedBySurface;
      registryOffenders = filter (name: missingFromRegistryBySurface.${name} != [ ]) (
        builtins.attrNames missingFromRegistryBySurface
      );
    in
    assert assertMsg (registryOffenders == [ ])
      "a Harness surface writes/creates a label lib/labels.nix doesn't know about — add a row for it to the registry: ${
        concatStringsSep "; " (
          map (n: "${n}: ${concatStringsSep ", " missingFromRegistryBySurface.${n}}") registryOffenders
        )
      }";
    registryOffenders;
  # harnessSurfaces with one surface's source replaced.
  withSurfaceSrc =
    path: src:
    harnessSurfaces
    // {
      ${path} = harnessSurfaces.${path} // {
        inherit src;
      };
    };
  # harnessSurfaces with the kind rows replaced.
  withKindRows = kinds: harnessSurfaces // { "lib/dispatch-kinds" = kindRowSurface kinds; };
  # Builds a check requiring assertHarnessWritesInRegistry to reject `path`
  # with `needle` replaced by a named constant; `what` names the literal for
  # the failure messages. The no-op guard catches a needle that stopped matching.
  expectNamedConstantRejection =
    {
      name,
      path,
      needle,
      constant,
      what,
    }:
    let
      doctoredSrc = replaceStrings [ needle ] [ constant ] harnessSurfaces.${path}.src;
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = withSurfaceSrc path doctoredSrc;
        registryLabels = allRegistryLabels;
      });
    in
    assert assertMsg (
      doctoredSrc != harnessSurfaces.${path}.src
    ) "${name}: ${what} no longer matches the doctoring pattern; update the replaceStrings needle";
    assert assertMsg (!result.success)
      "${name}: expected assertHarnessWritesInRegistry to reject a synthetic ${path} with ${what} moved to a named constant, but it evaluated successfully";
    pkgs.runCommand name { } "touch $out";

  # Names of the rows `reject` fails to reject: tryEval sees only success or
  # failure, never which throw fired, so a row passes on any throw and the
  # accept case beside the table is the only proof the helper runs at all.
  strays =
    reject: rows:
    map (r: "${r.name} (${r.description})") (filter (r: (builtins.tryEval (reject r)).success) rows);
  # A row's optional `guard` proves its doctoring took effect. Assert it
  # outside tryEval, where a failure would otherwise read as a rejection.
  deadGuards = rows: map (r: r.name) (filter (r: !(r.guard or true)) rows);

  # Issue #2641: each row doctors one guard shape the extractor could skip, so
  # each must make assertTriggerGuardsPinned reject.
  triggerGuardRejects =
    map
      (
        r:
        r
        // {
          guard = all (k: r.srcs.${k} != realTriggerGuardSrcs.${k}) (builtins.attrNames r.srcs);
        }
      )
      [
        # Reading only the first guard line would let it through.
        {
          name = "second-guard";
          description = "a synthetic github agent-research.yml with a second guard line naming agent-study after the intact agent-research-trigger guard";
          srcs."github:agent-research.yml" =
            realTriggerGuardSrcs."github:agent-research.yml"
            + "\n      if: github.event.label.name == 'agent-study'\n";
        }

        # Reading only the first literal on a line would let it through.
        {
          name = "same-line-guard";
          description = "a synthetic github agent-research.yml whose guard line also names agent-study after agent-research-trigger";
          srcs."github:agent-research.yml" =
            replaceStrings
              [ "if: github.event.label.name == 'agent-research-trigger'" ]
              [
                "if: github.event.label.name == 'agent-research-trigger' || github.event.label.name == 'agent-study'"
              ]
              realTriggerGuardSrcs."github:agent-research.yml";
        }

        # An `agent-*` label-shape filter would drop it and let the first guard carry the check.
        {
          name = "non-agent-label-guard";
          description = "a synthetic github agent-research.yml with a second guard line naming ready-for-agent after the intact agent-research-trigger guard";
          srcs."github:agent-research.yml" =
            realTriggerGuardSrcs."github:agent-research.yml"
            + "\n      if: github.event.label.name == 'ready-for-agent'\n";
        }

        # Same label-shape filter, same line.
        {
          name = "same-line-non-agent-label-guard";
          description = "a synthetic github agent-dispatch.yml whose guard line also compares against ready-for-agent after agent-trigger";
          srcs."github:agent-dispatch.yml" =
            replaceStrings
              [ "if: github.event.label.name == 'agent-trigger'" ]
              [
                "if: github.event.label.name == 'agent-trigger' || github.event.label.name == 'ready-for-agent'"
              ]
              realTriggerGuardSrcs."github:agent-dispatch.yml";
        }

        # A `!=` gate is no `== '<literal>'` comparison; a line filter keyed on the
        # exact `==` text never sees it.
        {
          name = "negated-guard";
          description = "a synthetic github agent-research.yml with a second guard line using != against agent-study after the intact agent-research-trigger guard";
          srcs."github:agent-research.yml" =
            realTriggerGuardSrcs."github:agent-research.yml"
            + "\n      if: github.event.label.name != 'agent-study'\n";
        }

        # The literal pattern cannot parse it, so the intact literal must not carry
        # the line.
        {
          name = "same-line-unparsed-guard";
          description = "a synthetic github agent-dispatch.yml whose guard line also compares against ready-for-agent without spaces around ==";
          srcs."github:agent-dispatch.yml" =
            replaceStrings
              [ "if: github.event.label.name == 'agent-trigger'" ]
              [
                "if: github.event.label.name == 'agent-trigger' || github.event.label.name=='ready-for-agent'"
              ]
              realTriggerGuardSrcs."github:agent-dispatch.yml";
        }

        # Issue #2528 AC3: a file-wide token check could not show this. Renaming
        # only the guard line leaves dozens of bystander `agent-research`
        # occurrences in the same file, so the token stays present regardless.
        {
          name = "renamed-research-trigger";
          description = "a synthetic github agent-research.yml with the dispatch-trigger guard renamed from agent-research-trigger to agent-study";
          srcs."github:agent-research.yml" =
            replaceStrings
              [ "if: github.event.label.name == 'agent-research-trigger'" ]
              [ "if: github.event.label.name == 'agent-study'" ]
              realTriggerGuardSrcs."github:agent-research.yml";
        }
      ];

  # assertLabelsPinned rejects (issue #2528 AC3). The trigger-guard table
  # doctors one `if:` line, which assertLabelsPinned's whole-file token scan
  # never looks at; these doctor the workflow sets themselves.
  labelsPinnedRejects = [
    (
      let
        renamedGithub =
          replaceStrings [ "agent-research-recommend" ] [ "agent-research-approved" ]
            workflowSets.github;
      in
      {
        name = "research-rename";
        description = "a synthetic workflowSets.github with agent-research-recommend renamed to agent-research-approved";
        args = {
          inherit requiredLabels;
          workflowSets = workflowSets // {
            github = renamedGithub;
          };
        };
        guard = renamedGithub != workflowSets.github;
      }
    )

    # Proves the tokenize plus exact `elem` membership check rejects the
    # substring-prefix drift class (issue #2528). The synthetic set carries
    # several compound agent-research-* labels but never the standalone token,
    # so a hasInfix check would wrongly pass where exact tokenization must
    # reject.
    {
      name = "tokenize-exact-match";
      description = "a synthetic workflowSets containing only compound agent-research-* labels and never the standalone agent-research token";
      args = {
        requiredLabels = [ "agent-research" ];
        workflowSets.github = ''
          agent-research-recommend
          agent-research-in-progress
          agent-research-failed
        '';
      };
    }
  ];
in
{
  # One accept plus one reject table per helper. Every doctored guard source
  # must differ from the real one, or the row proves nothing.
  dispatch-labels-trigger-guards-pinned =
    let
      stray = strays (r: assertTriggerGuardsPinned (realTriggerGuardSrcs // r.srcs)) triggerGuardRejects;
      dead = deadGuards triggerGuardRejects;
    in
    assert (assertTriggerGuardsPinned realTriggerGuardSrcs) == [ ];
    assert assertMsg (dead == [ ])
      "a triggerGuardRejects row's doctoring is a no-op; update its replaceStrings needle, for: ${concatStringsSep ", " dead}";
    assert assertMsg (stray == [ ])
      "expected assertTriggerGuardsPinned to reject every row, but it evaluated successfully for: ${concatStringsSep ", " stray}";
    pkgs.runCommand "dispatch-labels-trigger-guards-pinned" { } "touch $out";

  dispatch-labels-pinned-in-workflows =
    let
      stray = strays (r: assertLabelsPinned r.args) labelsPinnedRejects;
      dead = deadGuards labelsPinnedRejects;
    in
    assert (assertLabelsPinned { inherit requiredLabels workflowSets; }) == [ ];
    assert assertMsg (dead == [ ])
      "a labelsPinnedRejects row's doctoring is a no-op; update its replaceStrings needle, for: ${concatStringsSep ", " dead}";
    assert assertMsg (stray == [ ])
      "expected assertLabelsPinned to reject every row, but it evaluated successfully for: ${concatStringsSep ", " stray}";
    pkgs.runCommand "dispatch-labels-pinned-in-workflows" { } "touch $out";

  # Asserts every label literal the harnessSurfaces above write is a name in
  # lib/labels.nix (issues #2528, #2749). This is the check that would have
  # failed before lib/labels.nix grew a reviewFinding row.
  label-registry-covers-harness-writes =
    assert
      (assertHarnessWritesInRegistry {
        inherit harnessSurfaces;
        registryLabels = allRegistryLabels;
      }) == [ ];
    pkgs.runCommand "label-registry-covers-harness-writes" { } "touch $out";

  # Proves assertHarnessWritesInRegistry catches a de-prefixed rename
  # (issue #2528). A shape-only filter would have discarded "review-finding"
  # before the membership check, so the surface would extract [ ] and this
  # regression would have had nothing to reject: the fail-open gap it closes.
  label-registry-covers-harness-writes-regression =
    let
      doctoredKinds = map (
        k:
        if (k.findingLabel or "") == "agent-review-finding" then
          k // { findingLabel = "review-finding"; }
        else
          k
      ) dispatchKinds;
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = withKindRows doctoredKinds;
        registryLabels = allRegistryLabels;
      });
    in
    assert assertMsg (elem "review-finding" (labelsWrittenBy (kindRowSurface doctoredKinds)))
      "label-registry-covers-harness-writes-regression: no kind row carries agent-review-finding, so the doctoring is a no-op";
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-regression: expected assertHarnessWritesInRegistry to reject a synthetic kind row with agent-review-finding de-prefixed to review-finding, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-regression" { } "touch $out";

  # The same for the butler row's patchLabel, the one axis a single row sets.
  label-registry-covers-harness-writes-patch-label-regression =
    let
      doctoredKinds = map (
        k: if k ? patchLabel then k // { patchLabel = "agent-unregistered-label"; } else k
      ) dispatchKinds;
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = withKindRows doctoredKinds;
        registryLabels = allRegistryLabels;
      });
    in
    assert assertMsg (elem "agent-unregistered-label" (labelsWrittenBy (kindRowSurface doctoredKinds)))
      "label-registry-covers-harness-writes-patch-label-regression: no kind row carries a patchLabel, so the doctoring is a no-op";
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-patch-label-regression: expected assertHarnessWritesInRegistry to reject a synthetic butler row with patchLabel agent-unregistered-label, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-patch-label-regression" { } "touch $out";

  # Rows that stop carrying any label (a renamed field, say) must fail through
  # emptyOffenders rather than pass vacuously.
  label-registry-covers-harness-writes-no-row-labels-regression =
    let
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = withKindRows (
          map (
            k:
            removeAttrs k [
              "findingLabel"
              "patchLabel"
            ]
          ) dispatchKinds
        );
        registryLabels = allRegistryLabels;
      });
    in
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-no-row-labels-regression: expected assertHarnessWritesInRegistry to reject kind rows with no findingLabel or patchLabel, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-no-row-labels-regression" { } "touch $out";

  # Proves assertHarnessWritesInRegistry catches doctor.go's hand-written
  # ResearchLabelNamesFor() literal drifting from lib/labels.nix's researchFinding
  # row (issue #2749, ADR 0041). Without doctor.go as a surface, a rename on
  # either side went undetected and metaFor() fell through to the gray
  # no-description default instead of erroring. The converse is the check below.
  label-registry-covers-harness-writes-research-finding-drift-regression =
    let
      doctoredDoctorSrc =
        replaceStrings [ ''"agent-research-finding"'' ] [ ''"agent-unregistered-label"'' ]
          harnessSurfaces."cmd/launcher/internal/doctor/doctor.go".src;
      doctoredHarnessSurfaces = harnessSurfaces // {
        "cmd/launcher/internal/doctor/doctor.go" =
          harnessSurfaces."cmd/launcher/internal/doctor/doctor.go"
          // {
            src = doctoredDoctorSrc;
          };
      };
      extractedLabels = labelsWrittenBy {
        src = doctoredDoctorSrc;
        extract = extractResearchLabelNamesLiteral;
      };
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = doctoredHarnessSurfaces;
        registryLabels = allRegistryLabels;
      });
    in
    assert assertMsg (extractedLabels == [ "agent-unregistered-label" ])
      "label-registry-covers-harness-writes-research-finding-drift-regression: expected extractResearchLabelNamesLiteral to find [ \"agent-unregistered-label\" ] on the doctored ResearchLabelNamesFor() literal (not [ ]), but got: ${concatStringsSep ", " extractedLabels}";
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-research-finding-drift-regression: expected assertHarnessWritesInRegistry to reject a synthetic doctor.go with ResearchLabelNamesFor()'s agent-research-finding literal renamed to agent-unregistered-label, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-research-finding-drift-regression" { }
      "touch $out";

  # The converse of the check above (issue #2749 AC3): the registry side is
  # doctored instead, so doctor.go's still-correct literal is no longer a name
  # in allRegistryLabels. Maps over allRegistryLabels rather than lib/labels.nix's
  # raw rows because that list is what the assertion checks membership against.
  label-registry-covers-harness-writes-research-finding-registry-rename-regression =
    let
      doctoredRegistryLabels = map (
        l: if l == "agent-research-finding" then "agent-research-note" else l
      ) allRegistryLabels;
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        inherit harnessSurfaces;
        registryLabels = doctoredRegistryLabels;
      });
    in
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-research-finding-registry-rename-regression: expected assertHarnessWritesInRegistry to reject a synthetic registry with agent-research-finding renamed to agent-research-note, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-research-finding-registry-rename-regression"
      { }
      "touch $out";

  # Mirrors the research-finding drift regression above for doctor.go's other
  # literal, AmbiguousLabelNames()'s "agent-ambiguous-spec" (issue #2817).
  # Guards against extractReturnStringSliceLabels going blind as much as
  # against assertHarnessWritesInRegistry itself.
  label-registry-covers-harness-writes-ambiguous-label-drift-regression =
    let
      doctoredDoctorSrc =
        replaceStrings [ ''"agent-ambiguous-spec"'' ] [ ''"agent-unregistered-label"'' ]
          harnessSurfaces."cmd/launcher/internal/doctor/doctor.go".src;
      doctoredHarnessSurfaces = harnessSurfaces // {
        "cmd/launcher/internal/doctor/doctor.go" =
          harnessSurfaces."cmd/launcher/internal/doctor/doctor.go"
          // {
            src = doctoredDoctorSrc;
          };
      };
      extractedLabels = labelsWrittenBy {
        src = doctoredDoctorSrc;
        extract = extractReturnStringSliceLabels;
      };
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = doctoredHarnessSurfaces;
        registryLabels = allRegistryLabels;
      });
    in
    # The shared `return []string{` marker also matches ButlerLabelNames()'s
    # untouched "agent-butler-finding", "agent-butler-patch" and
    # "agent-tuning-finding" literals (ADRs 0056, 0057, 0062) and
    # FlakeLabelNames()'s "agent-flake-finding", so the doctored
    # source yields all five, in file order.
    assert assertMsg
      (
        extractedLabels == [
          "agent-unregistered-label"
          "agent-butler-finding"
          "agent-butler-patch"
          "agent-tuning-finding"
          "agent-flake-finding"
        ]
      )
      "label-registry-covers-harness-writes-ambiguous-label-drift-regression: expected extractReturnStringSliceLabels to find [ \"agent-unregistered-label\" \"agent-butler-finding\" \"agent-butler-patch\" \"agent-tuning-finding\" \"agent-flake-finding\" ] on the doctored AmbiguousLabelNames() literal (not [ ]), but got: ${concatStringsSep ", " extractedLabels}";
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-ambiguous-label-drift-regression: expected assertHarnessWritesInRegistry to reject a synthetic doctor.go with AmbiguousLabelNames()'s agent-ambiguous-spec literal renamed to agent-unregistered-label, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-ambiguous-label-drift-regression" { }
      "touch $out";

  # ButlerLabelNames() returns several literals in one span; the extractor must
  # see the second ("agent-butler-patch"), not just the first (issue #4897).
  label-registry-covers-harness-writes-butler-patch-drift-regression =
    let
      originalDoctorSrc = harnessSurfaces."cmd/launcher/internal/doctor/doctor.go".src;
      doctoredDoctorSrc =
        replaceStrings [ ''"agent-butler-patch"'' ] [ ''"agent-unregistered-label"'' ]
          originalDoctorSrc;
      extractedLabels = labelsWrittenBy {
        src = doctoredDoctorSrc;
        extract = extractReturnStringSliceLabels;
      };
      result = builtins.tryEval (assertHarnessWritesInRegistry {
        harnessSurfaces = withSurfaceSrc "cmd/launcher/internal/doctor/doctor.go" doctoredDoctorSrc;
        registryLabels = allRegistryLabels;
      });
    in
    assert assertMsg (doctoredDoctorSrc != originalDoctorSrc)
      "label-registry-covers-harness-writes-butler-patch-drift-regression: the \"agent-butler-patch\" needle no longer matches doctor.go, so the doctoring is a no-op";
    assert assertMsg
      (
        extractedLabels == [
          "agent-ambiguous-spec"
          "agent-butler-finding"
          "agent-unregistered-label"
          "agent-tuning-finding"
          "agent-flake-finding"
        ]
      )
      "label-registry-covers-harness-writes-butler-patch-drift-regression: expected extractReturnStringSliceLabels to find [ \"agent-ambiguous-spec\" \"agent-butler-finding\" \"agent-unregistered-label\" \"agent-tuning-finding\" \"agent-flake-finding\" ] on the doctored ButlerLabelNames() literal, but got: ${concatStringsSep ", " extractedLabels}";
    assert assertMsg (!result.success)
      "label-registry-covers-harness-writes-butler-patch-drift-regression: expected assertHarnessWritesInRegistry to reject a synthetic doctor.go with ButlerLabelNames()'s agent-butler-patch literal renamed to agent-unregistered-label, but it evaluated successfully";
    pkgs.runCommand "label-registry-covers-harness-writes-butler-patch-drift-regression" { }
      "touch $out";

  # Proves ButlerLabelNames()'s second item turning into a named constant fails
  # closed even though the first literal still extracts (issue #4897).
  label-registry-covers-harness-writes-butler-patch-named-constant-regression =
    expectNamedConstantRejection
      {
        name = "label-registry-covers-harness-writes-butler-patch-named-constant-regression";
        path = "cmd/launcher/internal/doctor/doctor.go";
        needle = ''"agent-butler-patch"'';
        constant = "butlerPatchLabel";
        what = "ButlerLabelNames()'s agent-butler-patch literal";
      };

  # Proves a named constant as the sole item of a `return []string{...}` span
  # fails closed rather than yielding no segment (issue #6146).
  label-registry-covers-harness-writes-ambiguous-named-constant-regression =
    expectNamedConstantRejection
      {
        name = "label-registry-covers-harness-writes-ambiguous-named-constant-regression";
        path = "cmd/launcher/internal/doctor/doctor.go";
        needle = ''"agent-ambiguous-spec"'';
        constant = "ambiguousSpecLabel";
        what = "AmbiguousLabelNames()'s agent-ambiguous-spec literal";
      };

  # Same, for a named constant in the FIRST slot with literals after it (issue #6146).
  label-registry-covers-harness-writes-butler-finding-named-constant-regression =
    expectNamedConstantRejection
      {
        name = "label-registry-covers-harness-writes-butler-finding-named-constant-regression";
        path = "cmd/launcher/internal/doctor/doctor.go";
        needle = ''"agent-butler-finding"'';
        constant = "butlerFindingLabel";
        what = "ButlerLabelNames()'s agent-butler-finding literal";
      };
}
