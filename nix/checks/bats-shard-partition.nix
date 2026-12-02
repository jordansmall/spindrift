# Eval-time guard that the bats shards cover tests/*.bats exactly (issue
# #2648). It lives apart from bats.nix so it stays a system-independent stamp
# (default.nix's classifyStamps): bats.nix reads fixtures, this reads only the
# shard partition.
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
  # Concatenating rather than de-duplicating the shard lists means a double
  # assignment changes the length and fails the equality, not just the "every
  # file present" half. The assert sits in this attribute's own `let ... in
  # assert` so only forcing this derivation forces it; a module-top-level
  # assert would fail every consumer, including default.nix's `.shardNames`.
  "bats-shard-partition-covers-all-suites" =
    let
      unionSorted = builtins.sort (a: b: a < b) (pkgs.lib.concatMap shardFiles shardIndices);
    in
    assert pkgs.lib.assertMsg (unionSorted == allFiles)
      "bats shard partition does not cover tests/*.bats exactly: union of shardFiles across all ${toString shardCount} shards (${toString (builtins.length unionSorted)} entries) != tests/*.bats (${toString (builtins.length allFiles)} entries)";
    pkgs.runCommand "bats-shard-partition-covers-all-suites" { } "touch $out";
}
