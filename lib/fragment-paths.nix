# Where a lib/fragments.nix row's file lives under prompts/fragments/ (issue
# #5646, ADR 0068). A plain row is one root-level file; an `axis` row has one
# `<folder>/<fragment>` per folder its signal can pick at render time, plus, if
# `shared`, the root `<fragment>` that folders without their own fall back to.
# mkHarness's scan sites iterate `scanPathsOf`; the shipped-tree checks (image
# bake, golden coverage) iterate `pathsOf`. `axisSignals` exists only to render
# the Go signal-parity fixture (issue #5727). A new axis row or per-backend file
# is declared in `shipped`, independent of disk, so the shipped-tree checks fail
# when a declared file goes missing instead of shrinking their expected set
# (issue #5726).
let
  backends = import ./backends/default.nix;
  connectorNames = import ./connector-names.nix;

  # An axis picks its folder by signal, not backend name (mirroring the Go
  # assembler's axisFolder and the gates), so a backend riding another's arm
  # (a local tracker's Filer on GH) has no folder of its own. The registry
  # defaults for an omitted signal are documented in lib/backends/default.nix.
  axes = {
    tracker = {
      valid = "validAsTracker";
      signal = b: b.trackerAxisRead or "GITHUB";
    };
    filer = {
      valid = "validAsTracker";
      signal = b: b.trackerAxisFiler or "GH";
    };
    forge = {
      valid = "validAsCodeForge";
      signal = b: b.forgeBackend or "GH";
    };
  };
  # Mirrors the Go side: the signal lowercased, with "GH" the github arm's
  # forge/filer spelling.
  upper = builtins.genList (i: builtins.substring i 1 "ABCDEFGHIJKLMNOPQRSTUVWXYZ") 26;
  lower = builtins.genList (i: builtins.substring i 1 "abcdefghijklmnopqrstuvwxyz") 26;
  folderOf = signal: if signal == "GH" then "github" else builtins.replaceStrings upper lower signal;
  uniq = builtins.foldl' (acc: f: if builtins.elem f acc then acc else acc ++ [ f ]) [ ];
  axisFolders =
    axis:
    let
      a = axes.${axis} or (throw "lib/fragment-paths.nix: unknown axis ${axis}");
      folders = map (b: folderOf (a.signal b)) (builtins.filter (b: b.${a.valid} or false) backends);
    in
    uniq folders;

  # A fixture row for a name no first-party row owns, so the parity table pins
  # the third-party rule: the signal derives from the name, and the folder is the
  # name itself (ADR 0073), not the lowercased signal.
  thirdPartyFixture =
    let
      name = "acme-hub";
      arm = {
        signal = connectorNames.derivedSignal name;
        folder = name;
      };
    in
    {
      inherit name;
      tracker = arm;
      filer = arm;
      forge = arm;
    };

  # Per backend row, the raw signal and folder each axis it is valid for
  # resolves to. The Go defaults are applied in backend's runtime accessors, not
  # rendered into registry_gen.go, so the promptassembly parity test asserts
  # them against this table (issue #5727).
  firstPartyAxisSignals = map (
    b:
    {
      inherit (b) name;
    }
    // builtins.listToAttrs (
      map (axis: {
        name = axis;
        value =
          let
            signal = axes.${axis}.signal b;
          in
          {
            inherit signal;
            folder = folderOf signal;
          };
      }) (builtins.filter (axis: b.${axes.${axis}.valid} or false) (builtins.attrNames axes))
    )
  ) backends;
  axisSignals = firstPartyAxisSignals ++ [ thirdPartyFixture ];

  # A row's files across the given axis folders; a shared row's root file is
  # the one every other folder reads, so it is always listed.
  pathsFor =
    folders: row:
    if (row.axis or "") == "" then
      [ row.fragment ]
    else
      map (f: "${f}/${row.fragment}") folders ++ (if row.shared or false then [ row.fragment ] else [ ]);

  # The tolerant listing mkHarness's scan sites use over whatever fragmentsDir
  # they get (shipped, fixture, or override): a backend folder may legitimately
  # lack a row's file (it renders empty), so only the files present are listed.
  # A path a Connector declares is looked up in that Connector's dir.
  pathsIn =
    connectors: fragmentsDir: row:
    pathsFor (builtins.filter
      (f: builtins.pathExists (fileOf connectors fragmentsDir "${f}/${row.fragment}"))
      (
        axisFolders row.axis
        ++ map (c: c.name) (builtins.filter (c: ownFolder c row.axis c.name) connectors)
      )
    ) row;

  # A Connector contributes fragment files (issue #6857) as
  # `{ name; dir; shipped }`: `dir` is laid out `<folder>/<fragment>` like the
  # shipped tree, `shipped` has the shape of the `shipped` table below.
  pathOf = folder: frag: "${folder}/${frag}";
  declaredBy =
    shipped:
    builtins.concatMap (frag: map (f: pathOf f frag) shipped.${frag}) (builtins.attrNames shipped);
  fileOf =
    connectors: fragmentsDir: path:
    let
      owner = builtins.filter (c: builtins.elem path (declaredBy c.shipped)) connectors;
    in
    (if owner == [ ] then fragmentsDir else (builtins.head owner).dir) + "/${path}";

  # Per axis-row fragment, the folders the shipped tree carries a file in. An
  # empty list is legitimate: a folder without a row's file renders empty
  # (ADR 0068), and a `shared` row's root file stands in for every folder.
  shipped = {
    "filer-dedup.md" = [
      "github"
      "jira"
      "local"
    ];
    "fix-ci-read.md" = [ "github" ];
    "pr-body-issue-ref.md" = [ "local" ];
    "pr-body-no-issue-ref.md" = [ "local" ];
    "issue-read.md" = [ "local" ];
    "research-issue-read.md" = [ "local" ];
    "scout-issue-read.md" = [ ];
    "research-verdict-relay.md" = [ "local" ];
    "research-verdict-relay-socket.md" = [ "local" ];
    "issue-blocked-comment-relay.md" = [ "local" ];
  };

  axisRows = builtins.filter (r: (r.axis or "") != "") (import ./fragments.nix);
  allFolders = uniq (builtins.concatMap axisFolders (builtins.attrNames axes));

  # Every way `fragmentsDir` disagrees with `shipped`, each naming the path;
  # empty when it matches. The reverse direction (a file under a backend folder
  # that nothing declares) keeps a stray or misnamed file from going unnoticed.
  problemsWith =
    shipped: fragmentsDir:
    let
      forRow =
        row:
        let
          declared = shipped.${row.fragment} or null;
          folders = axisFolders row.axis;
        in
        if declared == null then
          [ "${row.fragment}: axis row has no entry in lib/fragment-paths.nix's `shipped`" ]
        else
          builtins.concatMap (
            f:
            if !builtins.elem f folders then
              [ "${f}/${row.fragment}: declared, but ${f} is not a folder of axis ${row.axis}" ]
            else if !builtins.pathExists (fragmentsDir + "/${f}/${row.fragment}") then
              [ "${f}/${row.fragment}: declared in lib/fragment-paths.nix but missing under ${fragmentsDir}" ]
            else
              [ ]
          ) declared;
      declaredPaths = builtins.concatMap (
        r: map (f: "${f}/${r.fragment}") (shipped.${r.fragment} or [ ])
      ) axisRows;
      strays =
        folder:
        if builtins.pathExists (fragmentsDir + "/${folder}") then
          map
            (
              n: "${folder}/${n}: present under ${fragmentsDir} but declared by no row in lib/fragment-paths.nix"
            )
            (
              builtins.filter (n: !builtins.elem "${folder}/${n}" declaredPaths) (
                builtins.attrNames (builtins.readDir (fragmentsDir + "/${folder}"))
              )
            )
        else
          [ ];
    in
    builtins.concatMap forRow axisRows
    ++ builtins.concatMap strays allFolders
    ++ map (
      k: "${k}: entry in lib/fragment-paths.nix's `shipped` names no axis row in lib/fragments.nix"
    ) (builtins.filter (k: !builtins.any (r: r.fragment == k) axisRows) (builtins.attrNames shipped));
  shippedProblemsIn = problemsWith shipped;

  # A third-party Connector's own folder, named after it, serves the axes its
  # backend row declares (issue #7647); mkHarness joins `axes` onto its
  # contribution. A first-party contribution has none and keeps core's folders.
  ownFolder =
    c: axis: f:
    f == c.name && builtins.elem axis (c.axes or [ ]);

  # Declaring an axis means serving it (issue #7647): a row of that axis with no
  # shared root fallback renders empty for the Connector unless it ships one.
  # Also run for a row that contributes no fragments (`shipped = { }`).
  unservedProblems =
    {
      name,
      axes,
      shipped,
    }:
    builtins.concatMap (
      axis:
      map
        (
          r:
          "${name}/${r.fragment}: the ${name} Connector declares axis ${axis}, but ships no ${r.fragment}, which has no shared root fallback"
        )
        (
          builtins.filter (
            r: r.axis == axis && !(r.shared or false) && !builtins.elem name (shipped.${r.fragment} or [ ])
          ) axisRows
        )
    ) axes;

  # Every way a Connector's declaration disagrees with the axes, the core
  # `shipped` table, the other Connectors, or its own dir; each names the path
  # and the Connector. A folder or fragment that is not a plain path component
  # is reported and never looked up, so a Connector cannot reach outside its
  # own `dir`.
  plain = s: s != "." && s != ".." && builtins.match "[^/]+" s != null;
  connectorProblemsWith =
    shipped: connectors:
    let
      coreDeclared = declaredBy shipped;
      forConnector =
        i: c:
        let
          by = "declared by the ${c.name} Connector";
          own = declaredBy c.shipped;
          earlier = builtins.genList (builtins.elemAt connectors) i;
          forFragment =
            frag:
            let
              row = builtins.filter (r: r.fragment == frag) axisRows;
              axis = (builtins.head row).axis;
            in
            if !plain frag then
              [ "${frag}: ${by}, but is not a plain fragment file name" ]
            else if row == [ ] then
              [ "${frag}: ${by}, but names no axis row in lib/fragments.nix" ]
            else
              builtins.concatMap (
                f:
                let
                  path = "${f}/${frag}";
                in
                if !plain f then
                  [ "${path}: ${by}, but ${f} is not a plain folder name" ]
                else if !builtins.elem f (axisFolders axis) && !ownFolder c axis f then
                  [ "${path}: ${by}, but ${f} is not a folder of axis ${axis}" ]
                else if !builtins.pathExists (c.dir + "/${path}") then
                  [ "${path}: ${by} but missing under ${c.dir}" ]
                else
                  [ ]
              ) c.shipped.${frag};
          strays =
            folder:
            map (n: "${folder}/${n}: present under ${c.dir} but not declared by the ${c.name} Connector") (
              builtins.filter (n: !builtins.elem "${folder}/${n}" own) (
                builtins.attrNames (builtins.readDir (c.dir + "/${folder}"))
              )
            );
          dirEntries = builtins.readDir c.dir;
          duplicates = builtins.concatMap (
            p:
            let
              owners =
                (if builtins.elem p coreDeclared then [ "lib/fragment-paths.nix's `shipped`" ] else [ ])
                ++ map (o: o.name) (builtins.filter (o: builtins.elem p (declaredBy o.shipped)) earlier);
            in
            if owners == [ ] then
              [ ]
            else
              [ "${p}: declared by both ${builtins.concatStringsSep " and " (owners ++ [ c.name ])}" ]
          ) own;
        in
        builtins.concatMap forFragment (builtins.attrNames c.shipped)
        ++ unservedProblems {
          inherit (c) name shipped;
          axes = c.axes or [ ];
        }
        ++ builtins.concatMap strays (
          builtins.filter (n: dirEntries.${n} == "directory") (builtins.attrNames dirEntries)
        )
        ++ map (
          n:
          "${n}: present at the top of ${c.dir}, but a Connector ships only <folder>/<fragment> files (${by})"
        ) (builtins.filter (n: dirEntries.${n} != "directory") (builtins.attrNames dirEntries))
        ++ duplicates;
    in
    builtins.concatLists (
      builtins.genList (i: forConnector i (builtins.elemAt connectors i)) (builtins.length connectors)
    );

  defaultFragmentsDir = ../templates/default/prompts/fragments;
  shippedProblems = shippedProblemsIn defaultFragmentsDir;

  # The shipped tree's expected files: what `shipped` and the Connectors
  # declare, not what is on disk, so a missing one fails the shipped-tree
  # checks rather than shrinking the set.
  pathsOf =
    connectors: row:
    let
      problems = shippedProblems ++ connectorProblemsWith shipped connectors;
    in
    if problems != [ ] then
      throw "lib/fragment-paths.nix: shipped per-backend fragment files disagree with the tree or a Connector's fragment dir:\n  ${builtins.concatStringsSep "\n  " problems}"
    else
      pathsFor (
        shipped.${row.fragment} ++ builtins.concatMap (c: c.shipped.${row.fragment} or [ ]) connectors
      ) row;

  # Files a scan of `fragmentsDir` may read: pathsIn plus a deprecated row's
  # legacyFragment, but only when no primary file exists there, mirroring the
  # Go assembler (legacy read only when the primary is missing) so a stale
  # legacy file the assembler never renders cannot fail the build. Kept out of
  # pathsOf so the shipped-tree checks do not demand the legacy file exist.
  scanPathsOf =
    connectors: fragmentsDir: row:
    pathsIn connectors fragmentsDir row
    ++ (
      if
        row ? legacyFragment
        && builtins.all (p: !builtins.pathExists (fileOf connectors fragmentsDir p)) (
          pathsIn connectors fragmentsDir row
        )
      then
        [ row.legacyFragment ]
      else
        [ ]
    );

  # The registry over a set of Connector fragment contributions; `[ ]` is the
  # shipped tree alone.
  api = connectors: {
    # Over the shipped tree by default; pass a fragmentsDir to a consumer that
    # reads another one.
    pathsOf = pathsOf connectors;
    pathsIn = pathsIn connectors;
    scanPathsOf = scanPathsOf connectors;
    fileOf = fileOf connectors;
  };
in
api [ ]
// {
  withConnectors = api;
  inherit shippedProblemsIn axisSignals;

  # For the check's negative cases: the same comparisons over doctored inputs.
  inherit
    problemsWith
    connectorProblemsWith
    unservedProblems
    shipped
    declaredBy
    pathOf
    ;

  # The fragments/ folder one backend row reads from on `axis`, the same folder
  # pathsIn lists for that row.
  folderOf = axis: backend: folderOf (axes.${axis}.signal backend);

  # Whether an old-layout fragmentsDir handed to mkHarness (a test fixture;
  # fragmentsDir is not Consumer-tunable) may omit the row's files. The runtime
  # --prompt-dir fallback lives in the Go assembler (assemble.go).
  mayBeAbsent = row: (row.axis or "") != "" || row ? legacyFragment;
}
