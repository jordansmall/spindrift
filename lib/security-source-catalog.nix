# Single declaration of the built-in Security sources (ADR 0083): the
# alerts-scoped sources the Security dispatch kind sweeps. The generated Go
# (cmd/launcher/internal/chore/sources_gen.go) derives from this one list. A
# Consumer cannot declare a Security source, so the catalog is the whole
# set. A row declares a name, the forge.SecurityAlerts kind its source reads
# (alertKind), a closed classList the Box classifies an alert into
# (issue #4766), the neverPromote classes SECURITY_SOURCE_CLASSES may not
# name (a worker has nothing to do for them), and the defaultClasses that
# knob's default allow-list names.
let
  isSlug = s: builtins.match "[A-Za-z0-9_][A-Za-z0-9_-]*" s != null;
  dups = xs: builtins.filter (x: builtins.length (builtins.filter (y: y == x) xs) > 1) xs;

  # Throws unless every name, alertKind and class is a slug, every name is
  # unique, every classList is non-empty with no repeated class, and
  # neverPromote and defaultClasses draw only from the classList, the default
  # naming no never-promote class. Exported so
  # nix/checks/security-source-catalog.nix can feed it broken catalogs.
  checkSources =
    cs:
    let
      problems =
        builtins.concatMap (
          c:
          (if isSlug c.name then [ ] else [ "name ${builtins.toJSON c.name} is not a slug" ])
          ++ (
            if isSlug c.alertKind then
              [ ]
            else
              [ "${c.name}: alertKind ${builtins.toJSON c.alertKind} is not a slug" ]
          )
          ++ (if c.classList == [ ] then [ "${c.name}: classList is empty" ] else [ ])
          ++ map (k: "${c.name}: class ${builtins.toJSON k} is not a slug") (
            builtins.filter (k: !isSlug k) c.classList
          )
          ++ map (k: "${c.name}: duplicate class ${k}") (dups c.classList)
          ++ map (k: "${c.name}: neverPromote class ${builtins.toJSON k} is not on the classList") (
            builtins.filter (k: !builtins.elem k c.classList) c.neverPromote
          )
          ++ map (k: "${c.name}: defaultClasses class ${builtins.toJSON k} is not on the classList") (
            builtins.filter (k: !builtins.elem k c.classList) c.defaultClasses
          )
          ++ map (k: "${c.name}: defaultClasses class ${builtins.toJSON k} is in neverPromote") (
            builtins.filter (k: builtins.elem k c.neverPromote) c.defaultClasses
          )
        ) cs
        ++ map (n: "duplicate source ${n}") (dups (map (c: c.name) cs));
    in
    if problems == [ ] then
      cs
    else
      throw ("lib/security-source-catalog.nix: " + builtins.concatStringsSep "; " problems);

  sources = checkSources [
    {
      name = "dependency";
      alertKind = "dependency";
      classList = [
        # A patched version exists: bump it, including any lockfile or
        # vendor-hash edit the bump needs.
        "dependency-bump"
        # No fixed version exists: a human decides whether to replace,
        # remove or accept.
        "no-patch"
        "other"
      ];
      # Neither is promotable: with no fixed version or no clear action there
      # is nothing for a worker to bump.
      neverPromote = [
        "no-patch"
        "other"
      ];
      defaultClasses = [ "dependency-bump" ];
    }
    {
      name = "code";
      alertKind = "code";
      classList = [
        # A true positive with a confined fix: describe the fix and every
        # file it touches.
        "code-fix"
        # The alert is wrong: the finding recommends dismissal to a human,
        # with the reason and the evidence from the code.
        "false-positive"
        # A true positive whose fix is not confined, or anything else.
        "other"
      ];
      # The host never dismisses an alert: the Box's verdict is model output
      # shaped by repo content, so letting it close an alert would let crafted
      # code silence a real one. A false-positive finding is advice for a
      # human; other has no clear action for a worker.
      neverPromote = [
        "false-positive"
        "other"
      ];
      # No class promotes by default; an Operator may add code-fix.
      defaultClasses = [ ];
    }
  ];
  byName =
    field:
    builtins.listToAttrs (
      map (c: {
        inherit (c) name;
        value = c.${field};
      }) sources
    );
in
{
  inherit sources checkSources;
  names = map (c: c.name) sources;
  alertKinds = byName "alertKind";
  classLists = byName "classList";
  neverPromote = byName "neverPromote";
  # SECURITY_SOURCE_CLASSES's default, `<source>=<class>[,<class>...]` per source.
  classesDefault = builtins.concatStringsSep " " (
    map (c: "${c.name}=${builtins.concatStringsSep "," c.defaultClasses}") (
      builtins.filter (c: c.defaultClasses != [ ]) sources
    )
  );
}
