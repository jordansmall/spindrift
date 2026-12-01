# Pins lib/prompt-contract.nix's parityFixtures verdicts to the gate and
# marker semantics on the Nix side alone (issues #2320, #2244, #2356).
# promptassembly's TestValidatorMatchesParityFixtures only proves the
# runtime validator agrees with each fixture, so it misses both sides
# drifting together.
{ pkgs, ... }:
let
  promptContract = import ../../lib/prompt-contract.nix;
  inherit (pkgs.lib) assertMsg concatStringsSep;
  inherit (promptContract) parityFixtures validateMarkers;

  # parityFixtures carries only the gate/marker inputs and verdict, not the
  # row's severity, so a check scoped to reject-only fixtures resolves it
  # back through validateMarkers.
  severityById = id: (builtins.head (builtins.filter (r: r.id == id) validateMarkers)).severity;
in
{
  # Scoped to severity=="reject" fixtures: a warn row's gate=true,
  # markerPresent=false fixture has verdict=="advise" by construction, so an
  # unscoped check would wrongly fail on it.
  prompt-contract-parity-rejects-when-gate-true-and-marker-absent =
    let
      rejectFixtures = builtins.filter (f: severityById f.id == "reject") parityFixtures;
      matching = builtins.filter (f: f.gate && !f.markerPresent) rejectFixtures;
      bad = builtins.filter (f: f.verdict != "reject") matching;
      badIds = map (f: f.id) bad;
    in
    assert assertMsg (matching != [ ])
      "prompt-contract-parity: expected at least one severity==\"reject\" fixture with gate=true and markerPresent=false";
    assert assertMsg (bad == [ ])
      "prompt-contract-parity: every severity==\"reject\" fixture with gate=true and markerPresent=false must have verdict==\"reject\"; offending ids: [${concatStringsSep ", " badIds}]";
    pkgs.runCommand "prompt-contract-parity-rejects-when-gate-true-and-marker-absent" { } "touch $out";

  prompt-contract-parity-never-rejects-when-marker-present =
    let
      matching = builtins.filter (f: f.markerPresent) parityFixtures;
      bad = builtins.filter (f: f.verdict == "reject") matching;
      badIds = map (f: f.id) bad;
    in
    assert assertMsg (
      matching != [ ]
    ) "prompt-contract-parity: expected at least one fixture with markerPresent=true";
    assert assertMsg (bad == [ ])
      "prompt-contract-parity: no fixture with markerPresent=true may have verdict==\"reject\"; offending ids: [${concatStringsSep ", " badIds}]";
    pkgs.runCommand "prompt-contract-parity-never-rejects-when-marker-present" { } "touch $out";

  prompt-contract-parity-never-rejects-when-gate-false =
    let
      matching = builtins.filter (f: !f.gate) parityFixtures;
      bad = builtins.filter (f: f.verdict == "reject") matching;
      badIds = map (f: f.id) bad;
    in
    assert assertMsg (
      matching != [ ]
    ) "prompt-contract-parity: expected at least one fixture with gate=false";
    assert assertMsg (bad == [ ])
      "prompt-contract-parity: no fixture with gate=false may have verdict==\"reject\"; offending ids: [${concatStringsSep ", " badIds}]";
    pkgs.runCommand "prompt-contract-parity-never-rejects-when-gate-false" { } "touch $out";
}
