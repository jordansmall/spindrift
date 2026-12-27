# Update-mode regenerator for the Go-test goldens (issue #2951): prompt
# assembly, `spindrift stats`, the Digest corpora (the digestkit's own and
# each Chore's), the Ecosystem corpora, the Jira wiki-markup goldens, the
# daemon contract and report pipe fixtures, the demand record and golden
# queues, and the doctor runtime-only fixture. It runs the Go golden tests
# (cmd/launcher/internal/promptassembly/golden_integration_test.go,
# cmd/launcher/stats_test.go, cmd/launcher/stats_by_test.go,
# cmd/launcher/stats_reverts_test.go, cmd/launcher/stats_churn_test.go,
# cmd/launcher/internal/driver/bundle/referencedocs_test.go,
# cmd/launcher/internal/daemon/contract_fixture_test.go,
# cmd/launcher/internal/report/pipe_fixture_test.go,
# cmd/launcher/demand_fixture_test.go, cmd/launcher/demand_golden_test.go,
# cmd/launcher/doctor_runtime_only_fixture_test.go,
# cmd/launcher/internal/ecosystem/<ecosystem>/corpus_test.go,
# cmd/launcher/internal/ecosystemtest/ecosystemtest_test.go,
# cmd/launcher/internal/digestkit/digestkit_test.go,
# connectors/jira/wikimarkup_test.go,
# cmd/launcher/internal/<chore>/digest_corpus_test.go) with
# UPDATE_GOLDENS=1 (no Driver's Pass-log corpus is regenerated: each
# Driver's Connector owns its corpus and refuses UPDATE_GOLDENS), which flips
# their compare helpers from fail to overwrite. Separate from nix/regen.nix's
# regen verb because these goldens are the output of running the test, not a
# pure render of a Nix value.
{ pkgs, fixtures }:
let
  buildConstants = import ../lib/build-constants.nix;
  # Same derivation as nix/checks/default.nix's launcherGoModules (identical
  # attrs), so a regen run reuses the vendor tree the checks already built.
  launcherGoModules =
    (pkgs.buildGoModule {
      pname = "spindrift-launcher-modules";
      version = "0";
      src = ../cmd/launcher;
      vendorHash = buildConstants.launcherVendorHash;
    }).goModules;
  jira = (import ../connectors/jira).lib.connector { core = import ../core; };
