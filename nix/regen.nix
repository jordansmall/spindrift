# One-shot regenerator: `nix run .#regen` writes every row of
# nix/regen-artifacts.nix into the working tree, with the same renderers
# nix/checks/regen-clean.nix compares against, so a source-edit conflict
# resolves as: fix the Nix source, run this, commit. The man page is out of
# scope: every build renders it, so no committed copy exists.
{ pkgs }:
let
  artifacts = import ./regen-artifacts.nix { inherit (pkgs) lib; };
  # write_between below builds on this shared marker-splice implementation
  # (issue #2949). nix/checks/schema-drift.nix and nix/checks/baked-skills.nix
  # import the same one, so no file hand-mirrors the marker-splitting logic.
  inherit (import ../lib/documented-fact-splice.nix) spliceShellFn;
  # write() is a named shell-function string for the same reason as
  # write_between below. It leaves the file mode alone: no committed generated
  # target is executable.
  writeShellFn = ''
    write() {
      printf '%s' "$2" > "$root/$1"
      echo "regenerated $1"
    }
  '';
  # write_between lives in a named shell-function string so that
  # nix/checks/schema-drift.nix's regen-write-between-preserves-mode check
  # (issue #3128) exercises the real function against a fixture, not a copy
  # that could drift from what `nix run .#regen` runs.
  writeBetweenShellFn = ''
    # Replaces the lines strictly between (and preserving) a literal
    # begin/end marker line pair with $4, for a generated section embedded
    # in an otherwise hand-written file -- delegates to the shared `splice`
    # function above instead of its own awk pipeline.
    write_between() {
      local file="$root/$1" begin="$2" end="$3" content="$4"
      # Deliberately script-scope, not `local`: under `set -e` a failing
      # `splice` aborts before the `rm -f`, and the EXIT trap that cleans up
      # expands '$content_file' at fire time, after a local would have unwound.
      content_file="$(mktemp)"
      trap 'rm -f "$content_file"' EXIT
      printf '%s' "$content" > "$content_file"
      splice "$file" "$begin" "$end" "$content_file" "$file.regen-tmp"
      # `splice` writes $file.regen-tmp under the default umask, so a plain `mv`
      # would drop an executable bit (agent/entrypoint.sh is 100755). chmod
      # --reference before the mv keeps the replace atomic.
      chmod --reference="$file" "$file.regen-tmp"
      mv "$file.regen-tmp" "$file"
      rm -f "$content_file"
      trap - EXIT
      echo "regenerated $1 (generated section)"
    }
  '';
in
pkgs.writeShellApplication {
  name = "regen";
  runtimeInputs = [
    pkgs.git
    pkgs.gawk
    pkgs.go
    # write_between's `chmod --reference` (issue #3128) is a GNU extension that
    # BSD/macOS chmod lacks, and writeShellApplication supplies no coreutils of
    # its own. Without this pin, `nix run .#regen` on darwin (apps.regen is not
    # isLinux-gated) resolves /bin/chmod and dies on the unrecognised flag.
    pkgs.coreutils
  ];
  text = ''
    root="$(git rev-parse --show-toplevel)"
    if [ ! -f "$root/lib/env-schema.nix" ]; then
      echo "regen: $root doesn't look like the spindrift repo (no lib/env-schema.nix); refusing to write" >&2
      exit 1
    fi

    ${writeShellFn}

    ${spliceShellFn}

    ${writeBetweenShellFn}

    ${artifacts.renderScript artifacts.rows}
  '';
}
# `//` leaves outPath alone, so flake.nix's string coercion of this import still
# resolves. The attributes let the schema-drift and regen-clean checks exercise
# the exact functions `nix run .#regen` uses.
// {
  inherit (artifacts)
    validateRows
    renderScript
    documentedFactRow
    ;
  inherit spliceShellFn writeShellFn writeBetweenShellFn;
}
