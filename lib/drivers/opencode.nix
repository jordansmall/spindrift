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

  # Not beside auth.json: the launcher mounts a writable per-issue host
  # directory over this path, which would shadow auth.json were it
  # ~/.local/share/opencode itself. Nothing in spindrift reads the store now.
  sessionCacheDirRelative = ".local/share/opencode/spindrift-session";

  # An entry's `tools` list denies every mapped key it does not grant. A granted
  # key is omitted, never "allow": agent permission is last-match-wins, so an
  # "allow" would override the baked credential deny floor. `spawns` makes
  # `task` a map whose `*` deny must come first, as builtins.toJSON sorts it.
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
  # opencode reads natively. Only github-copilot/ has a rule: it is OAuth-only.
  # No other Provider has a credential gate, so launch misses an absent key.
  credentials = [
    {
      env = [ "OPENCODE_AUTH_CONTENT" ];
      modelPrefix = "github-copilot/";
      remedy = "set OPENCODE_AUTH_CONTENT for the github-copilot Provider (run 'opencode auth login -p github-copilot' on a host, then export the auth slice) under the opencode Driver";
    }
  ];

  # opencode model ids are `<provider>/<model>`; lib/mkHarness.nix drops a
  # worker whose model lacks the "/" and fails eval on any other bare roster or
  # default model.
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

  # OPENCODE_CONFIG_CONTENT merges after project config, so a Target repo cannot
  # re-enable the formatters and LSP servers it pins off (both spawn with
  # credentials in env), and the credential-deny keys land after a project's
  # `"*": "allow"` and hold. Exception: a project floor key declared before its
  # own `"*"` keeps its position and the `"*"` wins.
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

  # Sets the default of opencode's bash timeout (2 minutes otherwise); opencode
  # applies no maximum, so agent/opencode-guards.js caps a longer per-call
  # `timeout` at the same value. Env is the only route: no config key exists.
  bashTimeoutEnv = [ "OPENCODE_EXPERIMENTAL_BASH_DEFAULT_TIMEOUT_MS" ];

  # opencode composes subagents from the on-disk files agentFilesTemplate below
  # bakes, not a CLI flag, so this always returns "". It keeps claude.nix's
  # roster argument (issue #264) only to give mkHarness.nix one call site.
  agentsJsonTemplate = { roster }: "";

  # opencode discovers subagents by scanning these files. Every frontmatter
  # scalar is JSON-encoded so a newline or colon cannot inject a second YAML
  # key. An entry with neither `tools` nor `spawns` keeps the full tool set.
  agentFilesTemplate =
    { roster }:
    {
      # The claude PreToolUse Bash hooks never run under opencode, so this
      # auto-registered plugin runs the same baked hooks for its bash tool. It
      # is not a subagent file, so promptassembly's rewrite loop skips it.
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

  # A floor beneath credential-deny.sh, should the guard plugin fail to load; it
  # must be a literal "deny", as --auto approves every ask. Only bash lives
  # here: its rule set exceeds Linux's 128 KiB per-env-string limit. opencode
  # globs have no character classes, so boundaries are enumerated char by char.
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
