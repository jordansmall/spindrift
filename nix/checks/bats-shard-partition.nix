# Eval-time guard that the bats shards cover tests/*.bats exactly. It lives
# apart from bats.nix, which reads fixtures, so it stays a system-independent
# stamp (default.nix's classifyStamps).
{ pkgs, batsShards, ... }:
let
  inherit (batsShards)
    allFiles
    shardCount
    shardFiles
    shardIndices
    ;
in
{
  # Concatenating, not de-duplicating, makes a double assignment change the
  # length and fail. The assert sits in this attribute's own `let` so only
  # forcing this derivation forces it, not every reader of `.shardNames`.
  "bats-shard-partition-covers-all-suites" =
    let
      unionSorted = builtins.sort (a: b: a < b) (pkgs.lib.concatMap shardFiles shardIndices);
    in
    assert pkgs.lib.assertMsg (unionSorted == allFiles)
      "bats shard partition does not cover tests/*.bats exactly: union of shardFiles across all ${toString shardCount} shards (${toString (builtins.length unionSorted)} entries) != tests/*.bats (${toString (builtins.length allFiles)} entries)";
    pkgs.runCommand "bats-shard-partition-covers-all-suites" { } "touch $out";
}
