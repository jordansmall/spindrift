# Pinned dogfood exception (issues #6797, #6810, ADR 0073): the dogfood
# otherwise mimics a new Consumer, but runs these Connectors in shadow mode
# until each is promoted to primary. A Driver Connector replays
# Pass logs; a backend Connector would sample its reads at the row's
# `shadowEvery` rate. opencode (issue #6874) shadowed here until promoted to
# primary in nix/dogfood-primary.nix (issue #7000); pi (issue #6876) did too
# (issue #7001). claude (issue #6799), pi (issue #6878) and opencode (issue
# #6877) are cut over, with no native Strategy left to shadow.
# Its own file, not a nix/dogfood-defaults.nix leaf, because flake.nix sets
# `spindrift.connectors.<name>.shadow` at flake level, where that file's
# `system` argument does not exist. flake.nix reads the list from here;
# nix/fixtures.nix's mkHarness mirror reads it too and derives each Driver row
# from nix/connector-dirs.nix, so adding a name is the only edit. A Connector
# promoted to primary moves to nix/dogfood-primary.nix.
[ ]
