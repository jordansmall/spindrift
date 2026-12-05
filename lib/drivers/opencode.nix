# The opencode Driver: pure data only (ADR 0009, issue #624). ./default.nix
# validates this entry's shape and renders it into what lib/mkHarness.nix bakes
# into the image; the bats harness sources the same rendered preamble (#433).
{ lib }:
let
  # Claude Code roster tool names to opencode permission keys, the one home of
  # the mapping (issue #5347). Edit, Write and MultiEdit all land on opencode's
  # single `edit` key, so granting any of them grants all three.
  rosterToolPermissions = {
    Read = "read";
    Edit = "edit";
    Write = "edit";
    MultiEdit = "edit";
    Bash = "bash";
    Glob = "glob";
    Grep = "grep";
    WebFetch = "webfetch";
    WebSearch = "websearch";
    Agent = "task";
    Task = "task";
    TodoWrite = "todowrite";
    Skill = "skill";
  };

  permissionKeys = lib.unique (lib.attrValues rosterToolPermissions);

  # opencode's SQLite session store lives here instead of beside auth.json: the
  # launcher mounts a writable per-issue host directory over this path, which
  # would shadow auth.json were it ~/.local/share/opencode itself. Nothing in
  # spindrift reads the store since the native resume lookup went (issue #6877).
  sessionCacheDirRelative = ".local/share/opencode/spindrift-session";

  # An entry's `tools` list denies every mapped key it does not grant. A
  # granted key is omitted, never set to "allow": agent permission applies
  # after the global rules (last-match-wins), so an "allow" would override the
  # baked credential deny floor (issue #7744); an omitted key inherits the
  # floor, then opencode's default allow. An unmapped tool throws rather than
  # silently changing what the subagent may do. Keys the table never produces
  # (lsp, MCP/custom tools, ...) keep opencode's defaults. An explicit
  # `tools = [ ]` denies every mapped key, unlike an omitted one.
  #
  # `spawns` makes `task` a map (issue #5368). opencode rules are
  # last-match-wins, so `*` must come first: builtins.toJSON sorts it before
  # letters. The `*` deny also hides opencode's built-in subagents, so a target
  # absent from the roster throws. An empty `spawns` means spawn nothing.
  permissionLineFor =
    rosterNames: e:
    let
      tools = e.tools or [ ];
      unmapped = lib.filter (t: !(rosterToolPermissions ? ${t})) tools;
      allowed = map (t: rosterToolPermissions.${t}) tools;
      taskAllowed = !(e ? tools) || lib.elem "task" allowed;
      spawns = e.spawns or [ ];
      missing = lib.optionals taskAllowed (lib.filter (n: !(lib.elem n rosterNames)) spawns);
      scopedTask = {
        "*" = "deny";
      }
      // lib.genAttrs spawns (_: "allow");
      denied = k: e ? tools && !(lib.elem k allowed);
      # A granted key is omitted (see above) except task: opencode denies a
      # spawned subagent's own task tool unless its agent has an explicit task
      # rule, and task is no credential path, so "allow" cannot override the floor.
      grantsTask = e ? tools && lib.elem "task" allowed;
      keys = lib.filter (k: denied k || (k == "task" && (e ? spawns || grantsTask))) permissionKeys;
      valueFor =
        k:
        if denied k then
          "deny"
        else if e ? spawns then
          scopedTask
        else
          "allow";
    in
    if unmapped != [ ] then
      throw "opencode Driver: roster agent '${e.name}' lists tools with no opencode permission mapping: ${lib.concatStringsSep ", " unmapped}"
    else if missing != [ ] then
      throw "opencode Driver: roster agent '${e.name}' spawns ${lib.concatStringsSep ", " missing}, absent from the roster; add the entry or drop it from spawns"
    else if keys == [ ] then
      ""
    else
      "permission: ${builtins.toJSON (lib.genAttrs keys valueFor)}\n";

  paths = import ../credential-paths.nix;
  # No lib.unique: it is quadratic over thousands of patterns, and
  # listToAttrs already keeps the first of any duplicate key, all valued
  # "deny".
  deny = patterns: lib.genAttrs patterns (_: "deny");
  # Read and edit match the path relative to the worktree, so a credential
  # under $HOME arrives as ../../home/agent/...
  fileDeny = deny (
    lib.concatMap (p: [
      p
      "*/${p}"
    ]) paths
  );
