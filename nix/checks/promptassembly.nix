# Registry-ownership guard: a `fragment` or `var` identifier from
# lib/fragments.nix must never be hardcoded in the Go assemble-prompt module,
# so adding a fragment on an existing gate stays nix-only. `gate` names and
# `extraSubstVars` are exempt: gates.go computes gates, and SKILLS_FOUND is one.
{ pkgs, ... }:
let
  inherit (pkgs.lib) unique concatMapStringsSep;

  # lib/fragments.nix is a bare list of attrsets; it needs no pkgs.lib.
  registry = import ../../lib/fragments.nix;

  # A deprecated var and its replacement are both live, but removed_vars_gen.go
  # must name them to warn; regen renders that table from
  # lib/removed-fragment-vars.nix, so it is the one sanctioned mention.
  deprecatedRows = pkgs.lib.filterAttrs (_: r: (r.severity or "removed") == "deprecated") (
    import ../../lib/removed-fragment-vars.nix
  );
  deprecationVars =
    builtins.attrNames deprecatedRows ++ map (r: r.replacement) (builtins.attrValues deprecatedRows);
  protectedIdentifiers = pkgs.lib.subtractLists deprecationVars (
    unique (map (r: r.fragment) registry ++ map (r: r.var) registry)
  );

  identifierListFile = pkgs.writeText "promptassembly-registry-identifiers.txt" (
    concatMapStringsSep "\n" (x: x) protectedIdentifiers
  );

  # Tests legitimately reference fragment/var literals when they check the
  # loader against registry fixtures, so the guard reads only non-test
  # source (issue #474's fileset shape).
  promptassemblyNonTestSrc = pkgs.lib.fileset.toSource {
    root = ../../cmd/launcher/internal/promptassembly;
    fileset = pkgs.lib.fileset.fileFilter (
      f: f.hasExt "go" && !pkgs.lib.hasSuffix "_test.go" f.name
    ) ../../cmd/launcher/internal/promptassembly;
  };
in
{
  promptassembly-registry-ownership =
    pkgs.runCommand "promptassembly-registry-ownership"
      {
        nativeBuildInputs = [
          pkgs.gnugrep
          pkgs.gawk
        ];
      }
      ''
        # Blank out full-line `//` comments (preserving line numbers): doc
        # comments legitimately name fragments and vars. `-w` matches whole
        # identifiers, so a removed var extending a live var's name is no hit.
        found=0
        while IFS= read -r -d "" file; do
          if awk '/^[[:space:]]*\/\// { print ""; next } { print }' "$file" \
            | grep -n -w -F -f ${identifierListFile}; then
            echo "promptassembly-registry-ownership: hardcoded fragment/var identifier found in $file (above)" >&2
            found=1
          fi
        done < <(find ${promptassemblyNonTestSrc} ${../../cmd/launcher/driver-exec/assembleprompt_cmd.go} -name '*.go' -print0)

        if [ "$found" -ne 0 ]; then
          echo "promptassembly-registry-ownership: found lib/fragments.nix fragment/var identifiers hardcoded in non-test Go source -- a fragment on an existing gate must stay nix-only" >&2
          exit 1
        fi
        touch $out
      '';
}
