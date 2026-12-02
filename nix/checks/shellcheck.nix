# Portable: lints the repo's bash scripts. Split from bats.nix, whose
# bats-shard-N checks are Linux-only (see linuxOnlyCheckNames in default.nix).
{ pkgs, ... }:
let
  bashHooks = import ../../lib/bash-hooks.nix;
in
{
  shellcheck =
    pkgs.runCommand "shellcheck"
      {
        nativeBuildInputs = [ pkgs.shellcheck ];
      }
      ''
        # The launcher scripts are body fragments (they reference the
        # nix-rendered preamble), so they are shellcheck'd by
        # writeShellApplication at build time, not standalone here.
        # -x follows the hooks' `source credential-vars-parse` (issue #5373),
        # which needs the hooks and the helper to share one store directory.
        shellcheck --shell=bash -x \
          ${../../agent/entrypoint.sh} \
          ${../../agent/format-transcript.sh} \
          ${pkgs.lib.concatMapStringsSep " " (s: "${../../agent}/${s}") bashHooks.scripts} \
          ${pkgs.lib.concatMapStringsSep " " (s: "${../../agent}/${s}") bashHooks.helpers} \
          ${../../ab-orchestrator.sh} \
          ${../../.github/actions/forgejo-label-swap/label-swap.sh} \
          ${../../.github/actions/forgejo-issue-close/close-issue.sh} \
          ${../../.github/scripts/ci-changes.sh} \
          ${../../.github/scripts/ci-ok.sh} \
          ${../../.github/scripts/ci-partition-checks.sh} \
          ${../../.github/scripts/ci-image-set.sh} \
          ${../../.github/scripts/eval-stats-render.sh} \
          ${../../.github/scripts/eval-probe.sh} \
          ${../../nix/gate.sh} \
          ${../../nix/connector-dev.sh} \
          ${../../nix/new-connector.sh} \
          ${../../.github/scripts/eval-profile-top.sh} \
          ${../../tests/fakes/runtime} \
          ${../../tests/fakes/gh} \
          ${../../tests/helper.bash}
        touch $out
      '';
}