in
{
  name = "opencode";

  package = pkgs: pkgs.opencode;

  bin = "opencode";

  # An API-key Provider rides its secret env-schema row as plain Box env, which
  # opencode reads natively. Only github-copilot/ has a rule: it is OAuth-only
  # (ADR 0009 amendment, #260). Every other Provider has no credential gate
  # (see #7055), so a missing key is not caught at launch.
  credentials = [
    {
      env = [ "OPENCODE_AUTH_CONTENT" ];
      modelPrefix = "github-copilot/";
      remedy = "set OPENCODE_AUTH_CONTENT for the github-copilot Provider (run 'opencode auth login -p github-copilot' on a host, then export the auth slice) under the opencode Driver";
    }
  ];

  # opencode model ids are `<provider>/<model>`; lib/mkHarness.nix drops a
  # worker whose model lacks the "/" rather than bake an id opencode would
  # reject (issue #5331), and fails eval on any other bare roster or default
  # model (issue #5355). Optional: claude's ids are bare.
  providerNamespacedModels = true;

  # Only the flags shared by every invocation. driver-exec assembles the rest
  # of opencode's argv (positional prompt, -m, no --agents) around them.
  flagsCommon = "run --format json --auto";

  # opencode reads .claude/skills/ directly (ADR 0009); no opencode-specific
  # skills directory exists or is wired.
  skillsDirRelative = ".claude/skills";

  # promptassembly's file-rewrite loop (issue #2153) rewrites each baked agent
  # file through this path, so it must match the path agentFilesTemplate bakes
  # into, or the loop silently no-ops.
  agentFilesDirRelative = ".config/opencode/agents";

  # Issue #5349, ADR 0009: the launcher mounts a per-issue host directory over
  # this so a corrective resume continues the initial run's pinned session.
  inherit sessionCacheDirRelative;

  # OPENCODE_DB (an absolute path, used verbatim) relocates the store into the
  # mounted directory above; derived from it so the two cannot drift.
  #
  # OPENCODE_CONFIG_CONTENT (issue #5374) pins formatters and LSP servers off.
  # opencode spawns both with its full env, credentials included, and a Target
  # repo's own opencode.json can enable them; this source merges after project
  # config, so the Target repo cannot turn them back on.
  #
  # It also carries the read and edit credential-deny floors (issue #7744).
  # opencode merges permission objects with each key keeping its first
  # insertion position and matches last-wins, so in the baked global file the
  # deny keys sit before a project's `"*": "allow"`, which then wins. Merged
  # here, after project config, the deny keys land after that `"*"` and hold,
  # unless the project itself declares a floor key before its `"*"`: that key
  # keeps its early position, only its value changes, and the `"*"` still wins.
  # edit gates edit, write and apply_patch; the runtime check covers only edit
  # and write, as the pinned opencode enables apply_patch for gpt-* models
  # alone, which `opencode debug agent build` cannot reach.
  envCommon = {
    OPENCODE_DB = "/home/agent/${sessionCacheDirRelative}/opencode.db";
    OPENCODE_CONFIG_CONTENT = builtins.toJSON {
      formatter = false;
      lsp = false;
      permission = {
        read = fileDeny;
        edit = fileDeny;
      };
    };
  };

  # The Box merges this knob under `provider` into the pinned
  # OPENCODE_CONFIG_CONTENT, so a Target repo's opencode.json cannot redirect
  # a key the operator sets. Unset leaves OPENCODE_CONFIG_CONTENT untouched.
  envMerges = [
    {
      env = "OPENCODE_PROVIDERS_CONTENT";
      into = "OPENCODE_CONFIG_CONTENT";
      key = "provider";
    }
  ];

  # Issue #5351: opencode's bash tool defaults to a 2-minute timeout. This sets
  # that default; opencode applies no maximum itself, so the guard plugin
  # (agent/opencode-guards.js, issue #5381) caps a longer model-set per-call
  # `timeout` at the same value. It has no config-file key, so env is the only
  # route.
  bashTimeoutEnv = [ "OPENCODE_EXPERIMENTAL_BASH_DEFAULT_TIMEOUT_MS" ];

  # opencode composes subagents from the on-disk files agentFilesTemplate below
  # bakes, not a CLI flag, so this always returns "". It keeps claude.nix's
  # roster argument (issue #264) only to give mkHarness.nix one call site.
  agentsJsonTemplate = { roster }: "";

  # opencode discovers subagents by scanning these files; effort becomes its
  # reasoningEffort key (issue #2242). rosterLib.dropOptedOut drops empty-model
  # entries upstream, so e.model needs no fallback. Every frontmatter scalar is
  # JSON-encoded (issue #2152 slice C) so a newline or colon cannot inject a
  # second YAML key. An entry with neither `tools` nor `spawns` gets no
  # permission map and keeps opencode's full tool set.
  agentFilesTemplate =
    { roster }:
    {
      # The claude PreToolUse Bash hooks never run under opencode, so this
      # plugin (auto-registered from ~/.config/opencode/plugins/) runs the same
      # baked hooks for opencode's bash tool (issue #5346). It is not a
      # subagent file, so the rewrite loop in promptassembly never touches it.
      ".config/opencode/plugins/spindrift-guards.js" = builtins.readFile ../../agent/opencode-guards.js;
    }
    // lib.listToAttrs (
      map (e: {
        name = ".config/opencode/agents/${e.name}.md";
        value = ''
          ---
          description: ${builtins.toJSON (e.description or "")}
          mode: ${builtins.toJSON (e.mode or "subagent")}
          model: ${builtins.toJSON e.model}
          ${permissionLineFor (map (r: r.name) roster) e}${
            lib.optionalString ((e.effort or "") != "") "reasoningEffort: ${builtins.toJSON e.effort}\n"
          }---
          ${e.description or ""}
        '';
      }) roster
    );

  # Files baked under /home/agent (issue #5345). These deny rules are a floor
  # beneath the guard plugin's credential-deny.sh, holding the plain forms if
  # the plugin cannot load. They must be a literal "deny": --auto
  # (flagsCommon) approves every ask. Only bash lives here: the read and edit
  # floors sit in envCommon's OPENCODE_CONFIG_CONTENT, and bash cannot join
  # them since its rule set (~231 KB) exceeds Linux's 128 KiB per-env-string
  # limit (MAX_ARG_STRLEN). opencode globs have no character classes,
  # so the bash boundaries enumerate credential-deny.sh's lead and trail
  # classes char by char, minus `*` and `?` (wildcards here) and `\` (opencode
  # rewrites it to `/`).
  configFiles =
    let
      # The hook's classes negate [:alnum:] plus the excluded chars. Keep the
      # always-excluded `* ? \` in step with sweepChars in
      # nix/checks/drivers/opencode.nix.
      boundaryChars =
        excluded:
        lib.subtractLists (
          excluded
          ++ [
            "*"
            "?"
            "\\"
          ]
        ) (lib.stringToCharacters " \t\n!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~");
      leads = [
        ""
      ]
      ++ boundaryChars [
        "_"
        "."
        "-"
      ];
      trails = [
        ""
      ]
      ++ map (c: "${c}*") (boundaryChars [
        "_"
        "."
        "-"
        "/"
      ]);
    in
    {
      ".config/opencode/opencode.json" = builtins.toJSON {
        permission = {
          bash = deny (
            lib.concatMap (
              p:
              lib.concatMap (
                lead: map (trail: if lead == "" then p + trail else "*${lead}${p}${trail}") trails
              ) leads
            ) paths
          );
        };
      };
    };

  # opencode's CLI argv shape (ADR 0009, issue #2534). It has no --agents
  # equivalent, so agentsFlag is deliberately omitted: the nullable slot's
  # absent case.
  argvShape = {
    promptStyle = "positional";
    modelFlag = "-m";
    modelOmitEmpty = true;
    effortFlag = "--variant";
    sessionFlags = [
      "--title"
      "--session"
    ];
    order = [
      "driverFlags"
      "model"
      "effort"
      "session"
      "prompt"
    ];
  };
}
