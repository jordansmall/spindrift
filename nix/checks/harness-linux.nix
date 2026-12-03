# Linux-only harness checks: the agent-closure and bwrap packages they assert on
# exist only under isLinux (its Check row's linuxOnly).
{
  pkgs,
  config,
  fixtures,
  system,
  ...
}:
let
  inherit (fixtures)
    harness
    bwrapHarness
    bwrapHarnessArgs
    minimalDirectArgs
    ;
  bakedSettingCheck = import ./helpers/baked-setting-check.nix;
  # The only run-document keys that may differ from the dogfood bwrap
  # harness's for a non-default Driver's twin (both are bwrap, so the runner
  # itself never differs). The artifacts all derive from the Driver, its Roster
  # and imageAttrName; the settings are the daemon app names, the model, and
  # the claude-only EFFORT that a non-default Driver drops.
  commonAllowedDiff = [
    "artifacts.AGENT_ENV"
    "artifacts.AGENT_ENV_DRV"
    "artifacts.AGENT_FILES"
    "artifacts.AGENT_FILES_DRV"
    "artifacts.DRIVER"
    "artifacts.DRIVER_SESSION_CACHE_DIR"
    "artifacts.DRIVER_SKILLS_DIR"
    "artifacts.DRIVER_VERSION"
    "artifacts.FLAKE_IMAGE_ATTR"
    "artifacts.IMAGE_TAG"
    "artifacts.ROLE_MODELS"
    "settings.DAEMON_APP"
    "settings.DAEMON_SELF_APP"
    "settings.EFFORT"
    "settings.MODEL"
  ];
  bwrapDriverTwinWiring =
    {
      name,
      issue,
      twin,
      closure,
      allowedDiff,
    }:
    let
      inherit (pkgs.lib) assertMsg;
      appNames = [
        name
        "${name}-daemon"
      ];
    in
    assert builtins.all (
      app:
      assertMsg (config.apps ? ${app})
        "flake.nix must expose apps.${app} at the top level (issue ${issue}), got top-level app names: ${builtins.toJSON (builtins.attrNames config.apps)}"
      && assertMsg (
        config.apps.${app}.type == "app"
      ) "flake.nix's top-level apps.${app} must be a real app, got: ${builtins.toJSON config.apps.${app}}"
    ) appNames;
    assert assertMsg (config.packages ? ${closure})
      "flake.nix must expose packages.${closure} at the top level (issue ${issue}) so the twin's FLAKE_IMAGE_ATTR resolves, got top-level package names: ${builtins.toJSON (builtins.attrNames config.packages)}";
    pkgs.runCommand "${name}-app-wiring"
      {
        nativeBuildInputs = [ pkgs.jq ];
        twinDoc = twin.internals.runInputDocumentFile;
        dogfoodDoc = fixtures.dogfoodBwrapHarness.internals.runInputDocumentFile;
        allowedDiff = builtins.toJSON allowedDiff;
      }
      ''
        ${bakedSettingCheck}
        jq -n --slurpfile a "$dogfoodDoc" --slurpfile b "$twinDoc" '
          def differing($x; $y):
            [($x + $y) | keys_unsorted[] | select(. as $k | $x[$k] != $y[$k])];
          [ $a[0] | keys[] as $s | differing(.[$s]; $b[0][$s])[] | $s + "." + . ] | sort' > got.json
        check '.#${name}' DAEMON_APP "$twinDoc"
        check '.#${name}-daemon' DAEMON_SELF_APP "$twinDoc"
        if ! jq -e --argjson want "$allowedDiff" '. == ($want | sort)' got.json >/dev/null; then
          echo "twin run document differs from the dogfood bwrap harness's in unexpected keys: $(cat got.json); want exactly $allowedDiff" >&2
          exit 1
        fi
        touch $out
      '';
