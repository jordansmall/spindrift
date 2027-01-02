# Nix to bash preamble marshalling: turns lib/env-schema.nix and driver-registry
# data into what the Go launcher and the wrapper scripts read. Pure builtins
# only (no `pkgs.lib`) so a bare `nix eval` can test it with no locked nixpkgs.
let
  builtinsCompat = import ./builtins-compat.nix;
  inherit (builtinsCompat) concatStrings mapAttrsToList escapeShellArg;
  # The value handed to each row as `flakeImageAttr`, so the attr shape is
  # assembled once (issue #2667 review fix) while each row renders the key.
  flakeImageAttrFor = system: name: ".#packages.${system}.${name}";
  runnerRows = (import ./runners/index.nix { }).rows;
  connectorSandboxImageName = import ./connector-sandbox-image-name.nix;
in
rec {
  # Shell-escapes each baked default. Bool knobs use the colon-less `-`:
  # set-but-empty is their explicit-off encoding, and `:-` would re-default it
  # to on.
  renderDefaultsPreamble =
    {
      export ? false,
      flakeOptionEntries,
      mergedDefaults,
    }:
    concatStrings (
      mapAttrsToList (
        key: entry:
        let
          value = mergedDefaults.${key};
          prefix = if export then "export " else "";
          op = if (entry.kind or null) == "bool" then "-" else ":-";
        in
        ''
          ${prefix}${entry.env}=''${${entry.env}${op}${escapeShellArg value}}
        ''
      ) flakeOptionEntries
    );

  # The Go launcher reads BOX_ENV_VARS and builds the Box's env from it
  # (buildBoxEnv in cmd/launcher/internal/dispatch), so neither runner
  # backend needs a hand-enumerated forwarding list.
  renderBoxEnvVarsList =
    schema:
    builtins.concatStringsSep " " (
      map (e: e.env) (builtins.filter (e: e.boxEnv or false) (builtins.attrValues schema))
    );

  # The baked /agent/* path fallbacks (lib/agent-paths.nix), rendered as
  # `VAR=${VAR:-<baked>}` and not an overwrite: bats fixtures override a subset
  # of them through the environment.
  renderAgentPathsPreamble =
    agentPaths:
    concatStrings (
      mapAttrsToList (var: path: "${var}=\${${var}:-${escapeShellArg path}}\n") agentPaths
    );

  # The Launcher input document's `artifacts` section (ADR 0020). A runner
  # family's own keys come from its row (`runArtifacts`, ADR 0069 decision 7);
  # `...` carries those, so call `runArtifacts` below, which rejects unknown
  # names.
  renderRunArtifacts =
    {
      # The runner row (lib/runners): its name and artifact (which Box artifact
      # the family boots) become RUNNER_KIND and BOX_ARTIFACT, and its
      # `runArtifacts` function renders the family's own keys.
      row,
      driverEntry,
      launcherCurrencyHash,
      imageAttrName,
      runtime,
      # The host system and its Linux twin, bundled (issue #2770 slice 1). See
      # the FLAKE_LAUNCHER_ATTR comment below for why the two fields diverge.
      systems,
      boxEnvVars,
      # Capability signals lib/mkHarness.nix resolves from the backend
      # descriptor registry for the active pairing. Rendered as the strings
      # "true"/"false", which the generated inputdoc Flag accessor reads.
      hostMediatedRemote,
      outboxRelayCapable,
      inBoxUnreachableTracker,
      fullyLocal,
      # Facts lib/mkHarness.nix resolves from mergedDefaults/finalRoster. The
      # launcher forwards them as BOX_* env, which promptassembly.EnvFromEnviron
      # reads in the Box instead of re-deriving them.
      trackerAxisRead,
      trackerAxisWrite,
      trackerAxisFiler,
      forgeBackend,
      filerEnabled,
      workerProvisioned,
      scoutProvisioned,
      # Space-joined stems of the image's chores/*.md (issue #3905), so
      # butlerPreflight rejects a Chore with no prompt before claiming it.
      choreCatalog,
      # JSON {roster entry name: model} and the Driver CLI package version
      # (issue #4783), stamped onto each Pass log's dispatch_start.
      roleModels,
      driverVersion,
      ...
    }@args:
    row.runArtifacts (
      args
      // {
        flakeImageAttr = flakeImageAttrFor systems.linux imageAttrName;
        # mkHarness exposes the sandbox image as this fixed Linux package.
        connectorSandboxFlakeAttr = flakeImageAttrFor systems.linux connectorSandboxImageName;
      }
    )
    // {
      RUNNER_KIND = row.name;
      BOX_ARTIFACT = row.artifact;
      # forRuntime picks the bwrap row only for runtime=bwrap, so this is the
      # literal "bwrap" there and the chosen runtime on the OCI family.
      RUNTIME = runtime;
      DRIVER = driverEntry.name;
      DRIVER_SKILLS_DIR = "/home/agent/${driverEntry.skillsDirRelative}";
      # Empty when the Driver declares no session-state dir; the launcher then
      # mounts no driver cache on either backend.
      DRIVER_SESSION_CACHE_DIR =
        if driverEntry ? sessionCacheDirRelative then
          "/home/agent/${driverEntry.sessionCacheDirRelative}"
        else
          "";
      BOX_ENV_VARS = boxEnvVars;
      # Rendered against systems.host, unlike the rows' FLAKE_IMAGE_ATTR: the
      # launcher is a per-host-system Go binary that also runs on bwrap/darwin.
      FLAKE_LAUNCHER_ATTR = ".#packages.${systems.host}.launcher-currency";
      LAUNCHER_CURRENCY_HASH = launcherCurrencyHash;
      HOST_MEDIATED_REMOTE = if hostMediatedRemote then "true" else "false";
      OUTBOX_RELAY_CAPABLE = if outboxRelayCapable then "true" else "false";
      IN_BOX_UNREACHABLE_TRACKER = if inBoxUnreachableTracker then "true" else "false";
      FULLY_LOCAL = if fullyLocal then "true" else "false";
      TRACKER_AXIS_READ = trackerAxisRead;
      TRACKER_AXIS_WRITE = trackerAxisWrite;
      TRACKER_AXIS_FILER = trackerAxisFiler;
      FORGE_BACKEND = forgeBackend;
      FILER_ENABLED = if filerEnabled then "true" else "false";
      WORKER_PROVISIONED = if workerProvisioned then "true" else "false";
      SCOUT_PROVISIONED = if scoutProvisioned then "true" else "false";
      CHORE_CATALOG = choreCatalog;
      ROLE_MODELS = roleModels;
      DRIVER_VERSION = driverVersion;
    };

  # Restores the unknown-argument error that `...` above would swallow.
  # `flakeImageAttr` and `connectorSandboxFlakeAttr` are row formals but derived
  # above, so a caller-passed one would be silently overwritten.
  runArtifacts =
    let
      withoutDerived =
        fns:
        removeAttrs fns [
          "flakeImageAttr"
          "connectorSandboxFlakeAttr"
        ];
      sharedInputs = withoutDerived (
        builtins.foldl' (
          acc: row: acc // builtins.functionArgs row.runArtifacts
        ) (builtins.functionArgs renderRunArtifacts) runnerRows
      );
    in
    args:
    let
      allowed = sharedInputs // withoutDerived (builtins.functionArgs args.row.runArtifacts);
      unknown = builtins.filter (n: !(allowed ? ${n})) (builtins.attrNames args);
    in
    if unknown != [ ] then
      throw "preambles.runArtifacts: unknown argument(s) ${builtins.concatStringsSep ", " unknown}: neither the shared trailer nor any runner row (lib/runners) takes them (flakeImageAttr and connectorSandboxFlakeAttr are derived from systems.linux plus imageAttrName or the fixed connector sandbox image name, never passed)"
    else if !(builtins.elem args.runtime args.row.runtimes) then
      throw "preambles.runArtifacts: runtime ${args.runtime} is not one of runner row ${args.row.name}'s runtimes (${builtins.concatStringsSep ", " args.row.runtimes}); the document would name a family and a runtime that contradict each other"
    else
      renderRunArtifacts args;

  # Placeholder arguments for deriving the artifact keys that render: only the
  # output keys matter, so every value is a dummy. Exposed so
  # nix/checks/schema-drift.nix can render a stub row without a parallel copy.
  dummyRunArtifactArgs = {
    driverEntry = {
      name = "dummy";
      skillsDirRelative = "dummy";
      sessionCacheDirRelative = "dummy";
    };
    agentFilesPath = "dummy";
    agentEnvPath = "dummy";
    passwdFilePath = "dummy";
    groupFilePath = "dummy";
    agentFilesDrv = "dummy";
    agentEnvDrv = "dummy";
    passwdFileDrv = "dummy";
    groupFileDrv = "dummy";
    agentClosurePath = "dummy";
    prefetch = "dummy";
    imagePath = "dummy";
    imageHash = "dummy";
    imageAttrName = "dummy";
    launcherCurrencyHash = "dummy";
    imageName = "dummy";
    runtime = "dummy";
    imageDrv = "dummy";
    connectorSandboxImagePath = "dummy";
    connectorSandboxImageTag = "dummy";
    connectorSandboxImageDrv = "dummy";
    nixBuilderImage = "dummy";
    builderFallback = true;
    systems = {
      host = "dummy";
      linux = "dummy";
    };
    boxEnvVars = "dummy";
    hostMediatedRemote = false;
    outboxRelayCapable = false;
    inBoxUnreachableTracker = false;
    fullyLocal = false;
    trackerAxisRead = "dummy";
    trackerAxisWrite = "dummy";
    trackerAxisFiler = "dummy";
    forgeBackend = "dummy";
    filerEnabled = false;
    workerProvisioned = false;
    scoutProvisioned = false;
    choreCatalog = "dummy";
    roleModels = "dummy";
    driverVersion = "dummy";
    nixConfigPath = "dummy";
    nixConfigDrv = "dummy";
    nixStoreWritable = false;
    syscallFilterPath = "dummy";
    syscallFilterDrv = "dummy";
    connectorHostPath = "dummy";
    connectorHostDrv = "dummy";
  };

  # The run-document keys one row renders by itself (without the shared
  # trailer), for checks that compare a row against the whole document.
  rowArtifactKeys = row: builtins.attrNames (rowArtifactsStub row);

  # One row's artifacts rendered against dummyRunArtifactArgs. A stub value of
  # "true"/"false" marks a boolean artifact, which lib/renderers.nix's
  # renderLauncherArtifactsGo types as a Flag.
  rowArtifactsStub =
    row:
    row.runArtifacts (
      dummyRunArtifactArgs
      // {
        flakeImageAttr = "dummy";
        connectorSandboxFlakeAttr = "dummy";
      }
    );

  # The shared trailer's artifacts alone (a row rendering nothing of its own),
  # same placeholder convention as rowArtifactsStub.
  sharedArtifactsStub = renderRunArtifacts (
    dummyRunArtifactArgs
    // {
      row = {
        name = "dummy";
        artifact = "dummy";
        runArtifacts = _: { };
      };
    }
  );

  # The input renderLauncherArtifactsGo takes, so nix/regen.nix and the
  # "regen is clean" check derive the same Go from the same rows.
  launcherArtifactsInput = {
    shared = sharedArtifactsStub;
    families = map (row: {
      inherit (row) name goName;
      artifacts = rowArtifactsStub row;
    }) runnerRows;
  };

  # The Launcher input document (ADR 0020): `settings` holds resolved knob
  # values keyed by env var name, `artifacts` the nix-computed plumbing. The
  # generated wrapper passes its store path via a single `--input` flag.
  renderInputDocumentJSON =
    {
      settings,
      artifacts,
      drivers ? [ ],
      backends ? [ ],
    }:
    builtins.toJSON (
      {
        inherit settings artifacts;
      }
      # Absent when no Connector declares an outside Driver or backend, so an
      # existing document stays byte-identical.
      // (if drivers == [ ] then { } else { inherit drivers; })
      // (if backends == [ ] then { } else { inherit backends; })
    );
}
