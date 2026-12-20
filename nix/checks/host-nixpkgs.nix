# `hostNixpkgs` (issue #8444) moves every program that runs on the host or in
# the Connector sandbox onto its own nixpkgs, with no Consumer overlays or
# config, while the Box image keeps the Consumer's. Eval-only: each marker
# overlay reaches buildGoModule, so a program built from a marked set changes
# drvPath. The Box and host sets carry different markers, so a program leaking
# from the wrong set shows in its drvPath.
{
  pkgs,
  nixpkgs,
  system,
  ...
}:
let
  inherit (pkgs.lib) assertMsg;
  markGoModule = var: _final: prev: {
    buildGoModule = args: prev.buildGoModule (args // { ${var} = "1"; });
  };
  boxMarker = markGoModule "SPINDRIFT_BOX_MARKER";
  # Pre-built instances in the slot mkHarness reads, not an importable
  # builtins.toFile: importing a generated file that names ${nixpkgs} fails
  # under the read-only eval of `nix flake check --no-build`.
  hostMarked.spindriftSharedInstances =
    pkgs.lib.genAttrs
      [
        system
        (import ../../lib/nixpkgs-shared.nix).linuxTwin.${system}
      ]
      (
        forSystem:
        import nixpkgs {
          system = forSystem;
          overlays = [ (markGoModule "SPINDRIFT_HOST_MARKER") ];
        }
      );
  mk = extra: import ../../lib/mkHarness.nix ({ inherit nixpkgs system; } // extra);
  plain = mk { };
  overlaid = mk { overlays = [ boxMarker ]; };
  hostOnly = mk { hostNixpkgs = hostMarked; };
  pinned = mk {
    overlays = [ boxMarker ];
    hostNixpkgs = hostMarked;
  };
  explicitNull = mk { hostNixpkgs = null; };

  drvsOf = h: {
    launcher = h.internals.launcherBin.drvPath;
    daemon = h.internals.daemonBin.drvPath;
    connectorHost = h.internals.connectorHostLinuxBin.drvPath;
    sandboxImage = h.internals.connectorSandboxImage.drvPath;
    launcherCurrency = h.packages.launcher-currency.drvPath;
    image = h.image.drvPath;
  };
  by = builtins.mapAttrs (_: drvsOf) {
    inherit
      plain
      overlaid
      hostOnly
      pinned
      ;
  };
  # Not the run document or the spindrift wrapper: both embed the image path.
  hostPrograms = [
    "launcher"
    "daemon"
    "connectorHost"
    "sandboxImage"
    "launcherCurrency"
  ];
in
{
  host-nixpkgs-leaves-host-programs-unoverlaid =
    assert assertMsg (
      by.overlaid.launcher != by.plain.launcher
    ) "the Box marker must reach the launcher when hostNixpkgs is unset, or this check is vacuous";
    assert assertMsg (by.overlaid.connectorHost != by.plain.connectorHost)
      "the Box marker must reach the Connector host when hostNixpkgs is unset, or this check is vacuous";
    assert assertMsg (by.pinned.launcher != by.plain.launcher) "hostNixpkgs must supply the launcher";
    assert assertMsg (
      by.pinned.connectorHost != by.plain.connectorHost
    ) "hostNixpkgs must supply the Connector host the sandbox runs";
    assert assertMsg (builtins.all (n: by.pinned.${n} == by.hostOnly.${n}) hostPrograms)
      "hostNixpkgs must keep Consumer overlays off every host program: ${
        builtins.toJSON (builtins.filter (n: by.pinned.${n} != by.hostOnly.${n}) hostPrograms)
      }";
    assert assertMsg (
      by.pinned.image == by.overlaid.image
    ) "hostNixpkgs must leave the Box image on the Consumer's overlaid set";
    assert assertMsg (
      by.pinned.image != by.plain.image
    ) "the Box image must carry the Consumer's overlay, or this check is vacuous";
    pkgs.runCommand "host-nixpkgs-leaves-host-programs-unoverlaid" { } "touch $out";

  host-nixpkgs-null-is-omitted =
    assert assertMsg (
      drvsOf explicitNull == by.plain
    ) "hostNixpkgs = null must produce the same derivations as omitting it";
    pkgs.runCommand "host-nixpkgs-null-is-omitted" { } "touch $out";
}
