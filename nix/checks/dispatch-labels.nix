# The agent workflows hand-maintain their label literals in YAML, so a rename in
# lib/labels.nix could orphan a `gh issue edit --add-label` call unnoticed
# (issue #460). This is the registry -> workflows direction; the converse
# (every label the harness writes is in the registry) is a Go test,
# TestHarnessWrittenLabelsAreRegistered in cmd/launcher/internal/doctor.
#
# The workflow text is read in a build step, never at eval time (ADR 0085):
# Nix passes the registry in as arguments and the fileset lists exactly the
# files read, so the step re-runs only when one of them changes.
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatMap
    concatStringsSep
    escapeShellArg
    mapAttrsToList
    ;
  labels = import ../../lib/labels.nix;
  # agent-trigger and agent-recover-trigger are dispatch trigger vocabulary, not
  # user-tunable knobs, so they have no lib/env-schema.nix entry and are
  # anchored here against the workflows' own `if: github.event.label.name == '...'`
  # guards instead of a schema default. Every research literal is required too, but
  # only somewhere in each workflow set (GitHub and Forgejo), not necessarily in
  # agent-research.yml alone.
  requiredLabels =
    map (r: r.name) (labels.work ++ labels.research ++ labels.researchVerdicts) ++ labels.triggerOnly;

  # The GitHub set and the Forgejo Actions mirror (issue #1967) must anchor the
  # same vocabulary. Each set is scanned independently so a label present only
  # in one cannot mask its absence from the other.
  workflowDirs = {
    github = ".github/workflows";
    forgejo = ".forgejo/workflows";
  };
  setFiles = [
    "agent-dispatch.yml"
    "agent-recover.yml"
    "agent-research.yml"
  ];
  # Each file's own `if:` label guard, pinned per guard line: the literal
  # reappears dozens of times per file, so a file-wide token check survives the
  # guard pointing elsewhere. agent-research-close.yml is not a dispatch
  # trigger: the reject verdict is what fires the close, so its guard is pinned
  # to a verdict label, and renaming the verdict without the workflow would
  # leave rejected issues silently unclosed.
  guardLabels = {
    "agent-dispatch.yml" = "agent-trigger";
    "agent-recover.yml" = "agent-recover-trigger";
    "agent-research.yml" = "agent-research-trigger";
    "agent-research-close.yml" = "agent-research-reject";
  };
  guardExpectations = concatMap (
    dir:
    mapAttrsToList (file: label: {
      inherit label;
      path = "${dir}/${file}";
    }) guardLabels
  ) (builtins.attrValues workflowDirs);
  setPaths = mapAttrsToList (set: dir: {
    inherit set;
    paths = map (f: "${dir}/${f}") setFiles;
  }) workflowDirs;

  ciSrc = pkgs.lib.fileset.toSource {
    root = ../..;
    fileset = pkgs.lib.fileset.unions (
      map (p: ../.. + "/${p}") (
        pkgs.lib.unique (map (e: e.path) guardExpectations ++ concatMap (s: s.paths) setPaths)
      )
    );
  };

  # Blanks every character outside [a-z0-9-] and requires each label as an
  # exact token. A substring check would pin `agent-research` vacuously: it is a
  # prefix of other required labels, so any longer one still present keeps it
  # true after the standalone trigger usage is renamed away.
  tokenScanner = pkgs.writeText "label-tokens.awk" ''
    BEGIN { n = split(labels, want, " ") }
    {
      line = $0
      gsub(/[^a-z0-9-]/, " ", line)
      m = split(line, parts, " ")
      for (i = 1; i <= m; i++) seen[parts[i]] = 1
    }
    END {
      for (i = 1; i <= n; i++) if (!(want[i] in seen)) missing = missing " " want[i]
      if (missing != "") printf "%s: missing label literal(s):%s\n", set, missing
      exit (missing != "" ? 1 : 0)
    }
  '';
  # Any `if:` line mentioning github.event.label.name is a guard. Every
  # `== '<literal>'` on it must be the wanted label, and the reference count
  # must equal the literal count, so a `!=` or an unspaced `==` fails instead of
  # vanishing. Block-scalar (`if: >-`) guards put the reference on a later line
  # and are not seen.
  guardScanner = pkgs.writeText "label-guard.awk" ''
    index($0, "if:") && index($0, "github.event.label.name") {
      guards++
      line = $0
      refs = gsub(/github\.event\.label\.name/, "&", line)
      lits = 0; bad = 0; rest = $0
      while (match(rest, /github\.event\.label\.name == '[^']*'/)) {
        lit = substr(rest, RSTART, RLENGTH)
        sub(/^[^']*'/, "", lit); sub(/'$/, "", lit)
        lits++
        if (lit != want) bad = 1
        rest = substr(rest, RSTART + RLENGTH)
      }
      if (bad || refs != lits) {
        printf "%s:%d: guard must compare only to '%s': %s\n", FILENAME, FNR, want, $0
        fail = 1
      }
    }
    END {
      if (!guards) {
        printf "%s: no `if:` guard line mentioning github.event.label.name (want '%s')\n", FILENAME, want
        fail = 1
      }
      exit (fail ? 1 : 0)
    }
  '';

  intactGuard = "    if: github.event.label.name == 'agent-research-trigger'";
  # Each row names the scanner, its argument (wanted guard label, or the
  # required tokens), and the doctored text. Reject rows catch a scanner that
  # always accepts; accept rows pin a legitimate shape, so a scanner that
  # over-rejects fails on a named row rather than only on the real tree.
  # Every row must be judged as written.
  fixtures = [
    # Reading only the first guard line or first literal on a line would let
    # these through.
    {
      slug = "second-guard";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = ''
        ${intactGuard}
            if: github.event.label.name == 'agent-study'
      '';
    }
    {
      slug = "same-line-guard";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = "${intactGuard} || github.event.label.name == 'agent-study'";
    }
    # An `agent-*` label-shape filter would drop these and let the intact guard
    # carry the check.
    {
      slug = "non-agent-label-guard";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = ''
        ${intactGuard}
            if: github.event.label.name == 'ready-for-agent'
      '';
    }
    {
      slug = "same-line-non-agent-label-guard";
      scanner = "guard";
      arg = "agent-trigger";
      text = "    if: github.event.label.name == 'agent-trigger' || github.event.label.name == 'ready-for-agent'";
    }
    # A `!=` gate is no `== '<literal>'` comparison; a line filter keyed on the
    # exact `==` text never sees it.
    {
      slug = "negated-guard";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = ''
        ${intactGuard}
            if: github.event.label.name != 'agent-study'
      '';
    }
    # The literal pattern cannot parse it, so the intact literal must not carry
    # the line.
    {
      slug = "same-line-unparsed-guard";
      scanner = "guard";
      arg = "agent-trigger";
      text = "    if: github.event.label.name == 'agent-trigger' || github.event.label.name=='ready-for-agent'";
    }
    # A file-wide token check could not show this: bystander occurrences keep
    # the token present after only the guard line is renamed.
    {
      slug = "renamed-research-trigger";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = ''
        if: github.event.label.name == 'agent-study'
        - run: gh issue edit --add-label agent-research-trigger
      '';
    }
    {
      slug = "no-guard-line";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = "    - run: gh issue edit --add-label agent-research-trigger";
    }
    {
      slug = "research-rename";
      scanner = "tokens";
      arg = "agent-research-recommend";
      text = "gh issue edit --add-label agent-research-approved";
    }
    # Only compound agent-research-* labels, never the standalone token: a
    # substring check would wrongly pass where exact tokenization must reject.
    {
      slug = "tokenize-exact-match";
      scanner = "tokens";
      arg = "agent-research";
      text = ''
        agent-research-recommend
        agent-research-in-progress
        agent-research-failed
      '';
    }
    {
      slug = "intact-guard";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = intactGuard;
      accept = true;
    }
    # Only `if:` lines are guards; a bystander reference is not.
    {
      slug = "non-if-reference";
      scanner = "guard";
      arg = "agent-research-trigger";
      text = ''
        ${intactGuard}
              LABEL: ''${{ github.event.label.name }}
      '';
      accept = true;
    }
    {
      slug = "exact-token-among-longer";
      scanner = "tokens";
      arg = "agent-research";
      text = ''
        agent-research-recommend
        gh issue edit --add-label "agent-research"
      '';
      accept = true;
    }
  ];
  fixtureScript = concatStringsSep "\n" (
    map (f: "printf '%s\\n' ${escapeShellArg f.text} > fx/${f.slug}.yml") fixtures
  );
  judgeScript = concatStringsSep "\n" (
    map (
      f:
      "judge_fixture ${f.slug} ${f.scanner} ${escapeShellArg f.arg} ${
        if f.accept or false then "accept" else "reject"
      }"
    ) fixtures
  );
  treeScript = concatStringsSep "\n" (
    (map (
      s:
      "scan_tree tokens ${s.set} ${escapeShellArg (concatStringsSep " " requiredLabels)} ${concatStringsSep " " s.paths}"
    ) setPaths)
    ++ map (e: "scan_tree guard ${escapeShellArg e.label} ${e.path}") guardExpectations
  );
in
{
  dispatch-labels-pinned-in-workflows =
    assert assertMsg (requiredLabels != [ ] && guardExpectations != [ ])
      "dispatch-labels has no required labels or no guard expectations — the scan would pass vacuously.";
    pkgs.runCommand "dispatch-labels-pinned-in-workflows" { } ''
      tokens() { awk -v set="$1" -v labels="$2" -f ${tokenScanner} "''${@:3}"; }
      guard() { awk -v want="$1" -f ${guardScanner} "$2"; }
      scan_fixture() { kind=$1; arg=$2; shift 2; if [ "$kind" = tokens ]; then tokens fixture "$arg" "$@"; else guard "$arg" "$@"; fi; }

      mkdir fx
      ${fixtureScript}
      wrong=""
      judge_fixture() {
        if scan_fixture "$2" "$3" "fx/$1.yml" > /dev/null; then verdict=accept; else verdict=reject; fi
        [ "$verdict" = "$4" ] || wrong="$wrong $4-expected:$1"
      }
      ${judgeScript}
      [ -z "$wrong" ] || { echo "label scanners misjudge fixture(s):$wrong" >&2; exit 1; }

      work=$PWD
      cd ${ciSrc}
      failed=""
      scan_tree() {
        msg=$("$@") || { printf '%s\n' "$msg" >> "$work/scan_tree.out"; failed=1; }
      }
      ${treeScript}
      [ -z "$failed" ] || {
        echo "agent workflow label literal(s) disagree with lib/labels.nix — a schema, trigger-vocab, or research-label rename was not propagated to the workflows:" >&2
        cat "$work/scan_tree.out" >&2
        exit 1
      }
      touch $out
    '';
}
