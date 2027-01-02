# The one Bash hook table; every Driver's hooks render from it. Row order is the
# run order and each hook sees the args the earlier ones rewrote, so the tee
# must stay last. An `opencode` or `pi` attr runs the row in that Driver's guard
# plugin, before any permission check.
rec {
  hooks = [
    # run_in_background is a parameter of the Bash tool, not a tool name, so
    # --disallowedTools cannot strip it and only a PreToolUse hook can reject
    # it. Home-wide: it covers every pass sharing this $HOME.
    {
      script = "reject-background-bash.sh";
      event = "PreToolUse";
      matchers = [ "Bash" ];
      opencode.rewrites = false;
      pi.rewrites = false;
    }
    # The PreToolUse matcher is per-tool, so each tool needs its own entry. On
    # opencode a Target repo's opencode.json can override the baked deny floor,
    # so only this hook holds there.
    {
      script = "credential-deny.sh";
      event = "PreToolUse";
      matchers = [
        "Read"
        "Bash"
        "Edit"
        "Write"
      ];
      opencode.rewrites = false;
      pi.rewrites = false;
    }
    # Unsets every variable agent/credential-vars names on each Bash call and
    # denies /proc/<pid>/environ. Claude Code's CLAUDE_CODE_SUBPROCESS_ENV_SCRUB
    # cannot: it forces permission mode `default` and nests a bwrap sandbox that
    # cannot mount /proc inside the Box's own.
    {
      script = "env-credential-scrub.sh";
      event = "PreToolUse";
      matchers = [ "Bash" ];
      opencode.rewrites = true;
      pi.rewrites = true;
    }
    # Tees every Bash call's output to a log file and replaces the tool result
    # with a bounded tail, on every call and not just the overflow case
    # BASH_MAX_OUTPUT_LENGTH handles.
    {
      script = "bash-output-tee.sh";
      event = "PreToolUse";
      matchers = [ "Bash" ];
      opencode.rewrites = true;
      pi.rewrites = true;
    }
    {
      script = "bash-output-summary.sh";
      event = "PostToolUse";
      matchers = [ "Bash" ];
      opencode = { };
      pi = { };
    }
  ];

  scripts = map (r: r.script) hooks;

  # The opencode plugin and the pi bridge each run exactly one PostToolUse hook
  # and need `rewrites` on every PreToolUse one; checked here so every renderer
  # sees a valid table.
  consumerHooks =
    name: label:
    let
      rows = builtins.filter (r: r ? ${name}) hooks;
      after = builtins.filter (r: r.event == "PostToolUse") rows;
      unset = builtins.filter (r: r.event == "PreToolUse" && !(r.${name} ? rewrites)) rows;
    in
    if builtins.length after != 1 then
      throw "lib/bash-hooks.nix: the ${label} runs exactly one PostToolUse hook, got ${toString (builtins.length after)} -- give exactly one PostToolUse row a ${name} attr"
    else if unset != [ ] then
      throw "lib/bash-hooks.nix: ${(builtins.head unset).script}: a PreToolUse ${name} row has no ${name}.rewrites -- set it true when the hook rewrites the command"
    else
      rows;

  opencodeHooks = consumerHooks "opencode" "opencode plugin";
  piHooks = consumerHooks "pi" "pi bridge";

  # Bash the hooks source from beside themselves: baked verbatim (no shebang
  # to pin), never a settings.json entry, and named without .sh so the
  # `*.sh` hook globs in the image and opencode checks skip them.
  helpers = [ "credential-vars-parse" ];

  # Non-script files baked beside the hooks (read by every Driver).
  dataFiles = [ "credential-vars" ];
}
