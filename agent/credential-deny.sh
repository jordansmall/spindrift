#!/usr/bin/env bash
# PreToolUse hook: denies a Read/Bash/Edit/Write call naming a known credential
# path. A hook, not a permissions.deny rule, because the Box runs the Driver
# with --dangerously-skip-permissions, which bypasses permission rules.
set -euo pipefail

# Matches anywhere in $1: a Bash command can name a credential path
# mid-command. The .env variant suffix deliberately denies templates such as
# .env.example too. A text match with no shell state, so a path split across
# arguments or built from a variable escapes it.
targets_credential_path() {
  local s="$1"
  local lead='[^[:alnum:]_.-]'
  local trail='[^[:alnum:]_./-]'
  [[ "$s" =~ (^|$lead)\.claude/\.credentials\.json($|$trail) ]] && return 0
  [[ "$s" =~ (^|$lead)\.config/gh/hosts\.yml($|$trail) ]] && return 0
  [[ "$s" =~ (^|$lead)\.pi/agent/auth\.json($|$trail) ]] && return 0
  [[ "$s" =~ (^|$lead)\.pi/agent/models\.json($|$trail) ]] && return 0
  [[ "$s" =~ (^|$lead)\.local/share/opencode/auth\.json($|$trail) ]] && return 0
  [[ "$s" =~ (^|$lead)\.env(\.[[:alnum:]_-]+)?($|$trail) ]] && return 0
  [[ "$s" =~ (^|$lead)credentials/pi-models-token($|$trail) ]] && return 0
  return 1
}

input="$(cat)"

# Malformed stdin makes the extraction come back empty, which reads as "not a
# matching call" below and allows it. `|| true` keeps a jq parse failure from
# tripping `set -e` on the assignment itself.
tool_name="$(jq -r '.tool_name // empty' 2>/dev/null <<<"$input" || true)"
case "$tool_name" in
  Read | Bash | Edit | Write) ;;
  *) exit 0 ;;
esac

# Claude Code expects exit 0 either way: the decision is in the JSON printed
# to stdout, and printing nothing means allow.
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

target="$(jq -r '.tool_input.file_path // .tool_input.command // empty' 2>/dev/null <<<"$input" || true)"

if [ -n "$target" ] && targets_credential_path "$target"; then
  deny "Reading or writing credential files is rejected in headless Box runs -- auth is environment-based, so the Driver never needs to touch this file directly."
fi

exit 0
