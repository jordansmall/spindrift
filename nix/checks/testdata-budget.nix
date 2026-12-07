# Caps the total bytes of tracked files under any testdata/ directory (issue
# #7783), ADR 0077's second ratchet count. A git flake's source copy holds only
# tracked files, so the build-time sum counts tracked bytes; a symlink counts
# its link size, as git counts its blob.
{ pkgs, ... }:
let
  budget = 5715113;
in
{
  testdata-budget = pkgs.runCommand "testdata-budget" { } ''
    measure() { find "$1" -path '*/testdata/*' \( -type f -o -type l \) -printf '%s\n' | awk '{ s += $1 } END { print s + 0 }'; }
    within() {
      total=$(measure "$1")
      [ "$total" -le "$2" ] || {
        echo "tracked testdata is $total bytes, over its budget of $2; raise the budget in nix/checks/testdata-budget.nix" >&2
        return 1
      }
    }

    # The testdata file's 5 bytes and the symlink's 3 count; y sits outside
    # testdata.
    mkdir -p fx/a/testdata
    printf 'abcde' > fx/a/testdata/x
    ln -s abc fx/a/testdata/l
    printf 'abcdefghij' > fx/a/y

    if within fx 7 2> over.err; then echo "over-budget fixture accepted" >&2; exit 1; fi
    grep -q '8 bytes' over.err || { echo "overrun message lacks the total" >&2; cat over.err >&2; exit 1; }
    grep -q 'budget of 7' over.err || { echo "overrun message lacks the budget" >&2; cat over.err >&2; exit 1; }
    grep -q 'raise the budget' over.err || { echo "overrun message does not say to raise the budget" >&2; cat over.err >&2; exit 1; }
    within fx 8 || { echo "at-budget fixture rejected" >&2; exit 1; }

    within ${../..} ${toString budget}
    touch $out
  '';
}
