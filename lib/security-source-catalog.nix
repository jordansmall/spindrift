# Single declaration of the built-in Security sources (ADR 0083): the
# alerts-scoped sources the Security dispatch kind sweeps. The generated Go
# (cmd/launcher/internal/chore/sources_gen.go) derives from this one list. A
# Consumer cannot declare a Security source, so the catalog is the whole
# set. A row declares a name, the forge.SecurityAlerts kind its source reads
# (alertKind), and a closed classList the Box classifies an alert into
# (issue #4766).
let
  isSlug = s: builtins.match "[A-Za-z0-9_][A-Za-z0-9_-]*" s != null;
  dups = xs: builtins.filter (x: builtins.length (builtins.filter (y: y == x) xs) > 1) xs;

  # Throws unless every name, alertKind and class is a slug, every name is
  # unique, and every classList is non-empty with no repeated class. Exported
  # so nix/checks/security-source-catalog.nix can feed it broken catalogs.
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
}
