# The oci runner row: data plus the env knobs it owns (issue #5686, ADR 0068).
# The registry (./default.nix) documents the fields and fixes this row's order;
# lib/row-knobs.nix folds `knobs` into lib/env-schema.nix.
# "rancher" is an alias for Rancher Desktop's containerd mode (ADR 0027).
{
  name = "oci";
  goName = "OCI";
  runtimes = [
    "podman"
    "docker"
    "rancher"
  ];
  artifact = "oci-image";
  # The flake package the Harness exposes this family's artifact under by default.
  imageAttrName = "agent-image";
  networkModes = [
    "open"
    "no-host-loopback"
    "none"
    "host"
  ];
  # Settings this family ignores (index.nix adds the other rows' knobs). A
  # network mode listed per runtime is accepted but renders no flag, or the
  # runtime's own default, so it does not do what its name says there.
  unhonoured = {
    settings = [ ];
    networkModes = {
      podman = [ "host" ];
      docker = [
        "no-host-loopback"
        "host"
      ];
      rancher = [
        "no-host-loopback"
        "host"
      ];
    };
  };

  # The run-document keys only this family renders (ADR 0069 decision 7); the
  # shared keys live in lib/preambles.nix. The build-time vars let
  # EnsureReady build a missing image on demand at `run`.
  runArtifacts =
    {
      flakeImageAttr,
      connectorSandboxFlakeAttr,
      imagePath,
      imageHash,
      imageName,
      imageDrv,
      connectorSandboxImagePath,
      connectorSandboxImageTag,
      connectorSandboxImageDrv,
      nixBuilderImage,
      builderFallback,
      ...
    }:
    {
      FLAKE_IMAGE_ATTR = flakeImageAttr;
      IMAGE_ARCHIVE = imagePath;
      IMAGE_TAG = "${imageName}:${imageHash}";
      IMAGE_DRV = imageDrv;
      CONNECTOR_SANDBOX_IMAGE_ARCHIVE = connectorSandboxImagePath;
      CONNECTOR_SANDBOX_IMAGE_TAG = connectorSandboxImageTag;
      CONNECTOR_SANDBOX_IMAGE_DRV = connectorSandboxImageDrv;
      CONNECTOR_SANDBOX_FLAKE_ATTR = connectorSandboxFlakeAttr;
      NIX_BUILDER_IMAGE = nixBuilderImage;
      BUILDER_FALLBACK = if builderFallback then "true" else "false";
      NIX_VOLUME = "spindrift-nix";
    };

  knobs = {
    podmanNetwork = {
      env = "PODMAN_NETWORK";
      group = "infra";
      doc = "--network value for podman run; empty applies no flag (podman NAT default); set to 'pasta' to restrict egress";
      flakeOption = true;
      nixSubPath = "network.podman";
      boxEnv = false;
    };
  };
}
