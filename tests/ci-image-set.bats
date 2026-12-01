#!/usr/bin/env bats
# Issue #7724: .github/scripts/ci-image-set.sh prints the named image check
# group as installables for `nix build --stdin`. `nix` is a PATH stub that
# replays fixture JSON for the two attrs the script evaluates: the group
# (legacyPackages.<system>.checks-image-set-names) and checks.<system>'s names.

bats_require_minimum_version 1.5.0

# A PATH stub run by the interpreter running bats: a sandboxed build has no
# /usr/bin/env for an env shebang.
stub() { { printf "#!%s\n" "$BASH"; cat; } >"$STUBS/$1"; }

setup() {
  CI_IMAGE_SET_SH="${CI_IMAGE_SET_SH:-$BATS_TEST_DIRNAME/../.github/scripts/ci-image-set.sh}"
  STUBS="$BATS_TEST_TMPDIR/stubs"
  mkdir -p "$STUBS"
  export NIX_ARGV="$BATS_TEST_TMPDIR/nix.argv"
  export GROUP_JSON='["zeta-image","alpha-image"]'
  export CHECKS_JSON='["alpha-image","other","zeta-image"]'
  : >"$NIX_ARGV"
  PATH="$STUBS:$PATH"

  stub nix <<'STUB'
printf '%s\n' "$*" >>"$NIX_ARGV"
case "$*" in
  *checks-image-set-names*) printf '%s\n' "$GROUP_JSON" ;;
  *) printf '%s\n' "$CHECKS_JSON" ;;
esac
STUB
  chmod +x "$STUBS"/*
}

@test "prints the group as sorted installables" {
  run --separate-stderr bash "$CI_IMAGE_SET_SH" x86_64-linux
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '.#checks.x86_64-linux.%s\n' alpha-image zeta-image)" ]
}

@test "an empty group fails" {
  GROUP_JSON='[]' run --separate-stderr bash "$CI_IMAGE_SET_SH" x86_64-linux
  [ "$status" -ne 0 ]
  [[ "$stderr" == "ci-image-set:"*empty* ]]
  [ -z "$output" ]
}

@test "a listed check absent from checks.<system> fails and is named" {
  GROUP_JSON='["alpha-image","gone-a","gone-b"]' run --separate-stderr bash "$CI_IMAGE_SET_SH" x86_64-linux
  [ "$status" -ne 0 ]
  [[ "$stderr" == "ci-image-set:"* ]]
  [[ "$stderr" == *gone-a* ]]
  [[ "$stderr" == *gone-b* ]]
  [[ "$stderr" != *alpha-image* ]]
  [ -z "$output" ]
}

@test "a failing nix eval fails the script" {
  stub nix <<'STUB'
echo "error: boom" >&2
exit 1
STUB
  chmod +x "$STUBS"/*
  run --separate-stderr bash "$CI_IMAGE_SET_SH" x86_64-linux
  [ "$status" -ne 0 ]
  [ -z "$output" ]
}

@test "the group and the check names are read from the flake for the system" {
  run bash "$CI_IMAGE_SET_SH" aarch64-linux github:o/r
  [ "$status" -eq 0 ]
  grep -qF -- 'github:o/r#legacyPackages.aarch64-linux.checks-image-set-names' "$NIX_ARGV"
  grep -qF -- 'github:o/r#checks.aarch64-linux' "$NIX_ARGV"
  [[ "$output" == *"github:o/r#checks.aarch64-linux.alpha-image"* ]]
}

@test "bad arguments print usage and exit 2" {
  run --separate-stderr bash "$CI_IMAGE_SET_SH"
  [ "$status" -eq 2 ]
  [[ "$stderr" == *usage:* ]]
  run --separate-stderr bash "$CI_IMAGE_SET_SH" x86_64-linux . extra
  [ "$status" -eq 2 ]
}
