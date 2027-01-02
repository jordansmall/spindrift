# The Dispatch kind descriptor rows (ADR 0056), rendered into
# dispatchkind/kinds_gen.go by renderDispatchKindsGo, whose rowFields table
# defines the fields. Order is load-bearing: it is dispatchkind.All's order, the
# daemon's default pool order, so never builtins.readDir.
# Row rules: docs/reference.md "Dispatch kind rows".
[
  (import ./work.nix)
  (import ./research.nix)
  (import ./butler.nix)
  (import ./recover.nix)
  (import ./security.nix)
]
