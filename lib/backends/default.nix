# The backend descriptor registry (ADR 0005/0007), rendered into
# backend/registry_gen.go by renderBackendRegistryGo (lib/renderers.nix): its
# rowFields `doc` entries define the fields and its knownFields names each
# Nix-only field's reader. A plain list, as lib/env-schema.nix imports it with
# no `lib`. Order is load-bearing: both axes' choice orders derive from it.
[
  (import ./github.nix)
  (import ./git.nix)
  (import ./local.nix)
  (import ./jira.nix)
  (import ./forgejo.nix)
]
