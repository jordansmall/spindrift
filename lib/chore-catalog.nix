# Single declaration of the built-in butler Chores (ADR 0056): the
# butlerChoreClasses default, the generated Go builtins and the docs derive from
# it. List order is load-bearing: it fixes classesDefault's byte layout, which
# the docs and flag table render verbatim. A row with knobs must live in
# lib/chores/<name>.nix (nix/checks/row-knobs.nix).
let
  # Throws on a row that breaks the catalog's rules: an unknown scopeSource, a
  # promotion or patch class off its classList, a records-scoped chore that
  # promotes or patches (ADR 0062) or whose minRecordsKnob is not its own, or a
  # mergeByHand chore with no findingLabel (ADR 0070). Exported so
  # nix/checks/chore-catalog.nix can feed it broken catalogs.
  checkClassLists =
    cs:
    let
      missing =
        c: builtins.filter (k: !builtins.elem k c.classList) (c.promotionClasses ++ c.patchClasses);
      isRecords = c: (c.scopeSource or "tree") == "records";
      badScope = builtins.filter (
        c:
        !builtins.elem (c.scopeSource or "tree") [
          "tree"
          "records"
        ]
      ) cs;
      recordsBad = builtins.filter (c: isRecords c && (c.promotionClasses ++ c.patchClasses) != [ ]) cs;
      bad = builtins.filter (c: missing c != [ ]) cs;
      noLabel = builtins.filter (c: (c.mergeByHand or false) && (c.findingLabel or "") == "") cs;
      noMinRecords = builtins.filter (
        c: isRecords c && !(c ? minRecordsKnob && builtins.hasAttr c.minRecordsKnob (c.knobs or { }))
      ) cs;
    in
    if badScope != [ ] then
      throw (
        "lib/chore-catalog.nix: scopeSource must be \"tree\" or \"records\": "
        + builtins.concatStringsSep ", " (map (c: "${c.name}=${c.scopeSource}") badScope)
      )
    else if recordsBad != [ ] then
      throw (
        "lib/chore-catalog.nix: records-scoped chores must declare no promotionClasses or patchClasses: "
        + builtins.concatStringsSep ", " (map (c: c.name) recordsBad)
      )
    else if noLabel != [ ] then
      throw (
        "lib/chore-catalog.nix: mergeByHand chores must declare a non-empty findingLabel: "
        + builtins.concatStringsSep ", " (map (c: c.name) noLabel)
      )
    else if noMinRecords != [ ] then
      throw (
        "lib/chore-catalog.nix: records-scoped chores must declare a minRecordsKnob naming one of their own knobs: "
        + builtins.concatStringsSep ", " (map (c: c.name) noMinRecords)
      )
    else if bad == [ ] then
      cs
    else
      throw (
        "lib/chore-catalog.nix: classes not on the chore's classList: "
        + builtins.concatStringsSep "; " (
          map (c: "${c.name}: ${builtins.concatStringsSep ", " (missing c)}") bad
        )
      );

  chores = checkClassLists [
    {
      name = "bugs";
      classList = [
        "error-handling"
        "resource-leak"
        "correctness"
        "input-validation"
        "concurrency"
        "other"
      ];
      # Default promotion allow-list (BUTLER_CHORE_CLASSES), a subset of
      # classList.
      promotionClasses = [
        "error-handling"
        "resource-leak"
      ];
      # Patch rung (ADR 0057): a chore's patch-eligible subset of its
      # classList, [] until a class earns patch trust.
      patchClasses = [ ];
    }
    {
      name = "refactor";
      classList = [
        "dead-code"
        "duplication"
        "other"
      ];
      promotionClasses = [ "dead-code" ];
      patchClasses = [ ];
    }
    {
      name = "docs-drift";
      classList = [
        "stale-reference"
        "wrong-behaviour"
        "wrong-example"
        "wrong-code-comment"
        "other"
      ];
      promotionClasses = [ "stale-reference" ];
      patchClasses = [ "stale-reference" ];
    }
    (import ./chores/tuning.nix)
  ];
  names = map (c: c.name) chores;
  recordsScoped = map (c: c.name) (
    builtins.filter (c: (c.scopeSource or "tree") == "records") chores
  );
  mergeByHand = map (c: c.name) (builtins.filter (c: c.mergeByHand or false) chores);
  everyDefaults = builtins.listToAttrs (
    map (c: {
      inherit (c) name;
      value = c.every;
    }) (builtins.filter (c: c ? every) chores)
  );
  findingLabels = builtins.listToAttrs (
    map (c: {
      inherit (c) name;
      value = c.findingLabel;
    }) (builtins.filter (c: c ? findingLabel) chores)
  );
  # Chore name -> env name of its minimum new-Record knob (records-scoped
  # chores only); checkClassLists guarantees the key names an own knob.
  minRecordsKnobs = builtins.listToAttrs (
    map (c: {
      inherit (c) name;
      value = c.knobs.${c.minRecordsKnob}.env;
    }) (builtins.filter (c: c ? minRecordsKnob) chores)
  );
  # Chore name -> that knob's row default, so the Go side reads the knob with
  # the same default the generated reader does.
  minRecordsDefaults = builtins.listToAttrs (
    map (c: {
      inherit (c) name;
      value = c.knobs.${c.minRecordsKnob}.default;
    }) (builtins.filter (c: c ? minRecordsKnob) chores)
  );
  classLists = builtins.listToAttrs (
    map (c: {
      inherit (c) name;
      value = c.classList;
    }) chores
  );
  # Skips a chore with no promotion classes (a records-scoped one), as
  # patchClassesDefault does: parseClasses rejects an empty class list.
  classesDefault = builtins.concatStringsSep " " (
    map (c: "${c.name}=${builtins.concatStringsSep "," c.promotionClasses}") (
      builtins.filter (c: c.promotionClasses != [ ]) chores
    )
  );
  # Same rendering as classesDefault, but only for a chore with a non-empty
  # patchClasses -- an entry naming a chore with [] would fail
  # env-schema.nix's own grammar (parseClasses rejects an empty class list).
  patchClassesDefault = builtins.concatStringsSep " " (
    map (c: "${c.name}=${builtins.concatStringsSep "," c.patchClasses}") (
      builtins.filter (c: c.patchClasses != [ ]) chores
    )
  );
in
{
  inherit
    chores
    names
    classLists
    recordsScoped
    mergeByHand
    everyDefaults
    findingLabels
    minRecordsKnobs
    minRecordsDefaults
    classesDefault
    patchClassesDefault
    checkClassLists
    ;
}
