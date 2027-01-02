# The credential paths agent/credential-deny.sh refuses, as globs, for Drivers
# that don't read Claude Code hooks; drivers-credential-paths-hook-parity
# asserts the hook denies every entry.
[
  ".claude/.credentials.json"
  ".config/gh/hosts.yml"
  ".pi/agent/auth.json"
  ".pi/agent/models.json"
  ".local/share/opencode/auth.json"
  ".env"
  ".env.*"
  "credentials/pi-models-token"
]
