#!/usr/bin/env bash
# PostToolUse hook: once the log that bash-output-tee.sh wrote grows past the
# inline bound, replace the Bash tool result with the exit code, the log path,
# and the last few KB, since build and test errors sit near the end.
set -euo pipefail

input="$(cat)"

if [ "$(jq -r '.tool_name // empty' 2>/dev/null <<<"$input" || true)" != "Bash" ]; then
  exit 0
fi

command="$(jq -r '.tool_input.command // empty' 2>/dev/null <<<"$input" || true)"

# Hooks share no memory, so the log path comes from the wrapper line
# bash-output-tee.sh wrote. The last match wins: the user's own command sits
# inside the wrapper and may itself pipe through `tee -- "..."`.
log_file="$(grep -oE '^\} 2>&1 \| tee -- "[^"]+"' <<<"$command" | tail -n1 | sed -E 's/^.*tee -- "//; s/"$//' || true)"

if [ -z "$log_file" ] || [ ! -f "$log_file" ]; then
  exit 0
fi

tail_bytes="${BASH_OUTPUT_SUMMARY_TAIL_BYTES:-4096}"
size="$(stat -c%s "$log_file" 2>/dev/null || echo 0)"

if [ "$size" -le "$tail_bytes" ]; then
  exit 0
fi

exit_code="$(cat "$log_file.exit" 2>/dev/null || echo "unknown")"
tail_text="$(tail -c "$tail_bytes" "$log_file")"

summary="$(
  printf '%s\n' \
    "exit code: $exit_code" \
    "log file: $log_file" \
    "--- last $tail_bytes bytes of output ---" \
    "$tail_text"
)"

jq -n --arg summary "$summary" '{
  hookSpecificOutput: {
    hookEventName: "PostToolUse",
    updatedToolOutput: $summary
  }
}'