in
{
  # Ties the FLAKE_IMAGE_ATTR lib/preambles.nix bakes from a bwrap harness's
  # default `imageAttrName` (lib/runners/bwrap.nix, `agent-closure`) to the
  # package mkHarness.nix registers under that name. The first assert trips on
  # a rename of that row's `imageAttrName`, the shell compare on drift between
  # baked and registered names, which would leave Probe on the
  # isImageAttrMissing path (bug #2667).
  mkharness-agent-closure-package =
    let
      inherit (pkgs.lib) assertMsg;
    in
    assert assertMsg (bwrapHarness.packages ? agent-closure)
      "a bwrap harness must expose packages.agent-closure (issue #2667), got: ${builtins.toJSON (builtins.attrNames bwrapHarness.packages)}";
    assert assertMsg (!(harness.packages ? agent-closure))
      "an OCI harness must not expose packages.agent-closure, got: ${builtins.toJSON (builtins.attrNames harness.packages)}";
    pkgs.runCommand "mkharness-agent-closure-package"
      {
        runDoc = bwrapHarness.internals.runInputDocumentFile;
        packageNames = builtins.toJSON (builtins.attrNames bwrapHarness.packages);
      }
      ''
        attr=$(grep -o '"FLAKE_IMAGE_ATTR":"[^"]*"' "$runDoc" | sed -e 's/.*:"//' -e 's/"$//')
        name=''${attr##*.}
        case "$packageNames" in
          *"\"$name\""*) : ;;
          *)
            echo "runArtifacts baked FLAKE_IMAGE_ATTR=$attr naming package '$name', but bwrap harness packages are: $packageNames" >&2
            exit 1
            ;;
        esac
        touch $out
      '';

  # A second Harness in one flake needs its own output attribute (ADR 0064,
  # issue #5049); the baked freshness probe must follow that name, never the
  # default, or Probe would realize the first Harness's image.
  mkharness-image-attr-name =
    let
      inherit (pkgs.lib) assertMsg;
      ociNamed = import ../../lib/mkHarness.nix (
        minimalDirectArgs // { imageAttrName = "agent-image-test"; }
      );
      bwrapNamed = import ../../lib/mkHarness.nix (
        bwrapHarnessArgs // { imageAttrName = "agent-closure-test"; }
      );
      names = h: builtins.toJSON (builtins.attrNames h.packages);
    in
    assert assertMsg (
      ociNamed.packages ? agent-image-test
    ) "an OCI harness must expose its image under imageAttrName, got: ${names ociNamed}";
    assert assertMsg (!(ociNamed.packages ? agent-image))
      "an OCI harness with a custom imageAttrName must not also expose agent-image, got: ${names ociNamed}";
    assert assertMsg (
      bwrapNamed.packages ? agent-closure-test
    ) "a bwrap harness must expose its closure under imageAttrName, got: ${names bwrapNamed}";
    assert assertMsg (!(bwrapNamed.packages ? agent-closure))
      "a bwrap harness with a custom imageAttrName must not also expose agent-closure, got: ${names bwrapNamed}";
    assert assertMsg (
      !(builtins.tryEval
        (import ../../lib/mkHarness.nix (minimalDirectArgs // { imageAttrName = "spindrift"; })).packages
      ).success
    ) "an imageAttrName colliding with a built-in package must be rejected";
    assert assertMsg (
      !(builtins.tryEval
        (import ../../lib/mkHarness.nix (
          minimalDirectArgs // { imageAttrName = "connector-sandbox-image"; }
        )).packages
      ).success
    ) "an imageAttrName colliding with the connector sandbox image must be rejected";
    pkgs.runCommand "mkharness-image-attr-name"
      {
        ociDoc = ociNamed.internals.runInputDocumentFile;
        bwrapDoc = bwrapNamed.internals.runInputDocumentFile;
      }
      ''
        ${bakedSettingCheck}
        check '.#packages.${system}.agent-image-test' FLAKE_IMAGE_ATTR "$ociDoc"
        check '.#packages.${system}.agent-closure-test' FLAKE_IMAGE_ATTR "$bwrapDoc"
        touch $out
      '';

  # Nothing else pins that the agent-closure linkFarm bundles BOTH sub-closures.
  # Dropping the "env" or "files" entry from lib/mkHarness.nix's linkFarm call
  # would narrow the bwrap freshness signal to one dimension while every other
  # check stayed green, since mkharness-agent-closure-package above resolves
  # only the package name, never its contents.
  mkharness-agent-closure-bundles-both =
    pkgs.runCommand "mkharness-agent-closure-bundles-both"
      {
        agentClosure = bwrapHarness.packages.agent-closure;
        runDoc = bwrapHarness.internals.runInputDocumentFile;
      }
      ''
        agentFiles=$(grep -o '"AGENT_FILES":"[^"]*"' "$runDoc" | sed -e 's/.*:"//' -e 's/"$//')
        agentEnv=$(grep -o '"AGENT_ENV":"[^"]*"' "$runDoc" | sed -e 's/.*:"//' -e 's/"$//')

        for pair in "files:$agentFiles" "env:$agentEnv"; do
          entry=''${pair%%:*}
          want=''${pair#*:}
          got=$(readlink -f "$agentClosure/$entry")
          if [ "$got" != "$want" ]; then
            echo "agent-closure linkFarm entry '$entry' resolves to $got, want $want (the run document's AGENT_''${entry^^})" >&2
            exit 1
          fi
        done
        touch $out
      '';

  # Neither check above would catch a `prefetch`-only regression, and that is
  # still a Box-behavior change freshness must detect (issue #2954;
  # runArtifacts in lib/runners/bwrap.nix is where `prefetch` reaches the bwrap
  # Box as BAKED_PREFETCH). An A/B twin differing only in `prefetch` must give a
  # different agent-closure path, and that entry must hold the Box's own string.
  mkharness-agent-closure-tracks-prefetch =
    let
      inherit (pkgs.lib) assertMsg;
      prefetchHarness = import ../../lib/mkHarness.nix (
        bwrapHarnessArgs // { prefetch = "issue-2954-prefetch-probe"; }
      );
    in
    assert assertMsg
      (bwrapHarness.packages.agent-closure.outPath != prefetchHarness.packages.agent-closure.outPath)
      "two bwrap harnesses differing only in `prefetch` must produce different packages.agent-closure output paths (issue #2954), got the same path for both: ${bwrapHarness.packages.agent-closure.outPath}";
    pkgs.runCommand "mkharness-agent-closure-tracks-prefetch"
      {
        agentClosure = prefetchHarness.packages.agent-closure;
        runDoc = prefetchHarness.internals.runInputDocumentFile;
      }
      ''
        bakedPrefetch=$(grep -o '"BAKED_PREFETCH":"[^"]*"' "$runDoc" | sed -e 's/.*:"//' -e 's/"$//')
        # $() strips trailing newlines, so this is only a sound byte-exact
        # compare because pkgs.writeText emits none for this fixture's
        # literal (no trailing "\n" in the `prefetch` string passed in).
        got=$(cat "$agentClosure/prefetch")
        if [ "$got" != "$bakedPrefetch" ]; then
          echo "agent-closure linkFarm entry 'prefetch' contains $got, want $bakedPrefetch (the run document's BAKED_PREFETCH)" >&2
          exit 1
        fi
        touch $out
      '';

  # Pins the wiring the bwrap dogfood loop needs end-to-end (issue #2672):
  # flake.nix exposes the dogfood-bwrap app at the top level, and
  # freshness's Probe resolves FLAKE_IMAGE_ATTR against the flake's TOP-LEVEL
  # `packages.<system>`, not a harness's own attrset. Re-scoping agent-closure
  # to the local attrset would leave mkharness-agent-closure-package green
  # anyway.
  dogfood-bwrap-app-wiring =
    let
      inherit (pkgs.lib) assertMsg;
    in
    assert assertMsg (config.apps ? dogfood-bwrap)
      "flake.nix must expose apps.dogfood-bwrap at the top level (issue #2672) so `nix run .#dogfood-bwrap` actually resolves, got top-level app names: ${builtins.toJSON (builtins.attrNames config.apps)}";
    assert assertMsg (config.apps.dogfood-bwrap.type == "app")
      "flake.nix's top-level apps.dogfood-bwrap must be a real app, got: ${builtins.toJSON config.apps.dogfood-bwrap}";
    assert assertMsg (config.packages ? agent-closure)
      "flake.nix must expose packages.agent-closure at the top level (issue #2672) so FLAKE_IMAGE_ATTR=.#packages.<system>.agent-closure actually resolves, got top-level package names: ${builtins.toJSON (builtins.attrNames config.packages)}";
    # RUNNER_KIND=bwrap is already pinned by mkharness-defaults in
    # equivalence.nix. The eval-time asserts are this check's whole content; the
    # derivation exists only to give it a buildable output.
    pkgs.runCommand "dogfood-bwrap-app-wiring" { } "touch $out";

  # The pi Driver's bwrap twin of the dogfood harness (issue #6064):
  # flake.nix's dogfood-bwrap-pi / dogfood-bwrap-pi-daemon apps and the
  # top-level agent-closure-pi package are fed from
  # fixtures.dogfoodBwrapPiHarness.
  dogfood-bwrap-pi-app-wiring = bwrapDriverTwinWiring {
    name = "dogfood-bwrap-pi";
    issue = "#6064";
    twin = fixtures.dogfoodBwrapPiHarness;
    closure = "agent-closure-pi";
    # pi's row declares no bash-timeout variable, so the key drops as well.
    allowedDiff = commonAllowedDiff ++ [ "settings.DRIVER_BASH_TIMEOUT_MS" ];
  };

  # The opencode Driver's self-hosted bwrap twin (issue #6050). It keeps
  # opencode's own bash timeout and skills dir, so those keys match the
  # dogfood harness's.
  dogfood-bwrap-opencode-local-app-wiring = bwrapDriverTwinWiring {
    name = "dogfood-bwrap-opencode-local";
    issue = "#6050";
    twin = fixtures.dogfoodBwrapOpencodeLocalHarness;
    closure = "agent-closure-opencode-local";
    allowedDiff = pkgs.lib.remove "artifacts.DRIVER_SKILLS_DIR" commonAllowedDiff;
  };
}
