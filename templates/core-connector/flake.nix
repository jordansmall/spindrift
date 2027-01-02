{
  description = "A spindrift consumer on core plus the github Connector — headless coding agents, one disposable container per issue";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    spindrift.url = "github:jordansmall/spindrift?dir=core";
    # Core carries no Connector: this Consumer takes only the github row. Add
    # another (`?dir=connectors/forgejo`) the same way and register its
    # `connectorData`.
    spindrift-github = {
      url = "github:jordansmall/spindrift?dir=connectors/github";
      inputs.core.follows = "spindrift";
    };
  };

  outputs =
    inputs@{
      flake-parts,
      spindrift,
      spindrift-github,
      ...
    }:
    flake-parts.lib.mkFlake { inherit inputs; } {
      systems = [
        "aarch64-darwin"
        "aarch64-linux"
        "x86_64-linux"
      ];

      imports = [ spindrift.flakeModules.default ];

      spindrift.connectorData = [ spindrift-github.connectorData ];

      perSystem =
        { config, pkgs, ... }:
        {
          devShells.default = pkgs.mkShell { packages = [ config.packages.spindrift ]; };

          # Unset options under `perSystem.spindrift` keep spindrift's own
          # defaults (docs/flake-options.md). Secrets are runtime env: copy
          # harness.env.example to harness.env.
          spindrift = {
            # `p` is the image's Linux nixpkgs, not your host's.
            infra.image.packages = p: [ p.go ];

            # Warm any dependency caches after the clone (runs in the work tree).
            infra.image.prefetch = "go mod download || true";
          };
        };
    };
}
