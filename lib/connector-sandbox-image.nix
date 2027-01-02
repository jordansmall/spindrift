# The Connector sandbox image: connector-host alone, so a Connector runs in a
# container holding nothing beyond the one static binary. It declares no
# `config.Env` on purpose: the Box image's Env would hand a sandboxed Connector
# ambient configuration it never needs.
{
  pkgs,
  # The Linux build of connector-host (lib/harness-core.nix), not the host's.
  connectorHost,
  # Overridden only by the escape-test image (issue #7017), so loading it never
  # replaces the real one.
  name ? "spindrift-connector-sandbox",
}:
pkgs.dockerTools.buildLayeredImage {
  inherit name;
  tag = "latest";
  contents = [ connectorHost ];
  config = {
    Entrypoint = [ "${connectorHost}/bin/connector-host" ];
    # Numeric, so no /etc/passwd is needed in an image that has no /etc.
    User = "65534:65534";
    WorkingDir = "/";
  };
}
