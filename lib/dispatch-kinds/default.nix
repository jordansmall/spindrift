# The Dispatch kind descriptor rows (ADR 0056), one per kind in its own sibling
# file; renderDispatchKindsGo (lib/renderers.nix) renders them into
# dispatchkind/kinds_gen.go, and its rowFields table defines the fields. Order
# is load-bearing: it is dispatchkind.All's order, the daemon's default pool
# order, so never builtins.readDir.
[
  (import ./work.nix)
  (import ./research.nix)
  (import ./butler.nix)
  (import ./recover.nix)
  (import ./security.nix)
]
