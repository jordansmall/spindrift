# Shard partition for the `tests/*.bats` suite: the assignment bats.nix wires
# into `bats-shard-N`, plus the inputs of the bats-shard-partition.nix guard.
# Takes only `pkgs.lib`, not the `common` bundle.
{ pkgs, ... }:
let
  inherit (pkgs) lib;

  # Read the directory rather than hand-listing filenames, so a newly added
  # suite is picked up without editing this module.
  testsDir = ../../../tests;
  testsDirEntries = builtins.readDir testsDir;
  batsFiles = lib.filterAttrs (
    name: type: type == "regular" && lib.hasSuffix ".bats" name
  ) testsDirEntries;

  # The sort keeps the LPT assignment below reproducible across evaluations:
  # it seeds the tie-break comparator in fileCounts, and fixes the order the
  # coverage check compares against.
  allFiles = builtins.sort (a: b: a < b) (builtins.attrNames batsFiles);

  # The heaviest file floors the makespan, so more shards help only while some
  # shard's total exceeds that floor. Three is not a computed optimum: it stays
  # until CI shard wall-clock shows another shard pays for its derivation.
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

  # Greedy LPT bin-packing by @test count (heaviest file first, ties by
  # filename, into the lightest shard): round-robin by file index balances file
  # counts, not build time.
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
  # allFiles, shardCount and shardIndices feed the partition-coverage guard
  # in bats-shard-partition.nix.
  inherit
    allFiles
    shardCount
    shardFiles
    shardIndices
    shardNames
    ;
}
