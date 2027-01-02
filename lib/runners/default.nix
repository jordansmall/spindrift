# The runner-family rows (ADR 0069 decision 1), one per family of the `runtime`
# knob. Field meanings are the rowFields `doc` entries in lib/renderers.nix.
# Order is load-bearing (the enum and quickstart's first value), so never
# builtins.readDir.
# Row fields: docs/reference.md "Runner family rows".
[
  (import ./oci.nix)
  (import ./bwrap.nix)
]
