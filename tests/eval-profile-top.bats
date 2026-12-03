#!/usr/bin/env bats
# Issue #5861: eval-profile-top.sh renders a folded-stacks Nix eval profile as
# a "where did eval time go" Markdown report.

setup() {
  EVAL_PROFILE_TOP_SH="${EVAL_PROFILE_TOP_SH:-$BATS_TEST_DIRNAME/../.github/scripts/eval-profile-top.sh}"
  FIXTURE="$BATS_TEST_DIRNAME/testdata/eval-profile-top/profile.folded"
}

report() {
  run bash "$EVAL_PROFILE_TOP_SH" "$FIXTURE" /fake/root
  [ "$status" -eq 0 ]
}

@test "wrong argument counts print usage to stderr and exit 2" {
  run bash "$EVAL_PROFILE_TOP_SH"
  [ "$status" -eq 2 ]
  [[ "$output" == *usage:* ]]
  run bash "$EVAL_PROFILE_TOP_SH" "$FIXTURE" /fake/root extra
  [ "$status" -eq 2 ]
  [[ "$output" == *usage:* ]]
}

@test "a missing, empty, blank or count-less input gets the no-samples message and exits 0" {
  : >"$BATS_TEST_TMPDIR/empty.folded"
  printf '\n\n' >"$BATS_TEST_TMPDIR/blank.folded"
  printf 'x9\n' >"$BATS_TEST_TMPDIR/x9.folded"
  for f in absent empty blank x9; do
    echo "input: $f"
    run bash "$EVAL_PROFILE_TOP_SH" "$BATS_TEST_TMPDIR/$f.folded"
    [ "$status" -eq 0 ]
    [ "$output" = "No eval profile samples: $BATS_TEST_TMPDIR/$f.folded is missing or has no samples." ]
  done
}

@test "CRLF line endings do not hide the counts" {
  printf '/r/a.nix:3:1 4\r\n' >"$BATS_TEST_TMPDIR/crlf.folded"
  run bash "$EVAL_PROFILE_TOP_SH" "$BATS_TEST_TMPDIR/crlf.folded" /r
  [ "$status" -eq 0 ]
  [[ "$output" == *'| 1 | `a.nix:3` | 4 | 100.0% |'* ]]
}

@test "the report totals every stack line, credits only the leaf, shortens input names and keeps a position-less frame's raw text" {
  report
  [[ "$output" == *"Total samples: 39"* ]]
  # flake.nix:44:5 appears mid-stack with 9 samples below it, and as a leaf once.
  [[ "$output" == *'`flake.nix:44` | 1 | 2.6% |'* ]]
  # Two columns on one line aggregate into one row.
  [[ "$output" == *'| 1 | `nixpkgs/lib/attrsets.nix:1620` | 9 | 23.1% |'* ]]
  [[ "$output" == *'`«none»:0` | 2 |'* ]]
  [[ "$output" == *'`flakes-internal/call-flake.nix:5` | 1 |'* ]]
  [[ "$output" == *'`nixpkgs.lib/lib/modules.nix:404'* ]]
  [[ "$output" != *narHash* ]]
  [[ "$output" != *«github* && "$output" != *«flakes* ]]
  [[ "$output" == *'`source/pkgs/top-level/all-packages.nix:10` | 2 |'* ]]
  [[ "$output" != */nix/store* ]]
  [[ "$output" != */fake/root* ]]

  {
    printf '«github:o/r/main»/lib/a.nix:3:1 4\n'
    printf '«path:/nix/store/0123456789abcdfghijklmnpqrsvwxyz-source?narHash=x»/a.nix:3:1 4\n'
    printf '«string»:1:1 3\n«stdin»:2:1 2\n'
  } >"$BATS_TEST_TMPDIR/names.folded"
  run bash "$EVAL_PROFILE_TOP_SH" "$BATS_TEST_TMPDIR/names.folded"
  [ "$status" -eq 0 ]
  [[ "$output" == *'`r/lib/a.nix:3`'* ]]
  [[ "$output" == *'`source/a.nix:3`'* ]]
  [[ "$output" != *0123456789* ]]
  [[ "$output" == *'`«string»:1` | 3 |'* ]]
  [[ "$output" == *'| `«stdin»` | 2 |'* ]]
}

@test "rows rank by count then key, primop rows sit beside their plain frame, an empty leaf still ranks" {
  report
  top=$(grep -E '^\| [0-9]+ \|' <<<"$output")
  [[ "$(sed -n 2p <<<"$top")" == '| 2 | `nixpkgs.lib/lib/modules.nix:404 (primop seq)` | 6 | 15.4% |' ]]
  [[ "$(sed -n 3p <<<"$top")" == '| 3 | `nix/checks/default.nix:87` | 2 | 5.1% |' ]]
  [[ "$(sed -n 4p <<<"$top")" == '| 4 | `nix/checks/default.nix:87 (primop import)` | 2 | 5.1% |' ]]

  printf '/r/a.nix:1:1 1\n/r/b.nix:2:2; 9\n' >"$BATS_TEST_TMPDIR/empty-leaf.folded"
  run bash "$EVAL_PROFILE_TOP_SH" "$BATS_TEST_TMPDIR/empty-leaf.folded" /r
  [ "$status" -eq 0 ]
  top=$(grep -E '^\| [0-9]+ \|' <<<"$output")
  [[ "$(sed -n 1p <<<"$top")" == '| 1 | `` | 9 | 90.0% |' ]]
}

@test "the first table is cut at 15 rows" {
  report
  [ "$(grep -cE '^\| [0-9]+ \|' <<<"$output")" -eq 15 ]
  [[ "$output" != *'lib/f9.nix'* ]]
}

@test "the per-file table sums rows, primop rows counting toward their file" {
  report
  files=${output#*'## Self samples by file'}
  [[ "$files" == *'| `nixpkgs/lib/attrsets.nix` | 9 | 23.1% |'* ]]
  [[ "$files" == *'| `nixpkgs.lib/lib/modules.nix` | 8 | 20.5% |'* ]]
  [[ "$files" == *'| `nix/checks/default.nix` | 4 | 10.3% |'* ]]
}

@test "the repo root defaults to the working directory" {
  mkdir "$BATS_TEST_TMPDIR/repo"
  printf '%s/a.nix:3:1 4\n' "$BATS_TEST_TMPDIR/repo" >"$BATS_TEST_TMPDIR/p.folded"
  cd "$BATS_TEST_TMPDIR/repo"
  run bash "$EVAL_PROFILE_TOP_SH" "$BATS_TEST_TMPDIR/p.folded"
  [ "$status" -eq 0 ]
  [[ "$output" == *'| 1 | `a.nix:3` | 4 | 100.0% |'* ]]
}
