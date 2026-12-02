# The Check row helper (issue #7781, ADR 0077). `rows` is the table, keyed by a
# check file's path under nix/checks without `.nix`; `files` lists the same
# keys for every check file on disk. The table is validated whenever `checked`,
# `extraArgsOf` or `merge` yields attrs, so a bad table fails evaluation naming
# the file.
{ lib }:
{ rows, files }:
let
  inherit (lib) assertMsg concatStringsSep filter;
  inherit (builtins)
    attrNames
    hasAttr
    isInt
    isString
    ;

  fileOf = key: "nix/checks/${key}.nix";
  dependsOnValues = [
    "Consumer"
    "Box"
    "CI"
  ];
  # Lane fields: each holds the reason the file sits in that lane.
  laneFields = [
    "imageOnly"
    "linuxOnly"
    "docsLane"
    "docsGuardExempt"
  ];

  problemsOf =
    key:
    let
      row = rows.${key};
    in
    lib.optional (
      !(isString (row.guards or null) && row.guards != "")
    ) "${fileOf key}: row has no guards sentence"
    ++ lib.optional (
      !(builtins.elem (row.dependsOn or null) dependsOnValues)
    ) "${fileOf key}: dependsOn must be one of ${concatStringsSep ", " dependsOnValues}"
    ++ lib.optional (!isInt (row.attrs or null)) "${fileOf key}: row has no integer attrs budget"
    ++ lib.concatMap (
      f:
      lib.optional (
        row ? ${f} && !(isString row.${f} && row.${f} != "")
      ) "${fileOf key}: ${f} must be a non-empty reason string"
      # default.nix reads lane fields from top-level modules and attributes a
      # nested file's reads to its parent, so a nested row's field would be ignored.
      ++ lib.optional (
        row ? ${f} && lib.hasInfix "/" key
      ) "${fileOf key}: ${f} goes on the parent row; a nested file enters the build through its parent"
    ) laneFields;

  problems =
    map (key: "${fileOf key} has no Check row in nix/checks/helpers/check-rows.nix") (
      filter (key: !hasAttr key rows) files
    )
    ++ map (key: "${fileOf key} has a Check row but no such file") (
      filter (key: !builtins.elem key files) (attrNames rows)
    )
    ++ lib.concatMap problemsOf (attrNames rows);

  validTable = assertMsg (
    problems == [ ]
  ) "Check row table is invalid:\n  ${concatStringsSep "\n  " problems}";

  # Rows nest by the "<key>/" prefix: rows under a directory roll into the file
  # of the same name. The rollup only bounds that parent's total output when its
  # module re-exports the children (merge); the parent module budgets its own
  # checks, and each child file itself, through `checked`.
  rolledBudgetOf =
    key:
    rows.${key}.attrs
    + lib.foldl' (acc: k: acc + rows.${k}.attrs) 0 (
      filter (k: lib.hasPrefix "${key}/" k) (attrNames rows)
    );

  withinBudget =
    budgetOf: key: checks:
    let
      count = builtins.length (attrNames checks);
      budget = budgetOf key;
    in
    assert validTable;
    assert assertMsg (hasAttr key rows)
      "${fileOf key} has no Check row in nix/checks/helpers/check-rows.nix";
    assert assertMsg (
      count <= budget
    ) "${fileOf key} defines ${toString count} checks, over its attrs budget of ${toString budget}";
    checks;

  checked = withinBudget (key: rows.${key}.attrs);

  # The arguments a row's extraArgs names, drawn from `pool`.
  extraArgsOf =
    pool: key:
    let
      wanted = rows.${key}.extraArgs or [ ];
      unknown = filter (n: !(pool ? ${n})) wanted;
    in
    assert validTable;
    assert assertMsg (unknown == [ ])
      "${fileOf key}: its row's extraArgs names ${concatStringsSep ", " unknown}, which default.nix does not provide";
    lib.getAttrs wanted pool;

  merge =
    byKey:
    (lib.foldl'
      (
        acc: key:
        let
          checks = withinBudget rolledBudgetOf key byKey.${key};
          dup = filter (n: acc.checks ? ${n}) (attrNames checks);
        in
        assert assertMsg (dup == [ ])
          "${fileOf key} and ${fileOf acc.owner.${builtins.head dup}} both define check ${builtins.head dup}";
        {
          checks = acc.checks // checks;
          owner = acc.owner // lib.genAttrs (attrNames checks) (_: key);
        }
      )
      {
        checks = { };
        owner = { };
      }
      (attrNames byKey)
    ).checks;

  keysWith =
    field:
    assert validTable;
    filter (key: rows.${key} ? ${field}) (attrNames rows);
in
{
  inherit
    checked
    extraArgsOf
    keysWith
    merge
    ;
}
