# The runner-family rows (ADR 0069 decision 1), one per family of the `runtime`
# knob; lib/runners/index.nix derives the runtime enum and lookup from them.
# Field meanings are the rowFields `doc` entries in lib/renderers.nix. Order is
# load-bearing (the enum and quickstart's first value), so never
# builtins.readDir.
[
  (import ./oci.nix)
  (import ./bwrap.nix)
]
