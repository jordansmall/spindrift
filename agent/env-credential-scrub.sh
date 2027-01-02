#!/usr/bin/env bash
# PreToolUse hook: rewrites every Bash call through updatedInput to unset the
# credentials first. It sets no `permissionDecision`: an explicit allow could
# read as overriding a sibling hook's deny. Reads of /proc/<pid>/environ,
# which the unset cannot close, are denied outright.
set -euo pipefail

# A plain substring, not an enumeration of pid forms: the hook sees only
# unexpanded command text, and allowing unlisted forms would let
# `cat /proc/$$/environ` through. An indirectly built path still escapes it.
reads_any_environ() {
  local s="$1"
  [[ "$s" == *"/proc/"*"/environ"* ]] && return 0
  return 1
}

input="$(cat)"

# Malformed stdin makes this extraction come back empty, which reads as "not
# a matching call" and allows it, the same way credential-deny.sh does.
if [ "$(jq -r '.tool_name // empty' 2>/dev/null <<<"$input" || true)" != "Bash" ]; then
  exit 0
fi

deny() {
  jq -n --arg reason "$1" '{
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "deny",
      permissionDecisionReason: $reason
    }
  }'
  exit 0
}

tool_input="$(jq -c '.tool_input // empty' 2>/dev/null <<<"$input" || true)"
command="$(jq -r '.tool_input.command // empty' 2>/dev/null <<<"$input" || true)"

if [ -z "$tool_input" ] || [ -z "$command" ]; then
  exit 0
fi

if reads_any_environ "$command"; then
  deny "Reading a /proc/<pid>/environ path is rejected in headless Box runs -- the Driver's own process still holds its model-auth credential to authenticate, and the hook can't tell a safe self-reference (\$\$, \$BASHPID) from an unsafe one from command text alone, so every form is denied outright."
fi

# Fail closed with a deny: a non-zero exit is only a non-blocking hook error
# under Claude Code and would let the call run with its credentials intact.
# shellcheck source-path=SCRIPTDIR source=credential-vars-parse
if ! source "$(dirname "${BASH_SOURCE[0]}")/credential-vars-parse" 2>/dev/null; then
  deny "cannot source credential-vars-parse from beside this hook, so it cannot scrub the Bash call's environment; refusing to run it unscrubbed."
fi
if [ -z "$CREDENTIAL_VARS" ]; then
  deny "The credential variable list at $CREDENTIAL_VARS_FILE is missing or names no variables, so this hook cannot scrub the Bash call's environment; refusing to run it unscrubbed."
fi

new_command="unset $CREDENTIAL_VARS; $command"

jq -n --argjson orig "$tool_input" --arg cmd "$new_command" '{
  hookSpecificOutput: {
    hookEventName: "PreToolUse",
    updatedInput: ($orig + { command: $cmd })
  }
}'