in
pkgs.writeShellApplication {
  name = "regen-goldens";
  runtimeInputs = [
    pkgs.go
    pkgs.git
    pkgs.coreutils
  ];
  text = ''
    root="$(git rev-parse --show-toplevel)"
    if [ ! -f "$root/lib/env-schema.nix" ]; then
      echo "regen-goldens: $root doesn't look like the spindrift repo (no lib/env-schema.nix); refusing to write" >&2
      exit 1
    fi

    scratch="$(mktemp -d)"
    trap 'chmod -R +w "$scratch"; rm -rf "$scratch"' EXIT
    export TMPDIR="$scratch"

    # The vendor tree has to sit inside the module, and the invoking checkout
    # has none, so run the test from a copy of the module. The tests read
    # ../../templates, ../../docs, ../../dashboard and ../../contracts relative to the module,
    # so those four are symlinks back into the checkout. So are the module's
    # own testdata/golden, the promptassembly goldens
    # (internal/promptassembly/testdata/prompt-assembly-golden), each Digest corpus
    # (internal/*/testdata/digest, plus the digestkit's own testdata/corpus),
    # every Ecosystem corpus (internal/ecosystem{/*,test}/testdata/corpus),
    # and the Jira Connector's wiki-markup goldens (connectors/jira/testdata/wikimarkup),
    # so goldens written through them land in the repo.
    mkdir -p "$scratch/src/cmd"
    cp -r "$root/cmd/launcher" "$scratch/src/cmd/launcher"
    chmod -R +w "$scratch/src"
    cp -r ${launcherGoModules} "$scratch/src/cmd/launcher/vendor"
    ln -s "$root/templates" "$scratch/src/templates"
    ln -s "$root/docs" "$scratch/src/docs"
    # The whole dashboard dir, not its contract fixture: TestContractFixture
    # RemoveAlls that fixture, which would delete a symlink to it, not the files.
    ln -s "$root/dashboard" "$scratch/src/dashboard"
    ln -s "$root/contracts" "$scratch/src/contracts"
    rm -rf "$scratch/src/cmd/launcher/testdata/golden"
    ln -s "$root/cmd/launcher/testdata/golden" "$scratch/src/cmd/launcher/testdata/golden"
    golden_dir=internal/promptassembly/testdata/prompt-assembly-golden
    rm -rf "$scratch/src/cmd/launcher/$golden_dir"
    ln -s "$root/cmd/launcher/$golden_dir" "$scratch/src/cmd/launcher/$golden_dir"

    # The Digest corpora: any package with a testdata/digest
    # directory is a Chore's corpus, so a new records Chore is picked up
    # without touching this file.
    digest_pkgs=()
    for corpus in "$root"/cmd/launcher/internal/*/testdata/digest; do
      [ -d "$corpus" ] || continue
      rel="''${corpus#"$root"/cmd/launcher/}"
      rm -rf "$scratch/src/cmd/launcher/$rel"
      ln -s "$corpus" "$scratch/src/cmd/launcher/$rel"
      digest_pkgs+=("./''${rel%/testdata/digest}")
    done
    if [ "''${#digest_pkgs[@]}" -eq 0 ]; then
      echo "regen-goldens: no Digest corpus found under cmd/launcher/internal/*/testdata/digest" >&2
      exit 1
    fi
    kit_corpus=cmd/launcher/internal/digestkit/testdata/corpus
    rm -rf "$scratch/src/$kit_corpus"
    ln -s "$root/$kit_corpus" "$scratch/src/$kit_corpus"
    # Symlinked, not copied: ecosystemtest.Run also deletes goldens for stages a
    # row skips, and a copy would lose those deletions with the scratch tree.
    # Only ecosystemtest is named; every ecosystem package
    # (internal/ecosystem/<name>) carries its own corpus, found by glob so a new
    # ecosystem is picked up without touching this file.
    eco_pkgs=(./internal/ecosystemtest)
    eco_corpora=(
      cmd/launcher/internal/ecosystemtest/testdata/corpus
    )
    for corpus in "$root"/cmd/launcher/internal/ecosystem/*/testdata/corpus; do
      [ -d "$corpus" ] || continue
      rel="''${corpus#"$root"/}"
      eco_corpora+=("$rel")
      pkg="''${rel#cmd/launcher/}"
      eco_pkgs+=("./''${pkg%/testdata/corpus}")
    done
    for eco_corpus in "''${eco_corpora[@]}"; do
      if [ ! -d "$root/$eco_corpus" ]; then
        echo "regen-goldens: no Ecosystem corpus found at $eco_corpus" >&2
        exit 1
      fi
      rm -rf "$scratch/src/$eco_corpus"
      ln -s "$root/$eco_corpus" "$scratch/src/$eco_corpus"
    done
    # The jira Connector's goldens: its module sits beside a symlinked sdk (go.mod
    # replaces spindrift.dev/sdk with ../../sdk) and reads testdata/wikimarkup
    # through a symlink back into the checkout.
    jira_goldens=connectors/jira/testdata/wikimarkup
    ln -s "$root/sdk" "$scratch/src/sdk"
    mkdir -p "$scratch/src/connectors"
    cp -r "$root/connectors/jira" "$scratch/src/connectors/jira"
    chmod -R +w "$scratch/src/connectors/jira"
    rm -rf "$scratch/src/$jira_goldens"
    ln -s "$root/$jira_goldens" "$scratch/src/$jira_goldens"
    # Every other Connector contributes only its prompt fragments
    # (repopath.MergedPromptsDir globs ../../connectors/*/fragments). Copied, not
    # linked: copyTree's WalkDir does not follow a symlinked root.
    for fragments in "$root"/connectors/*/fragments; do
      [ -d "$fragments" ] || continue
      name="$(basename "$(dirname "$fragments")")"
      [ -d "$scratch/src/connectors/$name" ] && continue
      mkdir -p "$scratch/src/connectors/$name"
      cp -r "$fragments" "$scratch/src/connectors/$name/fragments"
      chmod -R +w "$scratch/src/connectors/$name"
    done

    ${import ./checks/helpers/go-check-env.nix}
    ${import ./checks/helpers/hosted-connector-env.nix { inherit pkgs; }}
    export SPINDRIFT_SEAM_FIXTURES_DIR=${fixtures.seamFixtures}
    # The demand goldens reach forge.Fake, whose fixturebuild.ConnectorDir
    # otherwise runs `nix build` from a flake above the cwd; scratch has none.
    export SPINDRIFT_CONNECTOR_FIXTURES_DIR=${fixtures.connectorWasm}
    export UPDATE_GOLDENS=1

    cd "$scratch/src/cmd/launcher"
    go test -count=1 -tags integration -run '^TestPromptAssemblyGoldens$' ./internal/promptassembly
    # Selects by name: a new statsGolden caller must end in Golden or start
    # with By, or update mode silently skips it (issue #4861). The By prefix
    # also matches TestStats_ByDimensionsDocumented, which reads ../../docs,
    # hence the docs link above (issue #5248).
    go test -count=1 -run '^TestStats_(.*Golden|By.*)$' .
    go test -count=1 -run '^TestDigestCorpus$' "''${digest_pkgs[@]}"
    go test -count=1 -run '^TestRunReplaysCorpusIntoGoldens$' ./internal/digestkit
    go test -count=1 -run '^TestCorpus$' "''${eco_pkgs[@]}"
    (cd "$scratch/src/connectors/jira" && SPINDRIFT_BACKEND_CONNECTOR_ROUTES=${pkgs.lib.escapeShellArg (builtins.toJSON jira.routes)} GOFLAGS=-mod=mod GOPROXY=off go test -count=1 -run '^TestToWikiMarkup_Goldens$' .)
    go test -count=1 -run '^TestContractFixture$' ./internal/daemon
    go test -count=1 -run '^TestReportPipeFixture$' ./internal/report
    go test -count=1 -run '^(TestDemandRecordFixture|TestDemandReport_GoldenQueuesAgreeWithDispatch)$' .
    go test -count=1 -run '^TestDoctorRuntimeOnlyResultFixture$' .
    # Rewrites the generated spans in docs/reference.md (the docs link above).
    go test -count=1 -run '^TestReferenceDocs_GeneratedSpans$' ./internal/driver/bundle
  '';
}
