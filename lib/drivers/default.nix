# The Driver registry (ADR 0009): one entry per in-box agent CLI. Rendering
# lives here (issue #624) so per-Driver files like ./claude.nix stay pure data.
# Go reads these rows through the generated Descriptors (descriptor_gen.go),
# kept in step by the "regen is clean" check. No Driver has a native Strategy:
# each is a Connector, loaded from its row's `module`.
{ lib }:
let
  # Optional attributes, shape-checked by the validators below unless noted:
  # - sessionCacheDirRelative is absent for a Driver with no resumable session
  #   state (see runArtifacts in lib/preambles.nix).
  # - envFiles: the Box writes each named env value to a home-relative file
  #   (mode 0600) before the Driver runs, for a CLI with no env-native
  #   credential store.
  # - envMerges: the Box parses each `env` value as a JSON object and sets it
  #   under `key` in the JSON-object value of envCommon.`into`, for a CLI whose
  #   only operator config channel is a baked env var.
  # - authContent: the env var holds a Provider-keyed auth store whose OAuth
  #   entries preflight limits to oauthProviders; apiKeyProviders maps an OAuth
  #   Provider id to the differently named Provider its API key is under.
  # - configFiles (home-relative path -> content, baked by lib/image.nix),
  #   `subagents` (default true; false provisions no subagent),
  #   effortOnModelLevels (the valid levels of a Driver whose effort rides on
  #   the model, lib/effort-on-model.nix) and packageLinks (home-relative path
  #   -> path inside the Driver's package; lib/image.nix symlinks each into the
  #   home layout, failing the build on a missing path) are unvalidated.
  # - module (ADR 0073) is the compiled Connector wasm that implements the
  #   Driver, carried by the Connector's row (a function of pkgs).
  requiredAttrs = [
    "name"
    "package"
    "bin"
    "flagsCommon"
    "skillsDirRelative"
    "agentsJsonTemplate"
    "agentFilesTemplate"
    "argvShape"
    "credentials"
  ];

  # Together with requiredAttrs this is the closed set of Driver row
  # attributes: assertShape refuses any other, so a misspelt optional attribute
  # cannot silently read as absent (e.g. lib/mkHarness.nix's
  # `providerNamespacedModels or false`). Add a new attribute here.
  optionalAttrs = [
    "agentFilesDirRelative"
    "authContent"
    "bashTimeoutEnv"
    "configFiles"
    "effortOnModelLevels"
    "envCommon"
    "envFiles"
    "envMerges"
    "module"
    "packageLinks"
    "providerNamespacedModels"
    "sessionCacheDirRelative"
    "subagents"
  ];
  knownAttrs = requiredAttrs ++ optionalAttrs;

  # A credential rule is plain data (ADR 0066 decision 7) so it can travel in
  # the launcher input document (ADR 0020). Unknown keys are refused so a
  # misspelt optional key cannot silently vanish.
  credentialRuleKeys = [
    "env"
    "labels"
    "modelPrefix"
    "remedy"
    "setupCommand"
    "setupHint"
  ];
  isNonEmptyStringList =
    v: builtins.isList v && v != [ ] && lib.all (s: builtins.isString s && s != "") v;
  # Quickstart shows a label only on the fallback prompt for a variable after
  # Env[0], reached once the setup command is declined; a label anywhere else
  # would never be shown, so it is refused rather than silently ignored.
  labelsOk =
    rule:
    let
      inherit (rule) labels;
      fallbackEnv = if builtins.isList (rule.env or null) then lib.drop 1 rule.env else [ ];
    in
    rule ? setupCommand
    && builtins.isAttrs labels
    && labels != { }
    && lib.all (k: lib.elem k fallbackEnv && builtins.isString labels.${k} && labels.${k} != "") (
      builtins.attrNames labels
    );
  credentialRuleErrors =
    rule:
    if !builtins.isAttrs rule then
      [ "must be an attribute set" ]
    else
      let
        unknownKeys = lib.filter (k: !(lib.elem k credentialRuleKeys)) (builtins.attrNames rule);
      in
      lib.optional (
        !(rule ? env && isNonEmptyStringList rule.env)
      ) "env must be a non-empty list of non-empty strings"
      ++ lib.optional (
        !(rule ? remedy && builtins.isString rule.remedy && rule.remedy != "")
      ) "remedy must be a non-empty string"
      ++ lib.optional (
        rule ? modelPrefix && !(builtins.isString rule.modelPrefix && rule.modelPrefix != "")
      ) "modelPrefix must be a non-empty string when present (omit it for a rule that always applies)"
      ++ lib.optional (
        rule ? setupCommand && !isNonEmptyStringList rule.setupCommand
      ) "setupCommand must be a non-empty list of non-empty strings when present"
      ++ lib.optional (
        rule ? setupHint
        && !(builtins.isString rule.setupHint && rule.setupHint != "" && rule ? setupCommand)
      ) "setupHint must be a non-empty string, and is only valid alongside setupCommand"
      ++
        lib.optional (rule ? labels && !labelsOk rule)
          "labels must be a non-empty attribute set of non-empty strings keyed by names in env after the first, and is only valid alongside setupCommand"
      ++ lib.optional (unknownKeys != [ ]) "unknown key(s): ${lib.concatStringsSep ", " unknownKeys}";

  # Refuses "", "." and ".." segments, which also covers a leading, trailing
  # or doubled "/". Callers guard with isString.
  hasBadPathSegment =
    path:
    lib.any (
      seg:
      lib.elem seg [
        ""
        "."
        ".."
      ]
    ) (lib.splitString "/" path);

  envFileKeys = [
    "env"
    "pathRelative"
  ];

  # The Box receives the entries as one space-separated "ENV=path" word list
  # (DRIVER_ENV_FILES), so an env that is not a shell-style name, or a path
  # with whitespace, would not round-trip.
  envFileErrors =
    entry:
    if !builtins.isAttrs entry then
      [ "must be an attribute set, got a ${builtins.typeOf entry}" ]
    else
      let
        unknownKeys = lib.filter (k: !(lib.elem k envFileKeys)) (builtins.attrNames entry);
        envOk =
          entry ? env
          && builtins.isString entry.env
          && builtins.match "[A-Za-z_][A-Za-z0-9_]*" entry.env != null;
        pathOk =
          entry ? pathRelative
          && builtins.isString entry.pathRelative
          && builtins.match "[^[:space:]]+" entry.pathRelative != null
          && !(hasBadPathSegment entry.pathRelative);
      in
      lib.optional (!envOk) "env must be a shell-style variable name"
      ++
        lib.optional (!pathOk)
          "pathRelative must be a non-empty relative path with no whitespace and no empty, \".\" or \"..\" segment (so no leading, trailing or doubled \"/\")"
      ++ lib.optional (unknownKeys != [ ]) "unknown key(s): ${lib.concatStringsSep ", " unknownKeys}";

  envMergeKeys = [
    "env"
    "into"
    "key"
  ];

  # `into` must be an envCommon key so the Box has a baked JSON object to
  # merge into; both names are rendered into shell, so they must be idents.
  envMergeErrors =
    entry: envCommon:
    if !builtins.isAttrs entry then
      [ "must be an attribute set, got a ${builtins.typeOf entry}" ]
    else
      let
        unknownKeys = lib.filter (k: !(lib.elem k envMergeKeys)) (builtins.attrNames entry);
        isIdent = v: builtins.isString v && builtins.match "[A-Za-z_][A-Za-z0-9_]*" v != null;
      in
      lib.optional (!(entry ? env && isIdent entry.env)) "env must be a shell-style variable name"
      ++ lib.optional (!(entry ? into && isIdent entry.into)) "into must be a shell-style variable name"
      ++ lib.optional (
        entry ? into && isIdent entry.into && !(envCommon ? ${entry.into})
      ) "into '${entry.into}' must be a key of the row's envCommon"
      ++ lib.optional (
        !(entry ? key && builtins.isString entry.key && entry.key != "")
      ) "key must be a non-empty string"
      ++ lib.optional (unknownKeys != [ ]) "unknown key(s): ${lib.concatStringsSep ", " unknownKeys}";

  authContentKeys = [
    "env"
    "oauthProviders"
    "apiKeyProviders"
  ];

  authContentErrors =
    entry:
    if !builtins.isAttrs entry then
      [ "must be an attribute set, got a ${builtins.typeOf entry}" ]
    else
      let
        unknownKeys = lib.filter (k: !(lib.elem k authContentKeys)) (builtins.attrNames entry);
      in
      lib.optional (
        !(entry ? env && builtins.isString entry.env && entry.env != "")
      ) "env must be a non-empty string"
      ++ lib.optional (
        !(entry ? oauthProviders && isNonEmptyStringList entry.oauthProviders)
      ) "oauthProviders must be a non-empty list of non-empty strings"
      ++ lib.optional (
        entry ? apiKeyProviders
        && !(
          builtins.isAttrs entry.apiKeyProviders
          && lib.all (
            k: k != "" && builtins.isString entry.apiKeyProviders.${k} && entry.apiKeyProviders.${k} != ""
          ) (builtins.attrNames entry.apiKeyProviders)
        )
      ) "apiKeyProviders must be an attribute set of non-empty strings to non-empty strings"
      ++ lib.optional (unknownKeys != [ ]) "unknown key(s): ${lib.concatStringsSep ", " unknownKeys}";

  # Names both the Driver and every missing attribute, so an incomplete entry
  # dies at build time rather than in a live Box.
  assertShape =
    driverName: entry:
    let
      missing = lib.filter (attr: !(entry ? ${attr})) requiredAttrs;
      unknown = lib.filter (attr: !(lib.elem attr knownAttrs)) (builtins.attrNames entry);
      # isString first, so a non-string value cannot throw out of splitString.
      # A "." segment is refused as a redundant spelling, though
      # homelayout.PopulateHome would clean it.
      sessionCacheDirRelativeBad =
        entry ? sessionCacheDirRelative
        && !(
          builtins.isString entry.sessionCacheDirRelative
          && !(hasBadPathSegment entry.sessionCacheDirRelative)
        );
      credentialsErrors =
        if !builtins.isList entry.credentials then
          [ "Driver '${driverName}' credentials must be a list of rules" ]
        else
          lib.concatLists (
            lib.imap0 (
              i: rule:
              map (e: "Driver '${driverName}' has an invalid credentials[${toString i}]: ${e}") (
                credentialRuleErrors rule
              )
            ) entry.credentials
          );
      envFilesErrors =
        if !(entry ? envFiles) then
          [ ]
        else if !builtins.isList entry.envFiles then
          [ "Driver '${driverName}' envFiles must be a list of { env, pathRelative } entries" ]
        else
          lib.concatLists (
            lib.imap0 (
              i: f:
              map (e: "Driver '${driverName}' has an invalid envFiles[${toString i}]: ${e}") (envFileErrors f)
            ) entry.envFiles
          );
      envMergesErrors =
        if !(entry ? envMerges) then
          [ ]
        else if !builtins.isList entry.envMerges then
          [ "Driver '${driverName}' envMerges must be a list of { env, into, key } entries" ]
        else
          let
            envCommon = if builtins.isAttrs (entry.envCommon or null) then entry.envCommon else { };
          in
          lib.concatLists (
            lib.imap0 (
              i: m:
              map (e: "Driver '${driverName}' has an invalid envMerges[${toString i}]: ${e}") (
                envMergeErrors m envCommon
              )
            ) entry.envMerges
          );
      # Tolerates malformed envFiles/credentials (those have their own errors)
      # so the drift check never throws a type error.
      declaredEnvs =
        let
          attrsOf = v: if builtins.isList v then lib.filter builtins.isAttrs v else [ ];
          envFileEnvs = map (f: f.env or null) (attrsOf (entry.envFiles or [ ]));
          credentialEnvs = lib.concatMap (r: if builtins.isList (r.env or null) then r.env else [ ]) (
            attrsOf (entry.credentials or [ ])
          );
        in
        envFileEnvs ++ credentialEnvs;
      authContentErrs =
        if !(entry ? authContent) then
          [ ]
        else
          let
            shapeErrors = authContentErrors entry.authContent;
          in
          map (e: "Driver '${driverName}' has an invalid authContent: ${e}") shapeErrors
          ++
            lib.optional (shapeErrors == [ ] && !(lib.elem entry.authContent.env declaredEnvs))
              "Driver '${driverName}' authContent.env '${entry.authContent.env}' is not the env of any envFiles entry or credentials rule";
      errors =
        lib.optional (
          missing != [ ]
        ) "Driver '${driverName}' is missing required attribute(s): ${lib.concatStringsSep ", " missing}"
        ++
          lib.optional (unknown != [ ])
            "Driver '${driverName}' has unknown attribute(s): ${lib.concatStringsSep ", " unknown} (lib/drivers/${driverName}.nix; the closed set is requiredAttrs ++ optionalAttrs in lib/drivers/default.nix)"
        ++ lib.optional sessionCacheDirRelativeBad "Driver '${driverName}' has an invalid sessionCacheDirRelative (must be a non-empty relative path with no empty, \".\" or \"..\" segment -- i.e. no leading/trailing or doubled slash), got: ${
          if builtins.isString entry.sessionCacheDirRelative then
            lib.generators.toPretty { } entry.sessionCacheDirRelative
          else
            "a ${builtins.typeOf entry.sessionCacheDirRelative}"
        }"
        ++
          lib.optional (entry ? module && !builtins.isFunction entry.module)
            "Driver '${driverName}' module must be a function of pkgs returning the Connector wasm file path, got a ${builtins.typeOf entry.module}"
        ++ envFilesErrors
        ++ envMergesErrors
        ++ authContentErrs
        ++ lib.optionals (!(lib.elem "credentials" missing)) credentialsErrors;
    in
    if errors != [ ] then throw (lib.concatStringsSep "; " errors) else entry;

  # Each slot must appear in a Driver's argvShape.order exactly once (ADR 0009,
  # issue #2534); the Go/bash side walks that order to assemble the CLI call.
  argvOrderSlots = [
    "prompt"
    "model"
    "agents"
    "session"
    "driverFlags"
    "effort"
  ];

  # Reports every argvShape problem, not just the first, so one build gives a
  # complete diagnosis.
  assertArgvShape =
    driverName: entry:
    let
      shape = entry.argvShape;
      promptStyle = shape.promptStyle or null;
      promptStyleValid = promptStyle == "flag" || promptStyle == "positional";
      promptFlagOk =
        promptStyle != "flag"
        || (shape ? promptFlag && builtins.isString shape.promptFlag && shape.promptFlag != "");
      modelFlagOk = shape ? modelFlag && builtins.isString shape.modelFlag && shape.modelFlag != "";
      modelOmitEmptyOk = shape ? modelOmitEmpty && builtins.isBool shape.modelOmitEmpty;
      # A nullable slot (issue #2534): absent means the Driver has no --agents
      # equivalent (opencode), so only a present-but-empty value is a violation.
      agentsFlagOk =
        !(shape ? agentsFlag) || (builtins.isString shape.agentsFlag && shape.agentsFlag != "");
      effortFlagOk = shape ? effortFlag && builtins.isString shape.effortFlag && shape.effortFlag != "";
      # The flag names this Driver's `session` answer may carry; core accepts
      # no other (issue #7507). An empty list is valid: a Driver with none.
      sessionFlags = shape.sessionFlags or null;
      sessionFlagsIsList = builtins.isList sessionFlags;
      sessionFlagsOk =
        sessionFlagsIsList
        && lib.all (f: builtins.isString f && f != "") sessionFlags
        && lib.unique sessionFlags == sessionFlags;
      order = shape.order or null;
      orderIsList = builtins.isList order;
      # A Driver with no agentsFlag has no "agents" slot in its order either.
      expectedSlots =
        if shape ? agentsFlag then argvOrderSlots else lib.filter (s: s != "agents") argvOrderSlots;
      missingSlots =
        if orderIsList then lib.filter (s: !(builtins.elem s order)) expectedSlots else expectedSlots;
      extraSlots =
        if orderIsList then lib.unique (lib.filter (s: !(builtins.elem s expectedSlots)) order) else [ ];
      duplicateSlots =
        if orderIsList then lib.filter (s: (lib.count (x: x == s) order) > 1) (lib.unique order) else [ ];
      orderOk = orderIsList && missingSlots == [ ] && extraSlots == [ ] && duplicateSlots == [ ];

      errors =
        lib.optional (
          !promptStyleValid
        ) ''argvShape.promptStyle must be "flag" or "positional", got: ${builtins.toJSON promptStyle}''
        ++ lib.optional (
          !promptFlagOk
        ) "argvShape.promptFlag must be a non-empty string when promptStyle is \"flag\""
        ++ lib.optional (!modelFlagOk) "argvShape.modelFlag must be a non-empty string"
        ++ lib.optional (!modelOmitEmptyOk) "argvShape.modelOmitEmpty must be a bool"
        ++
          lib.optional (!agentsFlagOk)
            "argvShape.agentsFlag must be a non-empty string when present (omit it entirely for a Driver with no --agents equivalent)"
        ++ lib.optional (!effortFlagOk) "argvShape.effortFlag must be a non-empty string"
        ++ lib.optional (!sessionFlagsOk) (
          if !sessionFlagsIsList then
            "argvShape.sessionFlags must be a list, got: ${builtins.toJSON sessionFlags}"
          else
            "argvShape.sessionFlags must be a list of distinct non-empty strings, got: ${builtins.toJSON sessionFlags}"
        )
        ++ lib.optional (!orderOk) (
          if !orderIsList then
            "argvShape.order must be a list, got: ${builtins.toJSON order}"
          else
            "argvShape.order must contain each of ${lib.concatStringsSep ", " expectedSlots} exactly once"
            + lib.optionalString (missingSlots != [ ]) "; missing: ${lib.concatStringsSep ", " missingSlots}"
            + lib.optionalString (extraSlots != [ ]) "; extra/unknown: ${lib.concatStringsSep ", " extraSlots}"
            + lib.optionalString (
              duplicateSlots != [ ]
            ) "; duplicated: ${lib.concatStringsSep ", " duplicateSlots}"
        );
    in
    if errors == [ ] then
      entry
    else
      throw "Driver '${driverName}' has an invalid argvShape: ${lib.concatStringsSep "; " errors}";

  # A row validated as the core entries are: shape, then argv shape.
  assertRow = driverName: entry: assertArgvShape driverName (assertShape driverName entry);

  # sessionFlags lives under argvShape; the descriptor field table reads it flat.
  descriptorRow = row: row // { inherit (row.argvShape) sessionFlags; };
  descriptorRows = lib.mapAttrs (_: descriptorRow) entries;

  # The row facts the Go Descriptor carries, under the keys its JSON tags read
  # (cmd/launcher/internal/driver/descriptor_gen.go): the fields
  # renderDriverDescriptorsGo renders. Absent optional facts stay absent.
  descriptorFacts =
    row:
    let
      flat = descriptorRow row;
    in
    {
      inherit (flat) name credentials sessionFlags;
    }
    // lib.getAttrs (lib.filter (k: flat ? ${k}) [
      "providerNamespacedModels"
      "effortOnModelLevels"
      "authContent"
      "envMerges"
    ]) flat;

  entries = {
    claude = assertRow "claude" (import ./claude.nix { inherit lib; });
    opencode = assertRow "opencode" (import ./opencode.nix { inherit lib; });
    pi = assertRow "pi" (import ./pi.nix { inherit lib; });
  };

  # Core Drivers whose host half is a Connector (ADR 0073, issue #6799): they
  # keep their in-box half here but have no native Go Strategy, so every
  # Consumer's host and Box load the Connector. Keep this a literal list of
  # quoted names: ci-changes.sh parses it, and anything else fails closed to
  # the full CI matrix.
  connectorHosted = [
    "claude"
    "pi"
    "opencode"
  ];

  # Names rendered into the preamble are interpolated into shell, so each must
  # be a plain identifier; `what` labels the offending field in the error.
  assertShellIdent =
    what: name:
    if builtins.match "[A-Za-z_][A-Za-z0-9_]*" name == null then
      throw "Driver ${what} '${name}' is not a valid shell identifier"
    else
      name;

  # Every env var any Driver credential rule names, plus every envFiles and
  # envMerges env (ADR 0066 decision 7): the Box's Bash scrub list (via
  # bashScrubEnv) and the bwrap runner's off-argv set both derive from it. An
  # envFiles or envMerges value is host-supplied content written into the Box
  # and may carry a literal secret even when no credential rule names it (pi's
  # PI_MODELS_CONTENT, issue #6048; opencode's OPENCODE_PROVIDERS_CONTENT).
  # Sorted and deduplicated so a render is stable across row order.
  credentialEnv = lib.sort (a: b: a < b) (
    lib.unique (
      lib.concatMap (
        driverEntry:
        lib.concatMap (rule: map (assertShellIdent "credentials env name") rule.env) driverEntry.credentials
        ++ map (f: assertShellIdent "envFiles env name" f.env) (driverEntry.envFiles or [ ])
        ++ map (m: assertShellIdent "envMerges env name" m.env) (driverEntry.envMerges or [ ])
      ) (builtins.attrValues entries)
    )
  );

  # The Box's Bash scrub list: credentialEnv plus every envMerges `into` var,
  # which carries the merged knob's content (a literal apiKey) once the Box
  # merges it. Kept out of credentialEnv, which also feeds the launcher's
  # host-side forwarding set, where `into` is a plain config var.
  bashScrubEnv = lib.sort (a: b: a < b) (
    lib.unique (
      credentialEnv
      ++ lib.concatMap (
        driverEntry: map (m: assertShellIdent "envMerges into name" m.into) (driverEntry.envMerges or [ ])
      ) (builtins.attrValues entries)
    )
  );

  # envCommon (issue #2011) renders as `export`, unlike the plain DRIVER_*
  # assignments, because the value must reach the agent CLI through
  # driver-exec's env inheritance.
  renderEnvCommon =
    driverEntry:
    lib.concatStrings (
      lib.mapAttrsToList (
        name: value: "export ${assertShellIdent "envCommon key" name}=" + lib.escapeShellArg value + "\n"
      ) (driverEntry.envCommon or { })
    );

  # bashTimeoutEnv (issue #4409) is plain data, not an export: the timeout is
  # known only at run time, so cmd/launcher/box exports it under each name.
  # Absent renders no line, so a Driver without it ignores the knob with no
  # branch on its name.
  renderBashTimeoutEnv =
    driverEntry:
    lib.optionalString (driverEntry ? bashTimeoutEnv) (
      "DRIVER_BASH_TIMEOUT_ENV="
      + lib.escapeShellArg (
        lib.concatStringsSep " " (map (assertShellIdent "bashTimeoutEnv name") driverEntry.bashTimeoutEnv)
      )
      + "\n"
    );

  # ADR 0009, issue #2534. A false or absent optional value renders no line,
  # never an empty-string assignment.
  renderArgvShape =
    driverEntry:
    let
      shape = driverEntry.argvShape;
    in
    "DRIVER_ARGV_PROMPT_STYLE="
    + lib.escapeShellArg shape.promptStyle
    + "\n"
    + lib.optionalString (shape ? promptFlag) (
      "DRIVER_ARGV_PROMPT_FLAG=" + lib.escapeShellArg shape.promptFlag + "\n"
    )
    + "DRIVER_ARGV_MODEL_FLAG="
    + lib.escapeShellArg shape.modelFlag
    + "\n"
    + lib.optionalString shape.modelOmitEmpty "DRIVER_ARGV_MODEL_OMIT_EMPTY=1\n"
    + lib.optionalString (shape ? agentsFlag) (
      "DRIVER_ARGV_AGENTS_FLAG=" + lib.escapeShellArg shape.agentsFlag + "\n"
    )
    + "DRIVER_ARGV_EFFORT_FLAG="
    + lib.escapeShellArg shape.effortFlag
    + "\n"
    + "DRIVER_ARGV_ORDER="
    + lib.escapeShellArg (lib.concatStringsSep " " shape.order)
    + "\n";

  # The ENV=path word list DRIVER_ENV_FILES carries, which the Box's
  # homelayout.ParseEnvFiles reads back; the piseam seam check reuses it.
  renderEnvFiles = lib.concatMapStringsSep " " (f: "${f.env}=${f.pathRelative}");

  # /home/agent is the image's fixed HOME (lib/image.nix's passwdFile), so these
  # paths bake in as absolute rather than depending on $HOME at run time.
  renderPreamble =
    driverEntry:
    "DRIVER_NAME="
    + lib.escapeShellArg driverEntry.name
    + "\n"
    + "DRIVER_BIN="
    + lib.escapeShellArg driverEntry.bin
    + "\n"
    + "DRIVER_FLAGS_COMMON="
    + lib.escapeShellArg driverEntry.flagsCommon
    + "\n"
    + "DRIVER_SKILLS_DIR="
    + lib.escapeShellArg "/home/agent/${driverEntry.skillsDirRelative}"
    + "\n"
    # Unset rather than empty when undeclared, so promptassembly's
    # file-rewrite loop (issue #2153) is a true no-op for a Driver whose
    # subagents use no on-disk agent files.
    + lib.optionalString (driverEntry ? agentFilesDirRelative) (
      "DRIVER_AGENT_FILES_DIR="
      + lib.escapeShellArg "/home/agent/${driverEntry.agentFilesDirRelative}"
      + "\n"
    )
    # Unset, not empty, for a Driver with no resumable session state (issue
    # #2843).
    # runArtifacts in lib/preambles.nix carries a same-named var to the host.
    + lib.optionalString (driverEntry ? sessionCacheDirRelative) (
      "DRIVER_SESSION_CACHE_DIR="
      + lib.escapeShellArg "/home/agent/${driverEntry.sessionCacheDirRelative}"
      + "\n"
    )
    # Home-relative on purpose: the Box joins its own HOME.
    + lib.optionalString (driverEntry ? envFiles) (
      "DRIVER_ENV_FILES=" + lib.escapeShellArg (renderEnvFiles driverEntry.envFiles) + "\n"
    )
    + renderEnvCommon driverEntry
    + renderBashTimeoutEnv driverEntry
    + renderArgvShape driverEntry;

  # The optional `env` names a row's `envFiles` and `envMerges` carry.
  envFileNames = row: map (f: f.env) (row.envFiles or [ ]);
  envMergeNames = row: map (m: m.env) (row.envMerges or [ ]);

  # A Harness's Driver rows resolved: `driverRows` (ADR 0073) checked as the
  # core entries are, merged over the core `entries`, and the selected
  # `driver`'s entry. The Go fallback reads the generated Descriptors and the
  # generated credential lists cover core rows only, so a row that would make
  # either disagree with the Nix side fails here instead of in a live Box.
  # A `lib.credentialNames` caller shares it, so its throws carry the
  # `mkHarness:` prefix there too.
  resolveDriverRows =
    driverRows: driver:
    let
      checkConnectorRow =
        name: row:
        let
          shaped = assertRow name row;
          core = entries.${name} or null;
          # From `shaped`, so a row missing `credentials` fails with assertRow's
          # shape message rather than a raw missing-attribute error.
          credentialEnvNames =
            lib.concatMap (rule: rule.env) shaped.credentials ++ envFileNames shaped ++ envMergeNames shaped;
          foreign = lib.filter (e: !(lib.elem e credentialEnv)) credentialEnvNames;
        in
        if row.name != name then
          throw "mkHarness: driverRows.${name} has name '${row.name}'; the two must match"
        else if row ? firstParty then
          throw "mkHarness: driverRows.${name} sets `firstParty`; mkHarness derives the mark itself from the batteries flake's own Connector wasm, so no row may set it"
        else if core != null then
          if descriptorFacts row == descriptorFacts core then
            shaped
          else
            throw "mkHarness: driverRows.${name} names a core Driver but its descriptor facts differ from lib/drivers/${name}.nix; the Go registry would disagree with Nix"
        else if !(row ? module) then
          throw "mkHarness: driverRows.${name} is outside the core registry and must carry a `module` (its Connector wasm)"
        else if foreign != [ ] then
          throw "mkHarness: driverRows.${name} names credential env(s) outside the core registry's generated set: ${lib.concatStringsSep ", " foreign}; the Box scrub list and runner off-argv set are generated from core rows only"
        else
          shaped;
      checkedRows = lib.mapAttrs checkConnectorRow driverRows;
      # Forced whole, so every row is checked whichever Driver the Harness selects.
      connectorEntries = builtins.deepSeq checkedRows checkedRows;
      driverEntries = entries // connectorEntries;
    in
    {
      inherit connectorEntries;
      entry =
        driverEntries.${driver}
          or (throw "mkHarness: unknown driver '${driver}'; known drivers: ${lib.concatStringsSep ", " (lib.attrNames driverEntries)}");
    };
in
{
  # The Driver the single-Driver shorthand implies when `driver` is unset.
  shorthandDriver = "claude";
  inherit
    entries
    connectorHosted
    assertShape
    assertArgvShape
    assertRow
    descriptorFacts
    descriptorRows
    requiredAttrs
    knownAttrs
    renderPreamble
    renderEnvFiles
    credentialEnv
    bashScrubEnv
    envFileNames
    envMergeNames
    resolveDriverRows
    ;
}
