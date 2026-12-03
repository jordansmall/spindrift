# Pinned dogfood exception (issue #6998, ADR 0073): the dogfood runs these
# Connectors in primary mode. A Driver Connector is the Driver in place
# of the native Strategy, with no fallback. A backend row cannot be listed: the
# module refuses `primary` on one (issue #7456).
# Dropping a name here restores the native path without a code revert. A row is
# never in both this list and nix/dogfood-shadow.nix (flake.nix asserts it);
# flake.nix reads both, and nix/fixtures.nix's mirror derives each
# Driver row from nix/connector-dirs.nix via `dogfoodDriverRows`, marking it
# primary through `primaryDrivers`. opencode (issue #7000) is listed: its
# native Strategy stays registered for every other Consumer, and dropping the
# name here restores it on the dogfood.
# claude and pi are not listed: they are cut over (issues #6799, #6878), have
# no native Strategy, and each Connector is the Driver for every Consumer.
[
  "opencode"
]
