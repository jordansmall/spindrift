# Shard partition for the `tests/*.bats` suite (issue #2648, slices 1 and 4).
# Needs only `pkgs.lib`, not the `common` bundle the other nix/checks/*.nix
# modules take. Returns the shard assignment bats.nix wires into the per-shard
# `bats-shard-N` derivations, plus an eval-only coverage check default.nix
# merges into `sourceChecks`.
{ pkgs, ... }:
let
  inherit (pkgs) lib;

  # Read the directory rather than hand-listing filenames, so a newly added
  # suite is picked up without editing this module.
  testsDir = ../../tests;
  testsDirEntries = builtins.readDir testsDir;
  batsFiles = lib.filterAttrs (
    name: type: type == "regular" && lib.hasSuffix ".bats" name
  ) testsDirEntries;

  # The sort keeps the LPT assignment below reproducible across evaluations:
  # it seeds the tie-break comparator in fileCounts, and fixes the order the
  # coverage check compares against.
  allFiles = builtins.sort (a: b: a < b) (builtins.attrNames batsFiles);

  # The heaviest file floors the makespan (the largest shard total), so more
  # shards help only while some shard's total exceeds that floor; all three
  # sit above it today, so a fourth would cut the @test makespan. Three is
  # issue #4294's count, not a computed optimum: it stays until CI shard
  # wall-clock, not @test totals, shows another shard pays for its derivation
  # (issue #6205).
  shardCount = 3;
  shardIndices = lib.range 0 (shardCount - 1);
  shardNames = map (i: "bats-shard-${toString i}") shardIndices;

  # `builtins.match` anchors the whole string, and bats' `@test` always starts
  # at column 0 in this repo, so "@test.*" is exact with no leading-whitespace
  # variant to account for.
  countTests =
    file:
    let
      content = builtins.readFile (testsDir + "/${file}");
      lines = lib.splitString "\n" content;
      isTestLine = line: builtins.match "@test.*" line != null;
    in
    builtins.length (builtins.filter isTestLine lines);

  # Round-robin by file index balances file counts but not test counts: one
  # file can carry far more @test cases than the 1-20 range of most, so a
  # shard holding it plus a few mid-size files dominates build time. Bin-pack
  # with greedy LPT instead: heaviest file first, ties broken by filename,
  # into the shard with the smallest total.
  fileCounts = map (file: {
    inherit file;
    count = countTests file;
  }) allFiles;

  # Ties go to the lowest index, matching the seed order of finalShards'
  # `emptyShards` binding below.
  minTotalIndex =
    shards:
    let
      indexed = lib.imap0 (i: s: {
        inherit i;
        inherit (s) total;
      }) shards;
      lowest = lib.foldl' (
        best: entry: if entry.total < best.total then entry else best
      ) (builtins.head indexed) (builtins.tail indexed);
    in
    lowest.i;

  finalShards =
    let
      sortedByCountDesc = builtins.sort (
        a: b: if a.count != b.count then a.count > b.count else a.file < b.file
      ) fileCounts;
      emptyShards = map (_: {
        total = 0;
        files = [ ];
      }) shardIndices;
    in
    lib.foldl' (
      shards: entry:
      let
        idx = minTotalIndex shards;
        target = builtins.elemAt shards idx;
        updated = {
          total = target.total + entry.count;
          files = target.files ++ [ entry.file ];
        };
      in
      lib.imap0 (i: s: if i == idx then updated else s) shards
    ) emptyShards sortedByCountDesc;

  # Membership is LPT-assigned, but run order within a shard sorts back to
  # alphabetical, matching the old catch-all `bats tests/` run. LPT's
  # descending-by-count order is an implementation detail of balancing.
  shardFiles = shardIdx: builtins.sort (a: b: a < b) (builtins.elemAt finalShards shardIdx).files;
in
{
  inherit
    shardNames
    shardFiles
    ;

  # Concatenating rather than de-duplicating the shard lists means a double
  # assignment changes the length and fails the equality, not just the "every
  # file present" half. The assert sits in this attribute's own `let ... in
  # assert` so only forcing this derivation forces it; a module-top-level
  # assert would fail every consumer, including default.nix's `.shardNames`.
  "bats-shard-partition-covers-all-suites" =
    let
      unionSorted = builtins.sort (a: b: a < b) (lib.concatMap shardFiles shardIndices);
    in
    assert lib.assertMsg (unionSorted == allFiles)
      "bats shard partition does not cover tests/*.bats exactly: union of shardFiles across all ${toString shardCount} shards (${toString (builtins.length unionSorted)} entries) != tests/*.bats (${toString (builtins.length allFiles)} entries)";
    pkgs.runCommand "bats-shard-partition-covers-all-suites" { } "touch $out";
}
