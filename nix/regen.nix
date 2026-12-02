# One-shot regenerator (issue #402): `nix run .#regen` renders every
# schema-generated artifact from its Nix source and writes it into the working
# tree. It renders the table in nix/regen-artifacts.nix, which holds the same
# renderers (lib/renderers.nix) that nix/checks/regen-clean.nix compares with
# the committed tree, so resolving a source-edit conflict is: fix the Nix
# source, run this, commit.

# This is spindrift's own dev workflow, not a consumer-facing option: it is
# not wired into env-schema.nix or the generated flake-options reference.

# The man page (lib/mkHarness.nix manpageRoff) is deliberately out of scope.
# Every `nix flake check` rebuilds it from the schema, so no committed copy
# exists to drift.

# templates/default/flake.nix's commented-out `settings` example is regen-owned
# and exhaustive between its BEGIN/END GENERATED SETTINGS EXAMPLE markers
# (issue #520), so a new knob needs an edit only in lib/env-schema.nix plus a
# regen run.
{ pkgs }:
let
  artifacts = import ./regen-artifacts.nix { inherit (pkgs) lib; };
  # write_between below builds on this shared marker-splice implementation
  # (issue #2949). nix/checks/schema-drift.nix and nix/checks/baked-skills.nix
  # import the same one, so no file hand-mirrors the marker-splitting logic.
  documentedFactChecker = import ../lib/documented-fact-checker.nix { inherit pkgs; };
  inherit (documentedFactChecker) spliceShellFn;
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
      # Under `set -e`, a failing `splice` (e.g. a missing marker) aborts the
      # whole script before reaching the unconditional `rm -f` further down,
      # leaking the mktemp'd file. An EXIT trap is what catches that, but its
      # body only sees a variable that is still in scope when the trap fires
      # -- a `local` would already have unwound with the function, so
      # content_file is deliberately script-scope (no `local`) here, letting
      # a single-quoted trap body ('$content_file' expanded at fire time, not
      # at trap-registration time) resolve it correctly.
      content_file="$(mktemp)"
      trap 'rm -f "$content_file"' EXIT
      printf '%s' "$content" > "$content_file"
      splice "$file" "$begin" "$end" "$content_file" "$file.regen-tmp"
      # `splice` writes $file.regen-tmp fresh under the default umask, so a
      # plain `mv` onto $file would silently drop an executable bit (issue
      # #3128: agent/entrypoint.sh is 100755, regen kept turning it 100644 on
      # every no-op run). chmod --reference before the mv instead of
      # rewriting $file in place, so the replace stays atomic -- a mid-write
      # failure can never leave $file truncated.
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
# `//` only adds an attribute, leaving outPath alone, so flake.nix's
# `${import ./nix/regen.nix { ... }}` string coercion still resolves. The
# attributes let nix/checks/schema-drift.nix and nix/checks/regen-clean.nix
# exercise the exact functions `nix run .#regen` uses
# (regen-write-between-preserves-mode and
# regen-write-between-cleans-up-temp-on-failure).
// {
  inherit (artifacts)
    validateRows
    renderScript
    documentedFactRow
    ;
  inherit spliceShellFn writeShellFn writeBetweenShellFn;
}
