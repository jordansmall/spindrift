// Source of the guard-runner code agent/opencode-guards.js and
// agent/pi-hook-bridge.js share: nix run .#regen splices everything after this
// header into each, between their GUARD RUNNER markers. Edit it here, not there.
// A fragment, not a module: execFileSync, CLAUDE_TOOLS and HOOKS_DIR come from
// each host file, so it never loads on its own.

// Bounds a hung guard like lib/image.nix's guardBound: Claude's own hook
// timeout is non-blocking, so unbounded it would let the call run.
const GUARD_TIMEOUT_MS = 10_000;
// The summary hook is a PostToolUse hook, which lib/image.nix leaves at
// Claude's default timeout.
const SUMMARY_TIMEOUT_MS = 60_000;

// A guard without a working jq exits 0 and allows the call (see guardHook in
// lib/image.nix), so a silent exit 0 is only trustworthy once jq has run.
let jqWorks = false;
function requireJq() {
  if (jqWorks) return;
  try {
    execFileSync("jq", ["-n", "true"], { stdio: "ignore", timeout: GUARD_TIMEOUT_MS });
  } catch (err) {
    throw new Error(`guard hooks cannot run (no working jq): ${err.message}, refusing the call`);
  }
  jqWorks = true;
}

function runHook(script, toolName, args, timeout, onFailure = "") {
  const tool = CLAUDE_TOOLS[toolName];
  const payload = JSON.stringify({ tool_name: tool.name, tool_input: tool.input(args) });
  let out;
  let parsed;
  try {
    out = execFileSync(`${HOOKS_DIR}/${script}`, [], {
      input: payload,
      encoding: "utf8",
      timeout,
    });
    parsed = out.trim() === "" ? {} : JSON.parse(out);
  } catch (err) {
    throw new Error(`${tool.name} hook ${script} failed: ${err.message}${onFailure}`);
  }
  return parsed.hookSpecificOutput ?? {};
}
