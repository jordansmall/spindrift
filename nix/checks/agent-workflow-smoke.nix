# Both hand-maintained control-plane workflow sets must reach the image build
# through the shared agent-setup composite and claim the issue first; this
# pins them (issue #1967). The GitHub set never sets `forge`, which keeps
# agent-setup's `gh api rate_limit` smoke test and `gh issue edit` claim.
# agent-research-close.yml claims no issue and builds no image, so it is in
# neither set; dispatch-labels.nix pins its label guard.
# Both sets must log to `.spindrift/logs/` (HostLogDirFor): a repo-root
# `logs/` is always empty (#3934). The Forgejo `comment: >-` copies of the
# recover-park and dispatch-blocked comments have drifted from the GitHub
# `--body` originals before (issue #4010), so their normalized text is pinned.
# `forgejo-label-swap-comment-safety`: the .forgejo workflows feed untrusted
# step outputs into the forgejo-label-swap composite's `comment:` input, safe
# only while action.yml passes it to label-swap.sh via env and the script
# encodes it with `jq --arg` (#4030). Only that one encoding line is pinned,
# not every use of `$comment` in label-swap.sh.
{ pkgs, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatMap
    concatStringsSep
    filter
    findFirst
    hasInfix
    hasSuffix
    removeSuffix
    replaceStrings
    splitString
    sublist
    trim
    ;
  inherit (pkgs.lib.lists) findFirstIndex;
  builtinsCompat = import ../../lib/builtins-compat.nix;
  setupSrc = builtins.readFile ../../.github/actions/agent-setup/action.yml;
  swapSrc = builtins.readFile ../../.github/actions/forgejo-label-swap/label-swap.sh;
  swapActionSrc = builtins.readFile ../../.github/actions/forgejo-label-swap/action.yml;
  githubWorkflows = {
    "agent-dispatch.yml" = builtins.readFile ../../.github/workflows/agent-dispatch.yml;
    "agent-recover.yml" = builtins.readFile ../../.github/workflows/agent-recover.yml;
    "agent-research.yml" = builtins.readFile ../../.github/workflows/agent-research.yml;
  };
  forgejoWorkflows = {
    "forgejo/agent-dispatch.yml" = builtins.readFile ../../.forgejo/workflows/agent-dispatch.yml;
    "forgejo/agent-recover.yml" = builtins.readFile ../../.forgejo/workflows/agent-recover.yml;
    "forgejo/agent-research.yml" = builtins.readFile ../../.forgejo/workflows/agent-research.yml;
  };

  setupHasSmoke = hasInfix "gh api rate_limit" setupSrc;
  setupForgeRoutes = hasInfix "inputs.forge != 'forgejo'" setupSrc;

  swapHitsForgejoRest = hasInfix "/api/v1/repos" swapSrc;

  swapCommentEnvLine = "SWAP_COMMENT: \${{ inputs.comment }}";
  swapCommentBoundViaEnv = hasInfix swapCommentEnvLine swapActionSrc;
  swapCommentOnlyInEnvBinding =
    !(hasInfix "inputs.comment" (replaceStrings [ swapCommentEnvLine ] [ "" ] swapActionSrc));
  swapCommentJsonEncoded = hasInfix "jq -n --arg b \"\$comment\"" swapSrc;
  # The step's only run: line, matched exactly — blocks a `${{ env.SWAP_COMMENT }}`
  # or `${{ inputs.comment }}` expression inlined into run:, a plain-scalar
  # continuation line, or an extra run step.
  swapRunLine = "run: bash \"\$GITHUB_ACTION_PATH/label-swap.sh\"\n";
  swapRunLineIsOnly =
    hasSuffix swapRunLine swapActionSrc && !hasInfix "run:" (removeSuffix swapRunLine swapActionSrc);

  wiresSetup = src: hasInfix "uses: ./.github/actions/agent-setup" src;

  githubMissingWire = filter (name: !wiresSetup githubWorkflows.${name}) (
    builtins.attrNames githubWorkflows
  );
  # A Codeberg runner has no `gh` and no api.github.com. A workflow that dropped
  # `forge: forgejo` would fall back onto the gh steps and fail on 401 before the
  # build; one that dropped the forgejo-label-swap claim would never take the issue.
  forgejoBroken = filter (
    name:
    let
      src = forgejoWorkflows.${name};
    in
    !(
      wiresSetup src
      && hasInfix "forge: forgejo" src
      && hasInfix "uses: ./.github/actions/forgejo-label-swap" src
    )
  ) (builtins.attrNames forgejoWorkflows);

  # Every agent workflow uploads its run logs. Any "logs/" left once the correct
  # dir is stripped out is a stale path, however it is quoted or prefixed.
  allWorkflows = githubWorkflows // forgejoWorkflows;
  badLogsDir = filter (
    name:
    let
      src = allWorkflows.${name};
    in
    !(
      hasInfix "path: .spindrift/logs/" src
      && !hasInfix "logs/" (replaceStrings [ ".spindrift/logs/" ] [ "" ] src)
    )
  ) (builtins.attrNames allWorkflows);
  # The strip above cannot see a `.spindrift/log/` typo in the marker path, so
  # pin the blocked-release step's test and read positively.
  badBlockedMarker =
    filter
      (
        name:
        let
          src = allWorkflows.${name};
        in
        !(hasInfix "-f .spindrift/logs/blocked.txt" src && hasInfix "cat .spindrift/logs/blocked.txt" src)
      )
      [
        "agent-dispatch.yml"
        "forgejo/agent-dispatch.yml"
      ];

  singleCapture =
    pattern: what: file: src:
    let
      matches = filter builtins.isList (builtins.split pattern src);
    in
    assert assertMsg (
      builtins.length matches == 1
    ) "expected exactly one ${what} in ${file}, found ${toString (builtins.length matches)}";
    builtins.head (builtins.head matches);

  # `[^"\\]`/`[^\n]*`, not `.*` (newline semantics differ across regex libs); the
  # `\n` must be a "" escape — a `''`-quoted string passes a literal `\` and `n`.
  # The `\\.` alternative keeps an escaped `\"` from ending the payload early.
  ghBody = singleCapture "--body \"(([^\"\\\\]|\\\\.)*)\"" "`--body \"…\"` payload";
  ghRecoverReason = singleCapture "RECOVER_REASON: ([^\n]*)" "`RECOVER_REASON:` env line";

  # GitHub shell-escapes backticks and double quotes as \` and \" inside a
  # `--body "…"` double-quoted string; undo both before comparing prose.
  unescapeShell = replaceStrings [ "\\`" "\\\"" ] [ "`" "\"" ];

  # Approximates YAML `>-` folding: join the block's lines with a single space,
  # trimming each. As in YAML, a blank line does not end the block; only the
  # first non-blank line shallower than the block's first non-blank line does.
  # Unlike YAML, a blank line folds to a space rather than a newline, so a
  # Forgejo-only paragraph break does not register as drift.
  fjComment =
    what: src:
    let
      splitOnMarker = builtins.split "comment: >-\n" src;
      markerMatches = filter builtins.isList splitOnMarker;
      rest =
        assert assertMsg (
          builtins.length markerMatches == 1
        ) "expected exactly one `comment: >-` in ${what}";
        builtins.elemAt splitOnMarker 2;
      lines = filter builtins.isString (builtins.split "\n" rest);
      indent = builtins.head (builtins.match "( *).*" (findFirst (l: trim l != "") "" lines));
      hasIndent = l: builtins.substring 0 (builtins.stringLength indent) l == indent;
      endIdx = findFirstIndex (l: trim l != "" && !hasIndent l) (builtins.length lines) lines;
    in
    concatStringsSep " " (map trim (sublist 0 endIdx lines));

  # Each row: the comment, the workflow basename both forges share, and the
  # substitutions lining up GitHub `--body` with Forgejo `comment: >-` prose.
  # The recover row reads its `to` from the GitHub env line, so the fallback
  # literal is pinned too; the dispatch row's `blockers` has no GitHub-side
  # expression, so its Forgejo expression is written out here.
  commentRows = [
    {
      name = "recover park comment";
      file = "agent-recover.yml";
      subst = [
        {
          from = "$RECOVER_REASON";
          to = ghRecoverReason "agent-recover.yml" githubWorkflows."agent-recover.yml";
        }
      ];
    }
    {
      name = "dispatch blocked-release comment";
      file = "agent-dispatch.yml";
      subst = [
        {
          from = "\${blockers}";
          to = "\${{ steps.blocked.outputs.blockers }}";
        }
      ];
    }
  ];

  # Forgejo folds a `comment: >-` block, so line breaks collapse to spaces;
  # fold GitHub's copy the same way before comparing.
  commentPairs = map (row: {
    inherit (row) name file;
    ghNorm = builtinsCompat.oneLine (
      replaceStrings (map (s: s.from) row.subst) (map (s: s.to) row.subst) (
        unescapeShell (ghBody row.file githubWorkflows.${row.file})
      )
    );
    fjNorm = builtinsCompat.oneLine (
      fjComment "forgejo/${row.file}" forgejoWorkflows."forgejo/${row.file}"
    );
  }) commentRows;
  commentMismatches = filter (p: p.ghNorm != p.fjNorm) commentPairs;

  # agent-setup freezes the initial installation token into GH_TOKEN for every
  # later step; the refresher only updates a file (issue #5259), so a shell
  # step that runs `gh` must re-read that file first. Scans workflow text only:
  # the gh calls inside the agent-setup composite run on the fresh token.
  # Steps are split on the `- name:` marker.
  rereadLine = ''GH_TOKEN=$(cat "$GH_APP_TOKEN_FILE")'';
  isGhCall = line: builtins.match "[[:space:]]*gh [a-z].*" line != null;
  staleTokenSteps =
    concatMap
      (
        name:
        map (step: "${name}: ${trim (builtins.head (splitString "\n" step))}") (
          filter (
            step:
            let
              lines = splitString "\n" step;
              ghIdx = findFirstIndex isGhCall null lines;
              rereadIdx = findFirstIndex (hasInfix rereadLine) null lines;
            in
            ghIdx != null && (rereadIdx == null || rereadIdx > ghIdx)
          ) (splitString "- name:" githubWorkflows.${name})
        )
      )
      (
        filter (name: hasInfix "gh-token-refresher" githubWorkflows.${name}) (
          builtins.attrNames githubWorkflows
        )
      );

  # The launcher exits 6 on any non-secret schema knob in its environment
  # (ADR 0020), so a workflow or composite action that writes one into a job
  # `env:` map or $GITHUB_ENV breaks every dispatch run at startup. The
  # gh-token-refresher once exported GH_TOKEN_REFRESH_FILE this way (#6623).
  knobNames = map (k: k.env) (
    filter (k: !(k.secret or false)) (builtins.attrValues (import ../../lib/env-schema.nix))
  );
  # A build step over just the workflow and action files, so it re-runs only
  # when one of them changes; the workflow text is never read at eval time.
  ciSrc = pkgs.lib.fileset.toSource {
    root = ../..;
    fileset = pkgs.lib.fileset.unions [
      (pkgs.lib.fileset.fileFilter (f: f.hasExt "yml" || f.hasExt "yaml") ../../.github/workflows)
      (pkgs.lib.fileset.fileFilter (f: f.hasExt "yml" || f.hasExt "yaml") ../../.forgejo/workflows)
      (pkgs.lib.fileset.fileFilter (
        f: f.name == "action.yml" || f.name == "action.yaml"
      ) ../../.github/actions)
    ];
  };
  knobScanner = pkgs.writeText "knob-env-scan.awk" ''
    BEGIN { while ((getline k < knobs) > 0) if (k != "") names[++n] = k }
    {
      for (i = 1; i <= n; i++) {
        k = names[i]
        if ($0 ~ ("^[[:space:]]*" k ":") \
            || $0 ~ ("echo \"" k "=") \
            || $0 ~ ("(^|[^A-Za-z0-9_])" k "=.*GITHUB_ENV")) {
          printf "%s:%d: %s\n", FILENAME, FNR, k; hits++
        }
      }
    }
    END { exit (hits > 0) }
  '';
  # Fixture lines run against the fake knob, so the table needs no real knob
  # and still proves the scanner can fail on each shape it guards.
  fakeKnob = "SPINDRIFT_FAKE_KNOB";
  knobRejects = [
    {
      slug = "env-key";
      line = "  ${fakeKnob}: x";
    }
    {
      slug = "echo-assignment";
      line = "run: echo \"${fakeKnob}=1\"";
    }
    {
      slug = "github-env-line";
      line = "printf '%s\\n' ${fakeKnob}=1 >> \"$GITHUB_ENV\"";
    }
    {
      slug = "github-env-line-start";
      line = "${fakeKnob}=1 >> $GITHUB_ENV";
    }
  ];
  knobAccepts = [
    {
      slug = "longer-name-key";
      line = "  ${fakeKnob}_OTHER: x";
    }
    {
      slug = "prefixed-name-github-env";
      line = "X${fakeKnob}=1 >> $GITHUB_ENV";
    }
    {
      slug = "plain-step-line";
      line = "      - run: echo hello";
    }
  ];
  fixtureScript =
    dir: cases:
    concatStringsSep "\n" (
      map (c: "printf '%s\\n' ${pkgs.lib.escapeShellArg c.line} > ${dir}/${c.slug}.yml") cases
    );
in
{
  agent-workflows-control-plane-wiring =
    assert assertMsg setupHasSmoke
      "agent-setup/action.yml is missing the `gh api rate_limit` smoke test — the rate-limit preflight was removed or renamed.";
    assert assertMsg setupForgeRoutes
      "agent-setup/action.yml no longer forge-routes on `inputs.forge != 'forgejo'` — the GitHub-only smoke/claim steps are no longer skippable, so the forgejo templates cannot reuse this action.";
    assert assertMsg swapHitsForgejoRest
      "forgejo-label-swap/label-swap.sh no longer drives the Forgejo REST label API (`/api/v1/repos`) — the forgejo claim/undo path is broken.";
    assert assertMsg (githubMissingWire == [ ])
      "github agent workflow(s) no longer call ./.github/actions/agent-setup, so they skip the rate-limit smoke test: ${concatStringsSep ", " githubMissingWire}";
    assert assertMsg (forgejoBroken == [ ])
      "forgejo agent workflow(s) do not reach the build via agent-setup with `forge: forgejo` and a forgejo-label-swap claim — they would fall back onto the gh-shaped smoke/claim and fail on api.github.com: ${concatStringsSep ", " forgejoBroken}";
    pkgs.runCommand "agent-workflows-control-plane-wiring" { } "touch $out";

  forgejo-label-swap-comment-safety =
    assert assertMsg swapCommentBoundViaEnv
      "forgejo-label-swap/action.yml no longer binds `comment` via `SWAP_COMMENT: \${{ inputs.comment }}` env, character for character — untrusted step outputs (recover-reason, blockers) reaching `comment:` need the env indirection, not a shell expansion. A reformatted but equally safe binding (e.g. quoted) also trips this; if intentionally changed, update this check rather than hunting a regression.";
    assert assertMsg swapCommentOnlyInEnvBinding
      "forgejo-label-swap/action.yml references `inputs.comment` outside the SWAP_COMMENT env binding — any other reference could expand the untrusted value into a script body (run:, a `with: script:`, ...); if it is a safe use such as an `if:` test, update this check.";
    assert assertMsg swapCommentJsonEncoded
      "forgejo-label-swap/label-swap.sh no longer JSON-encodes the comment with `jq -n --arg b \"\$comment\"` — an untrusted comment could break out of the request body.";
    assert assertMsg swapRunLineIsOnly
      "forgejo-label-swap/action.yml's only run: must be its last line, exactly `run: bash \"\$GITHUB_ACTION_PATH/label-swap.sh\"` — so no `\${{ }}` expression (env.SWAP_COMMENT, inputs['comment'], ...) reaches a shell; if intentionally changed, update this check.";
    pkgs.runCommand "forgejo-label-swap-comment-safety" { } "touch $out";

  agent-workflows-log-dir =
    assert assertMsg (badLogsDir == [ ])
      "agent workflow(s) do not upload `.spindrift/logs/` or still reference a stale `logs/` dir — the launcher writes to `.spindrift/logs/` (dispatch.HostLogDirFor, issue #3934): ${concatStringsSep ", " badLogsDir}";
    assert assertMsg (badBlockedMarker == [ ])
      "agent dispatch workflow(s) no longer test and read `.spindrift/logs/blocked.txt` — a dependency-blocked issue would never be released (issue #3934): ${concatStringsSep ", " badBlockedMarker}";
    pkgs.runCommand "agent-workflows-log-dir" { } "touch $out";

  agent-workflows-comment-parity =
    assert assertMsg (commentMismatches == [ ]) (
      concatStringsSep "; " (
        map (
          p:
          "${p.name} drifted between .github/workflows/${p.file} and .forgejo/workflows/${p.file} (issue #4010): github=\"${p.ghNorm}\" forgejo=\"${p.fjNorm}\""
        ) commentMismatches
      )
    );
    pkgs.runCommand "agent-workflows-comment-parity" { } "touch $out";

  agent-workflows-refresh-reread =
    assert assertMsg (staleTokenSteps == [ ])
      "GitHub agent workflow step(s) run `gh` without first re-reading $GH_APP_TOKEN_FILE — agent-setup froze GH_TOKEN at job start, so once the ~1h installation token expires the call 401s (issue #5259): ${concatStringsSep ", " staleTokenSteps}";
    pkgs.runCommand "agent-workflows-refresh-reread" { } "touch $out";

  agent-workflows-no-knob-env =
    assert assertMsg (knobNames != [ ])
      "lib/env-schema.nix yields no non-secret knobs — the agent-workflows-no-knob-env scan would pass vacuously.";
    pkgs.runCommand "agent-workflows-no-knob-env" { } ''
      scan() { awk -v knobs="$1" -f ${knobScanner} "''${@:2}"; }

      echo ${fakeKnob} > fake-knobs
      mkdir reject accept
      ${fixtureScript "reject" knobRejects}
      ${fixtureScript "accept" knobAccepts}

      # An always-reject or always-accept scanner would pass the real tree
      # silently, so name every fixture it gets wrong at once.
      wrong=""
      for f in reject/*.yml; do
        if scan fake-knobs "$f" > /dev/null; then wrong="$wrong accepted:$(basename "$f" .yml)"; fi
      done
      for f in accept/*.yml; do
        if ! scan fake-knobs "$f" > /dev/null; then wrong="$wrong rejected:$(basename "$f" .yml)"; fi
      done
      [ -z "$wrong" ] || { echo "knob scanner misjudges fixture(s):$wrong" >&2; exit 1; }

      work=$PWD
      printf '%s\n' ${concatStringsSep " " (map pkgs.lib.escapeShellArg knobNames)} > knobs
      cd ${ciSrc}
      scan "$work/knobs" $(find .github .forgejo \( -name '*.yml' -o -name '*.yaml' \) | sort) > "$work/real.out" || {
        echo "workflow or action file(s) set a non-secret schema knob (line heuristic: an \`env:\` key, \`echo \"KNOB=\`, or \`KNOB=\` on a \$GITHUB_ENV line) — the launcher exits 6 on it (ADR 0020, #6623); pass a flag instead, or rename a plumbing variable:" >&2
        cat "$work/real.out" >&2
        exit 1
      }
      touch $out
    '';
}
