# Parses one "<key> = N" line out of lib/image.nix's nixConfigFile for the
# lore-parity and go-check-env checks. Exactly one whole-line match is
# required: a second would win or lose by position alone.
key:
let
  imageNixText = builtins.readFile ../../../lib/image.nix;
  imageNixLines = builtins.filter builtins.isString (builtins.split "\n" imageNixText);
  pattern = "[[:space:]]*${key} = ([0-9]+)[[:space:]]*";
  lineMatches = builtins.filter (l: builtins.match pattern l != null) imageNixLines;
in
if lineMatches == [ ] then
  throw "nix/checks/helpers/image-nix-setting.nix: no \"${key} = N\" line found anywhere in lib/image.nix -- has nixConfigFile been renamed or restructured?"
else if builtins.length lineMatches > 1 then
  throw "nix/checks/helpers/image-nix-setting.nix: found ${toString (builtins.length lineMatches)} \"${key} = N\" lines in lib/image.nix -- cannot tell which one nixConfigFile bakes."
else
  builtins.head (builtins.match pattern (builtins.head lineMatches))
