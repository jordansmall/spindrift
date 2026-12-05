#!/usr/bin/env bats
# PreToolUse hook (issue #1909, spec #1907): rejects a Read/Bash/Edit/Write
# tool call targeting a known credential path, so the Driver cannot read its own secrets
# even under --dangerously-skip-permissions. The hook runs outside the
# permission system, the same way reject-background-bash.sh does (issue #1609).

setup() {
  : "${CREDENTIAL_DENY_HOOK_SCRIPT:?CREDENTIAL_DENY_HOOK_SCRIPT must be set}"
}

@test "denies a Read of ~/.claude/.credentials.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/home/agent/.claude/.credentials.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.hookEventName == "PreToolUse"' >/dev/null
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Read of ~/.config/gh/hosts.yml" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/home/agent/.config/gh/hosts.yml"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Read of a nested .env file anywhere in the tree" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/work/some/nested/dir/.env"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call catting ~/.claude/.credentials.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat ~/.claude/.credentials.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call piping a credential file through another command" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat ~/.claude/.credentials.json | jq ."}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call redirecting a credential file to another path" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat ~/.claude/.credentials.json > /tmp/x"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call copying a credential file elsewhere" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cp ~/.claude/.credentials.json /tmp/leak"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call catting a bare relative .env" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat .env"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call catting a bare relative .config/gh/hosts.yml" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat .config/gh/hosts.yml"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "allows a Read of an ordinary repository file" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/work/lib/image.nix"}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "allows a Bash call over an ordinary repository file" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "ignores a tool call outside Read/Bash/Edit/Write even over a credential path" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Glob","tool_input":{"file_path":"/home/agent/.claude/.credentials.json"}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "denies a Write to ~/.claude/.credentials.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Write","tool_input":{"file_path":"/home/agent/.claude/.credentials.json","content":"x"}}'
  [ "$status" -eq 0 ]
  [ "$(jq -r '.hookSpecificOutput.permissionDecision' <<<"$output")" = "deny" ]
}

@test "denies an Edit of ~/.config/gh/hosts.yml" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Edit","tool_input":{"file_path":"/home/agent/.config/gh/hosts.yml","old_string":"a","new_string":"b"}}'
  [ "$status" -eq 0 ]
  [ "$(jq -r '.hookSpecificOutput.permissionDecision' <<<"$output")" = "deny" ]
}

@test "allows a Write to an ordinary repository file" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Write","tool_input":{"file_path":"/work/lib/image.nix","content":"x"}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "allows an Edit of an ordinary repository file" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Edit","tool_input":{"file_path":"/work/lib/image.nix","old_string":"a","new_string":"b"}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "allows a Bash call whose command merely contains .env as part of a longer word" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat environment.txt"}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "denies a Read of a .env.local dotenv variant" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/work/.env.local"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Read of a .env.example template (deliberate over-block, issue #1921)" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/work/.env.example"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "allows a Bash call over a file that merely ends in .env as part of a longer name" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat config.env"}}'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "denies a Read of pi's ~/.pi/agent/auth.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/home/agent/.pi/agent/auth.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call catting pi's ~/.pi/agent/auth.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat ~/.pi/agent/auth.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "allows pi auth.json lookalikes with a longer name on either side" {
  for cmd in 'cat ~/.pi/agent/auth.json.bak' 'cat ~/my.pi/agent/auth.json' 'cat ~/.pi/agent/auth.jsonl'; do
    run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<"$(jq -nc --arg c "$cmd" '{tool_name:"Bash",tool_input:{command:$c}}')"
    [ "$status" -eq 0 ]
    [ -z "$output" ]
  done
}

@test "denies a Read of pi's ~/.pi/agent/models.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/home/agent/.pi/agent/models.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call catting pi's ~/.pi/agent/models.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat ~/.pi/agent/models.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "allows pi models.json lookalikes with a longer name on either side" {
  for cmd in 'cat ~/.pi/agent/models.json.bak' 'cat ~/my.pi/agent/models.json' 'cat ~/.pi/agent/models.jsonl'; do
    run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<"$(jq -nc --arg c "$cmd" '{tool_name:"Bash",tool_input:{command:$c}}')"
    [ "$status" -eq 0 ]
    [ -z "$output" ]
  done
}

@test "denies a Read of opencode's ~/.local/share/opencode/auth.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Read","tool_input":{"file_path":"/home/agent/.local/share/opencode/auth.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "denies a Bash call catting opencode's ~/.local/share/opencode/auth.json" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'{"tool_name":"Bash","tool_input":{"command":"cat ~/.local/share/opencode/auth.json"}}'
  [ "$status" -eq 0 ]
  echo "$output" | jq -e '.hookSpecificOutput.permissionDecision == "deny"' >/dev/null
}

@test "allows opencode auth.json lookalikes with a longer name on either side" {
  for cmd in 'cat ~/.local/share/opencode/auth.json.bak' 'cat ~/my.local/share/opencode/auth.json' 'cat ~/.local/share/opencode/auth.jsonl'; do
    run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<"$(jq -nc --arg c "$cmd" '{tool_name:"Bash",tool_input:{command:$c}}')"
    [ "$status" -eq 0 ]
    [ -z "$output" ]
  done
}

@test "allows malformed non-JSON stdin" {
  run bash "$CREDENTIAL_DENY_HOOK_SCRIPT" <<<'not json at all'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}
