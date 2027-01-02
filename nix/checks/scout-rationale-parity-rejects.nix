# Pins nix/checks/helpers/scout-rationale-pointer-window.nix's matcher:
# scout-rationale-parity.nix only sees real comments, which all pass, so a
# regressed matcher would stay green. The accept cases stop an always-false
# matcher from passing every rejection vacuously.
{ pkgs, ... }:
let
  inherit (pkgs.lib) assertMsg concatStringsSep;
  hasPointerInWindow = import ./helpers/scout-rationale-pointer-window.nix { inherit (pkgs) lib; };
  needles = [
    "lib/mkHarness.nix"
    "scoutProvisioned"
  ];

  # Blocks the matcher must reject.
  rejects = [
    {
      slug = "non-adjacent-names";
      lines = [
        "// See lib/mkHarness.nix for the build details."
        "// Unrelated prose that fills the gap between the two"
        "// sentences of this comment block."
        "// The scoutProvisioned flag is mentioned only here."
      ];
    }
    {
      # The width boundary: rejected by a two-line window, accepted by any
      # wider one, so widening the window fails here.
      slug = "one-line-gap";
      lines = [
        "// See lib/mkHarness.nix for the build details."
        "// A full line of unrelated prose sits between the two names."
        "// The scoutProvisioned flag is mentioned only here."
      ];
    }
    {
      slug = "empty-block";
      lines = [ ];
    }
    {
      slug = "name-missing";
      lines = [
        "// scoutProvisioned is explained elsewhere."
        "// Nothing here names the canonical file."
      ];
    }
  ];

  # Blocks the matcher must accept.
  accepts = [
    {
      slug = "reflowed-across-two-lines";
      lines = [
        "// Some preamble about the opencode driver. For why, see lib/mkHarness.nix's"
        "// scoutProvisioned comment."
        "// Trailing unrelated prose."
      ];
    }
    {
      # The pointer sits in the block's final window, so a genList count that
      # drops the last window fails here.
      slug = "pointer-in-last-window";
      lines = [
        "// Leading unrelated prose about the opencode driver."
        "// More unrelated prose. For why, see lib/mkHarness.nix's"
        "// scoutProvisioned comment."
      ];
    }
    {
      slug = "single-line-block";
      lines = [ "# See lib/mkHarness.nix's scoutProvisioned comment." ];
    }
  ];

  matches = c: hasPointerInWindow needles c.lines;
  wrongAccepted = map (c: c.slug) (builtins.filter matches rejects);
  wrongRejected = map (c: c.slug) (builtins.filter (c: !matches c) accepts);
  name = "scout-rationale-parity-rejects";
in
{
  ${name} =
    assert assertMsg (
      wrongAccepted == [ ]
    ) "${name}: malformed pointers accepted: ${concatStringsSep ", " wrongAccepted}";
    assert assertMsg (
      wrongRejected == [ ]
    ) "${name}: real pointers rejected: ${concatStringsSep ", " wrongRejected}";
    pkgs.runCommand name { } "touch $out";
}
